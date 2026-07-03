#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""agent 파이프라인 스테이지 벤치 드라이버 (P2a Part2, tools/e2e-control 형제).

대표 프롬프트 세트를 실제 agent gRPC Chat 으로 순차 구동하고(컨테이너가 AGENT_METRICS=1 로
기동되어 있어야 함), agent JSON 로그에서 `event=="metric.stage"` 라인을 파싱해 `request_id`
(공유 logger nested `trace.request_id`)로 묶어 스테이지별 {count, sum_ms, avg_ms, max_ms}
+ 요청별 종단 지연을 리포트로 출력한다.

핵심 파싱·집계는 순수 함수(parse_metric_lines / aggregate_by_stage / aggregate_by_request /
format_report)로 두어 라이브 스택 없이 fixture 로 단위 검증한다(test_bench_aggregate.py).
라이브 end-to-end 는 스택 가용 시에만 구동(README 실행법 참조).

실행: python bench.py            # 로그 소스=AGENT_LOG_FILE(없으면 stdin)
"""
import json
import os
import sys
import time
import uuid

# 종단(end-to-end) 지연 계산 시 합산하는 최상위 스테이지 — 순차 실행되는 두 단계.
# tool_call 은 tool_loop_round 안에 중첩되므로 종단 합산에서 제외(이중 계산 방지)한다.
TOP_LEVEL_STAGES = ("llm_node", "tool_loop_round")

# 대표 프롬프트 세트 — LLM 경로(Fast-Path 미스)를 타 스테이지 분해가 의미 있도록 구성.
PROMPTS = [
    "거실 온도 알려줘",                          # 센서 조회 도구 1회
    "안방 에어컨을 26도로 설정해줘",              # 제어 도구 1회
    "매일 아침 7시에 거실등 켜줘",                # 규칙 등록(멀티 라운드 가능)
]


# ── 순수 파싱·집계 (라이브 무관, 단위 검증 대상) ──────────────────────────────────
def parse_metric_lines(lines):
    """JSON 로그 라인 iterable → metric.stage 레코드 리스트.

    각 레코드 = {"request_id", "stage", "duration_ms"} (+ round/tool 등 부가 필드 보존).
    request_id 는 공유 logger 가 contextvars 로 주입하는 nested `trace.request_id` 를 우선하고,
    없으면 top-level `request_id` 로 폴백한다(테스트 fixture·자기루트 로그 호환)."""
    out = []
    for line in lines:
        line = line.strip()
        if not line:
            continue
        try:
            rec = json.loads(line)
        except (ValueError, TypeError):
            continue
        if rec.get("event") != "metric.stage":
            continue
        stage = rec.get("stage")
        dur = rec.get("duration_ms")
        if stage is None or dur is None:
            continue
        rid = None
        trace = rec.get("trace")
        if isinstance(trace, dict):
            rid = trace.get("request_id")
        rid = rid or rec.get("request_id")
        item = {"request_id": rid, "stage": stage, "duration_ms": dur}
        for k in ("round", "tool"):
            if k in rec:
                item[k] = rec[k]
        out.append(item)
    return out


def aggregate_by_stage(records):
    """스테이지별 {count, sum_ms, avg_ms, max_ms}. avg_ms 는 소수 1자리 반올림."""
    agg = {}
    for r in records:
        s = r["stage"]
        a = agg.setdefault(s, {"count": 0, "sum_ms": 0, "max_ms": 0})
        a["count"] += 1
        a["sum_ms"] += r["duration_ms"]
        a["max_ms"] = max(a["max_ms"], r["duration_ms"])
    for a in agg.values():
        a["avg_ms"] = round(a["sum_ms"] / a["count"], 1) if a["count"] else 0.0
    return agg


def aggregate_by_request(records):
    """요청별 {total_ms(최상위 스테이지 합=종단 지연), stages(레코드 수)}."""
    per = {}
    for r in records:
        rid = r["request_id"]
        p = per.setdefault(rid, {"total_ms": 0, "stages": 0})
        p["stages"] += 1
        if r["stage"] in TOP_LEVEL_STAGES:
            p["total_ms"] += r["duration_ms"]
    return per


def format_report(records):
    """스테이지·요청 집계를 사람이 읽는 텍스트 리포트로 포매팅(순수 — 테스트 가능)."""
    by_stage = aggregate_by_stage(records)
    by_req = aggregate_by_request(records)
    lines = []
    lines.append(f"=== agent 스테이지 벤치 (metric.stage {len(records)}건, 요청 {len(by_req)}개) ===")
    lines.append(f"{'stage':<18} {'count':>6} {'sum_ms':>9} {'avg_ms':>9} {'max_ms':>9}")
    for stage in sorted(by_stage):
        a = by_stage[stage]
        lines.append(f"{stage:<18} {a['count']:>6} {a['sum_ms']:>9} {a['avg_ms']:>9} {a['max_ms']:>9}")
    lines.append("--- 요청별 종단 지연(최상위 스테이지 합) ---")
    for rid in sorted(by_req, key=lambda k: (k is None, k)):
        p = by_req[rid]
        lines.append(f"  {rid}: total={p['total_ms']}ms  (레코드 {p['stages']})")
    return "\n".join(lines)


# ── 로그 소스 ─────────────────────────────────────────────────────────────────
def read_log_lines(source=None):
    """로그 라인 iterable 반환. source=파일 경로면 파일, 아니면 AGENT_LOG_FILE, 없으면 stdin."""
    path = source or os.getenv("AGENT_LOG_FILE")
    if path:
        with open(path, encoding="utf-8") as f:
            return f.readlines()
    return sys.stdin.readlines()


# ── 라이브 드라이버 (스택 가용 시) ─────────────────────────────────────────────
def drive_prompts(agent_addr, prompts, timeout):
    """agent gRPC Chat 으로 프롬프트 순차 구동 → 전송한 request_id 목록 반환.

    스택·proto 미가용 환경에서는 import 실패로 조기 반환(라이브 이연 — README 참조)."""
    import grpc
    from omnihub_shared.proto import agent_pb2, agent_pb2_grpc, types_pb2

    channel = grpc.insecure_channel(agent_addr)
    stub = agent_pb2_grpc.AgentServiceStub(channel)
    user = types_pb2.User(id="bench", name="bench", scopes=["omnihub:resident", "omnihub:critical"])
    request_ids = []
    try:
        for text in prompts:
            rid = f"bench-{uuid.uuid4().hex[:12]}"
            session_id = f"bench-{uuid.uuid4().hex[:8]}"
            req = agent_pb2.ChatRequest(message=text, user=user, session_id=session_id)
            md = (("x-request-id", rid),)
            try:
                for resp in stub.Chat(req, timeout=timeout, metadata=md):
                    if resp.WhichOneof("payload") == "done":
                        break
            except grpc.RpcError as e:
                print(f"[warn] Chat 실패({text!r}): {e.details()}", file=sys.stderr)
            request_ids.append(rid)
            time.sleep(0.2)
    finally:
        channel.close()
    return request_ids


def main():
    """라이브: 프롬프트 구동(옵션) → 로그 파싱·집계·리포트.

    BENCH_DRIVE=1 이면 먼저 agent Chat 을 구동한 뒤 로그를 읽는다(로그 수집은 별도 — README).
    기본은 이미 수집된 로그(AGENT_LOG_FILE/stdin)만 집계한다."""
    if os.getenv("BENCH_DRIVE"):
        agent_addr = os.getenv("OMNIHUB_AGENT_GRPC", "agent:50052")
        timeout = float(os.getenv("BENCH_CHAT_TIMEOUT", "90"))
        try:
            rids = drive_prompts(agent_addr, PROMPTS, timeout)
            print(f"[bench] 구동 완료 request_ids={rids}", file=sys.stderr)
        except Exception as e:
            print(f"[bench] 라이브 구동 이연(스택 부재): {e}", file=sys.stderr)
        time.sleep(1.0)  # 로그 flush 여유
    records = parse_metric_lines(read_log_lines())
    print(format_report(records))
    return 0 if records else 1


if __name__ == "__main__":
    sys.exit(main())
