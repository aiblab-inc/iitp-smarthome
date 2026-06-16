"""Messenger 코어 단위검증 (telegram/discord 라이브러리 비의존 — root .venv 실행 가능).

실행: PYTHONPATH 에 packages/shared-py 주입 후 `python services/messenger/test_core.py`.
"""
import os
import sys
import json
import asyncio
from datetime import datetime

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../packages/shared-py")))

from core import routing, errors  # noqa: E402
from core.trace import inbound_trace, grpc_trace_metadata  # noqa: E402


class FakeRedis:
    """routing 테스트용 최소 async Redis 스텁."""

    def __init__(self, routing_hash: dict):
        self._h = {config_key: dict(routing_hash)}

    async def hgetall(self, key):
        return {k: v for k, v in self._h.get(key, {}).items()}

    async def hget(self, key, field):
        return self._h.get(key, {}).get(field)


config_key = routing.config.KEY_MESSENGER_ROUTING


def _routing_blob(accounts, quiet_start=None, quiet_end=None):
    d = {"accounts": accounts}
    if quiet_start is not None:
        d["quiet_start"] = quiet_start
    if quiet_end is not None:
        d["quiet_end"] = quiet_end
    return json.dumps(d, ensure_ascii=False)


PASS = 0
FAIL = 0


def check(name, cond):
    global PASS, FAIL
    if cond:
        PASS += 1
        print(f"  ✓ {name}")
    else:
        FAIL += 1
        print(f"  ✗ {name}")


async def test_routing_index():
    print("[routing index]")
    redis = FakeRedis({
        "u1": _routing_blob({"telegram": 12345, "discord": "67890"}),
        "u2": _routing_blob({"telegram": "55"}),
        "u3": _routing_blob({}),  # 미연동
    })
    idx = routing.RoutingIndex()
    n = await idx.rebuild(redis)
    check("index entry count = 3", n == 3)
    check("telegram int id → str lookup", idx.lookup("telegram", "12345") == "u1")
    check("discord str id lookup", idx.lookup("discord", "67890") == "u1")
    check("telegram u2", idx.lookup("telegram", "55") == "u2")
    check("unknown id → None", idx.lookup("telegram", "99999") is None)
    check("unknown provider → None", idx.lookup("signal", "12345") is None)

    # get_routing
    r = await routing.get_routing(redis, "u1")
    check("get_routing accounts", r and r["accounts"]["telegram"] == 12345)
    check("get_routing missing user → None", await routing.get_routing(redis, "zz") is None)


async def test_quiet_hours():
    print("[quiet hours]")
    r_overnight = {"quiet_start": "22:00", "quiet_end": "07:00"}
    r_daytime = {"quiet_start": "09:00", "quiet_end": "17:00"}

    def at(h, m=0):
        return datetime(2026, 6, 16, h, m).astimezone()

    check("overnight 23:00 in quiet", routing.in_quiet_hours(r_overnight, at(23)))
    check("overnight 03:00 in quiet", routing.in_quiet_hours(r_overnight, at(3)))
    check("overnight 12:00 not quiet", not routing.in_quiet_hours(r_overnight, at(12)))
    check("daytime 10:00 in quiet", routing.in_quiet_hours(r_daytime, at(10)))
    check("daytime 20:00 not quiet", not routing.in_quiet_hours(r_daytime, at(20)))
    check("no quiet fields → False", not routing.in_quiet_hours({"accounts": {}}, at(3)))
    check("None routing → False", not routing.in_quiet_hours(None, at(3)))
    check("malformed → False", not routing.in_quiet_hours({"quiet_start": "x", "quiet_end": "y"}, at(3)))


def test_taxonomy():
    print("[E2 taxonomy classification (N4)]")
    check("rate_limited transient", errors.is_transient(errors.RATE_LIMITED))
    check("unavailable transient", errors.is_transient(errors.UNAVAILABLE))
    check("timeout transient", errors.is_transient(errors.TIMEOUT))
    check("auth_failed permanent", not errors.is_transient(errors.AUTH_FAILED))
    check("invalid_recipient permanent", not errors.is_transient(errors.INVALID_RECIPIENT))
    check("http 503 transient", errors.is_transient(errors.upstream_http(503)))
    check("http 429 transient", errors.is_transient(errors.upstream_http(429)))
    check("http 403 permanent", not errors.is_transient(errors.upstream_http(403)))
    e = errors.SendError(errors.AUTH_FAILED, "bad token")
    check("SendError.transient prop", not e.transient)


def test_trace():
    print("[X5 root trace]")
    rid, cid = inbound_trace("telegram", "chat-77")
    check("correlation = provider:conversation", cid == "telegram:chat-77")
    check("request_id generated", bool(rid) and rid != cid)
    md = dict(grpc_trace_metadata(rid, cid))
    check("metadata x-request-id", md["x-request-id"] == rid)
    check("metadata x-correlation-id", md["x-correlation-id"] == cid)
    md2 = dict(grpc_trace_metadata("r2", ""))
    check("correlation falls back to request_id", md2["x-correlation-id"] == "r2")


async def main():
    await test_routing_index()
    await test_quiet_hours()
    test_taxonomy()
    test_trace()
    print(f"\n{PASS} passed, {FAIL} failed")
    sys.exit(1 if FAIL else 0)


if __name__ == "__main__":
    asyncio.run(main())
