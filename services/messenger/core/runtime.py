"""공통 배선 — 두 provider 서비스(telegram·discord)가 공유하는 라이프사이클 오케스트레이터.

provider main 은 (provider 이름, session 접두, send_fn, 봇 실행)만 제공하고 나머지(Redis 연결·
역색인·Chat 클라이언트·아웃바운드 normal/critical·health·manifest·X2 재미러·graceful)는
여기서 배선한다. ext-tools serve() 의 라이프사이클 패턴과 동형. (scope=resident 하드코딩이라
S2S 클라이언트 없음 — chat.py 참조.)
"""
import os
import json
import socket
import asyncio
import contextlib

from omnihub_shared.logger import get_logger

from . import config
from .routing import RoutingIndex
from .chat import AgentChatClient, handle_inbound
from .notify import OutboundDelivery, parse_event, _to_str
from .lifecycle import build_manifest, register_manifest, start_heartbeat, ReconnectHealer, graceful_teardown

log = get_logger("messenger")


class Runtime:
    def __init__(self, provider: str):
        self.provider = provider
        self.redis = None          # 명령용
        self.ps_redis = None       # pubsub 전용(socket_timeout=None, X2)
        self.stream_redis = None   # XREADGROUP block 전용(socket_timeout=None)
        self.index = RoutingIndex()
        self.chat_client = None
        self.outbound = None
        self._healer = None        # 강참조(weakref 콜백 GC 방지)
        self._tasks: list[asyncio.Task] = []

    async def start(self, send_fn) -> None:
        self.redis = await config.connect_redis()
        self.ps_redis = await config.connect_redis(socket_timeout=None)
        self.stream_redis = await config.connect_redis(socket_timeout=None)
        await self.index.rebuild(self.redis)
        self.chat_client = AgentChatClient()
        self.outbound = OutboundDelivery(self.redis, self.provider, send_fn, self.chat_client)

        manifest = build_manifest(self.provider)
        await register_manifest(self.redis, self.provider, manifest)
        log.info("manifest registered", service=self.provider)

        consumer = f"{self.provider}-{socket.gethostname()}-{os.getpid()}"
        self._tasks = [
            start_heartbeat(self.redis, self.provider),
            asyncio.create_task(self._control_pubsub(manifest)),
            asyncio.create_task(self.outbound.run_critical_consumer(self.stream_redis, consumer)),
            asyncio.create_task(self.outbound.run_hold_expiry()),
        ]
        log.info("messenger runtime started", provider=self.provider,
                 routing_entries=len(self.index))

    async def _control_pubsub(self, manifest: dict) -> None:
        """전용 pubsub 으로 profile_updated(역색인 재구성)·ws_active_changed(N6 flush)·
        notify normal(아웃바운드) 동시 구독 + X2 재연결 콜백 등록(소비자 SUBSCRIBE→HGETALL §11.6)."""
        async def _reindex():
            await self.index.rebuild(self.redis)

        self._healer = ReconnectHealer(self.redis, self.provider, manifest, extra=_reindex)
        while True:
            pubsub = self.ps_redis.pubsub()
            try:
                await pubsub.subscribe(
                    config.CHAN_PROFILE_UPDATED,
                    config.CHAN_WS_ACTIVE_CHANGED,
                    config.CHAN_NOTIFY_NORMAL,
                )
                if pubsub.connection is not None:
                    pubsub.connection.register_connect_callback(self._healer.on_reconnect)
                log.info("control pubsub subscribed", provider=self.provider)
                async for msg in pubsub.listen():
                    if msg.get("type") != "message":
                        continue
                    await self._dispatch(_to_str(msg.get("channel")), msg.get("data"))
            except asyncio.CancelledError:
                raise
            except Exception as e:
                log.warning("control pubsub loop error, retrying", err=str(e))
            finally:
                # 재시도(또는 취소) 전 항상 pubsub 닫기 — 과거엔 매 재연결마다 새 pubsub 만 만들고
                # 옛 것을 aclose 안 해 연결이 풀에 반환되지 않고 누수했다(장기 운영 풀 고갈).
                with contextlib.suppress(Exception):
                    await pubsub.aclose()
            await asyncio.sleep(2.0)

    async def _dispatch(self, channel: str, data) -> None:
        if channel == config.CHAN_PROFILE_UPDATED:
            await self.index.rebuild(self.redis)  # 역색인 재구성(데이터는 트리거로만)
        elif channel == config.CHAN_WS_ACTIVE_CHANGED:
            with contextlib.suppress(Exception):
                evt = json.loads(_to_str(data))
                await self.outbound.on_ws_changed(evt.get("user_id"), bool(evt.get("active")))
        elif channel == config.CHAN_NOTIFY_NORMAL:
            evt = parse_event(data)
            if evt:
                await self.outbound.deliver_normal(evt)

    async def handle_message(self, external_id: str, conversation_id: str,
                             session_id: str, text: str, reply) -> None:
        """provider main 의 인바운드 DM 핸들러가 호출(DM 가드는 provider 가 선처리, N7)."""
        await handle_inbound(
            provider=self.provider, external_id=external_id, conversation_id=conversation_id,
            session_id=session_id, text=text, reply=reply,
            index=self.index, chat_client=self.chat_client, redis=self.redis,
        )

    async def teardown(self) -> None:
        log.info("messenger runtime teardown", provider=self.provider)
        await graceful_teardown(self.redis, self.provider, self._tasks)
        with contextlib.suppress(Exception):
            await self.chat_client.close()
        for r in (self.ps_redis, self.stream_redis, self.redis):
            with contextlib.suppress(Exception):
                await r.aclose()
