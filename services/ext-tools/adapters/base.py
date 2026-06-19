"""BaseAdapter — 모든 외부 연동 어댑터 공통 골격 (svc-ext-tools §4·§7).

공통 책임:
  ① Pydantic 입력 검증 (서버 권위) — 실패 시 invalid_args + detail
  ② E1 데드라인 예산 전파 — inbound gRPC 잔여(time_remaining)에서 per-attempt HTTP
     타임아웃·재시도 가부를 도출(어댑터는 *선호* 타임아웃만 선언). margin 1s.
  ③ 비멱등 timeout 의미론 — GET=timeout(재시도 대상) / POST=delivery_uncertain(blind 재호출 차단)

어댑터는 ArgsModel(Pydantic) + _do(parsed, http_timeout) 만 구현한다. _do는 성공 시
{"places": ...} 같은 result dict를 반환하고, taxonomy 실패는 ToolError를 raise 한다.
"""
import time
import httpx
from pydantic import BaseModel, ValidationError

from errors import ToolError, INVALID_ARGS, TIMEOUT, DELIVERY_UNCERTAIN, UPSTREAM_ERROR, RATE_LIMITED
from ratelimit import TokenBucket

MARGIN = 1.0            # 잔여 예산에서 빼는 응답 직렬화·반환 여유 (§7)
DEFAULT_BUDGET = 9.0    # 데드라인 미전파(time_remaining=None) 시 보수적 기본 (core.py timeout=10 - margin)


class BaseAdapter:
    method: str = ""                  # CallTool method 토큰 (라우팅 키)
    manifest_tool: dict = {}          # manifest tools[] 항목 (§3·§9.2)
    ArgsModel: type[BaseModel] = BaseModel

    idempotent: bool = True           # GET류=True / POST·webhook=False
    preferred_timeout: float = 8.0    # *선호* per-attempt HTTP 타임아웃 (잔여로 clamp)
    max_retries: int = 1              # GET=1(예산 허용 시) / POST=0

    # 클라이언트사이드 레이트리밋 토큰버킷 (§7) — 외부 호출 전 선제 제한.
    # 0=비활성. 어댑터별 오버라이드 가능. 초과 시 즉시 rate_limited(대기 없음, 데드라인 예산 보존).
    rate_limit_rps: float = 10.0      # refill rate (초당)
    rate_limit_burst: float = 20.0    # 버킷 용량(버스트)
    _bucket: TokenBucket | None = None

    def _rate_ok(self) -> bool:
        """토큰 1개 소비 가능 여부. rate_limit_rps<=0이면 비활성(항상 True)."""
        if self.rate_limit_rps <= 0:
            return True
        if self._bucket is None:
            self._bucket = TokenBucket(self.rate_limit_rps, self.rate_limit_burst)
        return self._bucket.allow()

    async def run(self, args: dict, time_remaining: float | None) -> dict:
        """검증 → 예산 도출 → _do 시도/재시도. 반환: {"ok":True,"result":{...}} | {"ok":False,...}."""
        # ① 입력 검증 (서버 권위) — 실패 = invalid_args + 필드 사유
        try:
            parsed = self.ArgsModel(**(args or {}))
        except ValidationError as e:
            return ToolError(INVALID_ARGS, _fmt_validation(e)).to_response()

        # ①.5 클라이언트사이드 레이트리밋 (§7) — 유효 요청만 토큰 소비, 초과 시 즉시 rate_limited.
        if not self._rate_ok():
            return ToolError(RATE_LIMITED).to_response()

        # ② 데드라인 예산 (E1)
        budget = max(0.0, (time_remaining if time_remaining is not None else DEFAULT_BUDGET) - MARGIN)
        max_attempts = 1 + (self.max_retries if self.idempotent else 0)
        start = time.monotonic()
        attempt = 0

        while True:
            attempt += 1
            remaining = budget - (time.monotonic() - start)
            attempts_left = max_attempts - attempt + 1
            per_attempt = min(self.preferred_timeout, remaining / attempts_left) if attempts_left > 0 else remaining
            if per_attempt <= 0:
                return self._timeout_response()

            try:
                result = await self._do(parsed, per_attempt)
                return {"ok": True, "result": result}
            except ToolError as te:
                return te.to_response()            # auth_failed·rate_limited·upstream_http_* 등 — 재시도 안 함
            except httpx.TimeoutException:
                if not self.idempotent:
                    return self._timeout_response()  # POST → delivery_uncertain (재시도 0)
                # 멱등 GET: 예산이 다음 시도를 허용할 때만 재시도 (§7)
                if attempt >= max_attempts:
                    return self._timeout_response()
                rem_after = budget - (time.monotonic() - start)
                next_left = max_attempts - attempt
                next_to = min(self.preferred_timeout, rem_after / next_left) if next_left > 0 else 0.0
                if next_to <= 0 or rem_after < next_to:
                    return self._timeout_response()
                # 예산 충분 → 루프 재진입(재시도)
            except httpx.HTTPError as e:
                return ToolError(UPSTREAM_ERROR, str(e)).to_response()

    def _timeout_response(self) -> dict:
        # 멱등 GET timeout=재시도 대상 / 비멱등 POST timeout=전송 불확실(blind 재호출 차단)
        return {"ok": False, "error": TIMEOUT if self.idempotent else DELIVERY_UNCERTAIN}

    async def _do(self, parsed: BaseModel, http_timeout: float) -> dict:
        raise NotImplementedError


def _fmt_validation(e: ValidationError) -> str:
    """Pydantic 오류 → LLM 1왕복 자가수정용 간결 필드 사유."""
    parts = []
    for err in e.errors():
        loc = ".".join(str(x) for x in err.get("loc", ())) or "(root)"
        parts.append(f"{loc}: {err.get('msg', 'invalid')}")
    return "; ".join(parts)
