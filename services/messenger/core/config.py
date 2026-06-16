"""Messenger 공유 코어 — 런타임 경로·Redis 키 상수·연결 헬퍼.

ext-tools(services/ext-tools/main.py) 와 동형: 제어망 Redis UDS 우선·TCP 폴백,
pubsub 전용 연결은 socket_timeout=None 필수(redis-py 8.0 기본 5s idle read 타임아웃이
재연결 폭주를 유발, D23-6 X2). 두 provider 서비스(telegram·discord)가 공유한다.
"""
import os

import redis.asyncio as aioredis


# ── 런타임 경로 / gRPC 타깃 ────────────────────────────────────────────────
def get_runtime_dir() -> str:
    rd = "/var/run/omnihub"
    if os.path.exists(rd) and os.access(rd, os.W_OK):
        return rd
    fb = "/tmp/omnihub"
    os.makedirs(fb, exist_ok=True)
    return fb


RUNTIME_DIR = get_runtime_dir()
REDIS_SOCKET = os.path.join(RUNTIME_DIR, "redis.sock")
AGENT_SOCKET = os.path.join(RUNTIME_DIR, "agent-grpc.sock")

# UDS 기본, 멀티컨테이너 단품검증 시 OMNIHUB_AGENT_GRPC=host:port 로 TCP 오버라이드
AGENT_GRPC = os.getenv("OMNIHUB_AGENT_GRPC") or f"unix:{AGENT_SOCKET}"

# Chat Server Streaming 전체 deadline (integration-messengers §2.1 — 60초)
CHAT_DEADLINE = float(os.getenv("OMNIHUB_CHAT_DEADLINE", "60"))


def agent_dial_target() -> str:
    """grpc.aio.insecure_channel 다이얼 타깃 — UDS=`unix:/abs` / TCP=host:port."""
    t = AGENT_GRPC
    if t.startswith("unix:"):
        return "unix:/" + t[len("unix:"):].lstrip("/")
    return t


# ── Redis 키/채널 (redis-keys.md §2·§6·§8) ─────────────────────────────────
KEY_MESSENGER_ROUTING = "omnihub:state:home:messenger_routing"   # Hash {user_id→JSON} (Gateway 투영, 소비)
KEY_MESSENGER_ACTIVE = "omnihub:state:home:messenger_active"     # Hash {user_id→{channel,ts}} (Messenger writer)
KEY_WS_ACTIVE = "omnihub:state:home:ws_active:{user_id}"         # 개별 키, EXISTS 판정 (N6)
KEY_SERVICES = "omnihub:sys:services"
CHAN_MANIFEST = "omnihub:event:sys:service_manifest"
CHAN_DOWN = "omnihub:event:sys:service_down"
CHAN_PROFILE_UPDATED = "omnihub:event:home:profile_updated"     # 역색인 재구성 트리거
CHAN_WS_ACTIVE_CHANGED = "omnihub:event:home:ws_active_changed"  # N6 보류 flush 트리거
CHAN_NOTIFY_NORMAL = "omnihub:event:notify:dispatch"            # normal pub/sub (best-effort)
STREAM_NOTIFY_CRITICAL = "omnihub:stream:notify:dispatch"       # critical durable Stream (N5)


def health_key(svc: str) -> str:
    return f"omnihub:sys:health:{svc}"


def ws_active_key(user_id: str) -> str:
    return KEY_WS_ACTIVE.format(user_id=user_id)


HEALTH_TTL = 15       # 키 만료(초) — 3회 누락=사망 (ipc-contracts §8.3)
HEALTH_INTERVAL = 5   # heartbeat 주기(초)


def _redis_tcp() -> tuple[str, int]:
    # 제어망 코어 컨벤션: REDIS_ADDR=host:port (agent·gateway·ext-tools 동형)
    addr = os.getenv("REDIS_ADDR")
    if addr:
        h, _, p = addr.partition(":")
        return h, int(p) if p else 6379
    url = os.getenv("REDIS_URL", "")
    host, port = os.getenv("REDIS_HOST", "redis"), int(os.getenv("REDIS_PORT", "6379"))
    if url.startswith("redis://"):
        hp = url[len("redis://"):].split("/")[0]
        if ":" in hp:
            host, port = hp.rsplit(":", 1)[0], int(hp.rsplit(":", 1)[1])
        else:
            host = hp
    return host, port


async def connect_redis(socket_timeout: "float | None" = ...) -> "aioredis.Redis":
    """제어망 Redis 연결. socket_timeout 미지정=redis-py 기본(명령용).
    pubsub/stream-block 전용은 socket_timeout=None 필수(idle read 타임아웃 회피, X2).
    """
    kw = {} if socket_timeout is ... else {"socket_timeout": socket_timeout}
    if os.path.exists(REDIS_SOCKET):
        return aioredis.Redis(unix_socket_path=REDIS_SOCKET, **kw)
    h, p = _redis_tcp()
    return aioredis.Redis(host=h, port=p, **kw)
