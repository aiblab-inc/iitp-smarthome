// M3 — 비스칼라 attribute 값 정규화 단위 회귀 가드 (DESIGN D30 M3).
//
// 실측 결함: OccupancySensing occupancy 가 object 로 넘어와 String(value) → "[object Object]"
// 로 HSET·발행돼 agent 프롬프트에 노이즈 유입(2026-07-06). 알려진 속성은 의미 스칼라,
// 미지 object 는 JSON 폴백, 스칼라는 통과가 계약이다.
//
// 실행(컨테이너): node --test normalize.test.js
import { test } from 'node:test';
import assert from 'node:assert';
import { normalizeAttrValue } from './normalize.js';

test('스칼라(boolean/number/string) → 그대로 통과', () => {
  assert.equal(normalizeAttrValue(6, 'onOff', true), true);
  assert.equal(normalizeAttrValue(8, 'currentLevel', 128), 128);
  assert.equal(normalizeAttrValue(96, 'operationalState', 'running'), 'running');
});

test('null/undefined → 그대로 통과(호출측 미기록 판단 보존)', () => {
  assert.equal(normalizeAttrValue(6, 'onOff', null), null);
  assert.equal(normalizeAttrValue(6, 'onOff', undefined), undefined);
});

test('occupancy bitmap object → occupied bool 추출 (실측 결함 재현 가드)', () => {
  assert.equal(normalizeAttrValue(0x406, 'occupancy', { occupied: true }), true);
  assert.equal(normalizeAttrValue(0x406, 'occupancy', { occupied: false }), false);
  assert.equal(normalizeAttrValue(0x406, 'occupancy', {}), false, 'occupied 부재 → false');
});

test('미지 object/array → JSON.stringify 폴백 ("[object Object]" 소멸)', () => {
  const v = normalizeAttrValue(513, 'someStruct', { a: 1, b: 'x' });
  assert.equal(v, '{"a":1,"b":"x"}');
  assert.notEqual(v, '[object Object]');
  assert.equal(normalizeAttrValue(513, 'someList', [1, 2]), '[1,2]');
});

test('bigint → 문자열(직접 값·object 내부 모두)', () => {
  assert.equal(normalizeAttrValue(144, 'activePower', 42n), '42');
  assert.equal(normalizeAttrValue(144, 'meta', { e: 9007199254740993n }), '{"e":"9007199254740993"}');
});
