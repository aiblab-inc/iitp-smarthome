"""
OmniHub 공유 로거. 서비스 시작 시 configure() 1회 호출 후 get_logger()로 사용.
JSON 포맷: ts, level, service, trace.{request_id, correlation_id}, msg
"""
import logging
import sys

import structlog


def _rename_event(logger, method, event_dict):
    event_dict["msg"] = event_dict.pop("event", "")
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
        wrapper_class=structlog.stdlib.BoundLogger,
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
    root.setLevel(logging.INFO)


def get_logger(service: str):
    """서비스 이름을 바인딩한 structlog 로거를 반환한다."""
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
