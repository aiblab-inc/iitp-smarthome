"""개발·벤치 파이프라인 스테이지 타이밍(P2a Part2). AGENT_METRICS 게이팅, 공유 logger 방출.
정본 design/metrics-benchmarking.md."""
import os, time
from contextlib import contextmanager
from omnihub_shared.logger import get_logger

log = get_logger("agent")  # 규약: service="agent" 단일 (CLAUDE.md 로깅 규격)
METRICS_ENABLED = bool(os.getenv("AGENT_METRICS"))

_emit_for_test = None  # 테스트 훅(프로덕션 None)

@contextmanager
def stage_timer(stage: str, **trace):
    """AGENT_METRICS 참일 때만 스테이지 소요를 metric.stage 로 방출(debug). 거짓이면 no-op."""
    if not METRICS_ENABLED:
        yield
        return
    t0 = time.perf_counter()
    try:
        yield
    finally:
        dur_ms = int((time.perf_counter() - t0) * 1000)
        rec = {"stage": stage, "duration_ms": dur_ms, **trace}
        if _emit_for_test is not None:
            _emit_for_test(rec)
        else:
            log.debug("stage timing", event="metric.stage", **rec)
