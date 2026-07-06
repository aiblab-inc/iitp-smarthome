"""home_context — HomeContext + 기기 canon/센서 상수/DuckDB 미러 헬퍼.
core.py 순수 분해(로직 불변). leaf(grpc_targets·tasks·matter_io)만 import."""
import os
import sys
import json
import time
import asyncio
import zoneinfo
import duckdb
import grpc
from datetime import datetime, timezone
from typing import Dict, List, Tuple, Any, Optional

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../../packages/shared-py")))
from omnihub_shared.proto import gateway_pb2, gateway_pb2_grpc
from omnihub_shared.proto import matter_pb2_grpc
from omnihub_shared.logger import get_logger
import db

from core.grpc_targets import DUCKDB_PATH, LOCAL_TZ, GATEWAY_GRPC, MATTER_GRPC, resolve_grpc_target
from core.tasks import _spawn
from core.matter_io import SafeFormatter, _safe_formatter

log = get_logger("agent")  # 규약: service="agent" 단일 (CLAUDE.md 로깅 규격)


# Matter 클러스터 ID → 표시명 (정본 = svc-matter.md DM3 클러스터 표, 23종)
# 2026-07-05 정본 드리프트 정정: 91=AirQuality(구 라벨 PowerSource 오기 — 캐시에 airQuality 속성이
# "배터리"로 오라벨 노출), 47=PowerSource 추가, IasZone(1280)·무근거 64636 제거 → BooleanState(69)·
# SmokeCoAlarm(92) 추가(M1 정정 미반영분 — 누수·접점 센서 상태가 프롬프트 비노출이던 실결함),
# Switch(59) 추가(이벤트 전용 — 속성 상태줄은 통상 없음).
CLUSTER_NAMES: Dict[int, str] = {
    6:     "OnOff (전원 제어)",
    8:     "LevelControl (밝기 제어)",
    768:   "ColorControl (색상 제어)",
    513:   "Thermostat (냉난방 온도조절)",
    514:   "FanControl (팬 제어)",
    516:   "ThermostatUserInterfaceConfiguration (온도조절기 UI 잠금)",
    59:    "Switch (무선 버튼)",
    1024:  "IlluminanceMeasurement (조도 측정)",
    1026:  "TemperatureMeasurement (온도 측정)",
    1029:  "RelativeHumidityMeasurement (습도 측정)",
    1030:  "OccupancySensing (재실 감지)",
    69:    "BooleanState (접점/누수 감지)",
    92:    "SmokeCoAlarm (연기/CO 경보)",
    257:   "DoorLock (도어락 제어)",
    258:   "WindowCovering (블라인드/커튼 제어)",
    91:    "AirQuality (공기질 등급)",
    1037:  "CarbonDioxideConcentrationMeasurement (CO2 농도)",
    47:    "PowerSource (배터리/전원 상태)",
    144:   "ElectricalPowerMeasurement (전력 계측)",
    96:    "OperationalState (세탁기/건조기 동작 상태)",
    129:   "ValveConfigurationAndControl (급수 밸브)",
    1066:  "Pm25ConcentrationMeasurement (PM2.5 미세먼지)",
    1069:  "Pm10ConcentrationMeasurement (PM10 미세먼지)",
}

# P8(plan-agent-prompt-tuning) — 프롬프트 노출 속성 화이트리스트(정본 표 = svc-agent.md
# §HomeContext 프롬프트 투사). 클러스터별 "상태·판단에 유의미한" 속성만 LLM 에 투사한다 —
# 미등재 속성(clusterRevision·숫자 원시 ID·min/max 한계치·내부 설정치)은 기기 수에 비례해
# 프롬프트를 부풀리고 주의를 희석한다(라이브 캐시 실측: Thermostat 1기기당 20필드 중 유효 4).
# 미등재 클러스터(방어)는 속성 없이 클러스터 이름만 노출(능력 신호는 보존).
_PROMPT_ATTRS: Dict[int, tuple] = {
    6:    ("onOff",),
    8:    ("currentLevel",),
    768:  ("currentHue", "currentSaturation", "colorTemperatureMireds"),
    513:  ("localTemperature", "occupiedCoolingSetpoint", "occupiedHeatingSetpoint", "systemMode"),
    514:  ("fanMode", "percentSetting"),
    516:  ("keypadLockout",),
    59:   (),  # Switch — 이벤트 전용(속성 상태줄 없음)
    1024: ("measuredValue",),
    1026: ("measuredValue",),
    1029: ("measuredValue",),
    1030: ("occupancy",),
    69:   ("stateValue",),
    92:   ("expressedState", "smokeState", "coState"),
    257:  ("lockState",),
    258:  ("currentPositionLiftPercent100ths", "targetPositionLiftPercent100ths", "operationalStatus"),
    91:   ("airQuality",),
    1037: ("measuredValue",),
    47:   ("batPercentRemaining", "wiredCurrentType"),
    144:  ("activePower", "voltage", "activeCurrent"),
    96:   ("operationalState", "countdownTime"),
    129:  ("currentState", "autoCloseTime"),
    1066: ("measuredValue",),
    1069: ("measuredValue",),
}

# ── device_type canon (D25 §25.4) — device_type_id → {en, ko} 공유 정적 JSON ────────
# en=LLM 추론(matter.js 표준명 미러) · ko=UI/응답(수기). 키=숫자 device_type_id(cluster_id 아님).
_CANON_PATH = os.path.abspath(os.path.join(os.path.dirname(__file__), "../../../packages/device-canon/device-types.json"))

def _load_device_canon() -> Dict[str, Dict[str, str]]:
    try:
        with open(_CANON_PATH, "r", encoding="utf-8") as f:
            return json.load(f).get("types", {})
    except Exception as e:
        log.error("Failed to load device-type canon; degrading to numeric labels", path=_CANON_PATH, err=str(e))
        return {}

_DEVICE_CANON: Dict[str, Dict[str, str]] = _load_device_canon()

def device_type_names(device_type: int) -> Tuple[str, str]:
    """device_type(숫자) → (en, ko). canon-miss/미번역은 빈 문자열로 graceful degrade(§25.4).

    reg 의 device_type 은 정수이므로 문자열 키로 조회. ko 미번역 시 호출측에서 en 폴백."""
    entry = _DEVICE_CANON.get(str(device_type)) if device_type else None
    if not entry:
        return ("", "")
    return (entry.get("en", ""), entry.get("ko", ""))

# ── query_sensor_history 폐쇄형 어휘 (db-schema §4.4 sensor_view 정본) ──────────
_SENSOR_METRICS = {"temperature", "humidity", "occupancy", "power_w", "co2", "pm25",
                   "pm10", "illuminance", "on_off", "lock", "contact"}
_SENSOR_BINARY = {"occupancy", "on_off", "lock", "contact"}  # 0/1 메트릭(duration_on 대상)
_SENSOR_AGGS = {"raw", "avg", "min", "max", "sum", "last", "kwh", "duration_on"}
_SENSOR_BUCKETS = {"none", "hour", "day"}
_SENSOR_UNIT = {"temperature": "°C", "humidity": "%RH", "power_w": "W", "co2": "ppm",
                "pm25": "µg/m³", "pm10": "µg/m³", "illuminance": "raw(log)",
                "occupancy": "0/1", "on_off": "0/1", "lock": "0/1", "contact": "0/1"}

def _mirror_regs_to_duckdb(devices: dict):
    """B2 — DuckDB device_registrations_cache 전체 재구축 (DELETE+INSERT mutate).
    db.duckdb_mutate 경유(재시도 래퍼) 전용 sync 헬퍼."""
    conn = duckdb.connect(DUCKDB_PATH)
    try:
        conn.execute("DELETE FROM device_registrations_cache;")
        for (node_id, ep), dev in devices.items():
            conn.execute(
                "INSERT OR REPLACE INTO device_registrations_cache (node_id, endpoint_id, label, space_id) VALUES (?, ?, ?, ?);",
                (node_id, ep, dev["label"], dev["space_id"])
            )
        conn.commit()
    finally:
        conn.close()


def _insert_state_log(node_id: str, ep: int, cl: int, attribute: str, value: str, source: str):
    """B3 — DuckDB device_state_log append-only INSERT (firehose).
    asyncio.to_thread 직접 경유 — mutate 래퍼 불요(lock/retry-free 정책)."""
    conn = duckdb.connect(DUCKDB_PATH)
    try:
        conn.execute(
            "INSERT INTO device_state_log (ts, node_id, endpoint_id, cluster_id, attribute, value, source) VALUES (?, ?, ?, ?, ?, ?, ?);",
            (datetime.now(timezone.utc), node_id, ep, cl, attribute, value, source)
        )
        conn.commit()
    finally:
        conn.close()


async def read_ext_state(redis, key):
    """확장 slot 상태를 Redis 타입에 맞게 읽어 (네이티브 dict, JSON 문자열) 튜플로 반환(계약 §114).

    확장 slot = Hash(JSON_PER_FIELD) → HGETALL + 필드별 json.loads. 코어 string(JSON) → GET 폴백.
    과거 redis.get() 단독은 Hash 키에서 WRONGTYPE 으로 cached_states 적재가 실패했다(2026-06-23 버그5).
    반환 두 번째 값은 analyze_log(extension_log.data)용 JSON 직렬화 문자열. 부재 시 (None, None).
    self_heal(cached_states 백필)과 main(초기 로딩·state 갱신)의 단일 리더 — 로직 드리프트 방지.
    """
    ktype = await redis.type(key)
    if isinstance(ktype, bytes):
        ktype = ktype.decode("utf-8")
    if ktype == "hash":
        h = await redis.hgetall(key)
        if not h:
            return None, None
        out = {}
        for k, v in h.items():
            ks = k.decode("utf-8") if isinstance(k, bytes) else k
            vs = v.decode("utf-8") if isinstance(v, bytes) else v
            try:
                out[ks] = json.loads(vs)
            except (ValueError, TypeError):
                out[ks] = vs
        return out, json.dumps(out, ensure_ascii=False)
    if ktype == "string":
        raw = await redis.get(key)
        if not raw:
            return None, None
        raw_str = raw.decode("utf-8") if isinstance(raw, bytes) else raw
        return json.loads(raw_str), raw_str
    return None, None


class HomeContext:
    def __init__(self, redis_client):
        self.redis = redis_client
        self.spaces: List[Dict[str, str]] = []
        # key: (node_id, ep) -> value: {label, space_id, online, clusters: {cl_id: {attr: val}}}
        self.devices: Dict[Tuple[str, int], Dict[str, Any]] = {}
        self.unassigned_devices: List[Dict[str, Any]] = []
        self.user_profiles: Dict[str, Dict[str, Any]] = {}
        self.presence: Dict[str, bool] = {}  # user_id -> present (home source 평가 + household 집계)
        self.household_tz = LOCAL_TZ  # absence active_window 경계 산정용(state:home:household.timezone, S2 정합)
        self.extensions: Dict[str, Any] = {}
        # X4 — 확장 health-alive 게이팅용 미러(liveness_refresh_loop가 갱신). 미관측=fail-open(True).
        self.service_health: Dict[str, bool] = {}

        # gRPC stubs
        self.gateway_stub: Optional[gateway_pb2_grpc.GatewayServiceStub] = None
        self.matter_stub: Optional[matter_pb2_grpc.MatterServiceStub] = None

    async def init_grpc_stubs(self):
        # Configure gRPC serviceConfig for resilient retries
        retry_policy = {
            "methodConfig": [{
                "name": [{}],
                "retryPolicy": {
                    "maxAttempts": 5,
                    "initialBackoff": "0.1s",
                    "maxBackoff": "1.5s",
                    "backoffMultiplier": 2.0,
                    "retryableStatusCodes": ["UNAVAILABLE", "ABORTED"]
                }
            }]
        }
        options = [("grpc.service_config", json.dumps(retry_policy))]
        
        gw_target = resolve_grpc_target(GATEWAY_GRPC)
        log.info("Connecting to Gateway Service", target=gw_target)
        gw_channel = grpc.insecure_channel(gw_target, options=options)
        self.gateway_stub = gateway_pb2_grpc.GatewayServiceStub(gw_channel)

        mat_target = resolve_grpc_target(MATTER_GRPC)
        log.info("Connecting to Matter Service", target=mat_target)
        mat_channel = grpc.insecure_channel(mat_target, options=options)
        self.matter_stub = matter_pb2_grpc.MatterServiceStub(mat_channel)

    async def self_heal(self):
        """자가 치유: Gateway gRPC 또는 Redis Shared Cache로부터 최신 집 구조와 기기 상태 복구"""
        log.info("Starting HomeContext self-heal...")
        
        # 1. Fetch Home Profile (Spaces and Registrations)
        profile_loaded = False
        if self.gateway_stub:
            try:
                log.info("Fetching home profile from Gateway via gRPC...")
                response = await asyncio.to_thread(
                    self.gateway_stub.GetHomeProfile,
                    gateway_pb2.GetHomeProfileRequest(), timeout=5.0
                )
                self.spaces = [{"id": s.id, "name": s.name} for s in response.spaces]
                
                # 원자적 재구축을 위한 임시 맵
                temp_devices = {}
                for reg in response.device_registrations:
                    temp_devices[(reg.node_id, reg.endpoint_id)] = {
                        "label": reg.label,
                        "space_id": reg.space_id,
                        "device_type": reg.device_type,  # D25 §25.3 스냅샷 → canon(en/ko) 조회 키
                        "online": True,
                        "sleeping": False,
                        "clusters": {}
                    }
                self.devices = temp_devices
                profile_loaded = True
                log.info("Successfully fetched profile via gRPC", spaces_count=len(self.spaces), devices_count=len(self.devices))
            except Exception as e:
                log.warning("Failed to fetch home profile via Gateway gRPC, falling back to Redis", err=str(e))

        if not profile_loaded:
            try:
                # Fallback: Redis Cache (state:home:spaces & state:device:reg)
                spaces_raw = await self.redis.hgetall("omnihub:state:home:spaces")
                self.spaces = [{"id": k, "name": v} for k, v in spaces_raw.items()]

                regs_raw = await self.redis.hgetall("omnihub:state:device:reg")
                temp_devices = {}
                for k, v in regs_raw.items():
                    # k format: "node_id:ep"
                    try:
                        node_id, ep_str = k.rsplit(":", 1)
                        ep = int(ep_str)
                        info = json.loads(v)
                        temp_devices[(node_id, ep)] = {
                            "label": info.get("label", ""),
                            "space_id": info.get("space_id", ""),
                            "device_type": int(info.get("device_type", 0)),  # D25 §25.3 reg 스냅샷
                            "online": True,
                            "sleeping": False,
                            "clusters": {}
                        }
                    except Exception as ex:
                        log.error("Failed to parse device registration from Redis", key=k, val=v, err=str(ex))
                self.devices = temp_devices
                log.info("Successfully loaded profile from Redis cache", spaces_count=len(self.spaces), devices_count=len(self.devices))
            except Exception as e:
                log.error("Critically failed to load home profile from Redis cache", err=str(e), event="service.context_load_failed")

        # 2. Fetch Unassigned Devices
        try:
            unassigned_raw = await self.redis.hgetall("omnihub:state:device:unassigned")
            self.unassigned_devices = []
            for node_id, catalog_str in unassigned_raw.items():
                try:
                    self.unassigned_devices.append(json.loads(catalog_str))
                except Exception as ex:
                    log.error("Failed to parse unassigned device catalog", node_id=node_id, err=str(ex))
        except Exception as e:
            log.error("Failed to fetch unassigned devices from Redis", err=str(e))

        # 3. Populate devices' real-time cluster state from Redis.
        #    정본: state:device:attr:{node}:{ep} (Hash, 필드 cl:{cl}:{attr}·availability).
        #    열거 = index Set SMEMBERS → HGETALL (SCAN MATCH 금지, redis-keys §1.4·§3).
        try:
            members = await self.redis.smembers("omnihub:state:device:attr:index")
            for m in members:
                member = m.decode("utf-8") if isinstance(m, bytes) else m
                # member format: "{node_id}:{ep}"
                try:
                    node_id, ep_str = member.rsplit(":", 1)
                    ep = int(ep_str)
                except ValueError:
                    continue
                if (node_id, ep) not in self.devices:
                    continue
                state_raw = await self.redis.hgetall(f"omnihub:state:device:attr:{member}")
                clusters = {}
                for cl_attr, val in state_raw.items():
                    cl_attr_str = cl_attr.decode("utf-8") if isinstance(cl_attr, bytes) else cl_attr
                    val_str = val.decode("utf-8") if isinstance(val, bytes) else val
                    if cl_attr_str == "availability":
                        # M4 3-상태(online | offline | sleeping) → online/sleeping 파생
                        self.devices[(node_id, ep)]["online"] = (val_str == "online")
                        self.devices[(node_id, ep)]["sleeping"] = (val_str == "sleeping")
                    else:
                        # cl_attr format: cl:(cluster_id):(attribute)
                        subparts = cl_attr_str.split(":")
                        if len(subparts) >= 3 and subparts[0] == "cl":
                            try:
                                cl_id = int(subparts[1])
                            except ValueError:
                                continue
                            clusters.setdefault(cl_id, {})[subparts[2]] = val_str
                self.devices[(node_id, ep)]["clusters"] = clusters
            log.info("Successfully populated real-time device states from Redis (attr index)")
        except Exception as e:
            log.error("Failed to load real-time device states from Redis", err=str(e))

        # 4. Mirror to DuckDB device_registrations_cache (mutate: DELETE+INSERT → duckdb_mutate 재시도 래퍼)
        try:
            await asyncio.to_thread(db.duckdb_mutate, _mirror_regs_to_duckdb, self.devices)
            log.info("Successfully mirrored device registrations to DuckDB Cache")
        except Exception as e:
            log.error("Failed to mirror device registrations to DuckDB", err=str(e))

        # 4.5. Fetch User Profiles from Redis Shared Cache (state:home:profiles)
        try:
            profiles_raw = await self.redis.hgetall("omnihub:state:home:profiles")
            temp_profiles = {}
            for user_id, profile_json in profiles_raw.items():
                user_id_str = user_id.decode("utf-8") if isinstance(user_id, bytes) else user_id
                profile_json_str = profile_json.decode("utf-8") if isinstance(profile_json, bytes) else profile_json
                try:
                    temp_profiles[user_id_str] = json.loads(profile_json_str)
                except Exception as ex:
                    log.error("Failed to parse user profile from Redis cache", user_id=user_id_str, err=str(ex))
            self.user_profiles = temp_profiles
            log.info("Successfully loaded user profiles from Redis cache", profiles_count=len(self.user_profiles))
        except Exception as e:
            log.error("Failed to fetch user profiles from Redis Shared Cache", err=str(e))

        # 4.6. Presence 캐시 self-heal (state:home:presence, X2 소비자 측 — home source 평가용)
        try:
            presence_raw = await self.redis.hgetall("omnihub:state:home:presence")
            temp_presence = {}
            for uid, rec in presence_raw.items():
                uid_str = uid.decode("utf-8") if isinstance(uid, bytes) else uid
                rec_str = rec.decode("utf-8") if isinstance(rec, bytes) else rec
                try:
                    temp_presence[uid_str] = bool(json.loads(rec_str).get("present", False))
                except Exception:
                    pass
            self.presence = temp_presence
            log.info("Loaded presence cache from Redis", users=len(self.presence))
        except Exception as e:
            log.error("Failed to fetch presence from Redis Shared Cache", err=str(e))

        # 4.7. Household timezone self-heal (state:home:household.timezone, S2 정합 — absence active_window용)
        try:
            tz_raw = await self.redis.hget("omnihub:state:home:household", "timezone")
            if tz_raw:
                tz_str = tz_raw.decode("utf-8") if isinstance(tz_raw, bytes) else tz_raw
                self.household_tz = zoneinfo.ZoneInfo(tz_str)
                log.info("Loaded household timezone", tz=tz_str)
        except Exception as e:
            log.warning("Failed to load household timezone — fallback to LOCAL_TZ", err=str(e))

        # 5. Recover extension service manifests (omnihub:services Self-Healing)
        try:
            services_raw = await self.redis.hgetall("omnihub:sys:services")
            for svc_key, manifest_bytes in services_raw.items():
                svc_name = svc_key.decode("utf-8") if isinstance(svc_key, bytes) else svc_key
                manifest_str = manifest_bytes.decode("utf-8") if isinstance(manifest_bytes, bytes) else manifest_bytes
                try:
                    manifest = json.loads(manifest_str)
                    if svc_name not in self.extensions:
                        self.extensions[svc_name] = {"manifest": manifest, "cached_states": {}}
                    else:
                        self.extensions[svc_name]["manifest"] = manifest
                    # cached_states 백필 — self_heal 은 매니페스트만 복원하고 cached_states 를 비워
                    # 두었기에, 재시작·재-heal 직후 확장 컨텍스트(기상 등)가 다음 push 이벤트 전까지
                    # {N/A} 로 렌더링되던 콜드스타트 갭이 있었다(D30 on-online 백필과 동형). redis 는
                    # 확장 상태의 source-of-truth(TTL 무기한)이므로 여기서 즉시 재조회해 채운다.
                    for contrib in manifest.get("context_contributions", []):
                        cache_key = contrib.get("redis_cache_key")
                        if not cache_key:
                            continue
                        try:
                            state, _ = await read_ext_state(self.redis, cache_key)
                            if state is not None:  # 부재/빈 읽기는 기존 캐시 보존(비덮어쓰기)
                                self.extensions[svc_name]["cached_states"][cache_key] = state
                        except Exception as ex:
                            log.error("Failed to backfill cached_states during self-heal",
                                      ext=svc_name, key=cache_key, err=str(ex))
                except Exception as ex:
                    log.error("Failed to parse extension manifest during self-heal", ext=svc_name, err=str(ex))
            if services_raw:
                log.info("Extension manifests recovered from Redis", count=len(services_raw))
        except Exception as e:
            log.error("Failed to recover extension manifests from Redis", err=str(e))


    def update_device_state(self, node_id: str, ep: int, cl: int, attribute: str, value: str, triggered_by: str = "user"):
        """GIL 원자적으로 인메모리 상태 갱신 및 DuckDB 영속화"""
        # cl=0, ep=0: matter 서비스 발행 노드 레벨 시스템 이벤트 → 해당 노드의 모든 엔드포인트에 전파
        if cl == 0 and ep == 0 and attribute in ('online', 'sleeping'):
            bool_val = value not in ('0', 'false', 'False')
            for (nid, ep_num), dev in self.devices.items():
                if nid == node_id and ep_num != 0:
                    dev[attribute] = bool_val
            return

        key = (node_id, ep)
        if key not in self.devices:
            # 프로필에 없는 경우 자가 치유 예약 또는 임시 등록
            self.devices[key] = {
                "label": f"Unknown {node_id}:{ep}",
                "space_id": "",
                "device_type": 0,  # attr-only 임시 등록 — reg 스냅샷 부재(canon-miss degrade)
                "online": True,
                "sleeping": False,
                "clusters": {}
            }

        clusters = self.devices[key]["clusters"]
        if cl not in clusters:
            clusters[cl] = {}

        # 1. 인메모리 상태 동기 갱신 (no await)
        clusters[cl][attribute] = value

        # 2. DuckDB 비동기 영속화 (triggered_by → source 도출)
        source = "rule" if triggered_by.startswith("rule") else "user"
        _spawn(self._log_state_to_duckdb(node_id, ep, cl, attribute, value, source))

    def log_matter_event(self, node_id: str, ep: int, cl: int, event_name: str, payload: dict):
        """M2 — Matter 프로토콜 Event 를 device_state_log 에 적재.
        attribute=`evt:{event_name}`, value=payload JSON, source='device'(db-schema §241).
        sensor_view 는 (cluster_id, attribute) 필터라 evt 행이 자동 제외(정규화 오염 없음)."""
        value = json.dumps(payload, ensure_ascii=False) if payload else "{}"
        _spawn(
            self._log_state_to_duckdb(node_id, ep, cl, f"evt:{event_name}", value, source="device"))

    async def _log_state_to_duckdb(self, node_id: str, ep: int, cl: int, attribute: str, value: str, source: str = "user"):
        try:
            await asyncio.to_thread(_insert_state_log, node_id, ep, cl, attribute, str(value), source)
        except Exception as e:
            log.error("Failed to write state log to DuckDB", node_id=node_id, ep=ep, cl=cl, err=str(e))

    def update_availability(self, node_id: str, ep: int, state: str) -> int:
        """M4 — availability 3-상태를 HomeContext 격리 반영(self_heal 파싱과 동형).
        online=즉시 도달 / sleeping=ICD 휴면(큐 허용) / offline=차단. 룰 평가는 하지 않는다.
        (node,ep) 추적 시 그 엔드포인트만, 아니면 노드 전 엔드포인트(물리 도달성)."""
        online = (state == "online")
        sleeping = (state == "sleeping")
        if (node_id, ep) in self.devices:
            targets = [(node_id, ep)]
        else:
            targets = [k for k in self.devices if k[0] == node_id]
        for k in targets:
            self.devices[k]["online"] = online
            self.devices[k]["sleeping"] = sleeping
        return len(targets)

    def set_presence(self, user_id: str, present: bool) -> bool:
        """presence 캐시 갱신 후 household 집계(any=재실) 반환.
        갱신-먼저-집계: 마지막 1인 외출 트랜지션이 stale 상태로 평가되지 않도록(advisor)."""
        self.presence[user_id] = bool(present)
        return any(self.presence.values())

    def build_dynamic_extension_context(self) -> str:
        """등록된 확장 서비스의 context_contributions를 100% 인메모리로 조립 (SafeFormatter + 1000자 가드레일)"""
        section_lines = []
        for name, ext_info in self.extensions.items():
            # X4 — health-alive JOIN: health 키 부재(하드 크래시=service_down 불발) 확장은
            # stale 상태 주입 금지. 미관측(아직 폴링 전)은 fail-open(True).
            if not self.service_health.get(name, True):
                continue
            manifest = ext_info.get("manifest", {})
            contribs = manifest.get("context_contributions")
            if not contribs or not isinstance(contribs, list):
                continue
            cached_states = ext_info.get("cached_states", {})
            for contrib in contribs:
                section_title = contrib.get("section_title")
                format_template = contrib.get("format_template")
                if not section_title or not format_template:
                    continue
                cache_key = contrib.get("redis_cache_key", "")
                state_dict = cached_states.get(cache_key, {})
                rendered = _safe_formatter.format(format_template, **state_dict)
                if len(rendered) > 1000:
                    rendered = rendered[:1000] + "\n... [글자 수 초과로 보안 차단 Truncated]"
                section_lines.append(f"=== {section_title} ===")
                section_lines.append(rendered)
                section_lines.append("")
        if not section_lines:
            return ""
        return "\n".join(["아래는 연동 서비스에서 제공하는 참고 정보입니다.", ""] + section_lines)

    def resolve_audience(self, audience: Optional[str]) -> List[str]:
        """notify audience(`household` | `user:{id}`)를 profiles 캐시 기반 user_id 집합으로 전개.
        Agent는 사람(user_id)까지만 안다 — 전송수단은 Messenger 소유(integration-messengers §2.7)."""
        if not audience:
            return []
        if audience == "household":
            return list(self.user_profiles.keys())
        if audience.startswith("user:"):
            uid = audience[len("user:"):]
            if uid in self.user_profiles:
                return [uid]
            log.warning("notify audience user_id not in profiles cache — skip", user_id=uid)
            return []
        log.warning("notify audience format unrecognized — skip", audience=audience)
        return []

    def get_prompt_context(self) -> str:
        """LLM 시스템 프롬프트에 주입하기 위해 HomeContext 구조를 예쁘게 직렬화"""
        lines = []

        # Extension Services Context (동적 — extension-contract.md)
        ext_context = self.build_dynamic_extension_context()
        if ext_context:
            lines.append(ext_context)

        lines.append("=== 세대 내 공간 목록 ===")
        space_map = {}
        for sp in self.spaces:
            space_map[sp["id"]] = sp["name"]
            lines.append(f"- {sp['name']} (ID: {sp['id']})")
        lines.append("")

        # 공간별 기기 버킷 구성 (ep=0 제외)
        space_buckets: Dict[str, list] = {}
        unplaced: list = []
        for (node_id, ep), dev in self.devices.items():
            if ep == 0:
                continue
            sid = dev["space_id"]
            if sid:
                space_buckets.setdefault(sid, []).append((node_id, ep, dev))
            else:
                unplaced.append((node_id, ep, dev))

        lines.append("=== 기기 및 센서 현황 ===")

        # spaces 순서 유지, 기기 없는 공간은 건너뜀 (공간 목록 섹션에서 이미 인식)
        for sp in self.spaces:
            bucket = space_buckets.get(sp["id"])
            if not bucket:
                continue
            lines.append(f"\n[{sp['name']}]")
            for node_id, ep, dev in bucket:
                _render_device_lines(lines, node_id, ep, dev)

        if unplaced:
            lines.append("\n[공간 미지정 기기]")
            for node_id, ep, dev in unplaced:
                _render_device_lines(lines, node_id, ep, dev)

        if self.unassigned_devices:
            lines.append("")
            lines.append("=== 커미셔닝된 미할당 기기 (공간 배정 대기 — assign_device 로만 배정) ===")
            for udev in self.unassigned_devices:
                lines.append(f"- 기기명: {udev.get('product_name', '알수없는 기기')}, ID: {udev.get('node_id')}")

        if hasattr(self, "user_profiles") and self.user_profiles:
            lines.append("")
            # P9(plan-agent-prompt-tuning) — "극비" 류 헤더는 언급 회피/과잉 부연 노이즈.
            # 용도(개인화)와 발설 경계를 지시로 명시한다.
            lines.append("=== 가족 구성원 프로필 (개인화 참고용) ===")
            lines.append("아래 정보는 요청과 직접 관련될 때만 활용하고, 사용자가 먼저 묻지 않는 한 건강·복약 정보를 언급하지 마세요.")
            for user_id, p in self.user_profiles.items():
                p_lines = []
                if "role_in_family" in p: p_lines.append(f"가족역할: {p['role_in_family']}")
                if "age_group" in p: p_lines.append(f"연령: {p['age_group']}")
                if "dependency_level" in p: p_lines.append(f"의존도: {p['dependency_level']}")
                if "mobility" in p: p_lines.append(f"이동성: {p['mobility']}")
                if "cognitive_level" in p: p_lines.append(f"인지수준: {p['cognitive_level']}")
                if "chronic_conditions" in p and p["chronic_conditions"]: p_lines.append(f"만성질환: {p['chronic_conditions']}")
                if "medications" in p and p["medications"]: p_lines.append(f"복약스케줄: {p['medications']}")
                if "preferred_temp_min" in p or "preferred_temp_max" in p:
                    p_lines.append(f"선호온도: {p.get('preferred_temp_min', 'N/A')}°C ~ {p.get('preferred_temp_max', 'N/A')}°C")
                if "preferred_lux" in p: p_lines.append(f"선호조도: {p['preferred_lux']} lux")
                if "wake_time" in p: p_lines.append(f"기상시각: {p['wake_time']}")
                if "sleep_time" in p: p_lines.append(f"취침시각: {p['sleep_time']}")
                
                desc = ", ".join(p_lines)
                lines.append(f"• ID: {user_id} ({desc})")

        return "\n".join(lines)


# automation_rules 전체 컬럼 (3-클래스 + notify 컬럼, db-schema §3.1 정본)

def _device_type_label(device_type: int) -> str:
    """label 미할당 시 폴백 표시명 — device_type canon(§25.4 ko) 기반.

    cluster-set 추론 금지(§25.1): 능력(cluster)이 아니라 Matter Device Type ID로 결정.
    ko 미번역 시 en 폴백, canon-miss 는 일반 라벨로 graceful degrade."""
    en, ko = device_type_names(device_type)
    if ko:
        return f"{ko} (이름 미지정)"
    if en:
        return f"{en} (이름 미지정)"
    return "스마트 기기 (이름 미지정)"


def _render_device_lines(lines: list, node_id: str, ep: int, dev: Dict[str, Any]) -> None:
    """단일 기기를 프롬프트 라인으로 렌더링"""
    sleeping = dev.get("sleeping", False)
    online = dev.get("online", True)
    if sleeping:
        status = "슬리핑 중"
    elif online:
        status = "온라인"
    else:
        status = "오프라인"
    label = dev["label"] or _device_type_label(dev.get("device_type", 0))
    type_en, _ = device_type_names(dev.get("device_type", 0))  # canon en → LLM 타입 추론(§25.3)
    type_hint = f" [유형: {type_en}]" if type_en else ""
    lines.append(f"• {label}{type_hint} (상태: {status}, ID: node={node_id} ep={ep})")
    if not online and not sleeping:
        lines.append("  - (오프라인 — 조작 불가, 상태 정보 신뢰 불가)")
    else:
        if sleeping:
            lines.append("  - (슬리핑 중 — 명령 가능하나 수십 초 지연 있음. 아래는 마지막 알려진 상태)")
        # P8 — 화이트리스트 속성만 투사. 화이트리스트에 걸리는 속성이 없어도 클러스터 이름은
        # 남긴다(기기 능력 신호 — control_device 대상 선택 근거).
        clusters_desc = []
        for cl_id, attrs in dev.get("clusters", {}).items():
            if cl_id not in CLUSTER_NAMES:
                continue
            allow = _PROMPT_ATTRS.get(cl_id)
            shown = attrs if allow is None else {k: v for k, v in attrs.items() if k in allow}
            body = ", ".join(f"{k}: {v}" for k, v in shown.items())
            clusters_desc.append(f"  - {CLUSTER_NAMES[cl_id]} [cl={cl_id}]" + (f": {body}" if body else ""))
        lines.extend(clusters_desc) if clusters_desc else lines.append("  - (속성 데이터 없음)")


# Global Agent Core Singleton reference for Tools static call
