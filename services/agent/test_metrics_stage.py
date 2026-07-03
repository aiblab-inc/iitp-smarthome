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

if __name__ == "__main__":
    test_disabled_no_emit(); test_enabled_emits_stage_duration()
    print("OK — stage_timer")
