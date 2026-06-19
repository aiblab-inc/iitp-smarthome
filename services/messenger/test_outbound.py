"""P4 아웃바운드 단위검증 — N3 채널선택·quiet·N6 WS-hold/flush/만료 (normal)."""
import os
import sys
import json
import asyncio

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../packages/shared-py")))

from core import select, config, routing as routing_mod  # noqa: E402
from core.notify import OutboundDelivery, parse_event  # noqa: E402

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
        self.hashes = {}      # key → {field → value}
        self.keys = set()     # for exists()

    def set_routing(self, user, accounts, quiet_start=None, quiet_end=None):
        d = {"accounts": accounts}
        if quiet_start:
            d["quiet_start"] = quiet_start
        if quiet_end:
            d["quiet_end"] = quiet_end
        self.hashes.setdefault(config.KEY_MESSENGER_ROUTING, {})[user] = json.dumps(d)

    def set_active(self, user, channel):
        self.hashes.setdefault(config.KEY_MESSENGER_ACTIVE, {})[user] = json.dumps({"channel": channel})

    def set_ws_active(self, user, active):
        k = config.ws_active_key(user)
        if active:
            self.keys.add(k)
        else:
            self.keys.discard(k)

    def set_household_tz(self, tz):
        self.hashes.setdefault(routing_mod.KEY_HOUSEHOLD, {})["timezone"] = tz

    async def hget(self, key, field):
        return self.hashes.get(key, {}).get(field)

    async def exists(self, key):
        return 1 if key in self.keys else 0


def make_delivery(provider, redis):
    sent = []

    async def send_fn(external_id, message, severity):
        sent.append((external_id, message, severity))

    d = OutboundDelivery(redis, provider, send_fn, chat_client=None)
    return d, sent


def evt(user, msg="알림", sev="normal"):
    return {"target_user_id": user, "message": msg, "severity": sev,
            "request_id": "r1", "correlation_id": "c1"}


def test_select():
    print("[N3 channel selection]")
    r_both = {"accounts": {"telegram": "1", "discord": "2"}}
    r_tg = {"accounts": {"telegram": "1"}}
    check("normal: last-active match", select.should_deliver_normal("telegram", r_both, "telegram"))
    check("normal: last-active other → no", not select.should_deliver_normal("telegram", r_both, "discord"))
    check("normal: no last-active → tiebreak telegram", select.should_deliver_normal("telegram", r_both, None))
    check("normal: no last-active → discord not chosen", not select.should_deliver_normal("discord", r_both, None))
    check("normal: not linked → no", not select.should_deliver_normal("discord", r_tg, None))
    check("normal: only discord linked, no last-active → discord", select.should_deliver_normal("discord", {"accounts": {"discord": "2"}}, None))
    # critical 은 자기 계정 보유 시 발송(전 채널 강제 방송) — has_account가 곧 판정.
    check("critical: linked → deliver", select.has_account("discord", r_both))
    check("critical: not linked → no", not select.has_account("discord", r_tg))


def test_parse():
    print("[flat event parse]")
    e = parse_event(json.dumps({"target_user_id": "u1", "message": "m", "severity": "critical",
                                "request_id": "r", "correlation_id": "c"}))
    check("json parse", e and e["severity"] == "critical" and e["correlation_id"] == "c")
    sm = parse_event({b"target_user_id": b"u1", b"message": b"m", b"severity": b"normal"})
    check("stream fieldmap parse (bytes)", sm and sm["target_user_id"] == "u1")
    check("missing target → None", parse_event(json.dumps({"message": "x"})) is None)


async def test_normal_delivery():
    print("[normal delivery + quiet]")
    redis = FakeRedis()
    redis.set_routing("u1", {"telegram": "tg1"})
    redis.set_active("u1", "telegram")
    d, sent = make_delivery("telegram", redis)
    await d.deliver_normal(evt("u1"))
    check("last-active telegram → sent", sent == [("tg1", "알림", "normal")])

    # other channel is last-active → telegram skips
    redis.set_active("u1", "discord")
    redis.set_routing("u1", {"telegram": "tg1", "discord": "dc1"})
    d2, sent2 = make_delivery("telegram", redis)
    await d2.deliver_normal(evt("u1"))
    check("last-active discord → telegram skip", sent2 == [])

    # quiet hours suppress (세대 tz 설정 시, 거의-상시 창 00:00-23:59)
    redis.set_household_tz("Asia/Seoul")
    redis.set_routing("u2", {"telegram": "tg2"}, quiet_start="00:00", quiet_end="23:59")
    redis.set_active("u2", "telegram")
    d3, sent3 = make_delivery("telegram", redis)
    await d3.deliver_normal(evt("u2"))
    check("quiet hours (household tz) → suppressed", sent3 == [])

    # quiet 필드 있으나 household tz 부재 → 오抑制 회피(발송)
    redis2 = FakeRedis()
    redis2.set_routing("u2b", {"telegram": "tg2b"}, quiet_start="00:00", quiet_end="23:59")
    redis2.set_active("u2b", "telegram")
    d3b, sent3b = make_delivery("telegram", redis2)
    await d3b.deliver_normal(evt("u2b"))
    check("quiet but no household tz → delivered (no false-suppress)", sent3b == [("tg2b", "알림", "normal")])

    # not linked → skip
    redis.set_routing("u3", {"discord": "dc3"})
    d4, sent4 = make_delivery("telegram", redis)
    await d4.deliver_normal(evt("u3"))
    check("not linked → skip", sent4 == [])


async def test_ws_hold():
    print("[N6 WS-hold / flush / expiry]")
    redis = FakeRedis()
    redis.set_routing("u1", {"telegram": "tg1"})
    redis.set_active("u1", "telegram")
    redis.set_ws_active("u1", True)
    d, sent = make_delivery("telegram", redis)
    await d.deliver_normal(evt("u1", "보류대상"))
    check("ws_active → held (no immediate send)", sent == [] and len(d._held.get("u1", [])) == 1)

    # ws_active_changed inactive → flush
    redis.set_ws_active("u1", False)
    await d.on_ws_changed("u1", active=False)
    check("flush on inactive → sent", sent == [("tg1", "보류대상", "normal")])
    check("held cleared after flush", "u1" not in d._held)

    # expiry: held + still ws_active → drop
    redis.set_ws_active("u1", True)
    await d.deliver_normal(evt("u1", "만료drop"))
    await d._sweep_once(now=10 ** 12)  # 먼 미래 → 만료 강제
    check("expiry + still active → dropped", sent == [("tg1", "보류대상", "normal")] and "u1" not in d._held)

    # expiry: held then ws inactive → send
    redis.set_ws_active("u1", True)
    await d.deliver_normal(evt("u1", "만료send"))
    redis.set_ws_active("u1", False)
    await d._sweep_once(now=10 ** 12)
    check("expiry + inactive → sent", sent[-1] == ("tg1", "만료send", "normal"))


async def main():
    test_select()
    test_parse()
    await test_normal_delivery()
    await test_ws_hold()
    print(f"\n{PASS} passed, {FAIL} failed")
    sys.exit(1 if FAIL else 0)


if __name__ == "__main__":
    asyncio.run(main())
