// L1 — 콜드스타트 attr 백필+publish 단위 회귀 가드.
//
// 콜드스타트(omnihub-redis ephemeral 재시작)로 state:device:attr 의 cl:* 값이 유실되면
// agent self-heal 이 clusters={} 가 되어 control 게이트가 조용히 실패하고, 프론트 라이브
// 상태표시(WS device_state)도 빈 채로 남는다. reMirrorOwnedState(redis 재연결) 시 노드별로
// backfillColdStartState 를 호출해 기기에서 값을 능동 read → canonical publishAttributeChange
// 로 HSET+발행하면 멤버십·값·프론트 표시가 일괄 복구된다(DESIGN D27 L1).
//
// 가드: ⓑ 콜드스타트(cl:* 부재)에만 ⓒ sleeping/ICD skip ⓐ activeReadNode no-publish 계약
// 불변(별도 read 루프로 publishAttributeChange 경유, typed oneof 보존).
//
// 실행(컨테이너): node --test backfill.test.js
import { test } from 'node:test';
import assert from 'node:assert';
import { backfillColdStartState } from './backfill.js';

const makeAttr = (value) => ({ get: async (_remote) => value });
const makeCluster = (id, attrs) => ({ id, attributes: attrs });
const makeDevice = (number, clusters) => ({ number, getAllClusterClients: () => clusters });
const makeNode = (devices) => ({ getDevices: () => devices });

function depsWith({ hkeysResult, availability = 'online' }) {
  const published = [];
  const deps = {
    redis: { hkeys: async (_key) => hkeysResult },
    publishAttributeChange: async (nid, ep, cl, attr, val, tb) =>
      published.push({ nid, ep, cl, attr, val, tb }),
    availabilityOf: () => availability,
    log: { info() {}, warn() {} },
  };
  return { deps, published };
}

test('콜드스타트(cl:* 부재) → 값 능동 read 후 publishAttributeChange(backfill) 발행', async () => {
  const { deps, published } = depsWith({ hkeysResult: ['availability'] }); // cl:* 없음 = 콜드스타트
  const node = makeNode([makeDevice(1, [makeCluster(6, { onOff: makeAttr(true) })])]);

  const r = await backfillColdStartState(deps, node, 'node-1');

  assert.equal(r.backfilled, 1, '콜드스타트인데 백필 미수행');
  assert.deepEqual(published, [
    { nid: 'node-1', ep: 1, cl: 6, attr: 'onOff', val: true, tb: 'backfill' },
  ], 'canonical publishAttributeChange 미경유 또는 인자 불일치');
});

test('평시(cl:* 생존) → skip, publish 없음(평시 재연결·blip I/O 폭주 차단 ⓑ)', async () => {
  const { deps, published } = depsWith({ hkeysResult: ['availability', 'cl:6:onOff'] });
  const node = makeNode([makeDevice(1, [makeCluster(6, { onOff: makeAttr(true) })])]);

  const r = await backfillColdStartState(deps, node, 'node-1');

  assert.equal(r.backfilled, 0, 'cl:* 생존인데 재백필됨');
  assert.equal(published.length, 0, 'cl:* 생존인데 publish 발생 — 이벤트 폭주 위험');
});

test('sleeping/ICD 노드 → 백필 안 함(last-known 유지 ⓒ)', async () => {
  const { deps, published } = depsWith({ hkeysResult: ['availability'], availability: 'sleeping' });
  const node = makeNode([makeDevice(1, [makeCluster(6, { onOff: makeAttr(true) })])]);

  const r = await backfillColdStartState(deps, node, 'node-1');

  assert.equal(published.length, 0, 'sleeping 노드를 force-read 함');
  assert.equal(r.sleeping, true, 'sleeping 단락 미표기');
});

test('typed oneof 보존 — bool/int/string 값 그대로 publishAttributeChange 에 전달', async () => {
  const { deps, published } = depsWith({ hkeysResult: [] });
  const node = makeNode([
    makeDevice(1, [makeCluster(6, { onOff: makeAttr(false) }), makeCluster(8, { currentLevel: makeAttr(128) })]),
  ]);

  await backfillColdStartState(deps, node, 'node-9');

  const byAttr = Object.fromEntries(published.map((p) => [p.attr, p.val]));
  assert.strictEqual(byAttr.onOff, false, 'bool 값 손실');
  assert.strictEqual(byAttr.currentLevel, 128, 'int 값 손실');
});
