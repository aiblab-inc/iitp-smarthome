"""SSRF baseline (svc-ext-tools §7, D23-5 E7) — 호스트 성분을 받는 어댑터 공통 인프라.

generic call_webhook 폐기로 LLM 임의-URL 표면은 제거됐다(§4). 그럼에도 호스트 성분을
받는 잔여 어댑터를 위해 4대 결함(rebinding TOCTOU·리다이렉트·denylist 누락·스킴)을 제거한 baseline:
  ① 스킴 allowlist (http/https만)
  ② 호스트 1회 해석 → 해석된 '모든' IP를 is_global(default-deny)로 검증
  ③ 검증된 IP를 연결에 고정(pin) → 재해석(rebinding) 차단
  ④ 리다이렉트 비추종 (follow_redirects=False; 불가피 시 매 홉 재검증)

Kakao(§9)는 고정 호스트(dapi.kakao.com)·사용자 입력은 query 파라미터만이라 직접 위험은
없으나(§9.8), 본 helper 는 향후 호스트 성분 어댑터용 baseline 인프라로 둔다.
"""
import ipaddress
import socket
from urllib.parse import urlparse

import httpx

from errors import ToolError, BLOCKED_URL

ALLOWED_SCHEMES = ("http", "https")


def _resolve_safe_ips(url: str) -> tuple[str, list[str]]:
    """스킴·해석 IP 검증. 반환 (hostname, [검증된 IP]). 위반 시 ToolError(blocked_url)."""
    u = urlparse(url)
    # ① 스킴 allowlist (file://·gopher:// 등 차단)
    if u.scheme not in ALLOWED_SCHEMES:
        raise ToolError(BLOCKED_URL, f"scheme: {u.scheme or '(none)'}")
    if not u.hostname:
        raise ToolError(BLOCKED_URL, "host: (none)")
    # ② 호스트 1회 해석 → 모든 IP is_global(default-deny)
    port = u.port or (443 if u.scheme == "https" else 80)
    try:
        infos = socket.getaddrinfo(u.hostname, port, proto=socket.IPPROTO_TCP)
    except socket.gaierror as e:
        raise ToolError(BLOCKED_URL, f"resolve: {e}")
    ips = {ai[4][0] for ai in infos}
    if not ips:
        raise ToolError(BLOCKED_URL, "resolve: empty")
    for ip in ips:
        # 공인 아니면 차단 (private·loopback·169.254·100.64·fe80·IPv4-mapped 전부 default-deny)
        if not ipaddress.ip_address(ip).is_global:
            raise ToolError(BLOCKED_URL, f"non-global {ip}")
    return u.hostname, list(ips)   # ③ 검증된 IP를 연결에 고정


class _PinnedTransport(httpx.AsyncHTTPTransport):
    """검증된 IP에 직접 연결(Host 보존·SNI 보존) → DNS 재해석(rebinding/TOCTOU) 차단."""

    def __init__(self, ip: str, **kw):
        super().__init__(**kw)
        self._ip = ip

    async def handle_async_request(self, request: httpx.Request) -> httpx.Response:
        host = request.url.host
        request.url = request.url.copy_with(host=self._ip)
        request.headers["Host"] = host
        request.extensions["sni_hostname"] = host  # TLS SNI·cert 검증은 원 호스트명 유지
        return await super().handle_async_request(request)


def safe_client(url: str, *, timeout: float) -> tuple[httpx.AsyncClient, str]:
    """SSRF baseline 적용 httpx 클라이언트 + 정규화 URL 반환.

    호출자는 반환 url 로 요청하고 client 를 async with 로 닫는다. 위반 시 ToolError(blocked_url).
    """
    hostname, ips = _resolve_safe_ips(url)
    transport = _PinnedTransport(ips[0])
    client = httpx.AsyncClient(transport=transport, timeout=timeout, follow_redirects=False)
    return client, url
