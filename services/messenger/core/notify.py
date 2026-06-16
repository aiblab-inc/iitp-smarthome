"""아웃바운드 알림 전달 (integration-messengers §2.2·§6.2·§2.7, N3·N4·N5·N6).

두 substrate 동시 소비:
  ① normal   : SUBSCRIBE event:notify:dispatch (ephemeral, best-effort) — N6 WS-hold 적용.
  ② critical : XREADGROUP <provider> stream:notify:dispatch (durable, P5) — quiet/last-active/보류 우회.

와이어는 flat JSON/Stream 필드맵이 정본(redis-keys §6): {target_user_id, message, severity,
request_id, correlation_id}. proto TraceContext 는 명목 — flat 필드를 직접 파싱한다.
"""
import json
import asyncio

from omnihub_shared.logger import get_logger

from . import config
from .routing import get_routing, get_last_active_channel, in_quiet_hours
from .select import should_deliver_normal, should_deliver_critical, has_account
from .retry import send_with_retry, Outcome
from .trace import bind_trace, clear_trace

log = get_logger("messenger")

HOLD_SECONDS = 300          # N6 — WS-active 시 normal 최대 5분 보류
EXPIRY_SWEEP_INTERVAL = 30  # 보류 만료 sweep 주기(초)


def parse_event(raw) -> "dict | None":
    """flat 페이로드 파싱(pub/sub message data 또는 Stream 필드맵 dict 모두 지원)."""
    if isinstance(raw, dict):
        d = {(k.decode() if isinstance(k, bytes) else k):
             (v.decode() if isinstance(v, bytes) else v) for k, v in raw.items()}
    else:
        if isinstance(raw, bytes):
            raw = raw.decode()
        try:
            d = json.loads(raw)
        except (ValueError, TypeError):
            return None
    if not d.get("target_user_id") or d.get("message") is None:
        return None
    return {
        "target_user_id": d["target_user_id"],
        "message": d.get("message", ""),
        "severity": d.get("severity", "normal"),
        "request_id": d.get("request_id", ""),
        "correlation_id": d.get("correlation_id", ""),
    }


class _Held:
    __slots__ = ("event", "deadline")

    def __init__(self, event, deadline):
        self.event = event
        self.deadline = deadline


class OutboundDelivery:
    """provider별 아웃바운드 오케스트레이터. send_fn(external_id, message, severity) 은 provider
    main 의 발송 primitive(실패 시 errors.SendError raise). chat_client 는 dead-letter sink(P5)."""

    def __init__(self, redis, provider: str, send_fn, chat_client):
        self.redis = redis
        self.provider = provider
        self.send_fn = send_fn
        self.chat_client = chat_client
        self._held: dict[str, list[_Held]] = {}

    # ── 공통 ──────────────────────────────────────────────────────────────
    def _account(self, routing) -> "str | None":
        val = ((routing or {}).get("accounts") or {}).get(self.provider)
        if val is None:
            return None
        s = str(val).strip()
        return s or None

    async def _ws_active(self, user_id: str) -> bool:
        try:
            return bool(await self.redis.exists(config.ws_active_key(user_id)))
        except Exception:
            return False  # 부재 취급 → 즉시 발송(보류 안 함, 무해)

    async def _send(self, user_id: str, external_id: str, event: dict) -> Outcome:
        bind_trace(event.get("request_id", ""), event.get("correlation_id", ""))
        try:
            return await send_with_retry(
                lambda: self.send_fn(external_id, event["message"], event["severity"]),
                provider=self.provider, user_id=user_id,
            )
        finally:
            clear_trace()

    # ── ① normal (best-effort + N6 hold) ───────────────────────────────────
    async def deliver_normal(self, event: dict) -> None:
        user_id = event["target_user_id"]
        routing = await get_routing(self.redis, user_id)
        ext = self._account(routing)
        if not ext:
            return  # 이 provider 미연동 — skip(다른 provider 가 처리)
        last_active = await get_last_active_channel(self.redis, user_id)
        if not should_deliver_normal(self.provider, routing, last_active):
            return  # last-active 채널 아님 / fallback tiebreak 비선택
        if in_quiet_hours(routing):
            log.info("normal suppressed (quiet hours)", provider=self.provider, user_id=user_id)
            return
        if await self._ws_active(user_id):
            self._hold(user_id, event)  # 대시보드 응시 중 → 5분 보류(N6)
            return
        await self._send(user_id, ext, event)  # normal=best-effort(outcome 무시)

    # ── N6 WS-active 보류/릴레이 ────────────────────────────────────────────
    def _hold(self, user_id: str, event: dict) -> None:
        deadline = asyncio.get_event_loop().time() + HOLD_SECONDS
        self._held.setdefault(user_id, []).append(_Held(event, deadline))
        log.info("normal held (ws_active)", provider=self.provider, user_id=user_id,
                 held=len(self._held[user_id]))

    async def _flush_user(self, user_id: str) -> None:
        items = self._held.pop(user_id, [])
        for h in items:
            routing = await get_routing(self.redis, user_id)
            ext = self._account(routing)
            if ext:
                await self._send(user_id, ext, h.event)

    async def on_ws_changed(self, user_id: str, active: bool) -> None:
        """ws_active_changed 구독 콜백. active→inactive 시 보류 normal flush(§6.2)."""
        if not active:
            await self._flush_user(user_id)

    async def _sweep_once(self, now: "float | None" = None) -> None:
        """만료된 보류 항목 1회 처리 — deadline 도달 시 ws_active 재확인(active=drop·inactive=발송).
        누락된 전환 이벤트·Gateway 크래시(TTL 만료=inactive)에 견고(blind-drop 금지, §6.2)."""
        now = asyncio.get_event_loop().time() if now is None else now
        for user_id in list(self._held.keys()):
            items = self._held.get(user_id, [])
            due = [h for h in items if h.deadline <= now]
            if not due:
                continue
            remaining = [h for h in items if h.deadline > now]
            if remaining:
                self._held[user_id] = remaining
            else:
                self._held.pop(user_id, None)
            still_active = await self._ws_active(user_id)
            for h in due:
                if still_active:
                    log.info("held normal dropped (still ws_active at expiry)",
                             provider=self.provider, user_id=user_id)
                    continue
                routing = await get_routing(self.redis, user_id)
                ext = self._account(routing)
                if ext:
                    await self._send(user_id, ext, h.event)

    async def run_hold_expiry(self) -> None:
        while True:
            await asyncio.sleep(EXPIRY_SWEEP_INTERVAL)
            await self._sweep_once()
