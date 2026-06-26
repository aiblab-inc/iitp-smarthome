// matter HIGH 회귀 가드 — `node.events.initialized` 대기는 항상 timeout race 로 감싼다.
//
// 노드가 끝내 초기화되지 않으면(오프라인·도달불가) bare `await node.events.initialized` 는 영구 hang 된다.
// InvokeCommand/WriteAttribute 는 Promise.race([..., timeout(COMMAND_TIMEOUT_MS, 'initialized')]) 로 막지만,
// Commission/OpenCommissioningWindow 는 과거 bare await 라 ① Commission 은 publishCommissioningResult 미발행
// → 호출자가 pub/sub 결과를 무한 대기 + 구독 누수, ② OpenCommissioningWindow 는 gRPC callback 미호출이었다.
//
// DI seam 이 없는 모듈레벨 gRPC 핸들러라 통합 단위 테스트가 어려워, 소스 스캔으로 bare await 금지를 강제한다
// (agent no_blocking_io ast-ratchet 동형). 신규 사용처가 timeout race 없이 추가되면 즉시 실패한다.
//
// 실행(컨테이너): node --test commission_init_timeout.test.js
import { test } from 'node:test';
import assert from 'node:assert';
import { readFileSync } from 'node:fs';

const SAFE = "Promise.race([node.events.initialized, timeout(";

test('모든 node.events.initialized 대기는 timeout race 로 감싼다 (bare await 금지)', () => {
  const src = readFileSync(new URL('./index.js', import.meta.url), 'utf8');
  const hits = src
    .split('\n')
    .map((line, i) => ({ line: line.trim(), n: i + 1 }))
    .filter(o => o.line.includes('node.events.initialized'));

  // 알려진 사용처 = InvokeCommand·WriteAttribute·Commission·OpenCommissioningWindow 4곳.
  // 사이트가 조용히 사라지면(가드 우회) 알아채도록 하한을 둔다.
  assert.ok(hits.length >= 4, `node.events.initialized 사용처 ${hits.length}곳 — 예상 4+ (사이트 누락?)`);

  for (const { line, n } of hits) {
    assert.ok(
      line.includes(SAFE),
      `index.js:${n} — node.events.initialized 가 timeout race 없이 사용됨(영구 hang 위험): ${line}`,
    );
  }
});
