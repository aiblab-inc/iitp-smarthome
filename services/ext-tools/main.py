"""OmniHub External Tools Service — core 백엔드(Redis 직접·gRPC over UDS).

Agent(LangGraph)가 자격증명 없이 method+args 만 전달하면, 이 서비스가 어댑터로
라우팅해 외부 API 를 격리 실행한다(svc-ext-tools.md §1). scheduler 동형의 코어
liveness(self-heartbeat sys:health)·manifest 등록(전체 swap, E3)을 따른다.

8a-1 범위: 서비스 골격 — gRPC servicer + cold start(manifest) + health heartbeat
+ graceful teardown. 어댑터 레지스트리는 8a-2, KakaoLocalAdapter 는 8a-4.
"""
import os
import sys
import json
import signal
import asyncio
import contextlib
from datetime import datetime, timezone

import grpc
import redis.asyncio as aioredis
from google.protobuf.struct_pb2 import Struct

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../packages/shared-py")))

from omnihub_shared.proto import ext_tools_pb2, ext_tools_pb2_grpc
from omnihub_shared.logger import configure, get_logger, bind_trace, clear_trace

log = get_logger("ext-tools")

SERVICE_NAME = "ext-tools"
HEALTH_TTL = 15       # 키 만료(초) — 3회 누락=사망 (ipc-contracts §8.3)
HEALTH_INTERVAL = 5   # heartbeat 주기(초)

# ── 런타임 경로 / gRPC 타깃 ────────────────────────────────────────────────
def get_runtime_dir() -> str:
    rd = "/var/run/omnihub"
    if os.path.exists(rd) and os.access(rd, os.W_OK):
        return rd
    fb = "/tmp/omnihub"
    os.makedirs(fb, exist_ok=True)
    return fb

RUNTIME_DIR = get_runtime_dir()
EXT_TOOLS_SOCKET = os.path.join(RUNTIME_DIR, "ext-tools-grpc.sock")
REDIS_SOCKET = os.path.join(RUNTIME_DIR, "redis.sock")

# UDS 기본, 멀티컨테이너 단품검증 시 OMNIHUB_EXT_TOOLS_GRPC=host:port 로 TCP 오버라이드
EXT_TOOLS_GRPC = os.getenv("OMNIHUB_EXT_TOOLS_GRPC") or f"unix:{EXT_TOOLS_SOCKET}"


def is_uds(t: str) -> bool:
    return t.startswith("unix:")


def uds_path(t: str) -> str:
    return "/" + t[len("unix:"):].lstrip("/")


def bind_target(t: str) -> str:
    if is_uds(t):
        return "unix:/" + t[len("unix:"):].lstrip("/")
    return "0.0.0.0:" + t.rsplit(":", 1)[-1]


def sockets_grpc_advertise(t: str) -> str:
    """manifest sockets.grpc 광고값 — UDS=절대경로 / TCP=host:port(Agent 가 dial)."""
    return uds_path(t) if is_uds(t) else t


def _redis_tcp() -> tuple[str, int]:
    # 제어망 코어 컨벤션: REDIS_ADDR=host:port (agent·gateway 동형). REDIS_URL 은 보조 폴백.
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


# ── Redis 키/채널 (redis-keys.md §8 · §sys) ────────────────────────────────
REDIS_KEY_SERVICES = "omnihub:sys:services"
REDIS_CHAN_MANIFEST = "omnihub:event:sys:service_manifest"
REDIS_CHAN_DOWN = "omnihub:event:sys:service_down"
REDIS_KEY_HOUSEHOLD = "omnihub:state:home:household"          # Hash {address, timezone} (D19)
REDIS_CHAN_HOUSEHOLD = "omnihub:event:home:household_updated"  # PUT /api/household (S2 정본)


def health_key(svc: str) -> str:
    return f"omnihub:sys:health:{svc}"


# ── gRPC Servicer ──────────────────────────────────────────────────────────
class ExtToolsServicer(ext_tools_pb2_grpc.ExtToolsServiceServicer):
    def __init__(self, registry):
        self.registry = registry  # method→adapter 라우터 (8a-2). 8a-1 은 비어있음.

    async def CallTool(self, request, context):
        # X5 — ingress trace 바인딩: Agent CallTool gRPC metadata 의 trace 를 ambient
        # 컨텍스트(contextvars)로 확립 → 이후 모든 로그가 trace 자동 방출(§8.5).
        md = dict(context.invocation_metadata())
        request_id = md.get("x-request-id", "")
        correlation_id = md.get("x-correlation-id") or request_id
        bind_trace(request_id, correlation_id)
        try:
            method = request.method
            # E1: inbound gRPC 데드라인이 단일 master 예산 — 잔여를 registry→adapter 로 전파
            time_remaining = context.time_remaining()
            args = dict(request.args)  # Struct → native dict (Agent make_ext_tool 직렬화와 대칭)
            log.info("CallTool received", method=method, time_remaining=time_remaining)
            try:
                r = await self.registry.call(method, args, time_remaining)
            except Exception as e:  # noqa: BLE001 — 미지 내부 오류는 호출 단위 에러로만 표면화(서비스 사망 아님, E6)
                log.warning("CallTool internal error", method=method, err=str(e))
                from errors import UPSTREAM_ERROR
                r = {"ok": False, "error": UPSTREAM_ERROR, "detail": str(e)}

            result_struct = Struct()
            if r.get("ok"):
                result_struct.update(r.get("result") or {})
                return ext_tools_pb2.CallToolResponse(ok=True, result=result_struct)
            # 실패: error=taxonomy 코드 + result.detail(선택, 필드별 사유)
            if r.get("detail"):
                result_struct.update({"detail": r["detail"]})
            log.info("CallTool failed", method=method, error=r.get("error"))
            return ext_tools_pb2.CallToolResponse(ok=False, error=r.get("error", "upstream_error"),
                                                  result=result_struct)
        finally:
            clear_trace()  # 스레드/태스크 재사용 시 이전 trace 오염 방지


# ── 서비스 라이프사이클 ─────────────────────────────────────────────────────
async def _connect_redis(socket_timeout: "float | None" = ...) -> "aioredis.Redis":
    # socket_timeout 미지정=redis-py 기본(명령용). pubsub 전용은 socket_timeout=None 필수
    # (redis-py 8.0 기본 5s 가 idle pubsub read 를 타임아웃→재연결 폭주시킴, X2).
    kw = {} if socket_timeout is ... else {"socket_timeout": socket_timeout}
    if os.path.exists(REDIS_SOCKET):
        log.info("Connecting to Core Control Redis via UDS", socket=REDIS_SOCKET)
        return aioredis.Redis(unix_socket_path=REDIS_SOCKET, **kw)
    h, p = _redis_tcp()
    log.warning("Redis UDS not found, falling back to TCP", socket=REDIS_SOCKET, addr=f"{h}:{p}")
    return aioredis.Redis(host=h, port=p, **kw)


async def _register_manifest(redis, manifest: dict) -> None:
    """manifest HSET(sys:services) → PUBLISH service_manifest (소유자 §11.6 순서). cold start·재미러 공유."""
    await redis.hset(REDIS_KEY_SERVICES, SERVICE_NAME, json.dumps(manifest, ensure_ascii=False))
    await redis.publish(REDIS_CHAN_MANIFEST, SERVICE_NAME)


class _ManifestHealer:
    """X2 — Redis 재연결 시 manifest 재미러(redis-keys §11.6). connect_callback(bound method,
    weakref)으로 (재)연결마다 발화 → 부재 센티넬 멱등 재HSET→PUBLISH. health 는 heartbeat 자동 복구."""

    def __init__(self, redis, manifest: dict):
        self._redis = redis
        self._manifest = manifest
        self._pending = False

    async def on_reconnect(self, _connection):
        if self._pending:
            return
        self._pending = True

        async def _do():
            try:
                if not await self._redis.hexists(REDIS_KEY_SERVICES, SERVICE_NAME):
                    await _register_manifest(self._redis, self._manifest)
                    log.info("manifest re-mirrored after Redis reconnect (X2)", service=SERVICE_NAME)
            except Exception as e:
                log.warning("manifest re-mirror failed", err=str(e))
            finally:
                self._pending = False
        asyncio.create_task(_do())


async def _read_household_address(redis) -> str:
    with contextlib.suppress(Exception):
        addr = await redis.hget(REDIS_KEY_HOUSEHOLD, "address")
        if addr:
            return addr.decode() if isinstance(addr, bytes) else addr
    return ""


async def setup_adapters(registry, redis):
    """등록 가능한 어댑터를 레지스트리에 채우고 세대 좌표 holder 를 반환한다.

    KAKAO_REST_API_KEY 부재 시 KakaoLocalAdapter 미등록(라이브 이연) — manifest tools[] 비게 됨.
    """
    from adapters.kakao import KakaoLocalAdapter, HomeLocation, geocode_address

    home = HomeLocation()
    key = os.getenv("KAKAO_REST_API_KEY")
    if not key:
        log.warning("KAKAO_REST_API_KEY 부재 — KakaoLocalAdapter 미등록(라이브 이연), manifest tools 비움")
        return home

    # 세대 주소 1회 지오코딩 (§9.7) — 실패/부재 시 전국 검색 graceful degrade
    addr = await _read_household_address(redis)
    if addr:
        with contextlib.suppress(Exception):
            home.xy = await geocode_address(key, addr)
        log.info("household geocoded", has_xy=home.xy is not None)
    else:
        log.info("household address 부재 — 전국 키워드 검색(graceful degrade)")

    registry.register(KakaoLocalAdapter(key, home))
    log.info("KakaoLocalAdapter registered", method="search_local_places")
    return home


async def _control_pubsub_loop(redis, home, manifest):
    """전용 pubsub 연결(socket_timeout=None)로 household_updated 구독 — (a) X2 재연결 manifest
    재미러 콜백 등록(kakao 무관 상시), (b) kakao 보유 시 세대 주소 재지오코딩(§9.7·E8).
    명령용 `redis`(소유자 HSET·health)와 분리 — pubsub 만 socket_timeout=None 필요."""
    from adapters.kakao import geocode_address
    key = os.getenv("KAKAO_REST_API_KEY")
    ps_redis = await _connect_redis(socket_timeout=None)  # pubsub 전용 — idle 5s 타임아웃 루프 회피
    healer = _ManifestHealer(redis, manifest)  # 강참조 유지(weakref 콜백 GC 방지)
    while True:
        try:
            pubsub = ps_redis.pubsub()
            await pubsub.subscribe(REDIS_CHAN_HOUSEHOLD)
            if pubsub.connection is not None:
                pubsub.connection.register_connect_callback(healer.on_reconnect)
            log.info("control pubsub subscribed (household_updated + X2 reconnect)", channel=REDIS_CHAN_HOUSEHOLD)
            async for msg in pubsub.listen():
                if msg.get("type") != "message":
                    continue
                if not key:
                    continue  # re-geocode 는 kakao 보유 시만(콜백은 위에서 상시 등록됨)
                addr = await _read_household_address(redis)
                new_xy = None
                if addr:
                    with contextlib.suppress(Exception):
                        new_xy = await geocode_address(key, addr)
                if new_xy is not None:
                    home.xy = new_xy
                # else: 지오코딩 실패/비주소 시 기존 xy 유지(B6) — 주소가 실제로 바뀌었는데
                # 지오코딩이 실패한 경우 stale xy 가 남을 수 있으나, 그게 xy 를 None 으로
                # 지워 전국 검색으로 degrade 시키는 것보다 낫다는 판단.
                log.info("household re-geocoded", has_xy=home.xy is not None)
        except Exception as e:
            log.warning("control pubsub loop error, retrying", err=str(e))
            await asyncio.sleep(5.0)


async def serve():
    configure()
    redis = await _connect_redis()

    # 1. gRPC 서버 bind (extension-contract §417 — 바인딩 100% 완료 후 manifest 등록)
    from registry import AdapterRegistry
    registry = AdapterRegistry()
    home = await setup_adapters(registry, redis)  # KakaoLocalAdapter 등록(키 보유 시) + 세대 지오코딩
    server = grpc.aio.server()
    ext_tools_pb2_grpc.add_ExtToolsServiceServicer_to_server(ExtToolsServicer(registry), server)

    if is_uds(EXT_TOOLS_GRPC):
        sock = uds_path(EXT_TOOLS_GRPC)
        if os.path.exists(sock):
            with contextlib.suppress(OSError):
                os.unlink(sock)
                log.info("Obsolete gRPC socket removed", socket=sock)
        os.makedirs(os.path.dirname(sock), exist_ok=True)

    server.add_insecure_port(bind_target(EXT_TOOLS_GRPC))
    await server.start()
    log.info("ext-tools gRPC started", target=bind_target(EXT_TOOLS_GRPC))

    if is_uds(EXT_TOOLS_GRPC):
        with contextlib.suppress(Exception):
            os.chmod(uds_path(EXT_TOOLS_GRPC), 0o770)
            log.info("gRPC socket permissions set to 0770", socket=uds_path(EXT_TOOLS_GRPC))

    # 2. manifest 등록 (HSET sys:services + PUBLISH service_manifest — 원자, bind 완료 후)
    from manifest import build_manifest
    manifest = build_manifest(tools=registry.manifest_tools(),
                              sockets_grpc=sockets_grpc_advertise(EXT_TOOLS_GRPC))
    await _register_manifest(redis, manifest)
    log.info("manifest registered", service=SERVICE_NAME, tools=[t["name"] for t in manifest["tools"]])

    # 3. self-heartbeat (sys:health:ext-tools, E6 — 코어 직접 5s/TTL15s). Redis 재시작 시
    #    health 는 이 SET 이 자동 복구, manifest 는 _control_pubsub_loop 의 X2 재연결 콜백이 재미러.
    async def heartbeat_loop():
        k = health_key(SERVICE_NAME)
        while True:
            try:
                await redis.set(k, datetime.now(timezone.utc).isoformat(), ex=HEALTH_TTL)
            except Exception as e:
                log.warning("health heartbeat write failed", service=SERVICE_NAME, err=str(e))
            await asyncio.sleep(HEALTH_INTERVAL)
    hb = asyncio.create_task(heartbeat_loop())

    # 3b. 제어 pubsub(household_updated 재지오코딩 §9.7·E8 + X2 재연결 manifest 재미러)
    resub = asyncio.create_task(_control_pubsub_loop(redis, home, manifest))

    # 4. graceful teardown (SIGTERM/SIGINT): DEL health + HDEL services + PUBLISH service_down
    stop_event = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGINT, signal.SIGTERM):
        with contextlib.suppress(NotImplementedError):
            loop.add_signal_handler(sig, stop_event.set)
    try:
        await stop_event.wait()
    finally:
        log.info("Termination signal received — graceful teardown")
        hb.cancel()
        resub.cancel()
        # 취소 완료까지 대기 — in-flight heartbeat SET 이 DEL 뒤에 서버에 도달해 health 키가
        # 되살아나는 레이스 차단(graceful DEL 결정론 보장, §8).
        for t in (hb, resub):
            with contextlib.suppress(asyncio.CancelledError, Exception):
                await t
        with contextlib.suppress(Exception):
            await redis.delete(health_key(SERVICE_NAME))
            await redis.hdel(REDIS_KEY_SERVICES, SERVICE_NAME)
            await redis.publish(REDIS_CHAN_DOWN, SERVICE_NAME)
        await server.stop(0)


if __name__ == "__main__":
    try:
        asyncio.run(serve())
    except KeyboardInterrupt:
        log.info("ext-tools Service stopped by User")
