#!/usr/bin/env python3
"""
OmniHub LLM 평가 실행기
사용법: python run_eval.py --model qwen2.5:7b [--url http://localhost:11434] [--category single_control_on] [--verbose] [--output result.json]
"""

import argparse
import json
import sys
import time
from pathlib import Path
from typing import Any

try:
    import requests
except ImportError:
    requests = None  # call_ollama 호출 시점에 체크

EVAL_DIR = Path(__file__).parent
HOME_CTX_PATH = EVAL_DIR / "home_context.json"
DATASET_PATH = EVAL_DIR / "dataset.jsonl"

TOOL_DEFINITIONS = [
    {
        "type": "function",
        "function": {
            "name": "control_device",
            "description": "스마트홈 기기를 제어합니다. 기기를 켜거나 끄고, 밝기나 온도를 조절합니다.",
            "parameters": {
                "type": "object",
                "properties": {
                    "node_id": {"type": "string", "description": "기기 노드 ID (예: node-0001)"},
                    "ep":      {"type": "integer", "description": "엔드포인트 번호 (보통 1)"},
                    "action":  {
                        "type": "string",
                        "enum": ["turn_on", "turn_off", "set_level", "set_temperature"],
                        "description": "turn_on(켜기) / turn_off(끄기) / set_level(밝기 0-254) / set_temperature(온도 °C)"
                    },
                    "value": {"type": "number", "description": "set_level: 0-254, set_temperature: 섭씨 온도"}
                },
                "required": ["node_id", "ep", "action"]
            }
        }
    },
    {
        "type": "function",
        "function": {
            "name": "query_sensor_history",
            "description": "특정 공간의 센서 이력 데이터를 조회합니다.",
            "parameters": {
                "type": "object",
                "properties": {
                    "space_id": {"type": "string", "description": "공간 ID (예: space-01)"},
                    "metric":   {"type": "string", "description": "조회할 지표 (예: temperature, humidity)"},
                    "hours":    {"type": "integer", "description": "조회 기간 (시간, 기본값 24)", "default": 24}
                },
                "required": ["space_id", "metric"]
            }
        }
    }
]


def build_system_prompt(ctx: dict) -> str:
    lines = ["당신은 스마트홈 AI 어시스턴트입니다. 아래 집 정보를 바탕으로 가족의 요청을 처리하세요.\n"]

    weather = ctx.get("extensions", {}).get("weather")
    if weather:
        lines.append("=== 현재 날씨 ===")
        lines.append(f"{weather['condition']}, {weather['temp']}°C, 바람 {weather['wind_mps']}m/s")
        forecasts = " / ".join(f"{f['time']} {f['condition']} {f['temp']}°C" for f in weather.get("forecast", []))
        if forecasts:
            lines.append(f"예보: {forecasts}")
        lines.append("")

    lines.append("=== 장치 현황 ===")
    for dev in ctx.get("devices", []):
        online_str = "(온라인)" if dev["online"] else "(오프라인)"
        lines.append(f"• {dev['label']} [{dev['space_name']}] {online_str}")

        clusters = dev.get("clusters", {})
        state_parts = []
        for cl_id, cl in clusters.items():
            state = cl.get("state", {})
            if state:
                state_str = ", ".join(f"{k}: {v}" for k, v in state.items())
                state_parts.append(f"cl={cl_id} {{{state_str}}}")
        if state_parts:
            lines.append(f"  상태: {', '.join(state_parts)}")

        cmd_parts, wr_parts = [], []
        for cl_id, cl in clusters.items():
            if cl.get("commands"):
                cmd_parts.append(f"cl={cl_id} [{', '.join(cl['commands'])}]")
            for attr, info in cl.get("writable", {}).items():
                if "min" in info and "max" in info:
                    wr_parts.append(f"cl={cl_id} {attr}({info['min']}-{info['max']}{info.get('unit','')})")
        if cmd_parts:
            lines.append(f"  명령: {', '.join(cmd_parts)}")
        if wr_parts:
            lines.append(f"  조절: {', '.join(wr_parts)}")
        lines.append(f"  ID: node={dev['node_id']} ep={dev['ep']}")
        lines.append("")

    unassigned = ctx.get("unassigned_devices", [])
    if unassigned:
        lines.append("=== 미할당 장치 ===")
        for dev in unassigned:
            lines.append(f"• node={dev['node_id']} ep={dev['ep']} (아직 방 미지정)")
        lines.append("")

    return "\n".join(lines)


def call_ollama(url: str, model: str, system_prompt: str, messages: list, timeout: int = 60) -> dict:
    if requests is None:
        raise ImportError("requests 패키지 필요: pip install requests")
    payload = {
        "model": model,
        "messages": [{"role": "system", "content": system_prompt}] + messages,
        "tools": TOOL_DEFINITIONS,
        "stream": False,
    }
    resp = requests.post(f"{url}/v1/chat/completions", json=payload, timeout=timeout)
    resp.raise_for_status()
    return resp.json()


def tokens_per_sec(usage: dict, elapsed_sec: float):
    """OpenAI-compat usage.completion_tokens / 벽시계 elapsed → tok/s. usage 부재·0초는 None(graceful)."""
    ct = (usage or {}).get("completion_tokens")
    if not ct or elapsed_sec <= 0:
        return None
    return round(ct / elapsed_sec, 1)


def parse_tool_calls(response: dict) -> list[dict]:
    choices = response.get("choices", [])
    if not choices:
        return []
    message = choices[0].get("message", {})
    raw_calls = message.get("tool_calls") or []
    result = []
    for tc in raw_calls:
        fn = tc.get("function", {})
        name = fn.get("name", "")
        try:
            args = json.loads(fn.get("arguments", "{}"))
        except (json.JSONDecodeError, TypeError):
            args = {}
        result.append({"name": name, "args": args})
    return result


def parse_response_text(response: dict) -> str:
    choices = response.get("choices", [])
    if not choices:
        return ""
    return choices[0].get("message", {}).get("content") or ""


# ---------- 채점 ----------

def _args_equal(expected_args: dict, actual_args: dict, tolerance: float = 0) -> tuple[bool, float]:
    """Returns (exact_match, partial_score 0-1)"""
    if not expected_args:
        return True, 1.0
    matched = 0
    for k, v in expected_args.items():
        actual_v = actual_args.get(k)
        if actual_v is None:
            continue
        if tolerance and k == "value":
            if abs(float(actual_v) - float(v)) <= tolerance:
                matched += 1
        else:
            if actual_v == v:
                matched += 1
    score = matched / len(expected_args)
    return score == 1.0, score


def score_case(case: dict, response_calls: list[dict], response_text: str) -> dict:
    eval_type = case["eval_type"]
    expected   = case["expected"]
    exp_calls  = expected.get("tool_calls", [])
    tolerance  = case.get("value_tolerance", 0)

    result: dict[str, Any] = {"id": case.get("id", ""), "eval_type": eval_type}

    if eval_type == "no_call":
        correct = len(response_calls) == 0
        result.update(correct=correct, score=1.0 if correct else 0.0,
                      note="도구 미호출 정확" if correct else f"불필요한 도구 호출: {response_calls}")
        return result

    if eval_type == "clarify":
        no_call = len(response_calls) == 0
        has_question = "?" in response_text
        correct = no_call and has_question
        result.update(correct=correct, score=1.0 if correct else (0.5 if no_call else 0.0),
                      note="명확화 질문 감지" if correct else ("도구 미호출이지만 질문 없음" if no_call else "잘못된 도구 호출"))
        return result

    if eval_type in ("exact", "partial"):
        if len(response_calls) != len(exp_calls):
            result.update(correct=False, score=0.0,
                          note=f"호출 수 불일치: 기대 {len(exp_calls)} ≠ 실제 {len(response_calls)}")
            return result
        total_score = 0.0
        for exp, resp in zip(exp_calls, response_calls):
            if resp["name"] != exp["name"]:
                result.update(correct=False, score=0.3, note=f"도구명 불일치: 기대 {exp['name']} ≠ {resp['name']}")
                return result
            exact, partial = _args_equal(exp["args"], resp["args"], tolerance if eval_type == "partial" else 0)
            total_score += partial
        avg = total_score / len(exp_calls) if exp_calls else 1.0
        correct = avg >= 0.99
        result.update(correct=correct, score=avg,
                      note="정확 일치" if correct else f"인수 부분 일치 ({avg:.0%})")
        return result

    if eval_type == "set_match":
        def call_key(c):
            return (c["name"], json.dumps(c["args"], sort_keys=True))
        exp_keys  = {call_key(c) for c in exp_calls}
        resp_keys = {call_key(c) for c in response_calls}
        matched   = len(exp_keys & resp_keys)
        total     = len(exp_keys)
        score     = matched / total if total else 1.0
        correct   = matched == total
        extra     = len(response_calls) - matched
        note = f"{matched}/{total} 일치"
        if extra:
            note += f", 불필요한 추가 호출 {extra}개"
        result.update(correct=correct, score=score, matched=matched, total=total, note=note)
        return result

    result.update(correct=False, score=0.0, note=f"알 수 없는 eval_type: {eval_type}")
    return result


# ---------- 실행 ----------

def load_dataset(category_filter: str | None) -> list[dict]:
    cases = []
    with DATASET_PATH.open(encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            case = json.loads(line)
            if category_filter and case.get("category") != category_filter:
                continue
            cases.append(case)
    return cases


def run_eval(model: str, url: str, category_filter: str | None, verbose: bool) -> list[dict]:
    ctx = json.loads(HOME_CTX_PATH.read_text(encoding="utf-8"))
    system_prompt = build_system_prompt(ctx)
    cases = load_dataset(category_filter)

    if not cases:
        print("[경고] 평가할 케이스가 없습니다.")
        return []

    print(f"\n모델: {model}  |  케이스 수: {len(cases)}\n{'─'*60}")
    results = []

    for i, case in enumerate(cases, 1):
        prefix = f"[{i:02d}/{len(cases)}] {case['id']}"
        try:
            t0 = time.time()
            response = call_ollama(url, model, system_prompt, case["messages"])
            elapsed = time.time() - t0

            calls = parse_tool_calls(response)
            text  = parse_response_text(response)
            score_result = score_case(case, calls, text)
            score_result["elapsed_sec"] = round(elapsed, 2)
            score_result["description"] = case["description"]
            score_result["category"]    = case["category"]
            usage = response.get("usage", {}) or {}
            score_result["completion_tokens"] = usage.get("completion_tokens")
            score_result["prompt_tokens"] = usage.get("prompt_tokens")
            score_result["tokens_per_sec"] = tokens_per_sec(usage, elapsed)
            results.append(score_result)

            symbol = "✓" if score_result["correct"] else "✗"
            score_str = f"{score_result['score']:.0%}"
            line = f"{symbol} {prefix}  [{score_str}]  {score_result['note']}  ({elapsed:.1f}s)"
            print(line)

            if verbose and not score_result["correct"]:
                print(f"     기대: {case['expected'].get('tool_calls', [])}")
                print(f"     실제: {calls}")
                if text:
                    print(f"     응답: {text[:120]}")

        except requests.exceptions.ConnectionError:
            print(f"✗ {prefix}  [연결 실패] Ollama가 {url} 에서 실행 중인지 확인하세요.")
            results.append({"id": case["id"], "correct": False, "score": 0.0,
                            "category": case["category"], "note": "connection_error"})
        except Exception as exc:
            print(f"✗ {prefix}  [오류] {exc}")
            results.append({"id": case["id"], "correct": False, "score": 0.0,
                            "category": case["category"], "note": str(exc)})

    return results


def print_summary(results: list[dict]) -> None:
    if not results:
        return

    print(f"\n{'═'*60}")
    print("평가 요약")
    print(f"{'═'*60}")

    by_category: dict[str, list[dict]] = {}
    for r in results:
        by_category.setdefault(r["category"], []).append(r)

    for cat, cat_results in sorted(by_category.items()):
        correct = sum(1 for r in cat_results if r["correct"])
        avg_score = sum(r["score"] for r in cat_results) / len(cat_results)
        print(f"  {cat:<30} {correct}/{len(cat_results)}  avg={avg_score:.0%}")

    total   = len(results)
    correct = sum(1 for r in results if r["correct"])
    avg     = sum(r["score"] for r in results) / total
    print(f"{'─'*60}")
    print(f"  전체: {correct}/{total}  정확도={correct/total:.1%}  평균점수={avg:.1%}")

    elapsed = [r.get("elapsed_sec", 0) for r in results if "elapsed_sec" in r]
    if elapsed:
        print(f"  응답시간: 평균 {sum(elapsed)/len(elapsed):.1f}s  최대 {max(elapsed):.1f}s")

    tps = [r["tokens_per_sec"] for r in results if r.get("tokens_per_sec") is not None]
    if tps:
        print(f"  처리량: 평균 {sum(tps)/len(tps):.1f} tok/s")


def main() -> None:
    parser = argparse.ArgumentParser(description="OmniHub LLM 평가 실행기")
    parser.add_argument("--model",    default="qwen2.5:7b",         help="Ollama 모델명")
    parser.add_argument("--url",      default="http://localhost:11434", help="Ollama 서버 URL")
    parser.add_argument("--category", default=None,                  help="특정 카테고리만 실행")
    parser.add_argument("--verbose",  action="store_true",           help="오답 케이스 상세 출력")
    parser.add_argument("--output",   default=None,                  help="결과 저장 경로 (JSON)")
    args = parser.parse_args()

    results = run_eval(args.model, args.url, args.category, args.verbose)
    print_summary(results)

    if args.output and results:
        out = {
            "model": args.model,
            "total": len(results),
            "correct": sum(1 for r in results if r["correct"]),
            "accuracy": sum(1 for r in results if r["correct"]) / len(results),
            "cases": results
        }
        Path(args.output).write_text(json.dumps(out, ensure_ascii=False, indent=2), encoding="utf-8")
        print(f"\n결과 저장: {args.output}")


if __name__ == "__main__":
    main()
