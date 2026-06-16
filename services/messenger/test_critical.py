"""P5 critical 단위검증 — deliver_critical ack 게이팅(§2.7) + N4 retry 분류.

XREADGROUP/XAUTOCLAIM 전체 루프는 라이브 Redis(OrbStack 구조검증/이연) 소관 —
여기선 ack 결정 로직과 dead-letter durable-write-gated ack 를 fake 로 검증.
"""
import os
import sys
import json
import asyncio

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../packages/shared-py")))

from core import config, errors  # noqa: E402
from core.notify import OutboundDelivery  # noqa: E402
from core.retry import Outcome, send_with_retry  # noqa: E402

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


class FakeRedis:
    def __init__(self):
        self.h = {}

    def set_routing(self, user, accounts, quiet_start=None, quiet_end=None):
        d = {"accounts": accounts}
        if quiet_start:
            d["quiet_start"], d["quiet_end"] = quiet_start, quiet_end
        self.h.setdefault(config.KEY_MESSENGER_ROUTING, {})[user] = json.dumps(d)

    async def hget(self, key, field):
        return self.h.get(key, {}).get(field)


class FakeChat:
    def __init__(self, record_ok=True):
        self.record_ok = record_ok
        self.calls = []

    async def record_dead_letter(self, **kw):
        self.calls.append(kw)
        return self.record_ok


def fields(user, msg="화재 감지", sev="critical"):
    return {"target_user_id": user, "message": msg, "severity": sev,
            "request_id": "r", "correlation_id": "c1"}


def make(provider, redis, chat, outcome=None):
    sent = []

    async def send_fn(ext, message, severity):
        sent.append((ext, message, severity))

    d = OutboundDelivery(redis, provider, send_fn, chat)
    if outcome is not None:
        async def _fake_send(user_id, ext, evt):
            sent.append((ext, evt["message"], evt["severity"]))
            return outcome
        d._send = _fake_send
    return d, sent


async def test_ack_gating():
    print("[critical ack gating (§2.7)]")
    redis = FakeRedis()
    redis.set_routing("u1", {"telegram": "tg1"})

    # success → ack
    d, sent = make("telegram", redis, FakeChat(), outcome=Outcome.SENT)
    ack = await d.deliver_critical("1-0", fields("u1"), delivery_count=1)
    check("SENT → ack(True) + sent", ack is True and sent == [("tg1", "화재 감지", "critical")])

    # transient exhausted → no-ack
    d, sent = make("telegram", redis, FakeChat(), outcome=Outcome.TRANSIENT_EXHAUSTED)
    ack = await d.deliver_critical("1-0", fields("u1"), delivery_count=1)
    check("TRANSIENT_EXHAUSTED → no-ack(False)", ack is False)

    # permanent → ack (stale logged)
    d, sent = make("telegram", redis, FakeChat(), outcome=Outcome.PERMANENT)
    ack = await d.deliver_critical("1-0", fields("u1"), delivery_count=1)
    check("PERMANENT → ack(True)", ack is True)

    # not linked (this provider) → silent ack, no send
    d, sent = make("discord", redis, FakeChat(), outcome=Outcome.SENT)
    ack = await d.deliver_critical("1-0", fields("u1"), delivery_count=1)
    check("no account → ack(True), no send", ack is True and sent == [])

    # poison-cap exceeded, record ok → ack, no send
    chat = FakeChat(record_ok=True)
    d, sent = make("telegram", redis, chat, outcome=Outcome.SENT)
    ack = await d.deliver_critical("9-0", fields("u1"), delivery_count=6)  # K=5
    check("poison-cap + record ok → ack(True), no send", ack is True and sent == [])
    check("dead-letter recorded poison_cap", chat.calls and chat.calls[0]["reason"] == "poison_cap"
          and chat.calls[0]["stream_id"] == "9-0" and chat.calls[0]["delivery_count"] == 6)

    # poison-cap exceeded, record FAILS → no-ack (durable-write-gated → PEL 잔류)
    chat = FakeChat(record_ok=False)
    d, sent = make("telegram", redis, chat, outcome=Outcome.SENT)
    ack = await d.deliver_critical("9-0", fields("u1"), delivery_count=6)
    check("poison-cap + record fail → no-ack(False)", ack is False)

    # unparseable poison → ack drop
    d, sent = make("telegram", redis, FakeChat(), outcome=Outcome.SENT)
    ack = await d.deliver_critical("3-0", {b"garbage": b"x"}, delivery_count=1)
    check("unparseable → ack(True) drop, no send", ack is True and sent == [])

    # critical bypasses quiet hours
    redis.set_routing("u2", {"telegram": "tg2"}, quiet_start="00:00", quiet_end="23:59")
    d, sent = make("telegram", redis, FakeChat(), outcome=Outcome.SENT)
    ack = await d.deliver_critical("1-0", fields("u2"), delivery_count=1)
    check("critical bypasses quiet → sent", ack is True and sent == [("tg2", "화재 감지", "critical")])


async def test_retry_classification():
    print("[N4 send_with_retry classification (fast backoff)]")
    fast = (0, 0, 0)

    # transient always fails → exhausted after 3
    attempts = {"n": 0}

    async def transient():
        attempts["n"] += 1
        raise errors.SendError(errors.RATE_LIMITED)

    out = await send_with_retry(transient, provider="telegram", user_id="u", backoff=fast)
    check("transient → TRANSIENT_EXHAUSTED after 3", out == Outcome.TRANSIENT_EXHAUSTED and attempts["n"] == 3)

    # permanent → immediate stop (1 attempt)
    attempts2 = {"n": 0}

    async def permanent():
        attempts2["n"] += 1
        raise errors.SendError(errors.AUTH_FAILED)

    out2 = await send_with_retry(permanent, provider="telegram", user_id="u", backoff=fast)
    check("permanent → PERMANENT, 1 attempt", out2 == Outcome.PERMANENT and attempts2["n"] == 1)

    # success first try
    async def ok():
        return None

    out3 = await send_with_retry(ok, provider="telegram", user_id="u", backoff=fast)
    check("success → SENT", out3 == Outcome.SENT)

    # transient then success
    state = {"n": 0}

    async def flaky():
        state["n"] += 1
        if state["n"] < 2:
            raise errors.SendError(errors.UNAVAILABLE)

    out4 = await send_with_retry(flaky, provider="telegram", user_id="u", backoff=fast)
    check("transient→success → SENT on retry", out4 == Outcome.SENT and state["n"] == 2)


async def main():
    await test_ack_gating()
    await test_retry_classification()
    print(f"\n{PASS} passed, {FAIL} failed")
    sys.exit(1 if FAIL else 0)


if __name__ == "__main__":
    asyncio.run(main())
