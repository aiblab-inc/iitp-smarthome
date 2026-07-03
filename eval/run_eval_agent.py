#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""OmniHub LLM 평가 실행기 (agent-충실판).

실제 agent(core.py)의 시스템 프롬프트·13개 툴 스키마·HomeContext 렌더를 복제한 `agent_fixtures`
를 사용한다. control_device 는 targets[] 스키마이며, 다중 기기는 1콜 집합으로 채점한다.

사용법: python eval/run_eval_agent.py --model gemma4:latest [--category ...] [--verbose] [--output x.json]
정본 미러: eval/agent_fixtures.py · 데이터셋 eval/dataset_agent.jsonl
"""
import argparse
import json
import time
from pathlib import Path

import requests

from agent_fixtures import TOOL_SCHEMAS, build_system_prompt
from run_eval import tokens_per_sec

EVAL_DIR = Path(__file__).parent
HOME_CTX_PATH = EVAL_DIR / "home_context.json"
DATASET_PATH = EVAL_DIR / "dataset_agent.jsonl"


def call_ollama(url, model, system_prompt, messages, timeout=90):
    payload = {
        "model": model,
        "messages": [{"role": "system", "content": system_prompt}] + messages,
        "tools": TOOL_SCHEMAS,
        "stream": False,
    }
    resp = requests.post(f"{url}/v1/chat/completions", json=payload, timeout=timeout)
    resp.raise_for_status()
    return resp.json()


def parse_tool_calls(response):
    choices = response.get("choices", [])
    if not choices:
        return []
    raw = choices[0].get("message", {}).get("tool_calls") or []
    out = []
    for tc in raw:
        fn = tc.get("function", {})
        try:
            args = json.loads(fn.get("arguments", "{}"))
        except (json.JSONDecodeError, TypeError):
            args = {}
        out.append({"name": fn.get("name", ""), "args": args})
    return out


def parse_response_text(response):
    choices = response.get("choices", [])
    return (choices[0].get("message", {}).get("content") or "") if choices else ""


# ---------- 채점 ----------

def _targets_set(args):
    """control_device targets[] → 비교용 frozenset{(node_id, ep)}"""
    ts = args.get("targets") or []
    s = set()
    for t in ts:
        if isinstance(t, dict):
            s.add((t.get("node_id"), t.get("ep", 1)))
    return frozenset(s)


def _norm_call(call, tolerance=0):
    """호출을 순서무관 비교 가능한 키로 정규화. control_device 는 targets 집합으로."""
    name = call["name"]
    a = call.get("args", {})
    if name == "control_device":
        val = a.get("value")
        # tolerance>0 이면 value 는 별도 비교하므로 키에서 제외
        if tolerance and val is not None:
            return (name, a.get("action"), _targets_set(a), "≈value")
        return (name, a.get("action"), _targets_set(a), val)
    return (name, json.dumps(a, sort_keys=True, ensure_ascii=False))


def _value_close(exp_call, resp_call, tolerance):
    ev = exp_call.get("args", {}).get("value")
    rv = resp_call.get("args", {}).get("value")
    if ev is None and rv is None:
        return True
    if ev is None or rv is None:
        return False
    try:
        return abs(float(ev) - float(rv)) <= tolerance
    except (TypeError, ValueError):
        return False


def score_case(case, calls, text):
    eval_type = case["eval_type"]
    expected = case["expected"]
    exp_calls = expected.get("tool_calls", [])
    tol = case.get("value_tolerance", 0)
    res = {"id": case.get("id", ""), "eval_type": eval_type}

    if eval_type == "no_call":
        ok = len(calls) == 0
        res.update(correct=ok, score=1.0 if ok else 0.0,
                   note="도구 미호출 정확" if ok else f"불필요한 도구 호출: {[c['name'] for c in calls]}")
        return res

    if eval_type == "clarify":
        no_call = len(calls) == 0
        ok = no_call and "?" in text
        res.update(correct=ok, score=1.0 if ok else (0.5 if no_call else 0.0),
                   note="명확화 질문 감지" if ok else ("도구 미호출이나 질문 없음" if no_call else "잘못된 도구 호출"))
        return res

    # exact / partial / set_match — 모두 순서무관 집합 비교 (control_device targets 집합 포함)
    use_tol = tol if eval_type == "partial" else 0
    exp_norm = [_norm_call(c, use_tol) for c in exp_calls]
    resp_norm = [_norm_call(c, use_tol) for c in calls]

    exp_pool = list(exp_norm)
    matched = 0
    value_ok = True
    for i, en in enumerate(exp_norm):
        if en in resp_norm:
            matched += 1
            if use_tol:  # partial: value 근접 검사
                ec = exp_calls[i]
                rc = next((c for c in calls if _norm_call(c, use_tol) == en), None)
                if rc is not None and not _value_close(ec, rc, tol):
                    value_ok = False
    total = len(exp_norm)
    extra = len(resp_norm) - matched
    score = (matched / total) if total else 1.0
    if use_tol and not value_ok:
        score *= 0.7
    correct = (matched == total) and (extra == 0) and value_ok
    note = f"{matched}/{total} 일치" + (f", 추가호출 {extra}개" if extra else "")
    if use_tol and not value_ok:
        note += ", value 오차초과"
    res.update(correct=correct, score=score, matched=matched, total=total, note=note)
    return res


# ---------- 실행 ----------

def load_dataset(category_filter):
    cases = []
    with DATASET_PATH.open(encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            c = json.loads(line)
            if category_filter and c.get("category") != category_filter:
                continue
            cases.append(c)
    return cases


def run_eval(model, url, category_filter, verbose):
    ctx = json.loads(HOME_CTX_PATH.read_text(encoding="utf-8"))
    system_prompt = build_system_prompt(ctx)
    cases = load_dataset(category_filter)
    if not cases:
        print("[경고] 평가할 케이스가 없습니다.")
        return []

    print(f"\n모델: {model}  |  케이스 수: {len(cases)}  (agent-충실판)\n{'─'*60}")
    results = []
    for i, case in enumerate(cases, 1):
        prefix = f"[{i:02d}/{len(cases)}] {case['id']}"
        try:
            t0 = time.time()
            response = call_ollama(url, model, system_prompt, case["messages"])
            elapsed = time.time() - t0
            calls = parse_tool_calls(response)
            text = parse_response_text(response)
            sr = score_case(case, calls, text)
            sr["elapsed_sec"] = round(elapsed, 2)
            sr["category"] = case["category"]
            usage = response.get("usage", {}) or {}
            sr["completion_tokens"] = usage.get("completion_tokens")
            sr["prompt_tokens"] = usage.get("prompt_tokens")
            sr["tokens_per_sec"] = tokens_per_sec(usage, elapsed)
            results.append(sr)
            sym = "✓" if sr["correct"] else "✗"
            print(f"{sym} {prefix}  [{sr['score']:.0%}]  {sr['note']}  ({elapsed:.1f}s)")
            if verbose and not sr["correct"]:
                print(f"     기대: {exp_compact(case['expected'].get('tool_calls', []))}")
                print(f"     실제: {exp_compact(calls)}")
                if text:
                    print(f"     응답: {text[:140]}")
        except requests.exceptions.ConnectionError:
            print(f"✗ {prefix}  [연결 실패] Ollama {url} 확인")
            results.append({"id": case["id"], "correct": False, "score": 0.0,
                            "category": case["category"], "note": "connection_error"})
        except Exception as exc:
            print(f"✗ {prefix}  [오류] {exc}")
            results.append({"id": case["id"], "correct": False, "score": 0.0,
                            "category": case["category"], "note": str(exc)})
    return results


def exp_compact(calls):
    return [{c["name"]: c.get("args", {})} for c in calls]


def print_summary(results):
    if not results:
        return
    print(f"\n{'═'*60}\n평가 요약\n{'═'*60}")
    by_cat = {}
    for r in results:
        by_cat.setdefault(r["category"], []).append(r)
    for cat, rs in sorted(by_cat.items()):
        correct = sum(1 for r in rs if r["correct"])
        avg = sum(r["score"] for r in rs) / len(rs)
        print(f"  {cat:<30} {correct}/{len(rs)}  avg={avg:.0%}")
    total = len(results)
    correct = sum(1 for r in results if r["correct"])
    avg = sum(r["score"] for r in results) / total
    print(f"{'─'*60}")
    print(f"  전체: {correct}/{total}  정확도={correct/total:.1%}  평균점수={avg:.1%}")
    el = [r.get("elapsed_sec", 0) for r in results if "elapsed_sec" in r]
    if el:
        print(f"  응답시간: 평균 {sum(el)/len(el):.1f}s  최대 {max(el):.1f}s")

    tps = [r["tokens_per_sec"] for r in results if r.get("tokens_per_sec") is not None]
    if tps:
        print(f"  처리량: 평균 {sum(tps)/len(tps):.1f} tok/s")


def main():
    ap = argparse.ArgumentParser(description="OmniHub LLM 평가 (agent-충실판)")
    ap.add_argument("--model", default="gemma4:latest")
    ap.add_argument("--url", default="http://localhost:11434")
    ap.add_argument("--category", default=None)
    ap.add_argument("--verbose", action="store_true")
    ap.add_argument("--output", default=None)
    args = ap.parse_args()
    results = run_eval(args.model, args.url, args.category, args.verbose)
    print_summary(results)
    if args.output and results:
        out = {"model": args.model, "total": len(results),
               "correct": sum(1 for r in results if r["correct"]),
               "accuracy": sum(1 for r in results if r["correct"]) / len(results),
               "cases": results}
        Path(args.output).write_text(json.dumps(out, ensure_ascii=False, indent=2), encoding="utf-8")
        print(f"\n결과 저장: {args.output}")


if __name__ == "__main__":
    main()
