"""_spawn 백그라운드 태스크 강참조 추적 회귀 가드 (L3).

라이브 E2E 2026-06-24: agent 의 redis 이벤트 구독 루프(start_redis_subscription)가 참조
미저장 create_task 로 떠 있어, chat 등 할당-유발 작업이 GC 를 유발하면 async-generator
(pubsub.listen()) 에 suspended 된 태스크가 수거됐다 → "Task was destroyed but it is pending"
+ "aclose(): asynchronous generator is already running" → 전 redis 이벤트 구독(self-heal·
device attribute_changed·automation 트리거·확장 게이팅)이 영구 정지. (heartbeat 등 sleep 기반
태스크는 타이머 핸들이 강참조라 생존 → async-gen 경로만 취약). NUMSUB=2→1 로 실증.

수정 = _spawn 헬퍼: (1) 생성 즉시 _background_tasks 에 강참조 등록(GC 수거 방지)
                    (2) 완료 시 done_callback 으로 자동 제거(누수 방지).

실행(컨테이너): python test_background_task_tracking.py
"""
import asyncio
import gc

import main


def test_spawn_retains_strong_reference_while_pending():
    """_spawn 한 pending 태스크는 로컬 참조를 버리고 GC 를 돌려도 강참조가 유지돼야 한다."""
    async def _run():
        main._background_tasks.clear()
        gate = asyncio.Event()

        async def worker():
            await gate.wait()

        # 반환 task 를 일부러 보관하지 않는다 → 추적 set 이 유일한 강참조.
        main._spawn(worker())
        gc.collect()  # 미추적이면 suspended 태스크가 수거될 수 있는 지점
        assert len(main._background_tasks) == 1, "pending 태스크 강참조 미유지 — GC 취약"

        gate.set()
        await asyncio.gather(*list(main._background_tasks))
        await asyncio.sleep(0)  # done_callback 실행 기회 부여
        assert len(main._background_tasks) == 0, "완료 태스크 자동 해제 안 됨 — set 누수"

    asyncio.run(_run())


def test_spawn_returns_running_task():
    """_spawn 은 실제로 코루틴을 스케줄해 완료까지 진행시켜야 한다(create_task 동치)."""
    async def _run():
        main._background_tasks.clear()
        ran = asyncio.Event()

        async def worker():
            ran.set()

        t = main._spawn(worker())
        await t
        assert ran.is_set(), "_spawn 한 코루틴이 실행되지 않음"

    asyncio.run(_run())


if __name__ == "__main__":
    test_spawn_retains_strong_reference_while_pending()
    print("OK: pending 태스크 강참조 유지 + 완료 시 자동 해제")
    test_spawn_returns_running_task()
    print("OK: _spawn 코루틴 실제 실행")
    print("=== _spawn 백그라운드 태스크 추적 회귀 가드 전체 통과 ===")
