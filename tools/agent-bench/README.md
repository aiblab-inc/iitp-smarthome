# agent 파이프라인 스테이지 벤치 드라이버 (P2a Part2)

대표 프롬프트 → `AgentService.Chat`(gRPC) → (Fast-Path 미스 → LLM 그래프) 경로를 **실제 agent로**
구동하고, agent 가 방출하는 `event="metric.stage"` 로그를 `request_id`로 묶어 **스테이지별 지연을
분해**한다. "실제 agent 에서 어디가 느린가"(LLM 추론 vs 도구 실행 vs 라운드)를 개발·벤치 시 계측하는 도구다.

정본 설계 = `design/metrics-benchmarking.md`. 계측 헬퍼 = `services/agent/metrics.py`(`stage_timer`).

## 계측 스테이지 (agent_core.py 그래프)

| stage | 위치 | 부가 필드 |
|---|---|---|
| `llm_node` | `_llm_node`·`_automation_llm_node` 의 LLM `.invoke()` | — |
| `tool_loop_round` | `_action_node` 라운드(도구 실행 루프 전체) | `round=<n>` |
| `tool_call` | 각 도구 `.invoke()` (tool_loop_round 내부 중첩) | `tool=<name>` |

각 라인은 공유 logger(structlog)가 `bind_trace`로 주입한 nested `trace.{request_id, correlation_id}`를
자동 동봉하므로(X5 상관), 파서는 `trace.request_id`로 요청을 묶는다.

## 자동화 경로 무-trace (리뷰 LOW)

자동화 실행기(`run_automation_rule`, `services/agent/main.py`)는 `bind_trace`를 호출하지 않는다
(호출은 `Chat`·`GetScheduledRules`·`ListChatSessions`·`GetChatHistory` gRPC 핸들러에 한정 — `main.py`).
따라서 `_automation_llm_node`(`services/agent/core/agent_core.py`)가 방출하는 `metric.stage` 로그는
structlog contextvars 에 바인딩된 `trace.request_id`가 없다(`stage_timer` 호출부도 `request_id`를
넘기지 않는다). 이 벤치 드라이버는 gRPC `Chat`만 구동하므로 대상 유즈케이스(스테이지별 지연 분해)는
정상 동작하지만, **라이브 로그창에 자동화가 동시 발화하면 무-trace `metric.stage` 라인이 파서의
`None`(request_id 미상) 버킷에 섞일 수 있다.** 자동화 경로에 `bind_trace`를 추가하는 것은 이번
범위 밖이다.

## 게이팅

계측은 env **`AGENT_METRICS`** truthy 일 때만 방출(`log.debug`, 레벨 `debug`). 미설정 시 완전 no-op —
`stage_timer`는 예외를 삼키지 않고 반환·제어 흐름을 바꾸지 않는 순수 감싸기다(로직 무영향).
로그가 실제로 보이려면 agent 를 `AGENT_METRICS=1` **및** `LOG_LEVEL=debug`로 기동해야 한다.

## 실행

### A. 집계만 (수집된 로그 → 리포트) — 라이브 스택 불요

```bash
# agent 로그 파일/스트림에서 metric.stage 를 집계
AGENT_LOG_FILE=/path/to/agent.log ../../.venv/bin/python3 bench.py
# 또는 stdin 파이프
docker compose logs --no-log-prefix agent | ../../.venv/bin/python3 bench.py
```

### B. 라이브 end-to-end (스택 가용 시)

```bash
# 1) agent 를 계측 on 으로 기동 (compose 환경변수)
#    AGENT_METRICS=1, LOG_LEVEL=debug 를 agent 서비스에 주입 후:
docker compose up -d
docker compose --profile seed run --rm home-seed   # 커미셔닝 선행(e2e-control 규약과 동일)

# 2) 프롬프트 구동 + 집계 (BENCH_DRIVE=1 이면 Chat 을 먼저 구동)
BENCH_DRIVE=1 OMNIHUB_AGENT_GRPC=agent:50052 \
AGENT_LOG_FILE=<agent stdout 캡처 파일> ../../.venv/bin/python3 bench.py
```

`BENCH_DRIVE=1`은 `PROMPTS`(bench.py 상단, Fast-Path 미스 발화)를 순차 전송해 그래프 스테이지를
발생시킨 뒤, 로그 소스에서 해당 `metric.stage`를 집계한다. 로그 수집(stdout→파일)은 배포 환경 소관이라
`AGENT_LOG_FILE`로 경로만 주입한다.

> 라이브 스모크는 스택(agent 컨테이너 + host Ollama)이 필요하다. 부재 시 라이브는 **이연**하고,
> 파싱·집계 정확성은 `test_bench_aggregate.py`(fixture 단위검증)로 보장한다.

## 리포트

스테이지별 `{count, sum_ms, avg_ms, max_ms}` + 요청별 종단 지연(최상위 스테이지 `llm_node`+
`tool_loop_round` 합 — `tool_call`은 라운드에 중첩되므로 이중 계산 제외).

## 단위 검증

```bash
../../.venv/bin/python3 test_bench_aggregate.py    # OK — bench aggregate
```

`parse_metric_lines`·`aggregate_by_stage`·`aggregate_by_request`·`format_report`는 순수 함수라
샘플 JSON 로그 fixture 로 라이브 없이 집계 정확성을 검증한다.
