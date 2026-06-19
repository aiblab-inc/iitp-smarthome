"""어댑터별 클라이언트사이드 토큰 버킷 (svc-ext-tools §7).

외부 API 호출 전 선제 제한 — 초과 시 어댑터가 즉시 `rate_limited`를 반환한다(대기 금지,
데드라인 예산 보존). asyncio 단일 스레드에서 `allow()`는 await가 없어 원자적이므로 락 불요.
"""
import time


class TokenBucket:
    """refill rate(초당) + burst 용량의 표준 토큰 버킷.

    now: 단조 시계(테스트에서 주입 가능). 기본 time.monotonic.
    """

    def __init__(self, rate: float, burst: float, now=time.monotonic):
        self.rate = rate
        self.capacity = burst
        self.tokens = burst
        self._now = now
        self.updated = now()

    def allow(self, n: float = 1.0) -> bool:
        """토큰 n개를 소비할 수 있으면 차감하고 True, 부족하면 False(무차감)."""
        t = self._now()
        # 경과 시간만큼 리필(용량 상한)
        self.tokens = min(self.capacity, self.tokens + (t - self.updated) * self.rate)
        self.updated = t
        if self.tokens >= n:
            self.tokens -= n
            return True
        return False
