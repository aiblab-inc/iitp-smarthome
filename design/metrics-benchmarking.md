# 개발·벤치마킹 메트릭 (P2a)

> **성격:** architect 구조분석의 P2a("경량 메트릭") 재프레이밍. **1차 소비자 = 개발·벤치마킹**(운영 상시 관측·프로덕션 SRE 대시보드 아님). 따라서 `/metrics` 엔드포인트·상시 Redis 게이지·능동 알람이 **아니라**, 기존 `eval/` 벤치 하네스와 공유 logger를 확장해 (1) LLM **처리량 정규화(tokens/s)** (2) 실 agent 파이프라인 **스테이지별 지연**을 측정한다. 정본 로깅 규격 = `design/logging.md`·CLAUDE.md 로깅 규격, 벤치 하네스 = `eval/README.md`.

## 요지·범위

기존 `eval/`(`run_eval.py` 일반 NLU·`run_eval_agent.py` agent NLU)은 이미 **정확도 + 종단 지연(elapsed_sec, 평균/최대) + 타임아웃**을 모델별로 측정하고 `results*/SUMMARY.md`에 표로 남긴다. P2a는 이 하네스의 **두 갭**만 메운다:

1. **처리량 정규화(tokens/s)** — 현재 벽시계 `elapsed_sec`만 있어 프롬프트 길이에 민감. 토큰 정규화로 공정 비교.
2. **실 파이프라인 스테이지 계측** — 현 하네스는 ollama 직접 호출(합성). 실제 `services/agent` 그래프에서 "어디가 느린가"는 미측정.

**비채택(의도):**
- **상시 Redis 게이지** — Redis는 제어망 SPOF(`design/redis-degradation.md`). 관측을 SPOF에 종속시키면 장애 시 가시성 상실 + SPOF 부하 가중 → 부적절.
- **`/metrics` 엔드포인트(Prometheus)** — 단일 세대 가전에 상시 스크레이프 스택은 과잉. dev 소비자엔 불요.
- **회귀 게이트·이력(CI baseline 비교)** — 이번 범위 밖(사용자 결정). 시점별 JSON 유지.

## Part 1 — eval/ tokens/s (이식성)

**메커니즘:** `call_ollama`가 쓰는 **OpenAI-compat `/v1/chat/completions`** 응답의 `usage.completion_tokens`(+`prompt_tokens`)를 캡처한다. ollama 네이티브 `eval_duration`에 묶지 않아 **모든 OpenAI-compat 백엔드에 이식**된다.

- `tokens_per_sec = usage.completion_tokens / elapsed_sec` (기존 측정 `elapsed_sec` 재사용).
- 케이스 결과 JSON에 `completion_tokens`·`prompt_tokens`·`tokens_per_sec` 필드 추가.
- `SUMMARY.md` 표에 `평균 tok/s`(+ 필요 시 평균 completion_tokens) 열 추가. 표 헤더 현행 = `모델 | 크기 | 정확도 | 평균점수 | 평균지연 | 최대지연 | 타임아웃`.
- 적용 대상 = `run_eval.py` + `run_eval_agent.py` 양쪽(동형).
- **caveat 유지:** tokens/s도 지연과 동일하게 **머신 종속**(dev macOS/mlx 측정) — SUMMARY 주석에 명시.

**검증:** 한 모델 재실행 → 결과 JSON에 tokens/s 존재·`completion_tokens/elapsed`와 일치, SUMMARY 표 열 렌더. `usage` 부재 백엔드는 graceful(tokens/s=null, 크래시 금지).

## Part 2 — 실 파이프라인 스테이지 계측 (구조화-로그 타이밍)

**메커니즘 = A(구조화-로그 메트릭 이벤트).** 실제 agent 그래프 스테이지를 타이머로 감싸 **공유 logger(structlog)**로 방출한다 — 비-Redis·기존 로그 스트림 재사용·trace 상관. (agent엔 이미 X5 trace `request_id`/`correlation_id`가 있어 이벤트를 요청 단위로 묶을 수 있다.)

**타이밍 이벤트 스키마(로깅 규격 정합):**
- `event="metric.stage"` (`<도메인>.<동사>` 규약 — 여기선 metric 도메인) + 선택 필드 `stage=<이름>`·`duration_ms`(정수) + 기존 trace 필드(`request_id`·`correlation_id`). 레벨 = `debug`(중요도 아닌 계측이므로 floor로 제어).

**계측 스테이지(agent 그래프):**
- `llm_node` — LLM 추론 노드 1회.
- `tool_loop_round` — tool-loop 라운드별(round index 포함).
- `tool_call` — 도구 호출별(`tool=control_device|ext_tool|query_*`), ext-tool gRPC·DB 쿼리 포함.
- `self_heal` — HomeContext self-heal 읽기(gRPC/Redis fallback).
- (LangGraph 노드 경계 = agent_core.py 그래프 빌더. 실제 스테이지 목록은 구현 시 그래프 노드에 맞춰 확정.)

**게이팅:** 평시 로그 노이즈·오버헤드 방지 위해 **env 플래그 `AGENT_METRICS`(기본 off)에서만 방출**. 벤치 실행 시 `AGENT_METRICS=1`로 켠다. (LOG_LEVEL=debug 재사용도 가능하나, 계측만 선택적으로 켜려면 전용 플래그가 명확 — 결정: 전용 `AGENT_METRICS`.)

**드라이버·집계:** 대표 프롬프트를 **실제 agent gRPC Chat로 구동**(`tools/e2e-control` 하네스 형제 스크립트, `AGENT_METRICS=1`)하고, agent JSON 로그에서 `event=metric.stage`를 `request_id`로 묶어 **스테이지별 지연 분해 리포트**(합계·평균·최대·라운드 수)로 집계. 산출 = `eval/`(또는 `tools/`) 하위 벤치 리포트.

**검증:** `AGENT_METRICS=1`로 대표 chat 1건 구동 → 로그에 스테이지 이벤트 방출·`request_id` 상관 확인 + 드라이버 집계 리포트가 스테이지 분해 출력. `AGENT_METRICS` 미설정 시 이벤트 0(오버헤드·노이즈 없음). 기존 agent 테스트(계측은 debug/gated라 로직 무영향) 무변경 통과.

## 실행 순서

1. **Part 1**(eval tokens/s) — 소·자기완결(eval/만). 먼저.
2. **Part 2**(파이프라인 계측 + 드라이버) — 중~대. 방금 리팩터한 `core/agent_core.py` 그래프에 계측 삽입 + 신규 드라이버. Part 1 후 별도 태스크.

## 정본 포인터

- 로깅 규격(레벨·`event`·선택 필드·`LOG_LEVEL` floor) = `design/logging.md`·CLAUDE.md.
- Redis SPOF·비-Redis 관측 근거 = `design/redis-degradation.md`.
- 벤치 하네스·데이터셋·SUMMARY = `eval/README.md`·`eval/results*/`.
