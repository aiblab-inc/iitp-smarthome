import fs from 'fs';
import path from 'path';
import crypto from 'crypto';
import grpc from '@grpc/grpc-js';
import protoLoader from '@grpc/proto-loader';
import Redis from 'ioredis';
import protobuf from 'protobufjs';
import { createLogger, runWithTrace } from 'omnihub-shared-js';
import { Environment, RuntimeService, Logger, LogLevel, LogFormat } from '@matter/main';
import * as AllClusters from '@matter/main/clusters';
import { BasicInformationCluster, GeneralCommissioning, DoorLock } from '@matter/main/clusters';
import { ClusterId, EndpointNumber, NodeId } from '@matter/main/types';
import { CommissioningController } from '@project-chip/matter.js';
import { NodeStates } from '@project-chip/matter.js/device';
import { backfillColdStartState } from './backfill.js';
import { buildCommissionPlan } from './commission-plan.js';
import { normalizeAttrValue } from './normalize.js';
import { makeKeyedSerializer } from './serialize.js';

const __dirname = import.meta.dirname;
const log = createLogger('matter');

// --- matter.js 라이브러리 로그 → 공유 pino 브리지 (svc-matter.md·logging.md §3) ---
// matter.js 자체 로그(기본 plaintext/ANSI)를 omnihub pino 로 흡수해 단일 JSON 스트림
// (ts/level/service/trace/msg)에 합친다. floor=MATTER_LOG_LEVEL(기본 info; matter.js DEBUG
// firehose 차단) · NOTICE→info 매핑(pino 에 notice 없음) · src:"matter.js"+facility 태그.
// ⚠️ 2중 게이트: MATTER_LOG_LEVEL 은 matter.js 발화를, omnihub LOG_LEVEL 은 pino 출력을 각각
// 게이트한다(AND). matter.js debug 를 보려면 둘 다 debug 로 설정.
const MATTER_TO_PINO = {
  [LogLevel.DEBUG]: 'debug',
  [LogLevel.INFO]: 'info',
  [LogLevel.NOTICE]: 'info',
  [LogLevel.WARN]: 'warn',
  [LogLevel.ERROR]: 'error',
  [LogLevel.FATAL]: 'fatal',
};
const MATTER_LEVEL_FLOOR = {
  debug: LogLevel.DEBUG, info: LogLevel.INFO, notice: LogLevel.NOTICE,
  warn: LogLevel.WARN, warning: LogLevel.WARN, error: LogLevel.ERROR, fatal: LogLevel.FATAL,
};
Logger.level = MATTER_LEVEL_FLOOR[String(process.env.MATTER_LOG_LEVEL || '').trim().toLowerCase()] ?? LogLevel.INFO;
{
  const dest = Logger.destinations.default;
  dest.format = LogFormat.formats.plain; // ANSI 제거 — pino 가 JSON 으로 래핑
  dest.write = (text, message) => {
    log[MATTER_TO_PINO[message.level] ?? 'info'](text, { src: 'matter.js', facility: message.facility });
  };
}

// ── ClusterType 조회 맵 (DM7) ─────────────────────────────────────────────────
const clusterById = new Map();
for (const exported of Object.values(AllClusters)) {
  if (exported && typeof exported === 'object' && typeof exported.id === 'number') {
    clusterById.set(exported.id, exported);
  }
}

function attrTypeName(schema) {
  if (!schema) return 'uint8';
  const ctor = schema.constructor?.name ?? '';
  if (/bool/i.test(ctor) || schema.type === 8)  return 'bool';
  if (/enum/i.test(ctor))                        return 'enum';
  if (/int8(?!6)/i.test(ctor))                   return 'int8';
  if (/int16/i.test(ctor) || schema.type === 0)  return 'int16';
  if (/int32/i.test(ctor))                       return 'int32';
  if (/uint16/i.test(ctor))                      return 'uint16';
  if (/uint32/i.test(ctor))                      return 'uint32';
  return 'uint8';
}

function extractAttributeMeta(name, attr) {
  const tlv = attr?.schema;
  const entry = { attribute: name, type: attrTypeName(tlv), unit: '' };
  if (typeof tlv?.bounds?.min === 'number') entry.min = tlv.bounds.min;
  if (typeof tlv?.bounds?.max === 'number') entry.max = tlv.bounds.max;
  if (entry.type === 'enum') {
    const byValue = tlv?.byValue ?? tlv?.enum;
    if (byValue) entry.values = Object.keys(byValue).map(Number).filter(n => !isNaN(n));
  }
  return entry;
}

function extractClusterMeta(clusterId) {
  const schema = clusterById.get(clusterId);
  if (!schema) return { cl_name: '', commands: [], writable_attributes: [] };
  return {
    cl_name: schema.name ?? '',
    commands: Object.keys(schema.commands ?? {}),
    writable_attributes: Object.entries(schema.attributes ?? {})
      .filter(([, attr]) => (attr.schema?.access?.rw ?? '').includes('W'))
      .map(([name, attr]) => extractAttributeMeta(name, attr)),
  };
}

// ── 환경변수 ─────────────────────────────────────────────────────────────────
const REGULATORY_COUNTRY = process.env.MATTER_REGULATORY_COUNTRY ?? 'XX';
// 0.17.1부터 test PAA 인증서 기본 허용으로 변경됨. false 명시 시에만 제한.
const ACCEPT_TEST_CERTS  = process.env.MATTER_ACCEPT_TEST_CERTS !== 'false';
const DISABLE_BLE        = process.env.MATTER_DISABLE_BLE !== 'false';

// ── 경로 설정 ─────────────────────────────────────────────────────────────────
function getRuntimeDirectory() {
  const dirs = ['/var/run/omnihub', '/tmp/omnihub'];
  for (const dir of dirs) {
    try {
      if (!fs.existsSync(dir)) fs.mkdirSync(dir, { recursive: true });
      const probe = path.join(dir, '.write_test');
      fs.writeFileSync(probe, '');
      fs.unlinkSync(probe);
      return dir;
    } catch { /* try next */ }
  }
  return '/tmp/omnihub';
}

function getStorageDirectory() {
  if (process.env.OMNIHUB_VAR_DIR) return process.env.OMNIHUB_VAR_DIR;
  const dirs = ['/var/lib/omnihub', path.join(process.env.HOME ?? '/tmp', '.omnihub')];
  for (const dir of dirs) {
    try {
      if (!fs.existsSync(dir)) fs.mkdirSync(dir, { recursive: true });
      const probe = path.join(dir, '.write_test');
      fs.writeFileSync(probe, '');
      fs.unlinkSync(probe);
      return dir;
    } catch { /* try next */ }
  }
  return '/tmp/omnihub';
}

const RUNTIME_DIR  = getRuntimeDirectory();
const SOCKET_PATH        = path.join(RUNTIME_DIR, 'matter-grpc.sock');
const REDIS_SOCKET       = path.join(RUNTIME_DIR, 'redis.sock');
const STORAGE_DIR        = getStorageDirectory();
const COMMAND_TIMEOUT_MS = 15_000;

// gRPC listen 엔드포인트: OMNIHUB_MATTER_GRPC 미설정 시 UDS 소켓 경로를 기본값으로 한다.
// "unix:/path"=UDS, "host:port"=TCP (개발환경 옵션).
function resolveGrpcEndpoint(target) {
  if (target.startsWith('unix:')) {
    const p = '/' + target.slice('unix:'.length).replace(/^\/+/, '');
    return { uds: true, path: p, bind: `unix:${p}` };
  }
  // TCP: bind 는 전 인터페이스(0.0.0.0:port), addr(=dial/manifest 광고)는 host:port 유지.
  const port = target.slice(target.lastIndexOf(':') + 1);
  return { uds: false, addr: target, bind: `0.0.0.0:${port}` };
}
const GRPC_ENDPOINT = resolveGrpcEndpoint(process.env.OMNIHUB_MATTER_GRPC || `unix:${SOCKET_PATH}`);

const timeout = (ms, label) =>
  new Promise((_, rej) => setTimeout(() => rej(new Error(`${label} timed out after ${ms}ms`)), ms));

log.info('Matter Service starting', { runtimeDir: RUNTIME_DIR, storageDir: STORAGE_DIR, event: 'service.starting' });

// ── Redis ─────────────────────────────────────────────────────────────────────
const redis = fs.existsSync(REDIS_SOCKET)
  ? new Redis({ path: REDIS_SOCKET })
  : (() => {
      const addr = process.env.REDIS_ADDR || '127.0.0.1:6379';
      const [h, p] = addr.split(':');
      log.warn('Redis UDS socket not found, falling back to TCP', { addr });
      return new Redis({ host: h, port: Number(p) || 6379 });
    })();

// ── Self-heartbeat (omnihub:sys:health:matter) ──────────────────────────────────
const HEALTH_TTL_S = 15;
const HEALTH_INTERVAL_MS = 5000;
let healthTimer = null;
// sweep 타이머 핸들 — 종료 시 clearInterval 로 정리(healthTimer 와 동일 패턴, 누수·이벤트루프 잔존 방지).
let pendingSweepTimer = null;
let guestSweepTimer = null;
function startHealthHeartbeat() {
  const key = 'omnihub:sys:health:matter';
  const beat = () => redis.set(key, new Date().toISOString(), 'EX', HEALTH_TTL_S)
    .catch(e => log.warn('health heartbeat write failed', { err: e.message }));
  beat(); // 즉시 1회
  healthTimer = setInterval(beat, HEALTH_INTERVAL_MS);
}

// ── Manifest (정규 — redis-keys §8.1) ────────────────────────────────────────────
const MATTER_MANIFEST = JSON.stringify({
  name: 'matter',
  version: '1.0.0',
  sockets: { grpc: GRPC_ENDPOINT.uds ? GRPC_ENDPOINT.path : GRPC_ENDPOINT.addr },
  tools: [],
  // events[] = Agent 가 동적 구독하는 채널 집합(svc-matter.md). commissioning_result 는
  // Agent 가 구독하지 않으므로(Gateway 만 WS 푸시용 하드코딩 구독) 미포함 — matter 는 계속 발행.
  events: [
    'omnihub:event:device:attribute_changed',
    'omnihub:event:device:availability',
    'omnihub:event:device:matter_event',
    'omnihub:event:device:queued_result',
    'omnihub:event:device:catalog',
    'omnihub:event:device:node_removed',
  ],
  context_contributions: {},
});

async function registerManifest() {
  await redis.hset('omnihub:sys:services', 'matter', MATTER_MANIFEST); // HSET 먼저
  await redis.publish('omnihub:event:sys:service_manifest', 'matter');  // PUBLISH 이후(DM4)
}

// ── X2 Redis 재미러(redis-keys §11.6) ───────────────────────────────────────────
// Redis 전체 유실(재시작) 시 인메모리 소유 상태 재구축: manifest + 노드별 cluster_meta +
// availability(현재 NodeStates 파생). health 는 heartbeat 가 자동 복구.
// 물리 Active Scan(기기 재탐색)은 서비스 자기 재시작에만 — 여기서는 수행하지 않는다.
// 단, attr 값(cl:*)은 ephemeral redis 유실 시 콜드스타트로만 한정해 backfillColdStartState 가
// 능동 read+publish 로 복구한다(L1). 평시 재연결·blip(cl:* 생존)은 skip → I/O 0 정신 보존.
async function reMirrorOwnedState() {
  try {
    await registerManifest();
    const nodeIds = controller.getCommissionedNodes();
    for (const matterNodeId of nodeIds) {
      const node = await controller.getNode(matterNodeId);
      const nodeId = toOmniNodeId(matterNodeId);
      await hsetClusterMeta(node).catch(e => log.warn('re-mirror cluster_meta failed', { nodeId, err: e.message }));
      // matter.js PairedNode 공개 접근자 = node.connectionState(NodeStates) — node.state 아님(undefined).
      await setNodeAvailability(node, nodeId, node.connectionState).catch(e => log.warn('re-mirror availability failed', { nodeId, err: e.message }));
      // L1 — 콜드스타트(cl:* 부재)에만 attr 값 backfill+publish (멤버십·값·프론트 WS 일괄 복구).
      // availability(위)가 availabilityState 를 먼저 채우므로 sleeping 가드가 정확히 동작.
      // D30 M1: 공용 in-flight 래퍼 경유 — on-online 백필과의 동시 실행(중복 publish) 차단.
      await runColdStartBackfill(node, nodeId)
        .catch(e => log.warn('cold-start attr backfill failed (X2)', { nodeId, err: e.message }));
    }
    log.info('Redis re-mirror complete (X2)', { nodes: nodeIds.length });
  } catch (e) {
    log.error('Redis re-mirror failed (X2)', { err: e.message });
  }
}

// ioredis 'ready' 는 매 (재)연결마다 발화 → 첫 ready(초기 연결)는 스킵, 이후 재연결에만 재미러.
let _redisReadyOnce = false;
redis.on('ready', () => {
  if (!_redisReadyOnce) { _redisReadyOnce = true; return; }
  log.info('Redis reconnect detected (ready) — re-mirroring owned state (X2)');
  reMirrorOwnedState();
});

// ── Protobuf ──────────────────────────────────────────────────────────────────
const protoRoot = new protobuf.Root();
protoRoot.resolvePath = (_origin, target) =>
  path.resolve(__dirname, '../../packages/proto', target);
// keepCase:true — protobufjs 기본값(camelCase)을 쓰면 publish* 의 snake_case
// payload 키(node_id, int32_val, triggered_by 등)가 .proto 필드(camelCase nodeId..)와
// 어긋나 통째로 드롭된다(node_id="" / value=null). proto 정의대로 snake_case 유지.
const eventsProto = protoRoot.loadSync(
  path.resolve(__dirname, '../../packages/proto/events.proto'),
  { keepCase: true },
);
const AttributeChangedEvent    = eventsProto.lookupType('omnihub.events.AttributeChangedEvent');
const CommissioningResultEvent = eventsProto.lookupType('omnihub.events.CommissioningResultEvent');
const NodeRemovedEvent         = eventsProto.lookupType('omnihub.events.NodeRemovedEvent');
// D22-3 신규(M2·M3·M4) — Phase B/C에서 발행. 토대로 미리 lookup.
const MatterEventMsg           = eventsProto.lookupType('omnihub.events.MatterEventMsg');
const AvailabilityChangedEvent = eventsProto.lookupType('omnihub.events.AvailabilityChangedEvent');
const QueuedCommandFailedEvent = eventsProto.lookupType('omnihub.events.QueuedCommandFailedEvent');

// ── node_id 변환 ──────────────────────────────────────────────────────────────
// OmniHub node_id = "node-{matterNodeId(bigint)}"
function toOmniNodeId(matterNodeId) {
  return `node-${matterNodeId.toString()}`;
}
function toMatterNodeId(nodeId) {
  return NodeId(BigInt(nodeId.replace('node-', '')));
}

// ── Helpers ───────────────────────────────────────────────────────────────────
function structToObj(struct) {
  if (!struct?.fields) return {};
  const out = {};
  for (const [k, v] of Object.entries(struct.fields)) {
    if (v.numberValue != null)  out[k] = v.numberValue;
    else if (v.boolValue != null)  out[k] = v.boolValue;
    else if (v.stringValue != null) out[k] = v.stringValue;
  }
  return out;
}

function toPascalCase(s) {
  return s[0].toUpperCase() + s.slice(1);
}

function traceIdsOf(call) {
  const get = key => { const m = call.metadata?.get(key); return m?.length ? m[0] : ''; };
  const reqId  = get('x-request-id');
  const corrId = get('x-correlation-id') || reqId;
  return { reqId, corrId };
}

function traceLog(call) {
  // X5 ambient(1044 wrapHandlersWithTrace→runWithTrace + logger mixin)가 핸들러 내 모든
  // 로그에 trace 를 자동 주입하므로 child 바인딩(withTrace)은 불요. 병용하면 mixin(동적)과
  // child(정적)가 이중으로 붙어 trace 필드가 중복 방출된다(라이브 E2E 2026-06-23). plain log 반환.
  void call;
  return log;
}

// X5 — gRPC 핸들러 일괄 ambient 래핑: call.metadata 의 trace 를 ALS 컨텍스트로 확립한 뒤
// 원 핸들러를 실행 → 핸들러 내부 모든 log 호출이 trace 자동 방출(reqLog 병존·호환).
function wrapHandlersWithTrace(handlers) {
  const wrapped = {};
  for (const [name, fn] of Object.entries(handlers)) {
    wrapped[name] = (call, callback) => {
      const { reqId, corrId } = traceIdsOf(call);
      return runWithTrace(reqId, corrId, () => fn(call, callback));
    };
  }
  return wrapped;
}

// RemoveNode 이후 in-flight attributeReport/state 전이가 정리된 키를 재생성하는 레이스 차단(M5).
const removedNodes = new Set();

// DM4: HSET 먼저, PUBLISH 이후 (Agent가 이벤트 수신 후 HGETALL 시 최신 보장)
async function publishAttributeChange(nodeId, ep, cl, attribute, value, triggeredBy = 'device', transactionId = '') {
  if (removedNodes.has(nodeId)) return;  // 삭제된 노드의 늦은 report 무시(writer-owns)
  // D30 M1: 루트 엔드포인트(ep0) 차단 — 앱 기기가 아니며(reg·agent·UI 는 ep≥1 만 소비),
  // 루트 진단 클러스터(cl51 rebootCount 등) 구독 이벤트가 node-X:0 인덱스 오염을 실측 유발.
  if (ep === 0) return;
  // M3(D30): struct/bitmap → 의미 스칼라·JSON 정규화 — "[object Object]" HSET·발행 차단.
  value = normalizeAttrValue(cl, attribute, value);
  const stateKey = `omnihub:state:device:attr:${nodeId}:${ep}`;
  await redis.hset(stateKey, `cl:${cl}:${attribute}`, String(value));
  await redis.sadd('omnihub:state:device:attr:index', `${nodeId}:${ep}`);

  const payload = {
    ts: new Date().toISOString(),
    node_id: nodeId, ep, cl, attribute,
    triggered_by: triggeredBy, transaction_id: transactionId,
  };
  // M8: proto oneof(bool_val/int32_val/double_val/string_val) 타입별 분기.
  if (typeof value === 'boolean')                                 payload.bool_val = value;
  else if (typeof value === 'string')                            payload.string_val = value;
  else if (typeof value === 'number' && Number.isInteger(value)) payload.int32_val = value;
  else if (typeof value === 'number')                            payload.double_val = value;
  else                                                           payload.string_val = String(value);

  const buf = AttributeChangedEvent.encode(AttributeChangedEvent.create(payload)).finish();
  await redis.publish('omnihub:event:device:attribute_changed', buf);
}

// ── M2: Matter 프로토콜 Event 전량 패스스루 (DM4·M2) ────────────────────────────
// 일회성 이벤트(OperationCompletion·LockOperation·InitialPress 등). PUBLISH only(상태 캐시
// 미오염). DuckDB evt: 적재는 Agent 소관(D22-6). payload 는 Struct(스키마 무관여 DM7).
const EVENT_PRIORITY = { 0: 'debug', 1: 'info', 2: 'critical' };

function jsonSafe(_k, v) { return typeof v === 'bigint' ? v.toString() : v; }
// google.protobuf.Struct Value 는 protobufjs 번들 공통타입이라 camelCase 필드만 인식(keepCase 무관).
function objToStruct(obj) {
  const fields = {};
  for (const [k, v] of Object.entries(obj ?? {})) {
    if (typeof v === 'boolean')      fields[k] = { boolValue: v };
    else if (typeof v === 'number')  fields[k] = { numberValue: v };
    else if (typeof v === 'bigint')  fields[k] = { stringValue: v.toString() };  // NodeId 등 64-bit
    else if (typeof v === 'string')  fields[k] = { stringValue: v };
    else if (v == null)              fields[k] = { nullValue: 0 };
    else                             fields[k] = { stringValue: JSON.stringify(v, jsonSafe) };  // 복합(bigint 포함)
  }
  return { fields };
}

async function publishMatterEvent(nodeId, ep, cl, eventName, ev) {
  if (removedNodes.has(nodeId)) return;
  const msg = MatterEventMsg.create({
    ts: new Date().toISOString(),  // 수신 시각(epochTimestamp 단위 모호 회피, dedup 은 event_number)
    node_id: nodeId, ep, cl, event: eventName,
    priority: EVENT_PRIORITY[ev.priority] ?? String(ev.priority ?? ''),
    event_number: typeof ev.eventNumber === 'bigint' ? ev.eventNumber.toString() : (ev.eventNumber ?? 0),
    payload: objToStruct(ev.data),
  });
  const buf = MatterEventMsg.encode(msg).finish();
  await redis.publish('omnihub:event:device:matter_event', buf);
  log.debug('matter_event published', { nodeId, ep, cl, matter_event: eventName });
}

async function publishCommissioningResult(success, nodeId, reason, commissionId = '') {
  const buf = CommissioningResultEvent.encode(
    CommissioningResultEvent.create({
      success, node_id: nodeId, reason, commission_id: commissionId,
    }),
  ).finish();
  await redis.publish('omnihub:event:device:commissioning_result', buf);
}

// ── 커미셔닝 진행 상태 (svc-matter DM2 §1-1) ──────────────────────────────────
// writer = Matter(커미셔닝 생명주기 소유자). Gateway 는 GET /api/devices/commission/{id}
// 로 읽기만 한다. TTL 10분 — 만료 후 조회는 404.
const COMMISSION_STATE_TTL_S = 600;
const commissionStateKey = id => `omnihub:state:device:commission:${id}`;

async function setCommissionState(commissionId, state) {
  if (!commissionId) return;  // 상관관계 미지정 호출(구 클라이언트) 방어 — 커미셔닝 자체는 진행
  await redis.set(
    commissionStateKey(commissionId), JSON.stringify(state), 'EX', COMMISSION_STATE_TTL_S,
  );
}

// knownAddress 가 있으면 matter.js 는 discovery 를 통째로 건너뛰고 그 주소로 직행한다
// (MatterController.commission — identifierData 무시). 대신 **폴백이 없으므로** IP 가
// stale/도달불가일 때의 mDNS 재시도는 여기서 직접 2차 호출로 구현한다.
async function runCommission(plan, reqLog) {
  const commissioning = {
    regulatoryLocation: GeneralCommissioning.RegulatoryLocationType.IndoorOutdoor,
    regulatoryCountryCode: REGULATORY_COUNTRY,
  };

  if (plan.knownAddress) {
    try {
      return await controller.commissionNode({
        commissioning,
        discovery: {
          identifierData: plan.identifierData,
          knownAddress: plan.knownAddress,
          discoveryCapabilities: { ble: plan.ble },
        },
        passcode: plan.passcode,
      });
    } catch (err) {
      reqLog.warn('Known-address commissioning failed; falling back to mDNS discovery', {
        ip: plan.knownAddress.ip, port: plan.knownAddress.port, reason: err.message,
      });
    }
  }

  return await controller.commissionNode({
    commissioning,
    discovery: {
      identifierData: plan.identifierData,
      discoveryCapabilities: { ble: plan.ble },
    },
    passcode: plan.passcode,
  });
}

// M1: cluster_meta(cl 단위 전역) 발행 — 커미셔닝/기동 시 노드 보유 cl 전량 idempotent UPSERT.
async function hsetClusterMeta(node) {
  const metaByCl = {};
  for (const device of node.getDevices()) {
    for (const cc of device.getAllClusterClients()) {
      const cl = cc.id ?? 0;
      if (!(cl in metaByCl)) metaByCl[cl] = JSON.stringify(extractClusterMeta(cl));
    }
  }
  if (Object.keys(metaByCl).length) {
    await redis.hset('omnihub:state:device:cluster_meta', metaByCl);
  }
}

// ICD(배터리 슬리핑) 판별 — matter.js 네이티브 플래그 사용(svc-matter.md DM2.1·134).
// node.deviceInformation.isIntermittentlyConnected 는 matter.js 가 root endpoint(0)의
// serverList 에 ICDManagement(cl 0x0046=70) 포함 여부로 산출한다(NodePhysicalProperties) → root 기준 보장.
// (구 구현은 node.getDevices() 순회로 판별했으나, getDevices()는 app endpoint 만 반환해
//  root 클러스터를 못 봐 항상 false 였다 — 라이브러리 네이티브 플래그로 정렬해 해소.)
// meta 미초기화(never-connected) 노드에서는 deviceInformation 이 없을 수 있어 옵셔널 체인.
function isIcdNode(node) {
  return node.deviceInformation?.isIntermittentlyConnected === true;
}

// ── M4: availability 3-상태 정규화·전파 (DM2.1) ──────────────────────────────
const BRIDGED_DEVICE_BASIC_INFO_CL = 57;  // cl 0x39 — 브리지 하위 기기 reachable
// 노드/ep별 직전 availability (인메모리) — Reconnecting debounce + 변화 감지(중복 발행 방지)
const availabilityState = new Map();  // `${nodeId}:${ep}` → "online" | "offline" | "sleeping"

function epIsBridgedChild(device) {
  return device.getAllClusterClients().some(cc => (cc.id ?? 0) === BRIDGED_DEVICE_BASIC_INFO_CL);
}

// NodeStates → 직접 노드 availability. Reconnecting=null(직전 유지). (DM2.1 정규화 규칙)
function directAvailability(nodeState, isIcd) {
  if (nodeState === NodeStates.Connected)    return 'online';
  if (nodeState === NodeStates.Reconnecting) return null;   // debounce — 직전값 유지
  // Disconnected | WaitingForDeviceDiscovery
  return isIcd ? 'sleeping' : 'offline';
}

// 단일 ep availability 적용: 변화 시에만 HSET(availability)+HDEL(구 online/sleeping)+PUBLISH.
async function applyAvailability(nodeId, ep, avail) {
  if (avail == null) return;  // debounce
  if (removedNodes.has(nodeId)) return;  // 삭제된 노드의 늦은 전이 무시(M5)
  const key = `${nodeId}:${ep}`;
  if (availabilityState.get(key) === avail) return;  // 무변화 → 미발행
  availabilityState.set(key, avail);

  const stateKey = `omnihub:state:device:attr:${nodeId}:${ep}`;
  await redis.hset(stateKey, 'availability', avail);
  await redis.hdel(stateKey, 'online', 'sleeping');  // 구 2-불리언 폐기(M4 통합)
  await redis.sadd('omnihub:state:device:attr:index', key);

  const buf = AvailabilityChangedEvent.encode(AvailabilityChangedEvent.create({
    ts: new Date().toISOString(), node_id: nodeId, ep, state: avail,
  })).finish();
  await redis.publish('omnihub:event:device:availability', buf);
  log.info('availability changed', { nodeId, ep, state: avail });
}

// 노드 stateChanged 처리 — 직접 ep는 NodeStates 파생, 브리지 하위 ep는 캐스케이드.
// 브리지 하위의 정상시 per-child reachable은 reachableChanged 구독에서 갱신(아래).
async function setNodeAvailability(node, nodeId, nodeState) {
  const isIcd = isIcdNode(node);
  const direct = directAvailability(nodeState, isIcd);
  if (direct == null) return;  // Reconnecting debounce — 전 ep 직전값 유지

  const becameOnline = direct === 'online';
  for (const d of node.getDevices()) {
    if (epIsBridgedChild(d)) {
      // 브리지 캐스케이드: 브리지 非Connected → 하위 offline. Connected 시 per-child는
      // reachableChanged가 정밀 갱신(Q3: sim 브리지 부재 — 코드만, 직접노드만 검증).
      if (nodeState !== NodeStates.Connected) await applyAvailability(nodeId, d.number, 'offline');
      else await applyAvailability(nodeId, d.number, await bridgedChildReachable(node, d) ? 'online' : 'offline');
    } else {
      await applyAvailability(nodeId, d.number, direct);  // 브리지 하위는 sleeping 없음
    }
  }

  // online 전환 시 M3 pending 재전달 훅 (B2에서 구현).
  if (becameOnline) {
    await onNodeOnline(node, nodeId).catch(e => log.warn('onNodeOnline failed', { nodeId, err: e.message }));
    // D30 M1 — 후발 접속 노드 콜드스타트 백필: 부팅·redis 유실 시점에 노드가 미접속이었으면
    // reMirror 백필이 빈손으로 끝난다 → online 전이마다 재시도. ep별 cl:* 존재 skip 가드(ⓑ)로
    // 평시 재접속 blip 엔 read 0·publish 0 (hkeys 조회만).
    // ⚠️ 본 경로는 **전이(에지)** 에서만 돈다 — 커미셔닝은 완료 시점에 이미 Connected 라 에지가
    // 없다. 커미셔닝 직후 초기값은 Commission 핸들러가 직접 호출해 채운다(2026-08-21).
    runColdStartBackfill(node, nodeId)
      .catch(e => log.warn('on-online cold-start backfill failed', { nodeId, err: e.message }));
  }
}

// per-node availability 직렬화 — setNodeAvailability 는 ep 마다 await 가 있어, 동시 stateChanged 두 개가
// 멀티-ep(브리지) 노드에서 인터리브하면 늦게 끝난 옛 전이가 endpoint N≥2 에 stale 값을 쓴다. nodeId 별로
// 순차 실행해 차단(다른 노드는 독립). 직렬화 프리미티브는 serialize.js(단위 검증 가능).
const runNodeAvailability = makeKeyedSerializer();

// D30 M1 — 콜드스타트 백필 공용 래퍼: 노드당 동시 1개(in-flight 가드).
// 호출 지점이 2곳(reMirror·on-online 전이)이라, 미접속 노드에서 read 대기 중이던 reMirror 백필이
// 접속 순간 성공하며 on-online 백필과 동시 실행 → 중복 publish 되는 경합이 실측됨(2026-07-06).
// 두 지점 모두 본 래퍼를 경유해 노드당 단일 실행을 보장한다(후속 호출은 skip 가드 ⓑ가 no-op 처리).
const backfillInflight = new Set();
function runColdStartBackfill(node, nodeId) {
  if (backfillInflight.has(nodeId)) return Promise.resolve({ backfilled: 0, skipped: 0, inflight: true });
  backfillInflight.add(nodeId);
  return backfillColdStartState(
    { redis, publishAttributeChange, availabilityOf: (n, id) => nodeAvailability(id, n), log },
    node, nodeId,
  ).finally(() => backfillInflight.delete(nodeId));
}
function enqueueNodeAvailability(node, nodeId, nodeState) {
  return runNodeAvailability(nodeId, () => setNodeAvailability(node, nodeId, nodeState));
}

// 브리지 하위 ep의 cl57 reachable 읽기 (브리지 Connected 전제). 읽기 실패 시 online 가정.
async function bridgedChildReachable(node, device) {
  try {
    const cc = device.getClusterClientById(ClusterId(BRIDGED_DEVICE_BASIC_INFO_CL));
    const r = await cc?.getReachableAttribute?.();
    return r !== false;
  } catch { return true; }
}

// ── M3: FIFO 제어 추적 큐 + ICD pending 큐 (flow-device-event §3.1 · DM5.1) ──────
// FIFO 추적: 동시 제어 명령을 attributeReport와 순서 결합 → triggered_by(caller).
// 키잉: WriteAttribute=(n,ep,cl,attr) 정확 / InvokeCommand=(n,ep,cl) cluster-level
// (명령은 결과 attribute를 명령 시점에 모름). pop은 정확→cluster 순.
// 한계(best-effort, TTL 20s): 물리/주기 report가 창 내 도착 시 stale caller를 pop해 오태깅 가능.
const FIFO_TTL_MS = 20_000;
const controlTracking = new Map();  // fifoKey → [{tx, caller, ts}]
const fifoKey = (n, ep, cl, attr) => `${n}:${ep}:${cl}:${attr ?? ''}`;

function pushControlTracking(n, ep, cl, attr, tx, caller) {
  if (!caller && !tx) return;  // 추적 정보 없으면 미적재(device-origin으로 남김)
  const key = fifoKey(n, ep, cl, attr);
  const arr = controlTracking.get(key) ?? [];
  arr.push({ tx: tx || '', caller: caller || 'user', ts: Date.now() });
  controlTracking.set(key, arr);
}
function popControlTracking(n, ep, cl, attr) {
  const now = Date.now();
  for (const key of [fifoKey(n, ep, cl, attr), fifoKey(n, ep, cl, undefined)]) {  // 정확 → cluster
    const arr = controlTracking.get(key);
    if (!arr) continue;
    while (arr.length && now - arr[0].ts > FIFO_TTL_MS) arr.shift();  // 만료 청소
    if (arr.length) { const it = arr.shift(); if (!arr.length) controlTracking.delete(key); return it; }
  }
  return null;
}

// ICD pending 큐: 노드별·인메모리·TTL 5분. wake 시 순차 전달 + FIFO 재주입. (재시작 소실 수용)
const PENDING_TTL_MS = 5 * 60_000;
const PENDING_SWEEP_MS = 30_000;
const pendingQueue = new Map();  // nodeId → [item{kind,ep,cl,command|attribute,cmdArg|rawValue,transaction_id,caller,expires_at}]

function enqueuePending(nodeId, item) {
  const arr = pendingQueue.get(nodeId) ?? [];
  arr.push({ ...item, expires_at: Date.now() + PENDING_TTL_MS });
  pendingQueue.set(nodeId, arr);
}

// 실패만 발행 (성공은 attributeReport 자연 전파 — DM5.1).
async function publishQueuedFailed(nodeId, item, reason) {
  const buf = QueuedCommandFailedEvent.encode(QueuedCommandFailedEvent.create({
    ts: new Date().toISOString(), node_id: nodeId, ep: item.ep, cl: item.cl,
    command: item.command ?? item.attribute ?? '', transaction_id: item.transaction_id || '',
    caller: item.caller || '', reason,
  })).finish();
  await redis.publish('omnihub:event:device:queued_result', buf);
  log.debug('queued_result published', { nodeId, reason, ep: item.ep, cl: item.cl });
}

// 만료 sweep — EXPIRED 발행 후 제거.
function startPendingSweep() {
  pendingSweepTimer = setInterval(() => {
    const now = Date.now();
    for (const [nodeId, arr] of pendingQueue) {
      const live = [];
      for (const it of arr) {
        if (now > it.expires_at) publishQueuedFailed(nodeId, it, 'EXPIRED').catch(e => log.warn('EXPIRED publish failed', { err: e.message }));
        else live.push(it);
      }
      if (live.length) pendingQueue.set(nodeId, live); else pendingQueue.delete(nodeId);
    }
  }, PENDING_SWEEP_MS);
}

// pending 항목 실제 전달 (wake 시).
async function deliverPendingItem(node, item) {
  const device = node.getDeviceById(EndpointNumber(item.ep));
  if (!device) throw new Error(`Endpoint ${item.ep} not found`);
  const cc = device.getClusterClientById(ClusterId(item.cl));
  if (!cc) throw new Error(`Cluster ${item.cl} not found`);
  if (item.kind === 'write') {
    const setter = cc[`set${toPascalCase(item.attribute)}Attribute`];
    if (typeof setter !== 'function') throw new Error(`Attribute ${item.attribute} not writable`);
    await Promise.race([setter.call(cc, item.rawValue), timeout(COMMAND_TIMEOUT_MS, item.attribute)]);
  } else {
    const fn = cc[item.command];
    if (typeof fn !== 'function') throw new Error(`Command ${item.command} not found`);
    await Promise.race([fn.call(cc, item.cmdArg), timeout(COMMAND_TIMEOUT_MS, item.command)]);
  }
}

// online 전환 훅 — M3 pending 재전달. 성공=무발행 / 만료=EXPIRED / 전달오류=DELIVERY_FAILED.
async function onNodeOnline(node, nodeId) {
  const arr = pendingQueue.get(nodeId);
  if (!arr?.length) return;
  pendingQueue.delete(nodeId);
  log.debug('node online — delivering pending', { nodeId, count: arr.length });
  for (const item of arr) {
    if (Date.now() > item.expires_at) { await publishQueuedFailed(nodeId, item, 'EXPIRED'); continue; }
    // FIFO 재주입(caller 추적) → 이후 attributeReport가 triggered_by와 결합(ICD도 user/rule 추적 성립)
    pushControlTracking(nodeId, item.ep, item.cl, item.kind === 'write' ? item.attribute : undefined, item.transaction_id, item.caller);
    try { await deliverPendingItem(node, item); }            // 성공 → 무발행
    catch (err) { log.warn('pending delivery failed', { nodeId, err: err.message }); await publishQueuedFailed(nodeId, item, 'DELIVERY_FAILED'); }
  }
}

// gRPC metadata 에서 caller 추출 ("user" | "rule:{id}"). 미전달 시 '' (device-origin 유지).
function callerOf(call) {
  const m = call.metadata?.get('caller');
  return m?.length ? m[0] : '';
}

// ── M7: 게스트 시간한정 임시 출입 (DoorLock 257, DM5.3) ──────────────────────────
const DOORLOCK_CL = 257;
const GUEST_REGISTRY = 'omnihub:state:device:guest_credential';
const GUEST_SWEEP_MS = 60_000;

function genPin(len) {  // crypto 난수 ASCII 숫자열
  let s = '';
  while (s.length < len) s += crypto.randomInt(0, 10).toString();
  return s.slice(0, len);
}

// 빈 userIndex 선정: 1..total 스캔, userStatus==Available(또는 미점유). 없으면 throw.
async function findFreeUserSlot(cc, total) {
  for (let i = 1; i <= total; i++) {
    try {
      const u = await cc.getUser({ userIndex: i });
      if (u?.userStatus == null || u.userStatus === DoorLock.UserStatus.Available) return i;
    } catch { return i; }  // 조회 실패 슬롯은 비어있다고 가정
  }
  throw new Error('no free user slot');
}

// 만료 게스트 회수 sweep(60s): end_ts 경과 → ClearUser + 레지스트리 HDEL. best-effort
// (보안은 YearDaySchedule가 enforce). 레지스트리가 Redis라 matter 재시작에도 회수 책임 유지.
function startGuestSweep() {
  guestSweepTimer = setInterval(async () => {
    try {
      const all = await redis.hgetall(GUEST_REGISTRY);
      const now = Math.floor(Date.now() / 1000);
      for (const [key, json] of Object.entries(all)) {
        let g; try { g = JSON.parse(json); } catch { continue; }
        if (!g.end_ts || now <= g.end_ts) continue;
        try {
          const node = await controller.getNode(toMatterNodeId(g.node_id));
          const cc = node.getDeviceById(EndpointNumber(g.ep))?.getClusterClientById(ClusterId(DOORLOCK_CL));
          if (cc) await cc.clearUser({ userIndex: g.user_index });
        } catch (e) { log.warn('guest sweep clearUser failed', { key, err: e.message }); }
        await redis.hdel(GUEST_REGISTRY, key);
        log.info('guest credential swept (expired)', { key });
      }
    } catch (e) { log.warn('guest sweep failed', { err: e.message }); }
  }, GUEST_SWEEP_MS);
}

// 노드 대표 availability — M4 캐시(availabilityState) 재사용(Q4). 직접 노드는 전 ep 동일.
// GetNodes/GetNodeState 가 능동 평가 없이 이 캐시값을 반환(능동 read 는 M6 GetNodeState 전용).
function nodeAvailability(nodeId, node) {
  for (const d of node.getDevices()) {
    const a = availabilityState.get(`${nodeId}:${d.number}`);
    if (a) return a;
  }
  return node.isConnected ? 'online' : 'offline';  // 캐시 미형성 시 폴백
}

// M6: 노드(또는 특정 ep) 전 클러스터 스칼라 attribute 능동 read(requestFromRemote) →
// state:device:attr 캐시 갱신(자가치유). PUBLISH 없음(caller가 응답으로 동기화).
// 비스칼라(list/struct)·미가독 attribute는 skip. (대규모 노드 bulk-read 최적화는 후속.)
async function activeReadNode(node, nodeId, epFilter) {
  for (const device of node.getDevices()) {
    if (device.number === 0) continue;  // D30 M1: 루트 ep 제외(인덱스 오염 차단, publish 경로와 동일 정책)
    if (epFilter && device.number !== epFilter) continue;
    const stateKey = `omnihub:state:device:attr:${nodeId}:${device.number}`;
    for (const cc of device.getAllClusterClients()) {
      const cl = cc.id ?? 0;
      const attrs = cc.attributes ?? {};
      for (const attrName of Object.keys(attrs)) {
        const ac = attrs[attrName];
        if (typeof ac?.get !== 'function') continue;
        try {
          // M3(D30): 정규화 후 스칼라면 기록 — occupancy 등 알려진 struct 도 의미 스칼라로 포섭.
          const v = normalizeAttrValue(cl, attrName, await ac.get(true));  // requestFromRemote=true → 강제 원격 read
          if (typeof v === 'boolean' || typeof v === 'number' || typeof v === 'string') {
            await redis.hset(stateKey, `cl:${cl}:${attrName}`, String(v));
          }
        } catch { /* 미가독 attribute skip */ }
      }
    }
  }
}

// ── Dynamic Introspection (DM7) ───────────────────────────────────────────────
async function buildCatalog(node, nodeId) {
  const basicInfo = node.getRootClusterClient(BasicInformationCluster);
  let info = { vendor_name: 'Unknown', product_name: 'Unknown', firmware_version: 'Unknown', serial_number: 'Unknown' };
  if (basicInfo) {
    try {
      const [vn, pn, fv, sn] = await Promise.all([
        basicInfo.getVendorNameAttribute().catch(() => 'Unknown'),
        basicInfo.getProductNameAttribute().catch(() => 'Unknown'),
        basicInfo.getSoftwareVersionStringAttribute().catch(() => 'Unknown'),
        basicInfo.getSerialNumberAttribute().catch(() => 'Unknown'),
      ]);
      info = { vendor_name: vn, product_name: pn, firmware_version: fv, serial_number: sn };
    } catch { /* defaults 유지 */ }
  }

  const endpoints = node.getDevices().map(device => ({
    ep: device.number,
    device_type: device.deviceType ?? 0,
    // cc.id: ClusterClientObj는 내부적으로 ClusterType.id를 노출함
    clusters: device.getAllClusterClients().map(cc => ({
      cl: cc.id ?? 0,
      ...extractClusterMeta(cc.id ?? 0),
    })),
  }));

  return { node_id: nodeId, info, availability: 'online', endpoints };
}

// 초기 상태 선기록(구 primeNodeState)은 D30 M1 로 폐기 — backfillColdStartState 가 대체한다
// (skip 가드 멱등·triggered_by='backfill'·전 스칼라 attr 포섭). 구 prime 은 ①skip 가드 없음
// (평시 재시작 재발행) ②triggered_by='device'(콜드스타트 자동화 오발화 구멍) ③PRIME 서브셋
// 한계(ColorControl 누락)로 제거.
//
// ⚠️ 대체의 **호출 지점**은 3곳 전부 필요하다 — 백필 자체는 setNodeAvailability(online 전이)
// 안에 있는데 그건 에지 트리거라, 전이가 없는 진입로는 따로 불러줘야 한다:
//   ① reMirrorOwnedState(redis 재연결)  ② stateChanged online 전이(부팅 복원·후발 접속)
//   ③ Commission 성공 직후 ← D30 M1 당시 누락. 커미셔닝은 끝난 순간 이미 Connected 라
//      stateChanged 가 뜨지 않아 availability·cl:* 가 둘 다 비었다(2026-08-21 실사고:
//      시드 15대 전원 미기록, 값이 보이던 5대는 순전히 시뮬레이터의 주기적 변경 리포트).

// ── Node Subscription 설정 (DM2.1, DM4) ──────────────────────────────────────
// 구독 등록된 nodeId 집합 — setupNodeSubscription 멱등 가드. 부팅 루프와 Commission(동시·재호출 포함)이
// 같은 노드에 리스너를 이중 등록하면 attributeChanged/stateChanged/eventTriggered 가 double-publish 된다.
// RemoveNode 에서 delete 해 재커미셔닝 시 새 PairedNode 가 다시 구독되게 한다.
const subscribedNodes = new Set();

function setupNodeSubscription(node, matterNodeId) {
  const nodeId = toOmniNodeId(matterNodeId);
  if (subscribedNodes.has(nodeId)) return; // 이미 구독됨 — 리스너 중복 등록(double-publish) 방지
  subscribedNodes.add(nodeId);

  node.events.attributeChanged.on(({ path: { endpointId, clusterId, attributeName }, value }) => {
    // 브리지 하위 reachable(cl57) 변화 → 센서 속성이 아니라 availability 재산출(M4, Q3 코드만)
    if (clusterId === BRIDGED_DEVICE_BASIC_INFO_CL && attributeName === 'reachable') {
      applyAvailability(nodeId, endpointId, value ? 'online' : 'offline')
        .catch(err => log.error('reachable availability failed', { nodeId, err: err.message }));
      return;
    }
    // M3 FIFO: 제어 추적 큐 pop → caller(triggered_by)·transaction_id 결합(없으면 device-origin)
    const tracked = popControlTracking(nodeId, endpointId, clusterId, attributeName);
    publishAttributeChange(nodeId, endpointId, clusterId, attributeName, value, tracked?.caller ?? 'device', tracked?.tx ?? '')
      .catch(err => log.error('publishAttributeChange failed', { nodeId, err: err.message }));
  });

  // M4: NodeStates → availability 3-상태(Reconnecting debounce·ICD sleeping·브리지 캐스케이드)
  node.events.stateChanged.on(info => {
    enqueueNodeAvailability(node, nodeId, info) // per-node 직렬화(동시 전이 인터리브 stale-write 방지)
      .catch(err => log.error('stateChanged handler error', { nodeId, err: err.message }));
  });

  // M2: Matter 프로토콜 Event 전량 패스스루 → event:device:matter_event (PUBLISH only)
  node.events.eventTriggered.on(data => {
    const { endpointId, clusterId, eventName } = data.path ?? {};
    for (const ev of data.events ?? []) {
      publishMatterEvent(nodeId, endpointId, clusterId, eventName, ev)
        .catch(err => log.error('publishMatterEvent failed', { nodeId, err: err.message }));
    }
  });

}

// ── CommissioningController 초기화 ────────────────────────────────────────────
Environment.default.vars.set('storage.path', STORAGE_DIR);

// matter.js 의 sqlite 스토리지 드라이버는 FileStorageDriver 와 달리 namespace
// 디렉토리를 생성하지 않는다. 따라서 컨트롤러 storage 경로(STORAGE_DIR/<id>)를
// 미리 만들어 두지 않으면 fresh 설치나 storage 초기화 직후
// 'unable to open database file' (SQLITE_CANTOPEN) 로 크래시한다.
const CONTROLLER_ID = 'omnihub-controller';
fs.mkdirSync(path.join(STORAGE_DIR, CONTROLLER_ID), { recursive: true });

const controller = new CommissioningController({
  environment: { environment: Environment.default, id: CONTROLLER_ID },
  autoConnect: false,
  adminFabricLabel: 'OmniHub',
});
await controller.start();
log.info('CommissioningController started', { storageDir: STORAGE_DIR, event: 'service.controller_ready' });

// 기존 commissioned 노드 복원 (서비스 재시작 시)
for (const matterNodeId of controller.getCommissionedNodes()) {
  const node = await controller.getNode(matterNodeId);
  setupNodeSubscription(node, matterNodeId);
  if (!node.isConnected) node.connect();
  await hsetClusterMeta(node).catch(e => log.warn('cluster_meta restore failed', { err: e.message }));
  log.info('Restored commissioned node', { nodeId: toOmniNodeId(matterNodeId), event: 'device.restored' });
}

// ── gRPC 핸들러 ───────────────────────────────────────────────────────────────
const matterServiceHandlers = {

  GetNodes: async (call, callback) => {
    const reqLog = traceLog(call);
    reqLog.debug('gRPC GetNodes called');
    try {
      const nodes = await Promise.all(
        controller.getCommissionedNodes().map(async matterNodeId => {
          const nodeId = toOmniNodeId(matterNodeId);
          const node   = await controller.getNode(matterNodeId);
          return {
            node_id: nodeId,
            availability: nodeAvailability(nodeId, node),  // M4 캐시 3-상태 재사용(Q4)
            endpoints: node.getDevices().map(d => ({
              ep: d.number, device_type: d.deviceType ?? 0,
              clusters: d.getAllClusterClients().map(cc => ({ cl: cc.id ?? 0, ...extractClusterMeta(cc.id ?? 0) })),
            })),
          };
        }),
      );
      callback(null, { nodes });
    } catch (err) {
      reqLog.error('GetNodes failed', { err: err.message });
      callback({ code: grpc.status.INTERNAL, details: err.message });
    }
  },

  GetNodeState: async (call, callback) => {
    const reqLog = traceLog(call);
    const { node_id, ep } = call.request;
    reqLog.debug('gRPC GetNodeState called', { node_id, ep });
    try {
      const node = await controller.getNode(toMatterNodeId(node_id));
      const avail = nodeAvailability(node_id, node);
      const epFilter = (typeof ep === 'number' && ep > 0) ? ep : null;  // 0/미지정=노드 전체
      // M6: 능동 read + 캐시 갱신(자가치유). sleeping ICD는 도달 불가 → force-read 안 함(캐시 last-known).
      if (avail !== 'sleeping') {
        await activeReadNode(node, node_id, epFilter)
          .catch(e => reqLog.warn('active read partial', { node_id, err: e.message }));
      }
      const devices = epFilter ? node.getDevices().filter(d => d.number === epFilter) : node.getDevices();
      callback(null, {
        node_id,
        availability: avail,  // M4 캐시 3-상태(능동 read는 위에서 캐시 HSET 갱신)
        endpoints: devices.map(d => ({
          ep: d.number, device_type: d.deviceType ?? 0,
          clusters: d.getAllClusterClients().map(cc => ({ cl: cc.id ?? 0, ...extractClusterMeta(cc.id ?? 0) })),
        })),
      });
    } catch (err) {
      reqLog.error('GetNodeState failed', { node_id, err: err.message });
      callback({ code: grpc.status.NOT_FOUND, details: `Node ${node_id} not found` });
    }
  },

  InvokeCommand: async (call, callback) => {
    const reqLog = traceLog(call);
    const { node_id, ep, cl, command, params, transaction_id } = call.request;
    reqLog.debug('gRPC InvokeCommand', { node_id, ep, cl, command, transaction_id });
    try {
      const node = await controller.getNode(toMatterNodeId(node_id));

      const device = node.getDeviceById(EndpointNumber(ep));
      if (!device) return callback(null, { ok: false, error: `Endpoint ${ep} not found on ${node_id}` });

      const cc = device.getClusterClientById(ClusterId(cl));
      if (!cc) return callback(null, { ok: false, error: `Cluster ${cl} not found on endpoint ${ep}` });

      const commandFn = cc[command];
      if (typeof commandFn !== 'function') {
        return callback(null, { ok: false, error: `Command '${command}' not found on cluster ${cl}` });
      }

      // 무인자(void) 커맨드(on/off/toggle/lock 등)에 빈 객체 {} 를 넘기면 matter.js 가
      // ValidationDatatypeMismatchError("Expected void, got object") 로 거부한다.
      // params 가 비어 있으면 인자 없이 호출한다.
      const caller = callerOf(call);
      const cmdArgs = structToObj(params);
      const cmdArg = Object.keys(cmdArgs).length > 0 ? cmdArgs : undefined;

      // ICD 슬리핑 장치: pending 큐 적재 — 즉시 queued 응답, wake 시 전달(M3 DM5.1)
      if (isIcdNode(node) && !node.isConnected) {
        enqueuePending(node_id, { kind: 'invoke', ep, cl, command, cmdArg, transaction_id, caller });
        reqLog.debug('ICD command queued (pending)', { node_id, command });
        return callback(null, { ok: true, queued: true });
      }

      // 일반 상시연결 장치: 동기 처리 (15초 타임아웃)
      // FIFO 추적 큐에 caller/tx 적재(cluster-level — 명령은 결과 attr 미지) → attributeReport 결합
      pushControlTracking(node_id, ep, cl, undefined, transaction_id, caller);
      if (!node.isConnected) node.connect();
      if (!node.initialized) await Promise.race([node.events.initialized, timeout(COMMAND_TIMEOUT_MS, 'initialized')]);
      await Promise.race([commandFn.call(cc, cmdArg), timeout(COMMAND_TIMEOUT_MS, command)]);
      callback(null, { ok: true, queued: false });
    } catch (err) {
      reqLog.error('InvokeCommand failed', { node_id, command, err: err.message });
      callback(null, { ok: false, error: err.message });
    }
  },

  WriteAttribute: async (call, callback) => {
    const reqLog = traceLog(call);
    const { node_id, ep, cl, attribute, value: valueField, transaction_id } = call.request;
    reqLog.debug('gRPC WriteAttribute', { node_id, ep, cl, attribute, transaction_id });
    try {
      const node = await controller.getNode(toMatterNodeId(node_id));

      const device = node.getDeviceById(EndpointNumber(ep));
      if (!device) return callback(null, { ok: false, error: `Endpoint ${ep} not found on ${node_id}` });

      const cc = device.getClusterClientById(ClusterId(cl));
      if (!cc) return callback(null, { ok: false, error: `Cluster ${cl} not found on endpoint ${ep}` });

      // oneof value 필드에서 실제 값 추출
      const rawValue = call.request[valueField];
      const setter = cc[`set${toPascalCase(attribute)}Attribute`];
      if (typeof setter !== 'function') {
        return callback(null, { ok: false, error: `Attribute '${attribute}' not writable on cluster ${cl}` });
      }

      const caller = callerOf(call);

      // ICD 슬리핑 장치: pending 큐 적재 — 즉시 응답, wake 시 전달(M3 DM5.1)
      if (isIcdNode(node) && !node.isConnected) {
        enqueuePending(node_id, { kind: 'write', ep, cl, attribute, rawValue, transaction_id, caller });
        reqLog.debug('ICD WriteAttribute queued (pending)', { node_id, attribute });
        return callback(null, { ok: true });
      }

      // 일반 상시연결 장치: 동기 처리 (15초 타임아웃)
      // FIFO 추적 큐에 caller/tx 적재(정확 attr 키) → attributeReport 결합
      pushControlTracking(node_id, ep, cl, attribute, transaction_id, caller);
      if (!node.isConnected) node.connect();
      if (!node.initialized) await Promise.race([node.events.initialized, timeout(COMMAND_TIMEOUT_MS, 'initialized')]);
      await Promise.race([setter.call(cc, rawValue), timeout(COMMAND_TIMEOUT_MS, attribute)]);
      callback(null, { ok: true });
    } catch (err) {
      reqLog.error('WriteAttribute failed', { node_id, attribute, err: err.message });
      callback(null, { ok: false, error: err.message });
    }
  },

  // DM2: 즉시 ACK, 실제 결과는 Redis Pub/Sub 비동기 수신 + state:device:commission:{id}
  Commission: async (call, callback) => {
    const reqLog = traceLog(call);
    const { commission_id: commissionId, credential } = call.request;
    reqLog.debug('gRPC Commission requested', { commissionId, credential });

    // pending 기록은 **ACK 이전**(svc-matter DM2 §1-1 순서 불변식) — 202 를 받은 클라이언트가
    // 즉시 폴링해도 404 레이스가 나지 않게 한다. 기록 실패는 상태 조회·409 판정을 통째로
    // 무력화하므로 커미셔닝을 시작하지 않고 ok:false 로 거절한다.
    try {
      await setCommissionState(commissionId, { status: 'pending' });
    } catch (err) {
      reqLog.error('Commission state write failed; refusing to start', { commissionId, reason: err.message });
      return callback(null, { ok: false });
    }

    callback(null, { ok: true }); // 즉시 ACK

    (async () => {
      const TIMEOUT_MS = 60_000;
      try {
        // credential 종류 분기(iOS pairing_code / Android on_network) + 실행.
        // 60초 예산은 knownAddress 1차 + mDNS 2차 시도를 합쳐 적용한다.
        const plan = buildCommissionPlan(call.request, { ble: !DISABLE_BLE });
        const matterNodeId = await Promise.race([
          runCommission(plan, reqLog),
          new Promise((_, rej) => setTimeout(() => rej(new Error('TIMEOUT')), TIMEOUT_MS)),
        ]);

        const nodeId = toOmniNodeId(matterNodeId);
        reqLog.info('Commissioning succeeded', { nodeId, commissionId, event: 'device.commissioned' });

        const node = await controller.getNode(matterNodeId);
        setupNodeSubscription(node, matterNodeId);
        if (!node.isConnected) node.connect();
        // InvokeCommand/WriteAttribute 동형 — bare await 면 노드 미초기화(오프라인) 시 영구 hang →
        // publishCommissioningResult 미발행으로 호출자가 pub/sub 결과를 무한 대기 + 구독 누수.
        if (!node.initialized) await Promise.race([node.events.initialized, timeout(COMMAND_TIMEOUT_MS, 'initialized')]);

        // 상태 키를 먼저 확정한 뒤 발행 — 이벤트를 본 소비자가 조회했을 때 stale pending 을
        // 보지 않게 하는 순서(성공 경로의 read-after-notify 정합).
        await setCommissionState(commissionId, { status: 'ready', node_id: nodeId }).catch(() => {});
        await publishCommissioningResult(true, nodeId, '', commissionId);

        await hsetClusterMeta(node);  // M1: cluster_meta 발행
        const catalog = await buildCatalog(node, nodeId);
        await redis.hset('omnihub:state:device:unassigned', nodeId, JSON.stringify(catalog));
        await redis.publish('omnihub:event:device:catalog', JSON.stringify(catalog));

        // 커미셔닝 직후 초기 상태 기록 — availability + 전 스칼라 attr 백필(위 §"초기 상태 선기록" ③).
        // stateChanged 는 전이에서만 뜨는데 커미셔닝 완료 시점의 노드는 이미 Connected 라 에지가
        // 없다 → 여기서 현재 connectionState 로 한 번 밀어넣어야 두 상태가 채워진다. 없으면 기기가
        // 스스로 값을 바꿀 때까지 프론트가 "상태 정보 없음"으로 남는다(조명·콘센트·도어락처럼
        // 자발적 변화가 없는 기기는 영영).
        // 멱등: 뒤이어 실제 전이가 겹쳐도 availability 는 무변화 미발행, 백필은 cl:* skip 가드(ⓑ)와
        // 노드당 in-flight 래퍼가 중복 read·publish 를 막는다. catalog 발행 뒤에 두어, 소비자가
        // 기기를 알기 전에 attr 이벤트가 먼저 도착하는 순서 역전을 피한다.
        await enqueueNodeAvailability(node, nodeId, node.connectionState)
          .catch(e => reqLog.warn('post-commission availability/backfill failed', { nodeId, err: e.message }));

      } catch (err) {
        reqLog.error('Commissioning failed', { reason: err.message, commissionId, event: 'device.commission_failed' });
        await setCommissionState(commissionId, { status: 'failed', reason: err.message }).catch(() => {});
        await publishCommissioningResult(false, '', err.message, commissionId).catch(() => {});
      }
    })();
  },

  RemoveNode: async (call, callback) => {
    const reqLog = traceLog(call);
    const { node_id } = call.request;
    reqLog.debug('gRPC RemoveNode', { node_id });
    try {
      const matterNodeId = toMatterNodeId(node_id);
      const node = await controller.getNode(matterNodeId);
      removedNodes.add(node_id);  // 이후 in-flight report/전이 차단(레이스 방지)
      subscribedNodes.delete(node_id);  // 재커미셔닝 시 새 PairedNode 가 다시 구독되게(멱등 가드 리셋)
      // ① matter.js decommission + pending 큐 폐기 (DM5.2)
      // node.isConnected === false 이면 tryDecommissioning=false 로 로컬만 제거
      await controller.removeNode(matterNodeId, node.isConnected);
      pendingQueue.delete(node_id);
      if (!node.isConnected) {
        reqLog.warn('Node was offline; local data removed without device decommission', { node_id });
      }

      // ② 자기 소유 키 원자 정리(writer-owns, MULTI/EXEC) — index 기준이라 offline 노드도 정리.
      //    cluster_meta 는 cl 전역(타 노드 공유)이라 노드 삭제로 지우지 않음.
      const members = await redis.smembers('omnihub:state:device:attr:index');
      const mine = members.filter(m => m.startsWith(`${node_id}:`));
      const tx = redis.multi();
      for (const m of mine) {
        tx.del(`omnihub:state:device:attr:${m}`);
        tx.srem('omnihub:state:device:attr:index', m);
        availabilityState.delete(m);
      }
      tx.hdel('omnihub:state:device:unassigned', node_id);
      await tx.exec();

      // ③ node_removed 발행 → 구독자(Gateway reg·Agent HomeContext)가 자기 키 정리
      const buf = NodeRemovedEvent.encode(NodeRemovedEvent.create({ node_id })).finish();
      await redis.publish('omnihub:event:device:node_removed', buf);

      reqLog.info('node removed', { node_id, event: 'device.removed' });
      callback(null, { ok: true });
    } catch (err) {
      reqLog.error('RemoveNode failed', { node_id, err: err.message, event: 'device.remove_failed' });
      callback(null, { ok: false, error: err.message });
    }
  },

  // DM2: 타 플랫폼 공유용 임시 페어링 코드 발급
  OpenCommissioningWindow: async (call, callback) => {
    const reqLog = traceLog(call);
    const { node_id, timeout_seconds } = call.request;
    reqLog.debug('gRPC OpenCommissioningWindow', { node_id, timeout_seconds });
    try {
      const node = await controller.getNode(toMatterNodeId(node_id));
      if (!node.isConnected) node.connect();
      // InvokeCommand/WriteAttribute 동형 — bare await 면 노드 미초기화 시 영구 hang → callback 미호출·핸들러 누수.
      if (!node.initialized) await Promise.race([node.events.initialized, timeout(COMMAND_TIMEOUT_MS, 'initialized')]);

      const { manualPairingCode } = await node.openEnhancedCommissioningWindow(timeout_seconds || 300);
      reqLog.info('Commissioning window opened', { node_id, event: 'device.window_opened' });
      callback(null, { ok: true, pairing_code: manualPairingCode });
    } catch (err) {
      reqLog.error('OpenCommissioningWindow failed', { node_id, err: err.message });
      callback(null, { ok: false, error: err.message });
    }
  },

  // M7: 게스트 시간한정 출입 부여 — 슬롯할당+PIN생성+SetUser/SetCredential/SetYearDaySchedule (DM5.3)
  GrantGuestAccess: async (call, callback) => {
    const reqLog = traceLog(call);
    const { node_id, ep, guest_name, start_ts, end_ts } = call.request;
    reqLog.debug('gRPC GrantGuestAccess', { node_id, ep, guest_name });
    try {
      const node = await controller.getNode(toMatterNodeId(node_id));
      const device = node.getDeviceById(EndpointNumber(ep));
      if (!device) return callback(null, { ok: false, error: `Endpoint ${ep} not found on ${node_id}` });
      const cc = device.getClusterClientById(ClusterId(DOORLOCK_CL));
      if (!cc) return callback(null, { ok: false, error: `DoorLock(257) not on endpoint ${ep}` });

      // 모든 DoorLock 호출은 COMMAND_TIMEOUT_MS race(InvokeCommand 동형) — 무응답 락에
      // bare await 가 영구 hang 되어 콜백 미호출·고아 슬롯이 남던 것을 차단한다.
      const race = (p, label) => Promise.race([p, timeout(COMMAND_TIMEOUT_MS, label)]);

      // ① 슬롯 할당
      const total = await race(cc.getNumberOfTotalUsersSupportedAttribute(), 'getTotalUsers');
      if (!total) return callback(null, { ok: false, error: 'lock supports no user slots (numberOfTotalUsersSupported=0)' });
      const userIndex = await race(findFreeUserSlot(cc, total), 'findFreeUserSlot');
      const credentialIndex = userIndex;
      const yearDayIndex = 1;

      // ② PIN 생성(락 Min/MaxPINCodeLength 범위, 가능하면 6자리)
      const minLen = (await race(cc.getMinPinCodeLengthAttribute(), 'getMinPin').catch(() => 4)) || 4;
      const maxLen = (await race(cc.getMaxPinCodeLengthAttribute(), 'getMaxPin').catch(() => minLen)) || minLen;
      const pinLen = Math.min(Math.max(minLen, 6), maxLen);
      const pin = genPin(pinLen);

      // ③ SetUser(Add, YearDayScheduleUser)
      await race(cc.setUser({
        operationType: DoorLock.DataOperationType.Add, userIndex,
        userName: guest_name || `guest-${userIndex}`, userUniqueId: null,
        userStatus: DoorLock.UserStatus.OccupiedEnabled,
        userType: DoorLock.UserType.YearDayScheduleUser,
        credentialRule: DoorLock.CredentialRule.Single,
      }), 'setUser');

      // setUser 성공 = 슬롯 점유됨 → 이후 단계 실패/타임아웃 시 고아 슬롯·자격증명을 반드시
      // 롤백(clearUser)한다. 롤백 없이 setYearDaySchedule 가 hang 하면 시간 윈도우 없는
      // 자격증명이 락에 남고 레지스트리 미기록으로 sweep 회수도 안 돼 영구 잔류할 수 있다.
      let rollback = true;
      try {
        // ④ SetCredential(Add, Pin)
        const credResp = await race(cc.setCredential({
          operationType: DoorLock.DataOperationType.Add,
          credential: { credentialType: DoorLock.CredentialType.Pin, credentialIndex },
          credentialData: Buffer.from(pin, 'ascii'),
          userIndex, userStatus: null, userType: null,
        }), 'setCredential');
        if (credResp?.status != null && credResp.status !== DoorLock.DlStatus?.Success && credResp.status !== 0) {
          rollback = false;
          await race(cc.clearUser({ userIndex }), 'clearUser').catch(() => {});  // 롤백
          return callback(null, { ok: false, error: `setCredential status=${credResp.status}` });
        }
        // ⑤ SetYearDaySchedule(시간 윈도우 — 락이 윈도우 밖 PIN 거부)
        await race(cc.setYearDaySchedule({
          yearDayIndex, userIndex,
          localStartTime: Number(start_ts), localEndTime: Number(end_ts),
        }), 'setYearDaySchedule');

        // ⑥ 레지스트리 기록(PIN 평문 제외) + PIN 응답 반환 — 여기까지 와야 sweep 회수 책임 성립
        await redis.hset(GUEST_REGISTRY, `${node_id}:${ep}:${userIndex}`,
          JSON.stringify({ node_id, ep, user_index: userIndex, guest_name, end_ts: Number(end_ts) }));
        rollback = false;
        reqLog.info('GrantGuestAccess ok', { node_id, ep, userIndex, event: 'guest.granted' });
        callback(null, { ok: true, pin, user_index: userIndex, credential_index: credentialIndex, year_day_index: yearDayIndex });
      } finally {
        if (rollback) {
          await race(cc.clearUser({ userIndex }), 'clearUser').catch(() => {});
          reqLog.warn('GrantGuestAccess rolled back orphaned user slot', { node_id, ep, userIndex, event: 'guest.rollback' });
        }
      }
    } catch (err) {
      reqLog.error('GrantGuestAccess failed', { node_id, err: err.message });
      callback(null, { ok: false, error: err.message });
    }
  },

  // M7: 게스트 출입 회수 — ClearUser(사용자+자격증명+스케줄 일괄) + 레지스트리 제거 (DM5.3)
  RevokeGuestAccess: async (call, callback) => {
    const reqLog = traceLog(call);
    const { node_id, ep, user_index } = call.request;
    reqLog.debug('gRPC RevokeGuestAccess', { node_id, ep, user_index });
    try {
      const node = await controller.getNode(toMatterNodeId(node_id));
      const cc = node.getDeviceById(EndpointNumber(ep))?.getClusterClientById(ClusterId(DOORLOCK_CL));
      if (!cc) return callback(null, { ok: false, error: `DoorLock(257) not on endpoint ${ep}` });
      await cc.clearUser({ userIndex: user_index });
      await redis.hdel(GUEST_REGISTRY, `${node_id}:${ep}:${user_index}`);
      reqLog.info('guest access revoked', { node_id, ep, user_index, event: 'guest.revoked' });
      callback(null, { ok: true });
    } catch (err) {
      reqLog.error('RevokeGuestAccess failed', { node_id, err: err.message });
      callback(null, { ok: false, error: err.message });
    }
  },
};

// ── gRPC Server ───────────────────────────────────────────────────────────────
function startServer() {
  const packageDefinition = protoLoader.loadSync(
    path.resolve(__dirname, '../../packages/proto/matter.proto'),
    {
      keepCase: true, longs: String, enums: String,
      defaults: true, oneofs: true,
      includeDirs: [path.resolve(__dirname, '../../packages/proto')],
    },
  );
  const matterProto = grpc.loadPackageDefinition(packageDefinition).omnihub.matter;

  const server = new grpc.Server();
  // X5 — 등록 시점 일괄 ALS 래핑: 각 핸들러를 runWithTrace 컨텍스트에서 실행해, 핸들러
  // 호출 체인의 모든 로그가 trace 를 자동 방출하게 한다(수동 reqLog 스레딩 불요).
  server.addService(matterProto.MatterService.service, wrapHandlersWithTrace(matterServiceHandlers));

  // UDS 모드에서만 잔존 소켓 정리 (TCP는 해당 없음)
  if (GRPC_ENDPOINT.uds && fs.existsSync(GRPC_ENDPOINT.path)) {
    try { fs.unlinkSync(GRPC_ENDPOINT.path); } catch { /* ignore */ }
  }

  server.bindAsync(
    GRPC_ENDPOINT.bind,
    grpc.ServerCredentials.createInsecure(),
    err => {
      if (err) {
        log.error('Failed to bind Matter gRPC server', { bind: GRPC_ENDPOINT.bind, err: err.message });
        process.exit(1);
      }
      // UDS 모드에서만 소켓 권한 0770 적용
      if (GRPC_ENDPOINT.uds) {
        try { fs.chmodSync(GRPC_ENDPOINT.path, 0o770); } catch { /* ignore */ }
      }
      log.info('Matter Hub Service running', { bind: GRPC_ENDPOINT.bind, event: 'service.ready' });
      // 정규 매니페스트 등록(redis-keys §8.1). 정의·순서는 registerManifest()로 일원화
      // (X2 재미러와 단일 출처 공유).
      registerManifest()
        .then(() => log.info('Manifest registered', { store: 'omnihub:sys:services', field: 'matter', event: 'service.registered' }))
        .catch(e => log.error('Manifest registration failed', { err: e.message }));
      startHealthHeartbeat(); // 서버 기동 완료 후 heartbeat 시작
      startPendingSweep();    // M3 pending 큐 TTL 만료 sweep(EXPIRED 발행)
      startGuestSweep();      // M7 게스트 자격증명 만료 sweep(60s)
    },
  );

  return server;
}

const server = startServer();

// matter.js runtime 종료 완료 시 gRPC 서버와 Redis 연결 정리
Environment.default.get(RuntimeService).stopped.on(async () => {
  if (healthTimer) clearInterval(healthTimer);
  if (pendingSweepTimer) clearInterval(pendingSweepTimer);
  if (guestSweepTimer) clearInterval(guestSweepTimer);
  // graceful: manifest HDEL + health DEL(durable) → service_down PUBLISH(live notify).
  // 모든 서비스 동급 패턴(kma 와 동일). 영구 종료 시 omnihub:sys:services 의 stale matter 방지.
  await redis.hdel('omnihub:sys:services', 'matter').catch(() => {});
  await redis.del('omnihub:sys:health:matter').catch(() => {});
  await redis.publish('omnihub:event:sys:service_down', 'matter').catch(() => {});
  await new Promise(res => server.tryShutdown(res));
  await redis.quit();
  log.info('Manifest/health 정리 및 service:down 발행, gRPC·Redis 연결 종료', { event: 'service.shutdown' });
});
