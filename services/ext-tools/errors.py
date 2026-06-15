"""E2 통일 에러 taxonomy (svc-ext-tools §5.1, D23-5 E2).

와이어는 `error`=닫힌 코드 토큰 + `result.detail`(선택)만 운반한다. `retriable` 도출은
Agent `make_ext_tool`(코드→가부 닫힌 표, proto 무변경) 소관 — 서버는 코드만 반환한다.
"""

# ── 닫힌 taxonomy 코드 (svc-ext-tools §5.1) ─────────────────────────────────
INVALID_ARGS = "invalid_args"            # 클라/서버 검증 실패 — detail에 필드별 사유
TIMEOUT = "timeout"                      # 멱등 GET 데드라인 (E1)
DELIVERY_UNCERTAIN = "delivery_uncertain"  # 비멱등(POST) timeout — blind 재호출 금지 (E1)
RATE_LIMITED = "rate_limited"            # 어댑터 토큰버킷·외부 429
AUTH_FAILED = "auth_failed"              # 외부 401
BLOCKED_URL = "blocked_url"              # SSRF 차단 (§7·E7)
UNKNOWN_METHOD = "unknown_method"        # 미등록 어댑터
UPSTREAM_ERROR = "upstream_error"        # 외부 연결/기타 오류
UNAVAILABLE = "unavailable"              # 서비스 사망(통상 Agent 게이팅으로 도달 전)


def upstream_http(status: int) -> str:
    """그 외 외부 HTTP 상태 → `upstream_http_{status}` (§5.1)."""
    return f"upstream_http_{status}"


class ToolError(Exception):
    """어댑터/검증 실패를 taxonomy 코드로 표면화. detail은 result.detail로 운반."""

    def __init__(self, code: str, detail: str | None = None):
        self.code = code
        self.detail = detail
        super().__init__(f"{code}: {detail}" if detail else code)

    def to_response(self) -> dict:
        r = {"ok": False, "error": self.code}
        if self.detail:
            r["detail"] = self.detail
        return r
