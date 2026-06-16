"""P3 인바운드 단위검증 — handle_inbound 경로(등록/미등록/Agent↓). grpc·proto 의존(코어)."""
import os
import sys
import asyncio

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../packages/shared-py")))

import grpc  # noqa: E402
from grpc.aio import AioRpcError  # noqa: E402

from core import chat  # noqa: E402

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


class FakeIndex:
    def __init__(self, mapping):
        self._m = mapping

    def lookup(self, provider, external_id):
        return self._m.get((provider, str(external_id)))


class FakeS2S:
    def __init__(self, scopes):
        self._s = scopes
        self.called_with = None

    async def get_user_scopes(self, user_id, request_id="", correlation_id=""):
        self.called_with = (user_id, request_id, correlation_id)
        return list(self._s)


class FakeRedis:
    def __init__(self):
        self.active = {}

    async def hset(self, key, field, value):
        self.active[(key, field)] = value


class FakeChat:
    def __init__(self, tokens=None, raise_unavailable=False):
        self._tokens = tokens or []
        self._raise = raise_unavailable
        self.last_call = None

    async def stream_chat(self, message, user_id, scopes, session_id, request_id, correlation_id):
        self.last_call = dict(message=message, user_id=user_id, scopes=scopes,
                              session_id=session_id, request_id=request_id,
                              correlation_id=correlation_id)
        if self._raise:
            raise AioRpcError(grpc.StatusCode.UNAVAILABLE, grpc.aio.Metadata(),
                              grpc.aio.Metadata(), details="agent down")
        for t in self._tokens:
            yield t


async def _run(index, s2s, chat_client, provider="telegram", external_id="12345", text="불 켜줘"):
    replies = []

    async def reply(msg):
        replies.append(msg)

    redis = FakeRedis()
    await chat.handle_inbound(
        provider=provider, external_id=external_id, conversation_id="chat-1",
        session_id=f"tg-{external_id}", text=text, reply=reply,
        index=index, s2s=s2s, chat_client=chat_client, redis=redis,
    )
    return replies, redis


async def main():
    print("[inbound: registered user]")
    idx = FakeIndex({("telegram", "12345"): "u1"})
    s2s = FakeS2S(["omnihub:resident"])
    fc = FakeChat(tokens=["거실 ", "불을 ", "켰습니다."])
    replies, redis = await _run(idx, s2s, fc)
    check("single accumulated reply", len(replies) == 1 and replies[0] == "거실 불을 켰습니다.")
    check("scopes active passed to Chat", fc.last_call["scopes"] == ["omnihub:resident"])
    check("session_id tg-prefixed", fc.last_call["session_id"] == "tg-12345")
    check("trace correlation = provider:conversation", fc.last_call["correlation_id"] == "telegram:chat-1")
    check("getUserScopes called with user", s2s.called_with[0] == "u1")
    check("last-active written", (chat.config.KEY_MESSENGER_ACTIVE, "u1") in redis.active)

    print("[inbound: unregistered user]")
    idx2 = FakeIndex({})
    s2s2 = FakeS2S([])
    fc2 = FakeChat(tokens=["should not run"])
    replies2, _ = await _run(idx2, s2s2, fc2)
    check("rejection message", replies2 == [chat._UNREGISTERED])
    check("Chat not called", fc2.last_call is None)
    check("getUserScopes not called", s2s2.called_with is None)

    print("[inbound: Agent down (UNAVAILABLE)]")
    idx3 = FakeIndex({("telegram", "12345"): "u1"})
    s2s3 = FakeS2S(["omnihub:resident"])
    fc3 = FakeChat(raise_unavailable=True)
    replies3, _ = await _run(idx3, s2s3, fc3)
    check("refined down message (no raw error)", replies3 == [chat._AGENT_DOWN])

    print("[inbound: empty response → refined message]")
    idx4 = FakeIndex({("telegram", "12345"): "u1"})
    fc4 = FakeChat(tokens=[])
    replies4, _ = await _run(idx4, FakeS2S([]), fc4)
    check("empty buffer → down message", replies4 == [chat._AGENT_DOWN])

    print(f"\n{PASS} passed, {FAIL} failed")
    sys.exit(1 if FAIL else 0)


if __name__ == "__main__":
    asyncio.run(main())
