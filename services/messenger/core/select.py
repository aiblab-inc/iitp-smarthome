"""N3 채널 선택 + N6 WS-hold 판정 (integration-messengers §2.2·§3.3·§6.2).

두 provider 서비스가 **독립**이라(서로 모름) 같은 공유 상태(routing.accounts + last_active)에서
**결정론적**으로 자기 발송 여부를 계산해야 한다(중복·누락 방지).
- critical: 연동된 전 채널이 각자 독립 발송(N3 fan-out=이중화, §2.6). → 자기 계정 보유 시 발송.
- normal: last-active 채널에만. last-active 부재 시 "연동 중 1개" — 두 서비스가 중복 없이 고르도록
  **고정 우선순위 tiebreak**(telegram > discord)로 연동분 중 최상위 1개를 선택.
"""

# normal last-active 부재 시 fallback 우선순위 (결정론적 중복 제거 tiebreak)
_PRIORITY = ("telegram", "discord")


def linked_providers(routing: "dict | None") -> list[str]:
    """routing.accounts 에 연동된 provider 목록(빈 값 제외)."""
    if not routing:
        return []
    accounts = routing.get("accounts") or {}
    if not isinstance(accounts, dict):
        return []
    return [p for p, ext in accounts.items() if ext is not None and str(ext).strip()]


def has_account(provider: str, routing: "dict | None") -> bool:
    return provider in linked_providers(routing)


def should_deliver_normal(provider: str, routing: "dict | None",
                          last_active_channel: "str | None") -> bool:
    """normal 알림을 이 provider 가 발송해야 하는가 (N3).
    last-active 가 연동 채널이면 그 채널만 / 부재·미연동이면 우선순위 최상위 연동분 1개."""
    linked = linked_providers(routing)
    if provider not in linked:
        return False  # 이 사용자는 이 provider 미연동
    if last_active_channel and last_active_channel in linked:
        return provider == last_active_channel
    # last-active 부재/무효 → 연동분 중 우선순위 최상위 1개(결정론적)
    for p in _PRIORITY:
        if p in linked:
            return provider == p
    return provider == linked[0]  # 우선순위 표 밖 provider 만 있을 때


def should_deliver_critical(provider: str, routing: "dict | None") -> bool:
    """critical 은 연동된 전 채널 강제 방송 — 자기 계정 보유 시 발송(quiet·last-active·보류 우회)."""
    return has_account(provider, routing)
