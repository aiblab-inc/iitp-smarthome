# 개발·벤치마킹 메트릭 구현 플랜 (P2a)

> **For agentic workers:** REQUIRED SUB-SKILL: `superpowers:subagent-driven-development`(권장) 또는 `superpowers:executing-plans`. 스텝은 체크박스(`- [ ]`). TDD(실패 테스트→구현→통과).

**Goal:** (Part 1) eval/ 벤치 하네스에 LLM 처리량 정규화(tokens/s)를 추가하고, (Part 2) 실 agent 파이프라인에 게이팅된 구조화-로그 스테이지 타이밍 계측 + 벤치 드라이버·집계를 추가한다.

**Architecture:** 1차 소비자=개발·벤치마킹(운영 관측 아님). tokens/s = OpenAI-compat `usage.completion_tokens / elapsed_sec`(백엔드 이식). 파이프라인 계측 = 공유 logger 타이밍 이벤트(`event=metric.stage`·`duration_ms`·기존 trace), `AGENT_METRICS` env 게이팅. 정본 = `design/metrics-benchmarking.md`.

**Tech Stack:** Python 3.11+(eval 스크립트·agent structlog), venv `.venv/bin/python3`. 테스트 = flat `test_*.py`.

## Global Constraints

- **정본 = `design/metrics-benchmarking.md`.** 로깅 규격(레벨·`event`·선택필드·`LOG_LEVEL` floor) = `design/logging.md`·CLAUDE.md.
- **공유 logger 필수**(`print()`/직접 logging 금지). Python = `omnihub_shared.logger`(structlog).
- **비침습**: 계측은 `AGENT_METRICS` 미설정 시 방출 0·오버헤드 무시가능. 기존 agent 테스트 무변경 통과.
- tokens/s·지연은 **머신 종속** caveat 유지(SUMMARY 주석).
- venv `.venv/bin/python3`. Greenfield.

---

## Task 1: Part 1 — eval/ tokens/s

**Files:**
- Modify: `eval/run_eval.py`(call_ollama 응답 usage 캡처 + tokens_per_sec + 결과 JSON·stdout 요약)
- Modify: `eval/run_eval_agent.py`(동형)
- Create: `eval/test_tokens_per_sec.py`(순수 계산 헬퍼 회귀 테스트)
- (수동) `eval/results*/SUMMARY.md`는 스크립트 비생성 — 재실행 후 사람이 갱신(코드 변경 아님).

**Interfaces:**
- Produces: `tokens_per_sec(usage: dict, elapsed_sec: float) -> float | None` — `usage.get("completion_tokens")`가 있고 `elapsed_sec>0`이면 `round(completion_tokens/elapsed_sec, 1)`, 아니면 `None`(graceful, usage 부재 백엔드).

- [ ] **Step 1: 실패 테스트 작성** — `eval/test_tokens_per_sec.py`

```python
"""tokens_per_sec 순수 계산 회귀 가드. 실행: python test_tokens_per_sec.py"""
import sys, pathlib
sys.path.insert(0, str(pathlib.Path(__file__).parent))
from run_eval import tokens_per_sec

def test_basic():
    assert tokens_per_sec({"completion_tokens": 100}, 2.0) == 50.0
def test_missing_usage():
    assert tokens_per_sec({}, 2.0) is None            # usage 부재 백엔드 graceful
def test_zero_elapsed():
    assert tokens_per_sec({"completion_tokens": 100}, 0.0) is None
def test_none_tokens():
    assert tokens_per_sec({"completion_tokens": None}, 2.0) is None

if __name__ == "__main__":
    test_basic(); test_missing_usage(); test_zero_elapsed(); test_none_tokens()
    print("OK — tokens_per_sec")
```

- [ ] **Step 2: 실패 확인**

Run: `cd eval && ../.venv/bin/python3 test_tokens_per_sec.py`
Expected: FAIL(`ImportError: cannot import name 'tokens_per_sec'`).

- [ ] **Step 3: 헬퍼 구현** — `eval/run_eval.py`에 추가(call_ollama 근방)

```python
def tokens_per_sec(usage: dict, elapsed_sec: float):
    """OpenAI-compat usage.completion_tokens / 벽시계 elapsed → tok/s. usage 부재·0초는 None(graceful)."""
    ct = (usage or {}).get("completion_tokens")
    if not ct or elapsed_sec <= 0:
        return None
    return round(ct / elapsed_sec, 1)
```

- [ ] **Step 4: 통과 확인**

Run: `cd eval && ../.venv/bin/python3 test_tokens_per_sec.py`
Expected: `OK — tokens_per_sec`.

- [ ] **Step 5: 결과 JSON·stdout 요약에 배선** — `eval/run_eval.py` 케이스 루프(현 `response = call_ollama(...)`·`elapsed` 계산 지점)

`response.get("usage", {})`를 캡처해 score_result에 추가:
```python
usage = response.get("usage", {}) or {}
score_result["completion_tokens"] = usage.get("completion_tokens")
score_result["prompt_tokens"] = usage.get("prompt_tokens")
score_result["tokens_per_sec"] = tokens_per_sec(usage, elapsed)
```
그리고 stdout 요약(현 `응답시간: 평균 …` 라인 근방)에 평균 tok/s 추가:
```python
tps = [r["tokens_per_sec"] for r in results if r.get("tokens_per_sec")]
if tps:
    print(f"  처리량: 평균 {sum(tps)/len(tps):.1f} tok/s")
```

- [ ] **Step 6: run_eval_agent.py 동형 적용**

`run_eval_agent.py`에도 `tokens_per_sec`(import 또는 동일 정의)·usage 캡처·요약 라인을 동형 배선. (import 재사용: `from run_eval import tokens_per_sec`.)

- [ ] **Step 7: 스모크 검증(라이브 백엔드 있으면)·구조 검증**

Run(백엔드 가용 시): `cd eval && ../.venv/bin/python3 run_eval.py --model gemma4:26b-mlx --category single_control_on --output /tmp/smoke.json && ../.venv/bin/python3 -c "import json; r=json.load(open('/tmp/smoke.json')); print('has_tps', any('tokens_per_sec' in x for x in r['results']))"`
Expected: `has_tps True`, 요약에 `처리량: 평균 … tok/s`.
백엔드 부재 시: Step 1~4 단위 통과 + `py_compile run_eval.py run_eval_agent.py`로 대체(라이브 스모크 이연 명시).

- [ ] **Step 8: 커밋**

```bash
git add eval/run_eval.py eval/run_eval_agent.py eval/test_tokens_per_sec.py
git commit -m "feat(eval): 처리량 정규화 tokens/s 벤치 메트릭 (P2a Part1)

OpenAI-compat usage.completion_tokens / elapsed 로 tok/s 산출(백엔드 이식·usage 부재 graceful).
결과 JSON·stdout 요약에 completion/prompt_tokens·tokens_per_sec 추가(run_eval·run_eval_agent).
머신 종속 caveat 유지, SUMMARY.md 는 수동 갱신. 회귀 test_tokens_per_sec.

Co-Authored-By: Claude Fable 5 <noreply@anthropic.com>"
```

---

## Task 2: Part 2 — 실 파이프라인 스테이지 계측 + 드라이버

**Files:**
- Create: `services/agent/metrics.py`(게이팅 타이밍 헬퍼)
- Modify: `services/agent/core/agent_core.py`(그래프 스테이지에 타이머 삽입)
- Create: `services/agent/test_metrics_stage.py`(헬퍼 회귀 테스트)
- Create: `tools/agent-bench/bench.py`(gRPC Chat 구동 + 로그 스테이지 집계) + `README.md`
- Modify: `services/agent/test_no_blocking_io_in_async.py`(신규 `core/*.py`·metrics.py는 글롭이 이미 커버 — FILES 무변경 확인만)

**Interfaces:**
- Consumes: 공유 logger(`omnihub_shared.logger`), agent trace(`request_id`/`correlation_id`, agent_core.py 기존).
- Produces:
  - `metrics.stage_timer(stage: str, **trace) -> ContextManager` — `AGENT_METRICS` 참일 때만 진입/이탈 시각차를 `log.debug(event="metric.stage", stage=stage, duration_ms=<int>, **trace)`로 방출. 거짓이면 no-op(오버헤드 무시가능).
  - `metrics.METRICS_ENABLED: bool` — `os.getenv("AGENT_METRICS")` truthy 판정(기동 1회 평가).
  - `tools/agent-bench/bench.py` — 대표 프롬프트를 agent gRPC Chat로 구동(`AGENT_METRICS=1`), agent 로그에서 `event=metric.stage`를 `request_id`로 묶어 스테이지별 {count·sum_ms·avg_ms·max_ms} 리포트 출력.

- [ ] **Step 1: 실패 테스트 작성** — `services/agent/test_metrics_stage.py`

```python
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
```

- [ ] **Step 2: 실패 확인**

Run: `cd services/agent && ../../.venv/bin/python3 test_metrics_stage.py`
Expected: FAIL(`ModuleNotFoundError: metrics`).

- [ ] **Step 3: 헬퍼 구현** — `services/agent/metrics.py`

```python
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
```

- [ ] **Step 4: 통과 확인**

Run: `cd services/agent && ../../.venv/bin/python3 test_metrics_stage.py`
Expected: `OK — stage_timer`.

- [ ] **Step 5: 그래프 스테이지에 타이머 삽입** — `services/agent/core/agent_core.py`

AgentCore의 LangGraph 노드/도구 실행 경로에 `with metrics.stage_timer(<stage>, request_id=rid, correlation_id=cid):`를 감싼다(기존 trace `rid`/`cid` 재사용). 최소 스테이지: `llm_node`(LLM 추론 노드), `tool_loop_round`(라운드별, `round=<n>` 추가), `tool_call`(도구 실행별, `tool=<name>` 추가). **실제 노드 경계는 현 그래프 빌더 구조에 맞춰 확정**하되, 계측은 로직을 바꾸지 않는 순수 감싸기여야 한다(반환·예외 흐름 불변 — `stage_timer`는 예외를 삼키지 않음). `import metrics` 추가.

Run: `cd services/agent && ../../.venv/bin/python3 -c "import core; import main" && echo IMPORT_OK`
Expected: `IMPORT_OK`(계측 삽입이 import·그래프 빌드 무파손).

- [ ] **Step 6: 기존 agent 테스트 무변경 통과 확인**

Run: `cd services/agent && for t in test_*.py; do ../../.venv/bin/python3 "$t" >/dev/null 2>&1 && echo "PASS $t" || echo "FAIL $t"; done`
Expected: 전건 PASS(신규 `test_metrics_stage.py` 포함) + `test_no_blocking_io_in_async.py`(metrics.py는 async 무방출·`core/*.py` 글롭 커버, 위반 0).

- [ ] **Step 7: 벤치 드라이버** — `tools/agent-bench/bench.py` + `README.md`

`tools/e2e-control` 형제로, 대표 프롬프트 세트를 agent gRPC Chat(`AGENT_METRICS=1` 컨테이너)로 순차 구동하고, agent JSON 로그(stdout/파일)에서 `event=="metric.stage"` 라인을 파싱해 `request_id`로 묶어 스테이지별 `{count, sum_ms, avg_ms, max_ms}` + 요청별 종단 지연을 리포트로 출력. 로그 소스·프롬프트 세트·실행법은 README에 문서화(e2e-control 규약 참조).

- [ ] **Step 8: 집계 단위 검증**

`bench.py`의 로그 파싱·집계 함수를 순수 함수로 두고, 샘플 로그 라인(JSON) fixture로 스테이지 집계가 맞는지 단위 검증(라이브 스택 불요). Run: `cd tools/agent-bench && ../../.venv/bin/python3 -c "..."` 또는 `test_bench_aggregate.py`. Expected: 스테이지별 count/avg/max 정확. **라이브 end-to-end(컨테이너 구동)는 스택 가용 시 스모크, 부재 시 이연 명시.**

- [ ] **Step 9: 커밋**

```bash
git add services/agent/metrics.py services/agent/test_metrics_stage.py services/agent/core/agent_core.py tools/agent-bench
git commit -m "feat(agent): 파이프라인 스테이지 타이밍 계측 + 벤치 드라이버 (P2a Part2)

AGENT_METRICS 게이팅 stage_timer(공유 logger event=metric.stage·duration_ms·trace 상관, debug).
AgentCore 그래프 스테이지(llm_node·tool_loop_round·tool_call) 순수 감싸기(로직 불변).
tools/agent-bench 드라이버가 실 agent gRPC Chat 구동→로그 request_id 집계로 스테이지 지연 분해.
검증: stage_timer 게이팅 test·기존 agent test 무변경·집계 단위·import 스모크.

Co-Authored-By: Claude Fable 5 <noreply@anthropic.com>"
```

---

## Self-Review (스펙 대조)

- **스펙 커버리지:** 설계 Part 1(tokens/s)=Task 1, Part 2(계측+드라이버)=Task 2. 비채택(Redis 게이지·/metrics·회귀게이트)은 범위 밖 명시. 갭 없음.
- **플레이스홀더:** Part 2 Step 5의 "실제 노드 경계 확정"은 그래프 구조 의존이라 구현 시 확정(스테이지 최소 목록·순수 감싸기 제약은 명시) — 이 외 플레이스홀더 없음.
- **타입/이름 일관성:** `tokens_per_sec(usage, elapsed_sec)`·`stage_timer(stage, **trace)`·`METRICS_ENABLED`·`event="metric.stage"`·`AGENT_METRICS` 전 태스크 일관.
- **비침습 검증:** 게이팅(off=no-op)·기존 테스트 무변경·순수 감싸기(예외 흐름 불변)를 Task 2에 명시.
