"""N4 발송 재시도용 E2 taxonomy (svc-ext-tools §5.1 / integration-messengers §2.6).

설계 계약: "E2 분류를 두 번 만들지 않음" — ext-tools 와 **동일한 닫힌 코드 토큰**을
재사용한다(provider 발송 실패를 transient/permanent 로 가른다). Messenger 는 외부 메신저
SDK 예외를 이 토큰으로 분류해 bounded 재시도(transient)·중단(permanent)을 결정한다.
"""

# ── 닫힌 taxonomy 코드 (ext-tools/errors.py 와 동일 토큰) ────────────────────
RATE_LIMITED = "rate_limited"        # 외부 429 / SDK rate-limit
AUTH_FAILED = "auth_failed"          # 봇 토큰 무효(401) — permanent
UNAVAILABLE = "unavailable"          # 외부 서비스 사망
UPSTREAM_ERROR = "upstream_error"    # 기타 외부 오류
TIMEOUT = "timeout"                  # 네트워크 타임아웃
INVALID_RECIPIENT = "invalid_recipient"  # 봇 차단·삭제된 계정(403/Forbidden) — permanent(stale-binding)


def upstream_http(status: int) -> str:
    return f"upstream_http_{status}"


# ── transient/permanent 분류 (N4) ───────────────────────────────────────────
# transient = 재시도 대상(지수 백오프), permanent = 즉시 중단(재시도 무의미).
_PERMANENT = frozenset({AUTH_FAILED, INVALID_RECIPIENT})


def is_transient(code: str) -> bool:
    """permanent(auth_failed·invalid_recipient) 외 + upstream_http_5xx 는 transient.
    upstream_http_4xx(429 제외)는 permanent 로 간주(클라 오류는 재시도 무의미)."""
    if code in _PERMANENT:
        return False
    if code.startswith("upstream_http_"):
        try:
            st = int(code.rsplit("_", 1)[-1])
        except ValueError:
            return True
        if st == 429:
            return True
        return st >= 500  # 5xx=transient, 그 외 4xx=permanent
    return True  # rate_limited·unavailable·upstream_error·timeout·미지=transient


class SendError(Exception):
    """provider 발송 실패를 taxonomy 코드로 표면화. provider main 의 send_primitive 가 raise."""

    def __init__(self, code: str, detail: str | None = None):
        self.code = code
        self.detail = detail
        super().__init__(f"{code}: {detail}" if detail else code)

    @property
    def transient(self) -> bool:
        return is_transient(self.code)
