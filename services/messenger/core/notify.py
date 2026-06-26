"""아웃바운드 알림 전달 (integration-messengers §2.2·§6.2·§2.7, N3·N4·N5·N6).

두 substrate 동시 소비:
  ① normal   : SUBSCRIBE event:notify:dispatch (ephemeral, best-effort) — N6 WS-hold 적용.
  ② critical : XREADGROUP <provider> stream:notify:dispatch (durable, P5) — quiet/last-active/보류 우회.

와이어는 flat JSON/Stream 필드맵이 정본(redis-keys §6): {target_user_id, message, severity,
request_id, correlation_id}. proto TraceContext 는 명목 — flat 필드를 직접 파싱한다.
"""
import json
import asyncio
import contextlib

from redis.exceptions import ResponseError

from omnihub_shared.logger import get_logger

from datetime import datetime

from . import config
from .routing import get_routing, get_last_active_channel, in_quiet_hours, household_tz
from .select import should_deliver_normal, has_account
from .retry import send_with_retry, Outcome
from .trace import bind_trace, clear_trace

log = get_logger("messenger")

HOLD_SECONDS = 300          # N6 — WS-active 시 normal 최대 5분 보류
EXPIRY_SWEEP_INTERVAL = 30  # 보류 만료 sweep 주기(초)

# N5 critical Stream consumer 파라미터
POISON_CAP = 5              # 전달 횟수 K — 초과 시 dead-letter(무한 XAUTOCLAIM 차단, §2.7)
AUTOCLAIM_MIN_IDLE_MS = 60_000  # 미-ack 엔트리 재청구 최소 유휴(ms) — 가동 중 재전달 타이머
XREAD_BLOCK_MS = 5_000     # XREADGROUP block(ms) — idle 시 주기적 XAUTOCLAIM 복귀


def _to_str(v) -> str:
    return v.decode() if isinstance(v, bytes) else str(v)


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

    async def _quiet_suppressed(self, routing) -> bool:
        """quiet hours 억제 판정 — 세대 tz(household.timezone 정본)로 현재 시각 계산(§6.2).
        tz 미상 시 억제 안 함(실 알림 창 오抑制 회피, normal best-effort)."""
        if not routing or not (routing.get("quiet_start") and routing.get("quiet_end")):
            return False
        tz = await household_tz(self.redis)
        if tz is None:
            return False  # tz 정본 부재 → quiet 정확 판정 불가 → 발송(오抑制 회피)
        return in_quiet_hours(routing, datetime.now(tz))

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
        if await self._quiet_suppressed(routing):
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

    # ── ② critical (durable Stream, at-least-once — N5 §2.7) ────────────────
    async def deliver_critical(self, entry_id, fields, delivery_count: int,
                               poison_cap: int = POISON_CAP) -> bool:
        """critical 엔트리 1건 처리. quiet/last-active/보류 우회(전 채널 강제 방송).
        반환 True=XACK / False=미-ack(PEL 잔류 → XAUTOCLAIM 재전달).

        ack 정책(§2.7): 발송 성공·permanent(stale 로그)·수신자부재 → ack /
        poison-cap K 초과 → dead-letter(RecordDeadLetter) 후 **성공 시에만** ack(durable-write-gated,
        Agent 다운 시 미-ack로 PEL 잔류) / transient 소진 → 미-ack."""
        sid = _to_str(entry_id)
        evt = parse_event(fields)
        if evt is None:
            log.warning("critical poison: unparseable entry dropped(ack)", stream_id=sid)
            return True  # 라우팅 불가 poison — 무한 재청구 차단 위해 ack drop
        user_id = evt["target_user_id"]
        routing = await get_routing(self.redis, user_id)
        if not has_account(self.provider, routing):
            return True  # 이 provider 미연동 — 수신자 부재 silent ack(다른 provider 가 처리)
        ext = self._account(routing)
        if delivery_count > poison_cap:
            ok = await self.chat_client.record_dead_letter(
                target_user_id=user_id, message=evt["message"], severity="critical",
                stream_id=sid, delivery_count=delivery_count, reason="poison_cap",
                correlation_id=evt.get("correlation_id", ""),
            )
            return ok  # durable-write-gated ack
        outcome = await self._send(user_id, ext, evt)  # 전 채널 강제 — quiet/hold 미적용
        if outcome in (Outcome.SENT, Outcome.PERMANENT):
            return True  # 성공 / permanent(stale-binding 로그됨) → ack
        return False  # transient 소진 → 미-ack → XAUTOCLAIM 재전달

    async def _delivery_count(self, stream_redis, entry_id) -> int:
        """XPENDING 으로 엔트리 누적 전달 횟수 조회(poison-cap 판정). 실패 시 1."""
        try:
            pend = await stream_redis.xpending_range(
                config.STREAM_NOTIFY_CRITICAL, self.provider,
                min=entry_id, max=entry_id, count=1,
            )
            if pend:
                return int(pend[0]["times_delivered"])
        except Exception:
            pass
        return 1

    async def _process_critical(self, stream_redis, entry_id, fields, delivery_count: int) -> None:
        if await self.deliver_critical(entry_id, fields, delivery_count):
            try:
                await stream_redis.xack(config.STREAM_NOTIFY_CRITICAL, self.provider, entry_id)
            except Exception as e:
                log.warning("XACK failed", stream_id=_to_str(entry_id), err=str(e))

    async def ensure_group(self, stream_redis) -> None:
        """XGROUP CREATE <provider> ... $ MKSTREAM 멱등(BUSYGROUP 무시, §2.7 bootstrap)."""
        try:
            await stream_redis.xgroup_create(
                config.STREAM_NOTIFY_CRITICAL, self.provider, id="$", mkstream=True
            )
            log.info("critical consumer group created", group=self.provider)
        except ResponseError as e:
            if "BUSYGROUP" not in str(e):
                raise

    async def run_critical_consumer(self, stream_redis, consumer_name: str) -> None:
        """provider consumer-group 소비 루프(§2.7). 재시작 시 PEL 재청구(XAUTOCLAIM min-idle 0)
        → 신규(>) → deliver → ack 판정. 가동 중 주기적 XAUTOCLAIM 으로 미-ack 재전달."""
        await self.ensure_group(stream_redis)
        first_pass = True
        while True:
            try:
                # 1. 재청구(restart 복구 + in-flight 재전달). 첫 패스는 min-idle 0(자기 PEL 즉시 복구).
                min_idle = 0 if first_pass else AUTOCLAIM_MIN_IDLE_MS
                cursor = "0-0"
                while True:
                    res = await stream_redis.xautoclaim(
                        config.STREAM_NOTIFY_CRITICAL, self.provider, consumer_name,
                        min_idle_time=min_idle, start_id=cursor, count=10,
                    )
                    next_cursor, claimed = res[0], res[1]
                    for entry_id, fields in claimed:
                        dc = await self._delivery_count(stream_redis, entry_id)
                        await self._process_critical(stream_redis, entry_id, fields, dc)
                    cursor = next_cursor
                    # cursor 만으로 종료(canonical XAUTOCLAIM drain). 구 `not claimed` 조기 break 는
                    # min-idle 필터로 현재 슬라이스가 비었어도 뒤쪽에 자격 엔트리가 있을 때 ~5s(XREAD block)
                    # 지연시켰다. cursor 는 매 호출 전진하다 keyspace 일주 시 "0-0" 반환 → 무한루프 없음.
                    if _to_str(cursor) in ("0-0", "0"):
                        break
                first_pass = False
                # 2. 신규 엔트리
                resp = await stream_redis.xreadgroup(
                    self.provider, consumer_name,
                    {config.STREAM_NOTIFY_CRITICAL: ">"}, count=10, block=XREAD_BLOCK_MS,
                )
                for _stream, entries in (resp or []):
                    for entry_id, fields in entries:
                        await self._process_critical(stream_redis, entry_id, fields, 1)
            except asyncio.CancelledError:
                raise
            except Exception as e:
                # Redis 재시작(비영속, X2) 시 스트림·그룹 소멸 → NOGROUP. 그룹 재생성으로 self-heal.
                log.warning("critical consumer loop error, re-ensuring group + retry", err=str(e))
                with contextlib.suppress(Exception):
                    await self.ensure_group(stream_redis)
                first_pass = True  # 재연결 후 자기 PEL 재청구(min-idle 0) 재실행
                await asyncio.sleep(2.0)
