"""grpc_targets (leaf) — 런타임 디렉터리·gRPC 타겟 해석·health 규약·경로 상수.
core.py 순수 분해(로직 불변). leaf: 다른 core 서브모듈을 import하지 않는다."""
import os
import zoneinfo

SQLITE_DB_PATH = "/tmp/omnihub/agent.db"
DUCKDB_PATH = "/tmp/omnihub/agent.duckdb"

def get_runtime_dir() -> str:
    runtime_dir = "/var/run/omnihub"
    if os.path.exists(runtime_dir) and os.access(runtime_dir, os.W_OK):
        return runtime_dir
    fallback_dir = "/tmp/omnihub"
    os.makedirs(fallback_dir, exist_ok=True)
    return fallback_dir

RUNTIME_DIR = get_runtime_dir()
GATEWAY_SOCKET = os.path.join(RUNTIME_DIR, "gateway-grpc.sock")
MATTER_SOCKET = os.path.join(RUNTIME_DIR, "matter-grpc.sock")
REDIS_SOCKET = os.path.join(RUNTIME_DIR, "redis.sock")


def resolve_grpc_target(target: str) -> str:
    """env target("unix:/path" | "host:port") → grpcio 채널/포트 문자열.

    grpcio는 "unix:/abs/path"(UDS)와 "host:port"(TCP)를 그대로 받는다.
    """
    if target.startswith("unix:"):
        return "unix:/" + target[len("unix:"):].lstrip("/")
    return target


def grpc_bind_target(target: str) -> str:
    """server bind 용. UDS=unix:/path 그대로, TCP=0.0.0.0:port(전 인터페이스).
    dial(resolve_grpc_target)은 host:port 유지 — 멀티컨테이너 bind/dial 분리."""
    if target.startswith("unix:"):
        return resolve_grpc_target(target)
    return "0.0.0.0:" + target.rsplit(":", 1)[-1]


def is_uds_target(target: str) -> bool:
    return target.startswith("unix:")


def uds_path(target: str) -> str:
    """UDS target에서 소켓 파일 절대경로 추출."""
    return "/" + target[len("unix:"):].lstrip("/")


# gRPC 엔드포인트: OMNIHUB_*_GRPC 미설정 시 UDS 소켓 경로를 기본값으로 한다.
GATEWAY_GRPC = os.getenv("OMNIHUB_GATEWAY_GRPC") or f"unix:{GATEWAY_SOCKET}"
MATTER_GRPC = os.getenv("OMNIHUB_MATTER_GRPC") or f"unix:{MATTER_SOCKET}"

# 서비스 liveness(self-heartbeat + 멀티 리더) 공통 규약.
HEALTH_TTL = 15       # 키 만료(초) — 3회 누락=사망
HEALTH_INTERVAL = 5   # heartbeat 주기(초)


def health_key(svc: str) -> str:
    return f"omnihub:sys:health:{svc}"  # 정본: redis-keys §8 (sys:health:{name})
LOCAL_TZ = zoneinfo.ZoneInfo(os.getenv("TZ", "Asia/Seoul"))
