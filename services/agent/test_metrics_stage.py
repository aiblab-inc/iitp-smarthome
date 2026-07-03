"""stage_timer 게이팅·방출 회귀 가드. 실행: python test_metrics_stage.py"""
import os, importlib

def _load(enabled):
    os.environ["AGENT_METRICS"] = "1" if enabled else ""
    import metrics; importlib.reload(metrics)
    return metrics

def test_disabled_no_emit():
    m = _load(False); emitted = []
    m._emit_for_test = emitted.append  # 테스트 훅
    with m.stage_timer("llm_node", request_id="r1"):
        pass
    assert emitted == []                      # off → 방출 0

def test_enabled_emits_stage_duration():
    m = _load(True); emitted = []
    m._emit_for_test = emitted.append
    with m.stage_timer("llm_node", request_id="r1"):
        pass
    assert len(emitted) == 1
    rec = emitted[0]
    assert rec["stage"] == "llm_node" and rec["request_id"] == "r1"
    assert isinstance(rec["duration_ms"], int) and rec["duration_ms"] >= 0

def test_enabled_reraises_and_still_emits():
    m = _load(True); emitted = []
    m._emit_for_test = emitted.append
    raised = False
    try:
        with m.stage_timer("s", request_id="r"):
            raise ValueError("boom")
    except ValueError:
        raised = True
    assert raised is True                 # 예외 재-raise(미삼킴)
    assert len(emitted) == 1 and emitted[0]["stage"] == "s"  # finally 방출
    assert isinstance(emitted[0]["duration_ms"], int)

if __name__ == "__main__":
    test_disabled_no_emit(); test_enabled_emits_stage_duration()
    test_enabled_reraises_and_still_emits()
    print("OK — stage_timer")
