"""구독 루프 재연결 시 직전 pubsub/redis 연결 정리 회귀 가드 (L3 잠복 2차 — 연결 누수).

start_redis_subscription 의 while True 루프는 매 반복 새 redis/pubsub 를 생성한다(main.py
~830·836). 연결 에러로 except 경로를 밟고 재시도할 때, 직전 반복의 pubsub/redis 를 aclose 하지
않으면 재연결을 거듭할수록 소켓·연결 객체(및 등록된 connect-callback)가 누적된다 → 잠복 누수.

이 결함은 L3(태스크 GC 사망)와 별개다:
  - L3 = 정상 연결 중 GC 가 구독 태스크를 수거 → 이벤트 처리 영구 정지(정확성).
  - 본 누수 = except(재연결) 경로가 밟혀야만 발생하는 자원 위생 결함, 처리는 정상 동작.
촉발 조건·근본원인·수정·검증이 직교하므로 별도 항목으로 분리해 검증한다.

핵심 불변식: finally 의 close 는 오직 예외 경로에서만 발화해야 한다. 정상 운영의
`async for pubsub.listen()` 은 무한 → try 는 예외로만 빠져나가므로 healthy-path(살아있는
연결)는 닫히지 않는다(X2 self-heal 의 same-connection 재연결은 listen() 이 raise 하지 않아
finally 미발화 → healer 무영향).

실행(컨테이너): python test_subscription_connection_cleanup.py
"""
import asyncio
import os

import main


class _StopLoop(BaseException):
    """while True 루프를 테스트에서 1회전 뒤 빠져나오기 위한 신호(except Exception 에 안 잡히게)."""


def test_retry_closes_previous_pubsub_and_redis():
    """재연결 retry 직전, 직전 반복의 pubsub·redis 가 각각 aclose 돼야 한다(누수 방지)."""
    async def _run():
        closed = {"pubsub": 0, "redis": 0}

        class _FakePubSub:
            connection = None  # register_connect_callback 분기(main.py:865) 건너뜀

            async def subscribe(self, *args, **kwargs):
                raise RuntimeError("forced subscribe failure")  # except 경로 진입

            def listen(self):  # 도달 안 함(subscribe 가 먼저 raise)
                raise AssertionError("listen() should not be reached")

            async def aclose(self):
                closed["pubsub"] += 1

        class _FakeRedis:
            def __init__(self, *args, **kwargs):
                pass

            def pubsub(self):
                return _FakePubSub()

            async def aclose(self):
                closed["redis"] += 1

        async def _fake_sleep(_seconds):
            # 첫 재시도 대기 진입 = 한 바퀴 돌았다는 뜻 → 루프 중단(실제 5s 대기 회피)
            raise _StopLoop()

        # 최소 home: subscribe 이전 home.extensions.items() 만 접근(main.py:852)
        class _FakeHome:
            extensions = {}

        _orig_redis = main.aioredis.Redis
        _orig_sleep = main.asyncio.sleep
        _orig_exists = main.os.path.exists
        main.aioredis.Redis = _FakeRedis
        main.asyncio.sleep = _fake_sleep
        main.os.path.exists = lambda _p: True  # UDS 분기 결정화
        try:
            try:
                await main.start_redis_subscription(_FakeHome(), None, None)
            except _StopLoop:
                pass
        finally:
            main.aioredis.Redis = _orig_redis
            main.asyncio.sleep = _orig_sleep
            main.os.path.exists = _orig_exists

        assert closed["pubsub"] == 1, f"retry 전 pubsub.aclose 미호출 — 누수 (got {closed['pubsub']})"
        assert closed["redis"] == 1, f"retry 전 redis.aclose 미호출 — 누수 (got {closed['redis']})"

    asyncio.run(_run())


if __name__ == "__main__":
    test_retry_closes_previous_pubsub_and_redis()
    print("OK: retry 직전 pubsub·redis 각각 aclose — 연결 누수 가드 통과")
    print("=== 구독 루프 연결 정리 회귀 가드 전체 통과 ===")
