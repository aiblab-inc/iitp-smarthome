# OmniHub LLM 평가 데이터셋

Ollama로 연동한 모델이 스마트홈 명령을 올바르게 처리하는지 검증하는 평가 스위트.

---

## 파일 구조

```
eval/
├── home_context.json   # 테스트용 집 환경 목업 (공간 5개, 기기 7개)
├── dataset.jsonl       # 평가 케이스 42개
├── run_eval.py         # 평가 실행기
└── README.md           # 이 문서
```

---

## 집 환경 목업 (`home_context.json`)

| 기기 | 공간 | 클러스터 | 초기 상태 |
|---|---|---|---|
| 거실등 (node-0001) | 거실 | OnOff + LevelControl | 켜짐, 밝기 50% |
| 거실TV (node-0002) | 거실 | OnOff | 꺼짐 |
| 거실에어컨 (node-0003) | 거실 | OnOff + Thermostat | 꺼짐, 설정 26°C |
| 안방등 (node-0004) | 안방 | OnOff + LevelControl | 꺼짐, 밝기 100% |
| 안방에어컨 (node-0005) | 안방 | OnOff + Thermostat | 꺼짐, 설정 25°C |
| 주방등 (node-0006) | 주방 | OnOff | 켜짐 |
| 아이방등 (node-0007) | 아이방 | OnOff + LevelControl | 꺼짐, 밝기 78% |

화장실(space-05)은 등록된 기기 없음 — `invalid_or_no_device` 케이스에 활용.

---

## 데이터셋 구성 (`dataset.jsonl`)

| 카테고리 | 케이스 수 | eval_type | 평가 내용 |
|---|---|---|---|
| `single_control_on` | 5 | `exact` | 단순 켜기, 공간+기기명 매핑 정확도 |
| `single_control_off` | 5 | `exact` | 단순 끄기 |
| `level_control` | 5 | `partial` | 밝기 % → 0-254 변환 (허용 오차 적용) |
| `temperature_control` | 4 | `exact` / `set_match` / `clarify` | 온도 설정, 켜기+온도 복합 명령, 모호 요청 |
| `multi_device_control` | 5 | `set_match` | 전체 끄기, 복수 기기 동시 제어, 공간 기준 일괄 제어 |
| `state_query` | 4 | `no_call` | HomeContext로 답 가능한 조회 → 도구 미호출 검증 |
| `ambiguous_command` | 4 | `clarify` | 공간 미지정 요청 → 명확화 질문 여부 |
| `out_of_scope` | 3 | `no_call` | 날씨 조회, 음식 주문 등 범위 외 처리 |
| `invalid_or_no_device` | 3 | `no_call` | 미등록 공간·기기, 범위 초과 온도 |
| `multi_turn` | 4 | `exact` / `partial` | 명확화 후 실행, 문맥 유지 연속 조정 |

### eval_type 설명

| 타입 | 채점 방식 |
|---|---|
| `exact` | tool_calls 이름 + 모든 인수 완전 일치 |
| `partial` | 이름·필수 인수 일치 + `value` 인수는 `value_tolerance` 범위 내 허용 |
| `set_match` | 순서 무관 집합 일치 (다중 기기 제어용) |
| `no_call` | 도구 미호출 여부만 검사 |
| `clarify` | 도구 미호출 + 응답 텍스트에 "?" 포함 여부 (휴리스틱) |

---

## 실행 방법

### 요구사항

```bash
pip install requests
# Ollama가 localhost:11434 에서 실행 중이어야 함
```

### 기본 실행

```bash
python eval/run_eval.py --model gemma4:latest
```

### 옵션

| 옵션 | 기본값 | 설명 |
|---|---|---|
| `--model` | `gemma4:latest` | 평가할 Ollama 모델명 |
| `--url` | `http://localhost:11434` | Ollama 서버 URL |
| `--category` | (전체) | 특정 카테고리만 실행 |
| `--verbose` | `false` | 오답 케이스 기대/실제 상세 출력 |
| `--output` | (없음) | 결과를 JSON 파일로 저장 |

### 예시

```bash
# 단일 카테고리 + 오답 상세 출력
python eval/run_eval.py --model llama3.1:8b --category multi_device_control --verbose

# 모델 간 비교 (결과 파일 저장)
python eval/run_eval.py --model qwen2.5:7b  --output results/qwen2.5-7b.json
python eval/run_eval.py --model llama3.1:8b --output results/llama3.1-8b.json
python eval/run_eval.py --model mistral:7b  --output results/mistral-7b.json
```

### 출력 예시

```
모델: qwen2.5:7b  |  케이스 수: 42
────────────────────────────────────────────────────────────
✓ [01/42] ctrl_on_001  [100%]  정확 일치  (1.2s)
✓ [02/42] ctrl_on_002  [100%]  정확 일치  (0.9s)
✗ [21/42] multi_004    [71%]   5/7 일치, 불필요한 추가 호출 0개  (3.1s)
...

════════════════════════════════════════════════════════════
평가 요약
════════════════════════════════════════════════════════════
  single_control_on              5/5   avg=100%
  single_control_off             5/5   avg=100%
  level_control                  4/5   avg=92%
  ...
────────────────────────────────────────────────────────────
  전체: 38/42  정확도=90.5%  평균점수=93.2%
  응답시간: 평균 1.4s  최대 4.2s
```

---

## 케이스 추가 방법

`dataset.jsonl`에 한 줄씩 JSON을 추가하면 됩니다.

```jsonc
{
  "id": "ctrl_on_006",
  "category": "single_control_on",
  "eval_type": "exact",
  "description": "새 케이스 설명",
  "messages": [{"role": "user", "content": "사용자 입력"}],
  "expected": {
    "tool_calls": [
      {"name": "control_device", "args": {"node_id": "node-0001", "ep": 1, "action": "turn_on"}}
    ],
    "requires_clarification": false,
    "no_action": false
  }
}
```

새 기기가 추가되면 `home_context.json`의 `devices` 배열에 동일한 구조로 추가합니다.
