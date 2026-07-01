# LLM 모델 비교 평가 (agent-충실판)

> 측정: 2026-07-01 · 환경: macOS + Ollama 0.30.11 (mlx) · 데이터셋 `eval/dataset_agent.jsonl` (42케이스)
> 평가 구성: 실제 agent(core.py)의 **시스템 프롬프트 verbatim + 13개 툴 + HomeContext 렌더** 복제 (`eval/agent_fixtures.py`)
> 재현: `python eval/run_eval_agent.py --model <name> --output eval/results_agent/<name>.json`

## 종합 (정확도 내림차순)

| 모델 | 크기 | 정확도 | 평균점수 | 평균지연 | 최대 | 타임아웃 |
|---|---|---|---|---|---|---|
| **gemma4:26b-mlx** *(현 기본값)* | 16GB | **83.3%** | **85.7%** | 12.2s | 81.9s | 2 |
| qwen3.6:27b-mlx | 19GB | 76.2% | 76.2% | 26.8s | 75.0s | 6 |
| gemma4:latest | 9.6GB | 73.8% | 78.8% | 9.1s | 27.5s | 0 |
| qwen3.5:9b-mlx | 8.9GB | 71.4% | 72.6% | 10.5s | 26.1s | 0 |
| gpt-oss:20b | 13GB | 71.4% | 73.8% | 6.9s | 23.7s | 0 |

## 단순판 → 충실판 변화 (순위 역전)

| 모델 | 단순 2-툴 | 충실판 13-툴 | Δ |
|---|---|---|---|
| gemma4:26b-mlx | 81.0% | **83.3%** | +2.3 |
| qwen3.6:27b-mlx | 61.9% | 76.2% | +14.3 |
| gemma4:latest | **92.9%** | 73.8% | **−19.1** |
| qwen3.5:9b-mlx | 61.9% | 71.4% | +9.5 |
| gpt-oss:20b | 59.5% | 71.4% | +11.9 |

## 결론

- **실제 agent 구성(13툴 + 제어/자동화 구분 프롬프트)에서는 `gemma4:26b-mlx`(현 기본값)가 최우수.** 큰 모델이 복잡한 도구 선택·구분 과제에 강함.
- 단순 2-툴 평가에선 `gemma4:latest`가 1등이었으나 충실판에서 -19.1 하락 → **단순 eval은 비대표적**. CLAUDE.md의 *"gemma4:26b-mlx 종합 최우수"* 기록이 대표성 있는 평가에선 **입증**됨(앞선 상충은 단순 eval 탓).

## 차이의 원인 (충실판이 어렵게 만든 요소)

- **툴 2개 → 13개**: control_device 외에 create_*_rule 3종 등 → 모델이 즉시제어를 자동화 규칙으로 오선택하는 실전 오류 발생(예: "다 꺼줘" → create_control_rule).
- **control_device 스키마**: `targets[]` 1콜 강제(다중기기), action 어휘 on/off/moveToLevel/...
- **실제 시스템 프롬프트**: 즉시제어 vs 예약·조건 자동화 구분 지시.

## 한계

- 단일 실행(temperature>0 → 비결정적), 반복 측정 아님.
- 개발용 macOS(mlx) 측정 → 지연시간 머신 종속(타깃 미니PC와 다름).
- **온도 설정(setpoint)은 실제 `control_device` action 어휘에 없음**(ACTION_CL 미포함) → 데이터셋의 온도 케이스 4건은 `action='on'`(에어컨 켜기)으로 단순화, setpoint 평가 제외. ⚠️ agent 자체의 프롬프트(1670: "에어컨 26도로 해줘"를 control_device 예시로 사용)와 툴 능력의 불일치 — 별도 검토 권장.

## 미러 주의

`eval/agent_fixtures.py`는 `services/agent/core.py`의 수동 미러(zero-drift 아님). core.py 변경 시 동기화 필요.
