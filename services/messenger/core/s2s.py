"""Python S2S 클라이언트 — getUserScopes (auth.md §2.1·§2.5·§140, DESIGN N8).

메신저 인바운드는 Tyk·OTT verify 미경유라 X-User-* 헤더가 없다 → 요청 시점에 S2S
`getUserScopes(user_id)` 로 scope 를 직접 조회한다(per-message, N8 — 캐시 없이 매 요청).
OAuth2 Client Credentials Bearer(auth.md §2.1, X-Service-Key 폐기). `active` scope 만 사용
(`omnihub:critical` 은 elevatable→active 미포함→메신저 승격 불가, 의도된 보안 경계 §2.5).

⚠️ auth.md §2.1 "Python 배제"는 Agent(LangGraph) 한정. 메신저는 N8 에서 getUserScopes
per-message 가 정답으로 확정됨(§140 도 메신저 S2S 명시). aib-auth 라이브 의존(S2S 자격·서버)은
운영자 제공 — 부재 시 빈 scope graceful degrade(읽기 전용 도구만), 라이브 E2E 이연.
"""
import os
import time

import httpx

from omnihub_shared.logger import get_logger

log = get_logger("messenger")

_TOKEN_REFRESH_MARGIN = 10  # 만료 10초 전 재발급 (auth.md §2.1)
_S2S_TIMEOUT = 5.0


class S2SClient:
    def __init__(self):
        self._base = (os.getenv("AUTH_SERVER_URL") or "").rstrip("/")
        self._client_id = os.getenv("S2S_CLIENT_ID") or ""
        self._client_secret = os.getenv("S2S_CLIENT_SECRET") or ""
        self._token = ""
        self._token_exp = 0.0
        self._http = httpx.AsyncClient(timeout=_S2S_TIMEOUT)
        if not (self._base and self._client_id and self._client_secret):
            log.warning("S2S 자격/서버 부재 — getUserScopes 라이브 이연(빈 scope graceful degrade)")

    @property
    def configured(self) -> bool:
        return bool(self._base and self._client_id and self._client_secret)

    async def _get_token(self, force: bool = False) -> str:
        now = time.monotonic()
        if not force and self._token and now < self._token_exp - _TOKEN_REFRESH_MARGIN:
            return self._token
        resp = await self._http.post(
            f"{self._base}/auth/token",
            json={
                "grant_type": "client_credentials",
                "client_id": self._client_id,
                "client_secret": self._client_secret,
            },
        )
        resp.raise_for_status()
        body = resp.json()
        self._token = body.get("access_token") or ""
        self._token_exp = now + float(body.get("expires_in") or 0)
        return self._token

    async def get_user_scopes(
        self, user_id: str, request_id: str = "", correlation_id: str = ""
    ) -> list[str]:
        """user 의 active scope 목록 반환. 부재/실패 시 [](읽기 전용 degrade).
        trace(X-Request-Id·X-Correlation-Id)를 S2S 호출에 릴레이(auth.md §75)."""
        if not self.configured:
            return []
        headers = {}
        if request_id:
            headers["X-Request-Id"] = request_id
        if correlation_id or request_id:
            headers["X-Correlation-Id"] = correlation_id or request_id
        for attempt in (1, 2):  # 401 시 토큰 재발급 후 1회 재시도
            try:
                token = await self._get_token(force=(attempt == 2))
                resp = await self._http.get(
                    f"{self._base}/internal/users/{user_id}/scopes",
                    headers={**headers, "Authorization": f"Bearer {token}"},
                )
                if resp.status_code == 401 and attempt == 1:
                    continue
                resp.raise_for_status()
                body = resp.json()
                active = body.get("active") or []
                return [s for s in active if isinstance(s, str)]
            except Exception as e:
                if attempt == 2:
                    log.warning("getUserScopes failed (graceful degrade to [])", user_id=user_id, err=str(e))
                    return []
        return []

    async def aclose(self) -> None:
        await self._http.aclose()
