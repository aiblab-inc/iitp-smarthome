// matter 회귀 가드 — Commission 성공 경로는 초기 상태(availability + attr 백필)를 직접 채운다.
//
// 백필(backfillColdStartState)은 setNodeAvailability 의 **online 전이** 안에서만 돈다. 그런데
// 커미셔닝은 완료 시점의 노드가 이미 Connected 라 stateChanged 에지가 발생하지 않는다 → 커미셔닝
// 직후 호출을 빼면 availability·cl:* 가 둘 다 비고, 기기가 스스로 값을 바꾸기 전까지 프론트가
// "상태 정보 없음"으로 남는다. 조명·콘센트·도어락처럼 자발적 변화가 없는 기기는 영영 비어 있다.
// (2026-08-21 실사고: home-seed 15대 전원 미기록. 값이 보이던 5대는 순전히 matter-sim 의 주기적
//  변경 리포트였고, 같은 BooleanState 라도 발화 확률이 낮은 누수센서는 비어 있었다.)
//
// D30 M1 이 구 primeNodeState 를 폐기하며 "online 전이 백필이 대체한다"고 가정했는데, 커미셔닝
// 경로엔 그 전이가 없다는 것이 누락의 정체다. 같은 착각이 재발하면 증상이 조용하다(에러 없음 ·
// 로그 없음 · 일부 기기만 정상) → 소스 스캔으로 호출 지점 자체를 고정한다.
//
// 모듈레벨 gRPC 핸들러라 DI seam 이 없다. 선례 = commission_init_timeout.test.js(동형 소스 스캔).
//
// 실행(컨테이너): node --test commission_prime_state.test.js
import { test } from 'node:test';
import assert from 'node:assert';
import { readFileSync } from 'node:fs';

const src = readFileSync(new URL('./index.js', import.meta.url), 'utf8');
const lines = src.split('\n');

// availability 기록 + (online 이면) 백필을 트리거하는 **호출**. enqueue* 는 per-node 직렬화 래퍼.
// 선언부(`function ...NodeAvailability(`)는 제외 — 호출 지점이 사라져도 선언은 남아 있어,
// 단순 개수 세기로는 회귀를 못 잡는다(가드 자체의 초기 결함이었음).
const PRIMES = l => /(enqueue|set)NodeAvailability\(/.test(l) && !/\bfunction\b/.test(l);

/** 앵커 라인부터 종료 조건까지의 소스 구간(호출 지점을 문맥으로 특정하기 위한 최소 스캐너). */
function region(startsWith, endsWith) {
  const start = lines.findIndex(l => l.includes(startsWith));
  assert.ok(start >= 0, `스캔 앵커 유실: "${startsWith}" 를 index.js 에서 찾지 못함`);
  const rel = lines.slice(start + 1).findIndex(l => l.includes(endsWith));
  assert.ok(rel >= 0, `스캔 앵커 유실: "${startsWith}" 이후 "${endsWith}" 경계를 찾지 못함`);
  return { start, end: start + 1 + rel, body: lines.slice(start, start + 1 + rel) };
}

// ③ 이번 사고의 당사자 — 에지가 없는 유일한 진입로라 누락돼도 조용하다.
test('Commission 성공 경로가 초기 상태를 직접 채운다 (stateChanged 에지에 기대지 않음)', () => {
  const r = region("event: 'device.commissioned'", '} catch (err) {');
  assert.ok(
    r.body.some(PRIMES),
    `index.js:${r.start + 1}~${r.end} — 커미셔닝 성공 후 availability/백필 호출이 없다. ` +
      '커미셔닝 시점의 노드는 이미 Connected 라 stateChanged 가 뜨지 않는다 → 초기 상태가 영영 빈다.',
  );
});

// ① redis 재연결 재미러 — attr 값 유실 복구 경로.
test('reMirrorOwnedState 가 노드별 availability/백필을 돌린다', () => {
  const r = region('async function reMirrorOwnedState()', 'Redis re-mirror complete');
  assert.ok(
    r.body.some(PRIMES),
    `index.js:${r.start + 1}~${r.end} — redis 재연결 재미러에 availability/백필 호출이 없다. ` +
      'ephemeral redis 재시작 시 기존 구독은 재프라이밍되지 않아 값이 영영 빈다.',
  );
});

// ② 전이 트리거 — 부팅 복원·후발 접속 경로.
test('stateChanged 핸들러가 availability 를 갱신한다', () => {
  const r = region('node.events.stateChanged.on(', '});');
  assert.ok(
    r.body.some(PRIMES),
    `index.js:${r.start + 1}~${r.end} — stateChanged 에 availability 갱신 호출이 없다. ` +
      '부팅 복원·후발 접속 노드가 상태 없이 남는다.',
  );
});
