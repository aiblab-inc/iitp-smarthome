"""
OmniHub 공유 로거. 서비스 시작 시 configure() 1회 호출 후 get_logger()로 사용.
JSON 포맷: ts, level, service, trace.{request_id, correlation_id}, msg
"""
import logging
import os
import sys

import structlog

_LEVELS = {
    "debug": logging.DEBUG,
    "info": logging.INFO,
    "warn": logging.WARNING,
    "warning": logging.WARNING,  # 별칭
    "error": logging.ERROR,
}


def _level_from_env() -> int:
    """LOG_LEVEL env로 출력 floor를 결정한다 (design/logging.md §1).
    허용(대소문자 무시): debug/info/warn(=warning)/error. 미설정·미인식 → INFO."""
    return _LEVELS.get(os.environ.get("LOG_LEVEL", "").strip().lower(), logging.INFO)


def _remap_event(kw: dict) -> dict:
    """사용자 `event` 필드를 `_event` 로 옮겨 structlog 메시지 파라미터(이름이 'event')와의
    인자 충돌을 피한다. `_rename_event` 가 출력 시 다시 `event` 로 환원한다."""
    if "event" in kw:
        kw["_event"] = kw.pop("event")
    return kw


class _EventFieldBoundLogger(structlog.stdlib.BoundLogger):
    """`log.X("메시지", event="<도메인>.<동사>")` 를 지원한다(CLAUDE.md 로깅 정본 — event 는
    핵심 질의 필드). structlog 의 메시지 파라미터 이름이 'event' 라 사용자 event 필드와 충돌하므로
    (`got multiple values for argument 'event'`), 메서드 첫 인자를 `msg` 로 받고 event kwarg 를
    `_event` 로 리맵한다. 출력 환원은 `_rename_event` 가 담당."""

    def debug(self, msg="", *args, **kw):
        return super().debug(msg, *args, **_remap_event(kw))

    def info(self, msg="", *args, **kw):
        return super().info(msg, *args, **_remap_event(kw))

    def warning(self, msg="", *args, **kw):
        return super().warning(msg, *args, **_remap_event(kw))

    warn = warning

    def error(self, msg="", *args, **kw):
        return super().error(msg, *args, **_remap_event(kw))

    def critical(self, msg="", *args, **kw):
        return super().critical(msg, *args, **_remap_event(kw))

    fatal = critical

    def exception(self, msg="", *args, **kw):
        return super().exception(msg, *args, **_remap_event(kw))

    def log(self, level, msg="", *args, **kw):
        return super().log(level, msg, *args, **_remap_event(kw))


def _rename_event(logger, method, event_dict):
    # structlog 는 메시지를 키 'event' 로 저장 → 'msg' 로 환원(JSON 포맷 정본).
    event_dict["msg"] = event_dict.pop("event", "")
    # 사용자가 event= 로 넘긴 마일스톤 태그(_remap_event 가 _event 로 옮긴 것)를 event 로 복원.
    if "_event" in event_dict:
        event_dict["event"] = event_dict.pop("_event")
    return event_dict


def configure() -> None:
    """전역 structlog + stdlib logging 브릿지를 설정한다. 프로세스당 1회만 호출."""
    pre_chain = [
        structlog.stdlib.add_log_level,
        structlog.processors.TimeStamper(fmt="iso", utc=True, key="ts"),
    ]
    structlog.configure(
        processors=[
            structlog.contextvars.merge_contextvars,
            *pre_chain,
            structlog.stdlib.ProcessorFormatter.wrap_for_formatter,
        ],
        logger_factory=structlog.stdlib.LoggerFactory(),
        wrapper_class=_EventFieldBoundLogger,
        cache_logger_on_first_use=True,
    )
    formatter = structlog.stdlib.ProcessorFormatter(
        processors=[
            structlog.stdlib.ProcessorFormatter.remove_processors_meta,
            _rename_event,
            structlog.processors.JSONRenderer(),
        ],
        foreign_pre_chain=pre_chain,
    )
    handler = logging.StreamHandler(sys.stdout)
    handler.setFormatter(formatter)
    root = logging.getLogger()
    root.handlers = []
    root.addHandler(handler)
    root.setLevel(_level_from_env())


def get_logger(service: str):
    """서비스 이름을 바인딩한 structlog 로거를 반환한다.

    structlog 는 `.bind()` 시점에 즉시 wrapper_class 를 고정한다. `log.X("메시지", event=...)`
    가 동작하려면 그 시점에 우리 `_EventFieldBoundLogger` 가 적용돼 있어야 한다(미적용 시
    기본 wrapper `make_filtering_bound_logger` 로 굳어 `got multiple values for argument
    'event'` 충돌).

    ⚠️ 2026-06-29 버그 수정 — `is_configured()` 가드 금지: 과거엔 `if not is_configured():
    configure()` 였으나, 외부 의존성(langchain/langgraph 등)이 우리보다 *먼저*
    `structlog.configure()` 를 호출하면 `is_configured()=True` 라 우리 configure() 가 스킵되어
    기본 wrapper 로 굳고 event= 충돌이 재발했다(agent liveness_refresh_loop 등에서 관측).
    → structlog 전역 상태를 신뢰하지 말고 **항상** 우리 configure() 로 wrapper_class 를
    재확정한다. configure() 는 멱등(핸들러 재설정 + LOG_LEVEL 재독)이고 get_logger 는 모듈
    로드 시 소수 회만 호출되므로 비용은 무시 가능하다."""
    configure()
    return structlog.get_logger().bind(service=service)


def bind_trace(request_id: str, correlation_id: str) -> None:
    """gRPC 핸들러 시작 시 호출. trace IDs를 현재 스레드 컨텍스트에 바인딩한다."""
    structlog.contextvars.clear_contextvars()
    structlog.contextvars.bind_contextvars(
        trace={"request_id": request_id, "correlation_id": correlation_id}
    )


def clear_trace() -> None:
    """gRPC 핸들러 종료 시 호출. 스레드 재사용 시 이전 trace 오염을 방지한다."""
    structlog.contextvars.clear_contextvars()
