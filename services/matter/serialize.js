// per-key 직렬화 — 같은 key 의 task 는 등록 순서대로 순차 실행(이전 완료 후 다음 시작), 다른 key 는 독립.
// 동시 stateChanged 핸들러가 멀티-ep 노드에서 per-device await 지점에 인터리브해 stale 값을 쓰는 것을 막는다.
// 꼬리 promise 가 끝나고 후속이 없으면 맵에서 제거(무한 성장 방지). 이전 task 실패는 체인을 끊지 않는다.

export function makeKeyedSerializer() {
  const chains = new Map(); // key → tail Promise

  function run(key, task) {
    const prev = chains.get(key) ?? Promise.resolve();
    const next = prev.catch(() => {}).then(task); // 이전 실패가 후속을 막지 않게 catch
    chains.set(key, next);
    // 정리 브랜치 — finally 는 거부를 전파하므로 .catch 로 삼킨다(반환 next 는 그대로 거부 유지 →
    // 호출자가 실제 에러를 받음). 이 branch 를 안 막으면 task 실패 시 unhandledRejection.
    next.finally(() => {
      if (chains.get(key) === next) chains.delete(key); // 자신이 꼬리면(후속 없음) 정리
    }).catch(() => {});
    return next;
  }
  run.pending = () => chains.size; // 테스트/관찰용

  return run;
}
