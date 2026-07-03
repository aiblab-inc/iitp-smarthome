"""bench.py 순수 파싱·집계 회귀 가드(라이브 스택 불요). 실행: python test_bench_aggregate.py"""
import json
import bench

# 샘플 agent JSON 로그 fixture — 공유 logger nested trace.request_id + metric.stage 방출 형태.
# req-A: llm 120ms → round 40ms(tool_call 35ms) → llm 80ms   / req-B: llm 200ms
_LINES = [
    json.dumps({"service": "agent", "level": "debug", "event": "metric.stage",
                "stage": "llm_node", "duration_ms": 120,
                "trace": {"request_id": "req-A", "correlation_id": "req-A"}}),
    json.dumps({"service": "agent", "level": "info", "event": "chat.request", "msg": "무관 라인"}),
    "not json at all",
    json.dumps({"service": "agent", "level": "debug", "event": "metric.stage",
                "stage": "tool_call", "duration_ms": 35, "tool": "query_sensor_history",
                "trace": {"request_id": "req-A", "correlation_id": "req-A"}}),
    json.dumps({"service": "agent", "level": "debug", "event": "metric.stage",
                "stage": "tool_loop_round", "duration_ms": 40, "round": 1,
                "trace": {"request_id": "req-A", "correlation_id": "req-A"}}),
    json.dumps({"service": "agent", "level": "debug", "event": "metric.stage",
                "stage": "llm_node", "duration_ms": 80,
                "trace": {"request_id": "req-A", "correlation_id": "req-A"}}),
    json.dumps({"service": "agent", "level": "debug", "event": "metric.stage",
                "stage": "llm_node", "duration_ms": 200,
                "trace": {"request_id": "req-B", "correlation_id": "req-B"}}),
]


def test_parse_filters_and_extracts_trace():
    recs = bench.parse_metric_lines(_LINES)
    assert len(recs) == 5                       # 비-metric·비-JSON 라인 제외
    assert all(r["request_id"] in ("req-A", "req-B") for r in recs)  # nested trace 추출
    tc = [r for r in recs if r["stage"] == "tool_call"][0]
    assert tc["tool"] == "query_sensor_history"  # 부가 필드 보존


def test_aggregate_by_stage():
    agg = bench.aggregate_by_stage(bench.parse_metric_lines(_LINES))
    assert agg["llm_node"]["count"] == 3
    assert agg["llm_node"]["sum_ms"] == 400       # 120+80+200
    assert agg["llm_node"]["avg_ms"] == 133.3     # 400/3
    assert agg["llm_node"]["max_ms"] == 200
    assert agg["tool_loop_round"]["count"] == 1 and agg["tool_loop_round"]["max_ms"] == 40
    assert agg["tool_call"]["count"] == 1 and agg["tool_call"]["sum_ms"] == 35


def test_aggregate_by_request_endtoend():
    per = bench.aggregate_by_request(bench.parse_metric_lines(_LINES))
    # req-A 종단 = 최상위(llm_node 120+80 + tool_loop_round 40) = 240, tool_call(중첩) 제외
    assert per["req-A"]["total_ms"] == 240
    assert per["req-A"]["stages"] == 4            # 레코드 수(중첩 포함)
    assert per["req-B"]["total_ms"] == 200


def test_format_report_smoke():
    out = bench.format_report(bench.parse_metric_lines(_LINES))
    assert "llm_node" in out and "req-A" in out and "total=240ms" in out


if __name__ == "__main__":
    test_parse_filters_and_extracts_trace()
    test_aggregate_by_stage()
    test_aggregate_by_request_endtoend()
    test_format_report_smoke()
    print("OK — bench aggregate")
