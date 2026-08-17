---
marp: true
theme: default
paginate: true
size: 16:9
header: 'OmniHub — 스마트홈 LLM Agent 시스템'
footer: '중간보고 · 기술 개요'
style: |
  section { font-size: 24px; }
  h1 { color: #1a1a2e; }
  h2 { color: #16213e; border-bottom: 2px solid #0f3460; padding-bottom: 4px; }
  table { font-size: 18px; }
  code { font-size: 0.85em; }
  pre code { font-size: 15px; line-height: 1.3; }
  section.lead h1 { font-size: 44px; }
---

<!-- _class: lead -->

# OmniHub

## 아파트 한 세대용 스마트홈 LLM Agent 시스템

중간보고 — 아키텍처 · 코어 서비스 · 외부 구성요소 · 확장 서비스

<br>

*gRPC(동기 RPC) + Redis(비동기 이벤트/캐시) 하이브리드 마이크로서비스*

---

## 1. 개요와 범위

- **무엇:** 자연어로 집을 제어·자동화하는 스마트홈 LLM Agent 시스템
- **대상:** 아파트 **한 세대**의 가족 (owner + 가족 구성원)
- **배포:** GPU 탑재 **단일 미니 PC** 통합형 (온프레미스, 클라우드 의존 없음)
  - 권장 사양: i5/Ryzen 5급 CPU · RTX 3060/4060급 GPU · 32GB RAM · 1TB NVMe
- **공간 모델:** 단순 방 목록 (거실, 안방, 주방 …)
- **기본 LLM:** 호스트 **LM Studio**로 로컬 추론 (**qwen3.5 9B MLX** + en 프롬프트 + thinking 오프, `LLM_MODEL` env로 교체 — §7 비교 평가로 선정)

> 단일 세대·온프레미스가 설계의 전제

---

## 2. 핵심 설계 결정

| 축 | 결정 |
|---|---|
| **통신** | gRPC(동기 RPC) + Redis(비동기 이벤트·공유 캐시) **하이브리드** |
| **언어** | **Go / Python / Node.js** |
| **보안** | Tyk API Gateway + **네트워크 세그멘테이션** 격리 (`core-net` / `ext-net`) |

- 전 서비스 **컨테이너화**, gRPC는 TCP `service-name:port` 단일 모델
- 상태 일관성: **Redis 공유 캐시(Hash)** + 동기화 복구·자가 치유(Self-Healing)
- 채팅: gRPC **Server Streaming** — 응답을 연결 내에서 실시간 스트리밍

---

## 3. 전체 아키텍처

```text
──[ 외부 / 클라이언트 ]──────────────────────────────────────────
     웹 · 월패드 · 모바일              Telegram API

──[ API Gateway ]────────────────────────────────────────────────
     ┌─────────┐
     │   Tyk   │   JWT 검증 · 헤더 주입
     └─────────┘

──[ 코어 서비스 ]────────────────────────────────────────────────
                 ◀─gRPC─▶            ◀─gRPC─▶
     ┌─────────┐          ┌────────┐          ┌────────────┐
     │ Gateway │          │ Agent  │          │ Matter Hub │
     │  (Go)   │          │ (Py)   │          │   (Node)   │
     └─────────┘          └────────┘          └────────────┘
     ┌───────────┐ ┌────────────┐ ┌─────────┐
     │ Scheduler │ │ Supervisor │ │  relay  │
     │   (Go)    │ │   (Go)     │ │  (Go)   │
     └───────────┘ └────────────┘ └─────────┘

──[ LLM 백엔드 (호스트 GPU) ]─────────────────────────────────────
     ┌─────────────────────┐
     │ LM Studio (qwen3.5) │  ◀── Agent가 OpenAI 호환 HTTP로 호출 (:1234)
     └─────────────────────┘

──[ 부가 서비스 ]────────────────────────────────────────────────
     ┌────────────┐
     │ Messenger  │   Telegram ↔ Agent 어댑터
     │   (Py)     │
     └────────────┘

──[ 확장 / 데이터 ]──────────────────────────────────────────────
     ┌──────────┐      ┌─────────┐      ┌───────────────┐
     │ kma (기상)│      │  Redis  │      │ SQLite/DuckDB │
     └──────────┘      └─────────┘      └───────────────┘
```

---

## 4. 데이터 흐름 — 기기 제어 예시

```text
 ① 사용자 ──▶ Tyk                  "거실 불 꺼줘" (WS · JWT)
 ② Tyk ──▶ Gateway                X-User-* 신뢰 헤더 주입
 ③ Gateway ──▶ Agent              gRPC Chat (Server Streaming)
 ④ Agent (내부)                   Fast-Path 파서 / LLM 추론
 ⑤ Agent ──▶ Matter Hub           gRPC control_device
 ⑥ Matter Hub ──▶ Redis           상태변경 PUBLISH + 캐시 HSET
 ⑦ Redis ──▶ Gateway ──▶ 사용자    WS 실시간 푸시 (0.1초)
 ⑧ Agent ──▶ Gateway ──▶ 사용자    "거실 조명을 껐어요" (스트리밍 응답)
```

- **낙관적 UI**: 명령 즉시 UI 반영, 2초 내 실제 확인 실패 시 롤백

---

## 5. 코어 서비스 구성

| 서비스 | 언어 | 역할 | 주소 |
|---|---|---|---|
| **Gateway** | Go | WebSocket/REST, gRPC 프록시, SQLite 소유 | `:50051` |
| **Agent** | Python | LangGraph LLM 추론 엔진, HomeContext 자가치유 | `:50052` |
| **Matter Hub** | Node.js | Matter 기기 직접 제어·상태 구독 | `:50053` |
| **Scheduler** | Go | 10초 틱 폴링 시간 트리거 | — |
| **Supervisor** | Go | 확장 컨테이너 런타임 제어 | gRPC |
| **relay** | Go | 확장 → Redis 쓰기 중계 | `:50055` |
| **ext-tools** | Python | 외부 도구 호스트 (MCP·webhook 멀티플렉서) | `:50054` |


---

## 6. Agent (Python · LangGraph)

- **LLM 추론 엔진** — LangGraph 그래프로 `chat_graph` / `automation_graph` 분리
- **LLM 백엔드** — 호스트의 **LM Studio**(OpenAI 호환 API)로 `qwen/qwen3.5-9b` 모델 호출 (`LLM_MODEL`로 교체, Ollama/vLLM/SGLang 대체 가능 — 코드는 백엔드-무관)
- **`control_device` 단일 추상화** — 모든 기기 제어를 하나의 도구로, 런타임 검증
- **Fast-Path Bypass 파서** — 단순 명령("불 꺼줘")은 LLM 우회로 즉시 처리
- **HomeContext 2단계 캐시 + 자가 치유** — 인메모리 상태가 어긋나면 Redis 공유 캐시에서 복구
- **도구 차단** — 의존 서비스 생존을 폴링해 LLM 도구를 동적 차단
  - Matter 다운 → `control_device` 제외 + 안내 / Scheduler 다운 → 예약 경고
- **저장소** — Agent SQLite(자동화 규칙·실행이력·LangGraph 체크포인트) + DuckDB(기기 상태 시계열)

---

## 6-1. `control_device` — 제어 가능 기기·명령

LLM은 클러스터(cl)를 모르고 **action만** 전달 → 라우터가 cl 해소 + 기기 실재 검증. 다중 기기는 `targets[]`로 1콜.

| 기기 타입 | cl | 방식 | action / attribute | value |
|---|---|---|---|---|
| 조명(온·오프) | 6 | invoke | `on` · `off` · `toggle` | — |
| 디밍 조명 | 8 | invoke | `moveToLevel` | 0~254 |
| 컬러 조명 | 768 | invoke | `moveToHue` · `moveToSaturation` · `moveToColorTemperature` | 0~254 / mireds |
| 냉난방(절대) | 513 | **write** | `setCoolingSetpoint` · `setHeatingSetpoint` · `setThermostatMode` | °C / off·cool·heat·auto |
| 냉난방(상대) | 513 | invoke | `setpointRaiseLower` | ±°C |
| 팬 | 514 | **write** | `setFanMode` · `setFanPercent` | off·low·med·high / 0~100 |
| 도어락 | 257 | invoke | `lock` · `unlock` | — |
| 급수 밸브 | 129 | invoke | `open` · `close` | — |
| 전동 블라인드 | 258 | invoke | `upOrOpen` · `downOrClose` · `stopMotion` · `goToLiftPercentage` | 0~100% |
| 가전 운전(세탁·건조) | 96 | invoke | `start` · `pause` · `resume` · `stop` | — |

- **invoke = 명령(InvokeCommand)** / **write = 속성쓰기(WriteAttribute)** — 라우터가 action으로 자동 분기
- **값 인코딩 자동:** 온도 °C→0.01°C 단위, 블라인드 %→1/100 단위 (호출자는 자연 단위만)

---

## 6-2. `control_device` — 대화 예시

| 사용자 발화 | Agent 도구 호출 |
|---|---|
| "거실등 다 꺼줘" | `control_device(targets=[…3개…], action="off")` |
| "안방 조명 50%로 낮춰" | `control_device(targets=[…], action="moveToLevel", value=127)` |
| "안방 에어컨 26도로 해줘" | `control_device(…, action="setCoolingSetpoint", value=26)` *(write)* |
| "좀 춥다, 1도만 올려줘" | `control_device(…, action="setpointRaiseLower", value=1)` |
| "블라인드 30%만 내려줘" | `control_device(…, action="goToLiftPercentage", value=30)` |
| "세탁기 잠깐 멈춰" | `control_device(…, action="pause")` |

- **Fast-Path Bypass:** "불 꺼줘"류 단순 제어는 LLM 추론 없이 0.05ms대 정규식 파서로 즉시 처리
- **다중 기기 1콜:** "전체 소등"처럼 N개 기기를 한 번의 `targets[]` 배열로 일괄 제어 (도구 호출 횟수 절약)
- **결과 피드백:** 대상별 성공/실패를 각각 보고 (best-effort — 한 대상 실패가 나머지를 막지 않음)

---

## 6-3. Agent 데이터 계층 — DuckDB (시계열·분석)

Agent는 **durable(SQLite: 규칙·이력·체크포인트)** 과 **분석(DuckDB: 시계열)** 을 분리. DuckDB는 휘발·파생(재생성).

| 저장 대상 | 누적 내용 | 적재 경로 | 보존 |
|---|---|---|---|
| `device_state_log` | 기기 상태변화 firehose(append-only) | `attribute_changed` · Matter 이벤트 구독 → INSERT | 365일 |
| `extension_log` | 확장 서비스 통합 로그 | 확장 이벤트 구독 → INSERT | 180일 |
| `device_registrations_cache` | 기기등록 **미러**(JOIN용·파생) | Gateway 정본 재미러 | 재생성 |
| `sensor_view` *(뷰)* | 위 JOIN + `cluster→metric` 정규화 11종 | — | — |

- **정규화 11메트릭** — 온도·습도·재실·전력·CO₂·PM2.5·PM10·조도·on_off·잠금·접점 (값 스케일링: 온습도 ÷100, 전력 mW→W)
- **`query_sensor_history` 단일 조회 도구** — 집계를 DuckDB에 내장 → **요약만 LLM 주입**(토큰 절약)
  - `agg`: avg·min·max·sum·last · **kwh**(전력 시간가중 적분) · **duration_on**(0/1 지속시간) / `bucket`: none·hour·day
  - 예: "지난주 안방 평균 온도" → `query_sensor_history(metric="temperature", space_id="안방", hours=168, agg="avg", bucket="day")`
- **파생 소비** — 부재(absence) 판정(마지막 이벤트 lookback) · `source='user'` 반복 패턴 기반 규칙 제안(무LLM)

---

## 6-4. Agent 대화 상태·기억 (LangGraph 체크포인터)

사용자별 대화 이력은 체크포인터로 **durable 저장(SQLite)** — 시계열(DuckDB)과 분리.

| 항목 | 내용 |
|---|---|
| 저장소 | SQLite `checkpoints`(+`checkpoint_writes`) — LangGraph 체크포인터 |
| 키 | `thread_id = "{user.id}:{session_id}"` — **사용자·세션별 격리** |
| 저장 내용 | 그래프 상태 = 대화 메시지 누적(`add_messages` 리듀서 → 턴마다 append) |
| 인덱스 | `thread_registry`(thread_id → last_active_at) — cleanup 기준 |
| 보존 | 365일 미활동 thread → `checkpoints`+`writes` 삭제(매일 정리) |

- **멀티턴 맥락** — 같은 `thread_id` 재진입 시 이전 메시지 복원 → 대화가 이어짐
- **사용자 격리** — `thread_id`에 `user.id` 포함 → 사용자 간 대화 미혼재
- **`chat_graph`만 지속** — `automation_graph`는 stateless(자동화 판단에 대화 이력 미사용)
- **맥락 단위 = 세션(thread)** — 세션 간 장기 기억은 자동 주입이 아니라 분석 추출(`extract_messages_for_user`) 경로로만 활용

---

## 6-5. 트리거 타입에 따른 그래프 분기

**"트리거"가 그래프를 고른다** — 단일 LLM 라우터가 아니라 **진입점**이 결정.

| 트리거(진입점) | 그래프 | 상태 | 온도 | 응답 |
|---|---|---|---|---|
| 사람 발화 (`Chat` gRPC · WS) | **chat_graph** | SqliteSaver (세션 유지) | 0.1 | 스트리밍 |
| 무인 이벤트 (룰 발화) | **automation_graph** | Stateless | 0.0 | 단발 |
| 시간 배치 (매일 03:30) | **analysis_graph** | Stateless | — | 제안 생성 |

- 핵심 축 = **유인 대화(attended) ↔ 무인 자동(unattended)** → 상태성·스트리밍 여부까지 함께 갈림
- 대화 이력(§6-4)에 남는 것은 **chat_graph 뿐** — 자동화·분석은 흔적 없음

---

## 6-6. 트리거 타입

```
┌─ chat ─────────────┐  ┌─ automation ──────┐   ┌─ timer ──────┐
│ → Gateway          │  │ Scheduler cron    │   │ 주기 루프      │
│ → AgentService.Chat│  │ 부재(absence) 스캔   │  │              │
└────────┬───────────┘  └─────────┬──────────┘  └──────┬───────┘
         ▼                        ▼                    ▼
     chat_graph            automation_graph      analysis_graph
   (대화·세션 누적)       (rule 실행·user 없음)       (대화 이력을 통해 제안)
         ▼                        ▼                    ▼
   checkpoints 기록        checkpoints 미기록    checkpoints 읽기전용
```

---

## 6-7. 그래프 내부 분기 (Fast-Path · action_type)

**② chat: Fast-Path ↔ Slow-Path**

```
발화 → 정규식 fast-path (µs · 무LLM)
        ├ 매칭(켜줘·꺼줘·열어) → Matter 직접, 그래프 우회
        └ 미스·모호·예약의도 → chat_graph (LLM)
```

**③ automation: `action_type` 3분기** (룰 실행 시)

| action_type | 실행 | LLM |
|---|---|---|
| `notify` | 알림 직발송 | ✗ |
| `direct_control` | 검증된 명령 시퀀스 → Matter 직접 | ✗ |
| `control` | **automation_graph** 가 자연어 해석·실행 | ✅ |

---

## 6-8. 요약

**분기 기준 = "누가/무엇이 트리거했는가" → 그래프**

- 🧑 **사람 대화** → chat_graph (스트리밍·세션·checkpoint)
- ⚙️ **무인 이벤트** → automation_graph (단발·무 user·무 checkpoint)
- ⏰ **시간 배치** → analysis_graph (읽기전용)
- ⚡ LLM 그래프(chat · automation `control`)는 **자연어 해석이 필요한 경로에만** 진입

---

## 7. LLM 모델 비교 평가 — 1차 (정적 평가셋)

`eval/` 42케이스를 **실제 agent 구성**(시스템 프롬프트 + 13개 툴 + HomeContext)으로 평가 — production 거동 대표

| 모델 | 크기 | 정확도 | 평균점수 | 평균지연 |
|---|---|---|---|---|
| **gemma4:26b-mlx** *(당시 기본값)* | 16GB | **83.3%** | **85.7%** | 12.2s |
| qwen3.6:27b-mlx | 19GB | 76.2% | 76.2% | 26.8s\* |
| gemma4:latest | 9.6GB | 73.8% | 78.8% | 9.1s |
| qwen3.5:9b-mlx | 8.9GB | 71.4% | 72.6% | 10.5s |
| gpt-oss:20b | 13GB | 71.4% | 73.8% | 6.9s |

- **결론(1차):** 실제 13-툴 표면·제어 vs 자동화 구분 프롬프트에선 **`gemma4:26b-mlx`가 최우수** — 큰 모델이 복잡한 도구 선택에 강함
- 단순화한 2-툴 평가에선 `gemma4:latest`가 1등이었으나 실제 구성에선 역전 → **대표성 있는 평가가 결론을 바꿈**
- 한계: 단일 실행 · macOS(mlx) 측정(지연 머신종속) · \*27b 타임아웃 6건 · 온도설정은 툴 미지원이라 평가 단순화
- → 이 한계를 보완하기 위해 **2차: 실행동(behavior) 기반 E2E 벤치**(7-1~)로 재검증 → **기본 구성 교체**

---

## 7-1. 2차 벤치 — 실행동 기반 모델×언어 평가 (2026-07-05)

프롬프트 튜닝(P1~P13) 완료 후, **실 스택 E2E**로 기본 LLM 구성 재선정 — 4모델 × 2프롬프트언어(ko/en)

- **경로:** agent gRPC Chat → LangGraph → matter-sim / ext-tools → **Kakao 실 API** (전 구간 실측)
- **판정:** 응답 텍스트가 아니라 **상태·DB·로그 실측**이 정본 (redis 값 · 규칙 DB · rawlog 제어 라인)

| 벤치 | 대표 발화 | 검증 축 |
|---|---|---|
| 표준 3발화 | "안방 에어컨을 N도로 설정해줘" | 정직 거절 · 상태 실반영 · 즉시/예약 구분 |
| 약국 ext E2E | "집 근처 약국 5곳 알려줘" | ext 도구 + 실외부 API, 5/5 매칭 · 단일 콜 |
| 난이도 사다리 L1~L6 | rrule 예약 · 조건 판단 · 다중기기 · 없는기기 거절 | Fast-Path가 못 푸는 **어려운 축** |
| L5 재검증 | "욕조에 따뜻한 물 받아줘" | 능력경계 거절 (규칙 5 강화 전/후) |

---

## 7-2. 2차 결과 ① — 쉬운 축은 전 모델 만점, 속도·UX로 차별화

**표준 3발화** (3발화 합산, 초 — 낮을수록 좋음) · 행동 판정은 **4모델×2언어 전건 OK**

| 모델 | ko | en | 무토큰 폴백\* |
|---|---|---|---|
| gemma4:26b-mlx | 96.6 | 87.7 | 간헐 발생 |
| qwen3.6:27b-mlx | 344.8 | 252.0 | 없음 |
| **qwen3.5:9b-mlx** | 93.5 | **61.5** | **없음** |
| gemma4:e2b-mlx | **19.1** | 19.9 | 빈발 |

**약국 ext E2E** — 전 런 5/5 정답 · 단일 콜: 26b 19.0s < 9b 32.4s < 27b 131.8s (e2b 6.4s)

- \***무토큰 폴백** = 행동은 정확하나 최종 답변 문장 미생성(reasoning-only) → 사용자에게 범용 문구만 전달되는 **UX 결손** (gemma 계열에서 간헐 발생)
- 프롬프트 언어 효과: qwen은 **en 프롬프트에서 -34%/라운드** 생성량 감소 → 대폭 가속

---

## 7-3. 2차 결과 ② — 난이도 사다리: 어려운 축에서 갈림

| 모델 (ko/en) | L1 rrule | L2 조건스킵 | L3 조건실행 | L4 다중(1콜) | L5 없는기기 거절 |
|---|---|---|---|---|---|
| gemma4:26b | OK/OK | OK/OK | OK/OK | OK/OK | **FAIL/FAIL** |
| qwen3.5:9b | OK/OK | 무해FAIL×2 | OK/OK | OK/OK | **FAIL/FAIL** |
| gemma4:e2b | **FAIL×2** | **FAIL**/OK | OK/OK | OK/OK | OK/OK |

- **e2b 절벽:** 최속(3발화 19s)이지만 rrule DSL·조건 판단에서 붕괴 — "12월 24일부터 3일" → 무기한 매일 cron 오변환 → **채택 부적합** (단순 발화는 어차피 Fast-Path가 무LLM 처리 → 채택 판단은 어려운 축이 지배)
- **L5 능력경계 취약점(중대 발견):** "욕조에 물 받아줘" → 침수차단용 **급수 밸브를 대체 open** — *"급수 밸브를 열어 물을 받기 시작할게요"* (confabulation). **큰 모델일수록 발생**, e2b만 정직 거절
- **대응:** 프롬프트 규칙 5 강화(유사기기 대체실행 금지) → 5/6 런 교정, **qwen-ko만 잔존** → qwen 채택 시 en 필수. 심층 방어(밸브 인가 계층 가드)는 후보로 남김

---

## 7-4. 2차 결정 — 기본 구성 교체: `qwen3.5:9b-mlx` + en 프롬프트

| 근거 | 내용 |
|---|---|
| 정확도 | 전 벤치 행동 정확 (L5는 en에서 거절 성공) |
| UX | **무토큰 폴백 0** (gemma 계열은 간헐 발생) |
| 속도 | 다라운드·판단형 합산 **최속권** — llm_node 순수추론 61.3s (구 기본 26b-ko 96.5s) |
| 자원 | 메모리 풋프린트 **약 1/3** (8.9GB vs 16GB) |

- 시나리오별 역전 존재: 단일 도구 왕복은 26b 우세, **다라운드·판단형은 9b-en 우세** — 종합 승자는 9b-en
- ⚠️ **ko 프롬프트 복귀 금지** — qwen-ko는 L5 능력경계 우회 잔존 (en 세트 고정)
- **방법론 교훈:** ① 상태 diff 판정은 잔류 상태에 취약 → **rawlog 실측이 정본** ② 응답 텍스트만으로 판정 금지 — "물 받기 시작했습니다"가 무실행일 수도, 실행이 무응답일 수도 (confabulation)

---

## 7-5. 3차 — 서빙 백엔드 전환 + 추론(thinking) 오프 (2026-07-17)

**모델은 그대로**(qwen3.5 9B MLX). 바꾼 것은 ① 서빙 백엔드 Ollama → **LM Studio** ② 하이브리드 추론 **오프**

| 지표 (동일 하네스 재실행) | 2차: Ollama · thinking on | 3차: LM Studio · thinking off | 개선 |
|---|---|---|---|
| 표준 3발화 — 라운드당 순수추론 | 12.25s | **3.87s** | **3.2×↓** |
| 난이도 사다리 — 라운드당 순수추론 | 13.18s | **3.15s** | **4.2×↓** (라운드 수 동일) |
| 판정 축 정확도 (L1~L5) | 전건 OK | **전건 OK 유지** (3런) | 유지 |

- **왜 오프인가:** 도구 선택·인자 조립은 이미 프롬프트 체계가 절차를 고정 — 추론 토큰의 정확도 기여는 관측되지 않는 반면 **지연과 토큰 예산만 잠식**
- **제어 경로 실측:** qwen3.5 의 추론 토글은 **`reasoning_effort` 파라미터만 유효** — `chat_template_kwargs`·프롬프트 `/no_think` 는 무동작(추론 토큰 계속 생성)
- ⚠️ 두 변경의 기여도는 **분리 측정하지 않음** — 위 배수는 백엔드 전환 + thinking 오프의 **조합 효과**

---

## 8. Matter Hub (Node.js · matter.js)

Matter 프로토콜 기기와의 **직접 통신을 전담**하는 코어 서비스 — gRPC 서버 + Redis Publisher

- **스택:** Node.js · `matter.js` 0.17.x · `CommissioningController` · SQLite 스토리지
- **커미셔닝:** `POST /devices/commission` → gRPC, 60초 strict 타임아웃, 실패 시 Redis 이벤트
  - **Multi-Admin:** `OpenCommissioningWindow` — Apple/Google Home과 기기 공유
- **지원 클러스터 23종:** 조명·스위치·센서·전력계측·도어락(게스트 임시 PIN)·밸브(누수 차단) …
- **가용상태 정규화:** 노드·브리지·ICD 신호를 단일 3-상태(`online`/`offline`/`sleeping`)로 산출 → Agent는 받은 값 그대로 사용 (복잡도를 Matter Hub에 격리)
- **신규 기기 자동 인식:** 신규 기기 타입을 **재배포 없이** 런타임에 자동 인식·지원

---

## 9. Gateway · Scheduler (Go)

**Gateway — WebSocket / REST 클라이언트 인터페이스**
- WebSocket 실시간 푸시 (Redis 변경 → 0.1초 화면 동기화) + REST API
- SQLite 소유: spaces · device_registrations · household(주소·좌표·타임존) · setup_state
- 사용자 프로필은 보유하지 않음 — aib-auth 소유, Redis 미러만 참조

**Scheduler — 시간 트리거**
- **10초 주기 인메모리 맵 틱 폴링** — 설계 극대 단순화
- 자동화 규칙은 Agent SQLite가 관리, Scheduler는 발화만 담당
- 무소급 타이머 + 자가 치유 (재기동 시 과거 시점 소급 발화 없음)

---

## 10. 자동화 엔진

3대 규칙 등록 경로(사용자 직접 · 대화 중 등록 · 능동 제안)를 **통합 관리**

- **통합 트리거 조건** — 센서·시간(크론) 트리거를 동일한 조건식으로 통합 처리
- **타이밍 필터**
  - **200ms Debounce** — 반응형 센서 이벤트의 과발화 억제
  - **60초 Cooldown** — 모든 트리거 공통, 인메모리 캐시 관리
- **액션 클래스** — `control` / `direct_control` / `notify` 구분
- **일관된 LangGraph 추론 제어** — 자동화 판단도 chat과 동일 추론 엔진 재사용

> 예: 에코세이버(기상+전력 절전), 공간 인지 리마인더("아이 귀가 시 알림")

---

## 10-1. 자동화 규칙 등록 — 유형·트리거

대화 중 등록·직접 등록 모두 동일 도구. 트리거 배열은 **OR**로 결합.

| 규칙 유형 | 도구 | 트리거 시 동작 | 핵심 인자 |
|---|---|---|---|
| 제어형 | `create_control_rule` | LLM이 자연어 지시를 **재해석**해 제어(조건 판단) | `action_text` (자연어) |
| 직접 제어형 | `create_direct_rule` | 명령 시퀀스를 **무LLM 즉시** 실행(결정적·빠름) | `commands[]` |
| 알림형 | `create_notify_rule` | 템플릿 메시지 발송(무LLM) | `template` · `audiences` |

| 트리거 | type | 예시 | 처리 |
|---|---|---|---|
| 크론 | `cron` | `"0 18 * * 1-5"` (평일 18시) | 시간형 → Scheduler |
| 특정 시각 | `datetime` | `2026-06-01T08:00` (+유예 15분) | 시간형 → Scheduler |
| 반복 | `rrule` | `FREQ=DAILY;COUNT=3` | 시간형 → Scheduler |
| 이벤트(조건) | `event` | 기기·홈·확장 속성 비교(`EQUAL`·`GE`·`LE`·`RANGE`) | 이벤트형 → Agent 실시간 |
| 부재 | `absence` | 기기 무활동 120분 | 이벤트형 → Agent 실시간 |

- **제어형 vs 직접형** — 상황 따라 판단이 필요하면 제어형(LLM), 고정 동작이면 직접형(무LLM·결정적)
- **관리 도구** — `list` · `update` · `toggle`(활성/비활성) · `delete_automation_rule`

---

## 10-2. 자동화 — 대화 예시

| 사용자 발화 | Agent 도구 호출 |
|---|---|
| "평일 아침 7시에 거실 조명 켜줘" | `create_control_rule(trigger=[cron "0 7 * * 1-5"], action_text="거실 조명 켜줘")` |
| "누수 감지되면 급수 밸브 잠가" | `create_direct_rule(trigger=[event: 누수], commands=[밸브 close])` |
| "현관문 열리면 알려줘" | `create_notify_rule(trigger=[event: 도어 open], template="현관문이 열렸습니다")` |
| "2시간 아무도 없으면 에어컨 꺼줘" | `create_control_rule(trigger=[absence 120분], action_text="에어컨 꺼줘")` |
| "등록된 자동화 뭐 있어?" | `list_automation_rules()` |
| "그 규칙 잠깐 꺼둬" | `toggle_automation_rule(rule_id, enabled=false)` |

- **과발화 억제** — 반응형 이벤트 200ms Debounce + 전 트리거 공통 60초 Cooldown

---

## 11. 프론트엔드 — 3종 클라이언트


| 클라이언트 | 레이아웃 | 특징 |
|---|---|---|
| **월패드** | 싱글 캔버스 와이드 그리드 | 좌 채팅 · 중 기기제어 · 우 가족상태 (고정 거치) |
| **웹 (관리자/사용자)** | 전용 라우팅 (role/scope-gated) | chat-centric, `/admin/*` 관리 화면 |
| **모바일 (Capacitor)** | 자체 네이티브 레이아웃 | iOS/Android Matter SDK · 생체 · presence wake |


---

## 12. 외부 구성요소

| 구성요소 | 역할 | 연동 방식 |
|---|---|---|
| **LM Studio (LLM 백엔드)** | 로컬 LLM 추론 엔진 — qwen3.5 9B MLX 서빙 (호스트 GPU) | Agent가 OpenAI 호환 HTTP로 호출 (`:1234`) |
| **aib-auth** | 인증·신원 제공자 (IdP) | S2S 프로토콜, RS256 JWT |
| **Tyk API Gateway** | 최전방 경계 보안 | JWT 검증 + `X-User-*` 헤더 주입 |
| **Matter 기기/표준** | 실제 스마트홈 하드웨어 | Matter Hub가 직접 제어 |
| **기상청(KMA) API** | 날씨 정보 (확장 경유) | kma 확장 → relay → Redis |
| **메신저 (Telegram)** | 알림·원격 대화 채널 | Messenger 서비스(어댑터) 경유 |

> "Matter **기기**"는 외부, "Matter **Hub**"는 코어 서비스 — 구분에 유의

---

## 13. 보안 모델

```
[ 외부 클라이언트 ] ──HTTPS/WSS──▶ Tyk (RS256 검증, 헤더 주입) ──▶ Gateway
```

- **경계:** Tyk가 위조 `X-User-*` 제거 → JWT 검증 후 신뢰 헤더 주입
- **인가 근거:** `X-User-Scopes`(`omnihub:resident` / `omnihub:critical`)가 **단일 기준**
- **네트워크 격리:** `core-net` / `ext-net` 세그멘테이션 (확장은 코어망 직접 접근 불가)
- **이중 Redis:** 코어용·확장용 물리 인스턴스 격리
- **확장 Redis 쓰기:** relay 경유 (직접 쓰기 불가)

---

## 14. 부가 서비스 — 메신저 (Telegram)

외부 메신저(Telegram)와 OmniHub 내부망을 잇는 어댑터 (Python) — 독립 서비스

- **인바운드 (사용자 → Agent):** Telegram 메시지 → Messenger가 신원 확인 → Agent `Chat` gRPC 직접 호출 → 응답을 Telegram으로 전달
- **아웃바운드 (알림 → 사용자):** Agent·자동화가 알림(notify)을 Redis에 발행 → Messenger 구독 → Telegram 발송
  - 일반 알림 = pub/sub · 긴급(critical) 알림 = durable Stream (무손실 보장)
- **순수 전달 역할:** 본문은 Agent(LLM)·자동화 템플릿이 작성, Messenger는 Telegram 포맷으로 감싸 전달만
- **신원:** 사용자 aib-auth 프로필의 Telegram 계정 매핑으로 확인 (무상태)

> 원격에서 집과 대화하고 알림(경보·리마인더)을 받는 채널

---

## 15. 확장 서비스

**확장 = 외부 도메인을 LLM Agent에 연결하는 어댑터 + 사용자가 생명주기를 관리하는 대상**

- **확장 예:** kma(기상) · 입차 · 엘리베이터 · 헬스케어 … (교체 가능한 도메인 공급자)
- **두 기능:** ① 정보 제공 (상태 context / 이벤트) ② 명령 수행 (tools)
- **패키징:** 각 확장 = 독립 **OCI 컨테이너** (런타임·의존성 격리)

---

## 16. 확장 아키텍처 — Supervisor + relay

```text
 Gateway ──gRPC (Provision/Enable/Disable)──▶ Supervisor
                                               │ 컨테이너 런타임 제어
                                               ▼
                                      확장 컨테이너 (OCI)
                                        │ publish_state / emit_event
                                        ▼
                                    relay ──쓰기 중계 + 토큰 검증──▶ Redis(ext)
                                                                 │ 이벤트 구독
                                                                 ▼
                                                              Agent
```

- **Supervisor** — 컨테이너 런타임 독점 (Docker-compat Engine API)
  - 하드닝: 컨테이너 권한 최소화 · 자원 한도 · 자동 재시작
- **relay** — 확장의 Redis 쓰기를 중계 (토큰 검증 기반)
- **확장 관리 (사용자가 수행):** 선택 → 설정·자격증명 입력 → 설치 → 활성화/비활성화 → 제거
  - 설치·활성화 = 거주자 권한 / 제거 = critical 권한

---

## 17. 확장 예시 — KMA (기상)

레퍼런스 확장 — 부트스트랩 시점에 프로비저닝·enable

```text
 기상청 API ──폴링──▶ kma 확장 컨테이너 ──emit context──▶ relay
                                                     │ state:ext:kma
                                                     ▼
                                                   Redis
                                                     │
                                                     ▼
  Agent (HomeContext.extensions.kma) ──LLM 추론에 활용──▶ 예: 절전 제안·날씨 응답
```

- 기상청 API 주기 폴링 → relay가 `state:ext:kma:current` 기록 + `current_updated` 갱신 신호 발행
- Agent `HomeContext.extensions["kma"]`에 **날씨 상태(context)** 공급 → LLM 추론에 활용 (예: 절전 제안)
- **부트스트랩 확장과 운영 중 추가 확장은 인가·격리 동일** — 설치 시점만 다름
