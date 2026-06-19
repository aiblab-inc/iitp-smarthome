"""서비스 라이프사이클 — health heartbeat·manifest 등록·X2 재미러·graceful teardown.

ext-tools(services/ext-tools/main.py) 와 동형. 두 provider 서비스(telegram·discord)가
각자 자기 이름(provider)으로 sys:services 자가등록 + sys:health 자가하트비트 한다.
메신저는 pure consumer — manifest tools/events/sockets 비움(G6 health 집계에만 포함).
"""
import json
import asyncio
import contextlib
from datetime import datetime, timezone

from omnihub_shared.logger import get_logger

from . import config

log = get_logger("messenger")


def build_manifest(name: str) -> dict:
    """pure consumer manifest — gRPC 서버 없음(sockets 생략)·tools/events 비움."""
    return {
        "name": name,
        "version": "0.0.0-dev",
        "tools": [],
        "events": [],
        "context_contributions": {},
    }


async def register_manifest(redis, name: str, manifest: dict) -> None:
    """manifest HSET(sys:services) → PUBLISH service_manifest (소유자 순서, §11.6). cold start·재미러 공유."""
    await redis.hset(config.KEY_SERVICES, name, json.dumps(manifest, ensure_ascii=False))
    await redis.publish(config.CHAN_MANIFEST, name)


def start_heartbeat(redis, name: str) -> asyncio.Task:
    """self-heartbeat (sys:health:{name}, 코어 직접 5s/TTL15s). Redis 재시작 시 health 자동 복구."""
    async def _loop():
        k = config.health_key(name)
        while True:
            try:
                await redis.set(k, datetime.now(timezone.utc).isoformat(), ex=config.HEALTH_TTL)
            except Exception as e:
                log.warning("health heartbeat write failed", service=name, err=str(e))
            await asyncio.sleep(config.HEALTH_INTERVAL)
    return asyncio.create_task(_loop())


class ReconnectHealer:
    """X2 — Redis 재연결 시 소유 상태 재미러(redis-keys §11.6). connect_callback(bound method,
    weakref) 으로 (재)연결마다 발화 → manifest 부재 센티넬 멱등 재HSET→PUBLISH + 소비자 재유입
    (routing 역색인 HGETALL 재구성 등 extra). 강참조를 호출측이 보유해야 한다(weakref GC 방지)."""

    def __init__(self, redis, name: str, manifest: dict, extra=None):
        self._redis = redis
        self._name = name
        self._manifest = manifest
        self._extra = extra  # async callable: 소비자 SUBSCRIBE→HGETALL 재유입(routing 등)
        self._pending = False

    async def on_reconnect(self, _connection):
        if self._pending:
            return
        self._pending = True

        async def _do():
            try:
                if not await self._redis.hexists(config.KEY_SERVICES, self._name):
                    await register_manifest(self._redis, self._name, self._manifest)
                    log.info("manifest re-mirrored after Redis reconnect (X2)", service=self._name)
                if self._extra is not None:
                    await self._extra()
            except Exception as e:
                log.warning("reconnect re-mirror failed", service=self._name, err=str(e))
            finally:
                self._pending = False
        asyncio.create_task(_do())


async def graceful_teardown(redis, name: str, tasks=()) -> None:
    """SIGTERM/SIGINT: 백그라운드 task 취소 대기 후 DEL health + HDEL services + PUBLISH service_down.
    in-flight heartbeat SET 이 DEL 뒤 도달해 health 가 되살아나는 레이스 차단(취소 완료까지 대기)."""
    for t in tasks:
        t.cancel()
    for t in tasks:
        with contextlib.suppress(asyncio.CancelledError, Exception):
            await t
    with contextlib.suppress(Exception):
        await redis.delete(config.health_key(name))
        await redis.hdel(config.KEY_SERVICES, name)
        await redis.publish(config.CHAN_DOWN, name)
