"""N4 bounded 재시도 (integration-messengers §2.6). E2 taxonomy 재사용(errors.py).

transient(rate_limited·upstream_5xx·unavailable·timeout·net) → 지수 백오프 재시도(권고 3회·0.5→1→2s).
permanent(auth_failed·invalid_recipient=봇 차단/삭제) → 즉시 중단 + stale-binding 경고 로그.
normal 은 소진 시 best-effort 손실 수용. critical 무손실은 N5 substrate(P5 ack 게이팅)가 처리.
"""
import enum
import asyncio

from omnihub_shared.logger import get_logger

from . import errors

log = get_logger("messenger")

# 권고 기본값(코드 소관, §2.6) — 정확값 D22 코드.
DEFAULT_MAX_ATTEMPTS = 3
DEFAULT_BACKOFF = (0.5, 1.0, 2.0)


class Outcome(enum.Enum):
    SENT = "sent"                          # 발송 성공
    PERMANENT = "permanent"                # permanent 실패(봇차단·삭제·토큰무효) — 중단
    TRANSIENT_EXHAUSTED = "transient"      # transient 재시도 소진 — 미-ack(critical 은 PEL 잔류)
    NO_RECIPIENT = "no_recipient"          # 이 provider 미연동 — 발송 대상 없음


async def send_with_retry(send_fn, *, provider: str, user_id: str,
                          max_attempts: int = DEFAULT_MAX_ATTEMPTS,
                          backoff=DEFAULT_BACKOFF) -> Outcome:
    """send_fn: async callable() — 발송 1회. 실패 시 errors.SendError(taxonomy code) raise.
    반환 Outcome 으로 호출측(P5 critical 소비자)이 ack 판정."""
    for attempt in range(max_attempts):
        try:
            await send_fn()
            return Outcome.SENT
        except errors.SendError as e:
            if not e.transient:
                # permanent = stale-binding 신호(§2.6) — 경고 표면화, 재시도 무의미
                log.warning("send permanent failure (stale-binding signal)",
                         provider=provider, user_id=user_id, code=e.code, detail=e.detail)
                return Outcome.PERMANENT
            if attempt < max_attempts - 1:
                delay = backoff[min(attempt, len(backoff) - 1)]
                log.info("send transient failure, retrying", provider=provider,
                         user_id=user_id, code=e.code, attempt=attempt + 1, delay=delay)
                await asyncio.sleep(delay)
            else:
                log.warning("send transient exhausted", provider=provider, user_id=user_id, code=e.code)
        except Exception as e:  # noqa: BLE001 — 미분류 예외는 transient 취급(보수적 재시도)
            if attempt < max_attempts - 1:
                await asyncio.sleep(backoff[min(attempt, len(backoff) - 1)])
            else:
                log.warning("send unclassified exhausted", provider=provider, user_id=user_id, err=str(e))
    return Outcome.TRANSIENT_EXHAUSTED
