"""ext-tools 어댑터 토큰버킷 단위 검증 (svc-ext-tools §7).

실행: ../../.venv/bin/python3 test_ratelimit.py  (services/ext-tools 에서)
"""
import asyncio

from pydantic import BaseModel

from ratelimit import TokenBucket
from adapters.base import BaseAdapter


def test_bucket_burst_and_refill():
    clk = [1000.0]
    tb = TokenBucket(rate=2.0, burst=3.0, now=lambda: clk[0])
    # 버스트 3개 즉시 허용, 4번째 거부
    assert tb.allow() and tb.allow() and tb.allow()
    assert not tb.allow()
    # 0.5초 경과 → 1토큰 리필(2rps × 0.5s)
    clk[0] += 0.5
    assert tb.allow()
    assert not tb.allow()
    # 10초 경과해도 용량 상한(3) 초과 리필 안 됨
    clk[0] += 10
    assert tb.allow() and tb.allow() and tb.allow()
    assert not tb.allow()


class _NoArgs(BaseModel):
    pass


class _OKAdapter(BaseAdapter):
    method = "x"
    ArgsModel = _NoArgs
    rate_limit_rps = 1.0
    rate_limit_burst = 2.0

    async def _do(self, parsed, http_timeout):
        return {"ok_data": 1}


class _NeedsArg(BaseModel):
    q: str


class _ValAdapter(BaseAdapter):
    method = "y"
    ArgsModel = _NeedsArg
    rate_limit_rps = 1.0
    rate_limit_burst = 1.0

    async def _do(self, parsed, http_timeout):
        return {"ok_data": 1}


async def _run_integration():
    a = _OKAdapter()
    # 버스트 2 → 2회 성공, 3회째 rate_limited (즉시 반환)
    assert (await a.run({}, 5.0))["ok"] is True
    assert (await a.run({}, 5.0))["ok"] is True
    assert await a.run({}, 5.0) == {"ok": False, "error": "rate_limited"}

    # 무효 요청은 토큰을 소비하지 않는다 (검증 후 레이트리밋, burst=1)
    v = _ValAdapter()
    bad = await v.run({}, 5.0)
    assert bad["ok"] is False and bad["error"] == "invalid_args", bad
    good = await v.run({"q": "hi"}, 5.0)
    assert good["ok"] is True, good  # 무효 요청이 토큰을 안 썼으므로 살아있음
    blocked = await v.run({"q": "hi"}, 5.0)
    assert blocked["error"] == "rate_limited", blocked


def test_integration():
    asyncio.run(_run_integration())


if __name__ == "__main__":
    test_bucket_burst_and_refill()
    print("OK: 토큰버킷 버스트/리필")
    test_integration()
    print("OK: 어댑터 통합(버스트→rate_limited, 무효=토큰 미소비)")
    print("=== ext-tools 토큰버킷 검증 전체 통과 ===")
