"""X5 루트 trace 생성 (integration-messengers §1·ipc-contracts §8.5).

메신저 봇은 Tyk 미경유라 X-Request-Id 가 없다 → Messenger 가 루트 trace 를 생성한다.
- 인바운드: correlation_id = chat/conversation id(사용자 메시지 간 연속성), request_id = 메시지당 신규.
- 아웃바운드: notify 이벤트의 flat 필드(correlation_id·request_id)를 계승(redis-keys §6 — 와이어는
  flat, proto TraceContext 는 명목). correlation_id 누락 시 request_id 폴백.

ChatRequest gRPC 호출 시 metadata (x-request-id·x-correlation-id) 로 전파한다(§8.5 동기 경계).
공유 logger 의 bind_trace/clear_trace 로 ambient 방출(수동 스레딩 0).
"""
import uuid

from omnihub_shared.logger import bind_trace, clear_trace  # noqa: F401  (re-export)


def new_request_id() -> str:
    return uuid.uuid4().hex


def inbound_trace(provider: str, conversation_id: str) -> tuple[str, str]:
    """인바운드 루트 trace. correlation = provider:conversation(연속성), request = 신규."""
    correlation_id = f"{provider}:{conversation_id}"
    return new_request_id(), correlation_id


def grpc_trace_metadata(request_id: str, correlation_id: str) -> list[tuple[str, str]]:
    """ChatRequest gRPC 호출용 metadata. 다운스트림(Agent)이 ambient 로 계승(§8.5)."""
    return [
        ("x-request-id", request_id),
        ("x-correlation-id", correlation_id or request_id),
    ]
