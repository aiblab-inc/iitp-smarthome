"""무상태 신원 바인딩 — messenger_routing 투영의 로컬 역색인 (integration-messengers §2.1·N1).

Messenger 는 자체 SQLite 가 없다. Gateway 가 aib-auth `profileData.accounts` 에서 민감정보를
제외해 미러링한 `state:home:messenger_routing` 투영만 읽어 (provider,external_id)→user_id 역색인을
구성한다. 기동·`profile_updated` 시 HGETALL 로 재구성(per-message S2S 역조회 없음).
"""
import json
import zoneinfo
from datetime import datetime, timezone

from omnihub_shared.logger import get_logger

from . import config

log = get_logger("messenger")

KEY_HOUSEHOLD = "omnihub:state:home:household"  # {address, timezone} (S2 정본)


def _as_str(v) -> str:
    return str(v).strip() if v is not None else ""


def _parse_routing(raw) -> dict:
    if raw is None:
        return {}
    if isinstance(raw, bytes):
        raw = raw.decode()
    try:
        d = json.loads(raw)
        return d if isinstance(d, dict) else {}
    except (ValueError, TypeError):
        return {}


class RoutingIndex:
    """(provider, external_id) → user_id 역색인. messenger_routing 투영에서 재구성."""

    def __init__(self):
        self._index: dict[tuple[str, str], str] = {}

    async def rebuild(self, redis) -> int:
        """HGETALL messenger_routing → 역색인 전면 재구성(REPLACE). 반환=인덱스 항목 수."""
        new_index: dict[tuple[str, str], str] = {}
        try:
            all_routing = await redis.hgetall(config.KEY_MESSENGER_ROUTING)
        except Exception as e:
            log.warning("routing index rebuild failed (HGETALL)", err=str(e))
            return len(self._index)  # 기존 인덱스 보존(부분 유실 방지)
        for user_id, raw in (all_routing or {}).items():
            uid = user_id.decode() if isinstance(user_id, bytes) else user_id
            accounts = (_parse_routing(raw).get("accounts") or {})
            if not isinstance(accounts, dict):
                continue
            for provider, ext in accounts.items():
                ext_s = _as_str(ext)
                if ext_s:
                    new_index[(str(provider), ext_s)] = uid
        self._index = new_index
        log.info("routing index rebuilt", entries=len(new_index))
        return len(new_index)

    def lookup(self, provider: str, external_id: str) -> "str | None":
        return self._index.get((provider, _as_str(external_id)))

    def __len__(self) -> int:
        return len(self._index)


async def get_routing(redis, user_id: str) -> "dict | None":
    """단일 user_id 의 routing 투영 {accounts, quiet_start, quiet_end} 조회(아웃바운드 forward)."""
    try:
        raw = await redis.hget(config.KEY_MESSENGER_ROUTING, user_id)
    except Exception as e:
        log.warning("get_routing failed", user_id=user_id, err=str(e))
        return None
    if raw is None:
        return None
    return _parse_routing(raw)


async def set_last_active(redis, user_id: str, channel: str) -> None:
    """인바운드 수신 시 last-active 채널 갱신 (N3). normal 알림 라우팅 기준."""
    payload = json.dumps(
        {"channel": channel, "ts": datetime.now(timezone.utc).isoformat()},
        ensure_ascii=False,
    )
    try:
        await redis.hset(config.KEY_MESSENGER_ACTIVE, user_id, payload)
    except Exception as e:
        log.warning("set_last_active failed", user_id=user_id, channel=channel, err=str(e))


async def get_last_active_channel(redis, user_id: str) -> "str | None":
    """user 의 최근 대화 채널(normal 채널 선택, N3). 부재 시 None."""
    try:
        raw = await redis.hget(config.KEY_MESSENGER_ACTIVE, user_id)
    except Exception:
        return None
    return (_parse_routing(raw).get("channel") or None) if raw is not None else None


# ── quiet hours (§6.2 — normal 만 존중, critical 관통) ──────────────────────
def _hhmm_to_min(v) -> "int | None":
    s = _as_str(v)
    if not s or ":" not in s:
        return None
    try:
        h, m = s.split(":", 1)
        hi, mi = int(h), int(m)
        if 0 <= hi < 24 and 0 <= mi < 60:
            return hi * 60 + mi
    except ValueError:
        return None
    return None


async def household_tz(redis) -> "zoneinfo.ZoneInfo | None":
    """세대 타임존 정본(state:home:household.timezone, S2). quiet hours 는 세대 로컬 벽시계라
    컨테이너 로컬(UTC)이 아닌 이 tz 로 '현재 시각'을 계산해야 한다. 부재/무효 시 None."""
    try:
        tz = await redis.hget(KEY_HOUSEHOLD, "timezone")
        if tz:
            tz = tz.decode() if isinstance(tz, bytes) else tz
            return zoneinfo.ZoneInfo(tz)
    except Exception as e:
        log.warning("household_tz lookup failed", err=str(e))
    return None


def in_quiet_hours(routing: "dict | None", now: "datetime | None" = None) -> bool:
    """routing.quiet_start~quiet_end(HH:MM, 자정 wraparound 지원) 안이면 True.
    `now`(세대 tz aware)는 호출측이 household_tz 로 계산해 주입한다. 값 부재·파싱 실패 시 False(억제 안 함)."""
    if not routing:
        return False
    start = _hhmm_to_min(routing.get("quiet_start"))
    end = _hhmm_to_min(routing.get("quiet_end"))
    if start is None or end is None or start == end:
        return False
    now = now or datetime.now().astimezone()
    cur = now.hour * 60 + now.minute
    if start < end:
        return start <= cur < end
    # wraparound (예: 22:00~07:00)
    return cur >= start or cur < end
