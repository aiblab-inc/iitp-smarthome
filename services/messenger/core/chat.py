"""인바운드 — 메신저 → AgentService.Chat (integration-messengers §2.1) + dead-letter RPC.

순수 transport: 본문은 Agent(LLM)가 작성(스트리밍 토큰)한다. 메신저는 스트리밍 미사용
provider(텔레그램·디스코드 모두)이므로 토큰을 누적 후 완료 시 일괄 발송한다(§2.1·N8 ④).
Agent↓(gRPC UNAVAILABLE)는 raw 오류 대신 "점검 중" 정제 메시지로 회신한다(X3 §8.4).
"""
import grpc

from omnihub_shared.logger import get_logger
from omnihub_shared.proto import agent_pb2, agent_pb2_grpc, types_pb2

from . import config
from .trace import inbound_trace, grpc_trace_metadata, bind_trace, clear_trace

log = get_logger("messenger")

_UNREGISTERED = "등록되지 않은 사용자입니다."
_AGENT_DOWN = "점검 중입니다. 잠시 후 다시 시도해 주세요."


class AgentChatClient:
    """Agent gRPC 채널 래퍼 — Chat(Server Streaming) + RecordDeadLetter(dead-letter sink)."""

    def __init__(self):
        self._channel = grpc.aio.insecure_channel(config.agent_dial_target())
        self._stub = agent_pb2_grpc.AgentServiceStub(self._channel)

    async def stream_chat(self, message: str, user_id: str, scopes: list[str],
                          session_id: str, request_id: str, correlation_id: str):
        """ChatRequest 스트리밍. 토큰을 yield, 완료는 정상 종료, 오류는 grpc.aio.AioRpcError 전파."""
        req = agent_pb2.ChatRequest(
            message=message,
            user=types_pb2.User(id=user_id, scopes=scopes),
            session_id=session_id,
        )
        md = grpc_trace_metadata(request_id, correlation_id)
        call = self._stub.Chat(req, metadata=md, timeout=config.CHAT_DEADLINE)
        async for resp in call:
            if resp.HasField("token"):
                yield resp.token
            elif resp.HasField("error"):
                log.warning("Chat stream error payload", error=resp.error)
            # resp.done 은 정상 종료 마커 — 루프 자연 종료

    async def record_dead_letter(self, *, target_user_id: str, message: str, severity: str,
                                 stream_id: str, delivery_count: int, reason: str,
                                 correlation_id: str) -> bool:
        """전달불가 critical → Agent 단일-writer SQLite 기록(db-schema §3.5). 성공 시 True
        → 호출측(critical 소비자)이 True 일 때만 XACK(durable-write-gated, P5)."""
        try:
            resp = await self._stub.RecordDeadLetter(
                agent_pb2.RecordDeadLetterRequest(
                    target_user_id=target_user_id, message=message, severity=severity,
                    stream_id=stream_id, delivery_count=delivery_count, reason=reason,
                    correlation_id=correlation_id,
                ),
                timeout=config.CHAT_DEADLINE,
            )
            return bool(resp.ok)
        except grpc.aio.AioRpcError as e:
            log.warning("RecordDeadLetter RPC failed (XACK 보류 → PEL 잔류·재청구)",
                     code=str(e.code()), detail=e.details())
            return False

    async def close(self):
        await self._channel.close()


# scope = resident 하드코딩(2026-06-24 결정). messenger 는 critical 을 구조적으로 지원하지
# 않고(active-only·승급 경로 없음) 단일 세대는 등록자 전원이 균일 resident 이며, messenger-s2s
# 는 시드 비대상(9b8dd19)이라 S2S getUserScopes 가 인증조차 불가였다 → 의존 제거. groups(수평
# 권한) 도입 시 per-message getUserScopes 재도입(seam, integration-messengers.md §2.5(N8)).
_RESIDENT_SCOPES = ["omnihub:resident"]


async def handle_inbound(*, provider: str, external_id: str, conversation_id: str,
                         session_id: str, text: str, reply, index, chat_client,
                         redis) -> None:
    """인바운드 단일 메시지 처리. reply=async callable(str). DM 가드는 provider main 소관(N7).

    1) 역색인 user_id (미스=거부) → 2) last-active 갱신 → 3) 루트 trace + scope=resident 하드코딩
    → 4) Chat 스트리밍 누적 → 5) 완료 시 일괄 발송 / Agent↓=정제 메시지(X3).
    """
    from .routing import set_last_active

    user_id = index.lookup(provider, external_id)
    if not user_id:
        log.info("inbound rejected: unregistered", provider=provider, external_id=external_id)
        await reply(_UNREGISTERED)
        return

    await set_last_active(redis, user_id, provider)
    request_id, correlation_id = inbound_trace(provider, conversation_id)
    bind_trace(request_id, correlation_id)
    try:
        scopes = _RESIDENT_SCOPES
        log.info("inbound chat", provider=provider, user_id=user_id, session_id=session_id,
                 scopes=scopes)
        buffer = []
        try:
            async for token in chat_client.stream_chat(
                text, user_id, scopes, session_id, request_id, correlation_id
            ):
                buffer.append(token)
        except grpc.aio.AioRpcError as e:
            log.warning("Agent Chat unavailable", code=str(e.code()), detail=e.details())
            await reply(_AGENT_DOWN)
            return
        await reply("".join(buffer) if buffer else _AGENT_DOWN)
    finally:
        clear_trace()
