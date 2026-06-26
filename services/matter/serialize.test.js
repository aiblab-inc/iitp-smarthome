// per-key 직렬화 회귀 — 동시 stateChanged 가 멀티-ep 노드에서 인터리브해 stale availability 를 쓰는 것을
// 막는 프리미티브. 같은 key 순차 · 다른 key 독립 · 실패 비전파 · 완료 후 정리를 검증한다.
//
// 실행(컨테이너): node --test serialize.test.js
import { test } from 'node:test';
import assert from 'node:assert';
import { makeKeyedSerializer } from './serialize.js';

const tracedTask = (order, label, ms = 10) => async () => {
  order.push(`${label}:start`);
  await new Promise(r => setTimeout(r, ms));
  order.push(`${label}:end`);
};

test('같은 key 는 순차 실행(인터리브 없음)', async () => {
  const run = makeKeyedSerializer();
  const order = [];
  const p1 = run('node-A', tracedTask(order, '1'));
  const p2 = run('node-A', tracedTask(order, '2')); // 1 진행 중 동시 등록
  await Promise.all([p1, p2]);
  // 직렬화 보장: 1 이 완전히 끝난 뒤 2 시작 (1:end 가 2:start 보다 앞)
  assert.deepStrictEqual(order, ['1:start', '1:end', '2:start', '2:end']);
});

test('다른 key 는 독립 실행(동시)', async () => {
  const run = makeKeyedSerializer();
  const order = [];
  await Promise.all([run('node-A', tracedTask(order, 'A')), run('node-B', tracedTask(order, 'B'))]);
  // 동시: 두 start 가 두 end 보다 앞(인터리브) — 직렬화였다면 A:end 가 B:start 앞이어야 함
  assert.deepStrictEqual(order.slice(0, 2).sort(), ['A:start', 'B:start']);
  assert.deepStrictEqual(order.slice(2).sort(), ['A:end', 'B:end']);
});

test('이전 task 실패가 후속 체인을 끊지 않는다', async () => {
  const run = makeKeyedSerializer();
  const order = [];
  await run('n', async () => { throw new Error('boom'); }).catch(() => order.push('1:caught'));
  await run('n', async () => { order.push('2:ran'); });
  assert.deepStrictEqual(order, ['1:caught', '2:ran']);
});

test('완료 후 맵 정리(무한 성장 방지)', async () => {
  const run = makeKeyedSerializer();
  await run('n', async () => {});
  await new Promise(r => setTimeout(r, 0)); // finally microtask flush
  assert.strictEqual(run.pending(), 0);
});
