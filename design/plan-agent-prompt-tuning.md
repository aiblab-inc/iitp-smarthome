# plan — Agent 프롬프트 성능 튜닝 제안 (초안, 미확정)

> 상태: **제안 문서** — DESIGN.md 미반영. 항목별 확정 후 코드 반영.
> 대상 모델: `gemma4:26b-mlx` (로컬 Ollama/MLX, `LLM_MODEL` 오버라이드 가능)
> ⚠️ 위 "대상 모델"은 **P1~P11 작성 당시(2026-07-04)** 기준이다. 현행 기본 구성은 P12(모델 교체, 2026-07-05) → P14(서빙 백엔드 교체·thinking 오프, 2026-07-17)로 갱신됐다 — 정본 = CLAUDE.md 확정 규격 + 본 문서 §P14.
> 측정 훅: `metrics.stage_timer("llm_node")` 이미 존재 (`services/agent/metrics.py`, `design/metrics-benchmarking.md`) — 각 항목 적용 전/후 p50·p95 비교 가능.
> 각 항목의 개선 프롬프트는 **한국어(KR)·영어(EN) 병기** — 로컬 sLLM 은 영문 지시 + "한국어로 답하라" 조합이 더 안정적인 경우가 많아, 두 버전을 그대로 A/B 벤치 소재로 사용한다(→ P12).

## 요약표

| # | 우선 | 항목 | 기대 효과 | 위치 |
|---|------|------|-----------|------|
| P1 | ✅ 적용(2026-07-05) | chat 시스템 프롬프트 정적/동적 분리(캐시 정렬) | **지연↓↓** (prefix KV-cache 재사용) | `services/agent/core/agent_core.py:643-670` |
| P2 | ✅ 적용(2026-07-05) | 멀티라운드 내 HomeContext·제안 스냅샷 고정 | 지연↓ + 라운드 간 일관성↑ | `agent_core.py:660,676-693` |
| P3 | ✅ 적용(2026-07-05) | automation 프롬프트 — 조건판단 허용·다중기기 1콜 규칙 추가 | **정확도↑** (조건룰 오실행·라운드 폭주 방지) | `agent_core.py:611-619` |
| P4 | ✅ 적용(2026-07-05) | automation 트리거 컨텍스트 미주입 | 정확도↑ (이벤트형 룰) | `services/agent/main.py:729` |
| P5 | ✅ 적용(2026-07-05) | "위 HomeContext" 참조 방향 오류 | 정확도↑ (소형 모델 참조 혼란 제거) | `agent_core.py:651` |
| P6 | ✅ 적용(2026-07-05) | 시스템 프롬프트 구조화 + rrule 세부 이관 | 정확도↑·토큰↓ | `agent_core.py:646-656` |
| P7 | ✅ 적용(2026-07-05) | AnalysisGraph — 제안 상한·DSL-표현가능 trigger·이력 감량 | 정확도↑·토큰↓ | `services/agent/core/analysis.py:58-84` |
| P8 | ✅ 적용(2026-07-05) | HomeContext 기기 속성 화이트리스트 | 토큰↓·주의 희석 방지 | `services/agent/core/home_context.py:541-565` |
| P9 | ✅ 적용(2026-07-05) | 가족 프로필 — 발설 금지 지시 + "극비" 헤더 조정 | 안전성↑·토큰↓ | `home_context.py:502-521` |
| P10 | ✅ 적용(2026-07-05) | ext 도구 인자 description 무의미 | 도구콜 정확도↑ | `agent_core.py:149-155` |
| P11 | ✅ 적용(2026-07-05) | ext 결과 절단이 JSON 파손 | 파싱 안정성↑ | `agent_core.py:92-98` |
| P12 | ✅ 인프라+1차 A/B(2026-07-05) | KR/EN 프롬프트 A/B 벤치 (`LLM_PROMPT_LANG`) | 모델별 최적 언어 확정 | `core/prompts.py` |
| P13 | ✅ 적용(2026-07-05) | 코어 도구 description 영문 단일화(한국어 예시 병기) | 도구콜 정확도↑ | `agent_core.py` @tool 13종 |
| P14 | ✅ 적용(2026-07-17) | 서빙 백엔드 Ollama→LM Studio + 하이브리드 thinking 오프(`LLM_REASONING_EFFORT`) | **지연↓↓** (라운드 평균 3~4×) | `agent_core.py`·`analysis.py`·compose |

---

## P1. chat 시스템 프롬프트 — 정적 앞·동적 뒤로 재배열 (KV-cache 정렬)

> **✅ 적용 완료(2026-07-05)** — `_llm_node` 재배열 + 시각 분 단위 절단. 재배열로 "위 HomeContext" 참조가 확정 오류가 되므로 해당 1단어만 "아래"로 정정(P5 본체는 미적용). 검증 = 단위테스트 14종 전부 통과 + 프롬프트 조립 스모크(스냅샷 사용·정적/동적 순서·라운드 간 바이트 불변·레거시 폴백).

**위치:** `services/agent/core/agent_core.py:643-670` (`AgentCore._llm_node`)

**문제:** 현재 프롬프트는 `역할 → 제어규칙 → {user_line} → {현재 시각(마이크로초 ISO)} → {HomeContext} → 능력경계 → 도구제약` 순서다. 마이크로초 단위 타임스탬프와 사용자 라인이 **정적 지시문 중간**에 끼어 있어, 매 라운드·매 턴 프롬프트 앞부분이 달라진다. llama.cpp/Ollama·MLX 계열 서버의 prefix KV-cache 는 앞에서부터 일치하는 구간만 재사용하므로, 26B 모델에서 매 도구 라운드마다 수천 토큰 prefill 을 전부 재계산한다. **프롬프트 내용 변경 없이 배치만 바꿔도 tool-loop 라운드(최대 5회)의 지연이 크게 준다.**

**개선:** ① 변하지 않는 지시문 전체를 앞으로, 변하는 것(사용자·시각·HomeContext·가용성 경고·제안)을 맨 뒤로. ② `datetime.now(LOCAL_TZ).isoformat()` → 분 단위 절단(`.strftime("%Y-%m-%dT%H:%M%z")`) — 같은 턴의 라운드 간 캐시 유지.

**개선 프롬프트 골격 (KR):**

```text
[정적 — 라운드/턴 간 불변, 캐시 재사용 구간]
당신은 아파트 세대 내부의 스마트홈 LLM 제어 에이전트 OmniHub입니다. … (규칙 1~6, §P6 구조 참조)

[동적 — 이 아래만 매 턴 갱신]
## 현재 상황
- 현재 대화 사용자: {name} (ID: {id}, 권한: {scope})
- 현재 시각: {YYYY-MM-DDTHH:MM+09:00}
## 집안 실시간 현황 (HomeContext)
{home_ctx}
{health_notes}
{suggestions}
```

**개선 프롬프트 골격 (EN):**

```text
[Static — identical across rounds/turns, KV-cache reusable]
You are OmniHub, the smart-home LLM control agent for a single apartment household. … (rules 1–6, see §P6)

[Dynamic — only the section below changes per turn]
## Current situation
- Current user: {name} (ID: {id}, privilege: {scope})
- Current time: {YYYY-MM-DDTHH:MM+09:00}
## Live home state (HomeContext)
{home_ctx}
{health_notes}
{suggestions}
```

---

## P2. 멀티라운드 내 HomeContext·제안 스냅샷 고정

> **✅ 적용 완료(2026-07-05)** — `ChatState.home`·`ChatState.suggestions` 필드 추가, 제안 조회는 `AgentCore.build_suggestions_note()`로 추출해 Chat RPC 진입 시 1회(`asyncio.to_thread`) 스냅샷 주입(`main.py` astream_events 입력). `_llm_node` 는 스냅샷 사용, 미주입(레거시·구 체크포인트) 시 라이브 폴백. `design/svc-agent.md` ChatState 스케치 동기화.

**위치:** `agent_core.py:660` (`self.home.get_prompt_context()` 라운드마다 호출), `agent_core.py:676-693` (pending_suggestions SQLite 라운드마다 조회)

**문제:** chat 그래프는 한 사용자 턴 안에서 llm→action→llm 루프를 최대 5회 돈다. 매 `_llm_node` 진입 시 HomeContext 재직렬화 + SQLite 재조회를 수행해 ① 라운드 간 프롬프트가 미세하게 흔들려 P1 캐시 정렬을 무효화하고 ② 도구 실행 도중 상태가 바뀌면 모델이 보는 세계와 도구 결과가 어긋난다. automation 그래프는 이미 트리거 시점 스냅샷 고정(§220, `AutomationState.home`)을 쓴다 — chat 만 불일치.

**개선:** `ChatState` 에 `home: str` 필드를 추가하고 `Chat()` RPC 진입 시 1회 스냅샷 → 라운드 간 재사용(automation 과 동일 패턴). 제안 조회도 턴당 1회. 프롬프트 문안 변경 없음(구조 변경).

---

## P3. automation 시스템 프롬프트 — 조건 판단 허용 + 다중기기 1콜 규칙

> **✅ 적용 완료(2026-07-05, KR 버전)** — 정적/동적 배치·시각 분 단위 절단도 P1 과 동일하게 정렬. 검증 = 조립 스모크 + 단위 14종 + **라이브 자동화 E2E**(합성 TriggerFiredEvent 2건: 실행형 룰 setpoint 2700→2600 sim 반영, 조건형 룰 "조건 미충족으로 실행하지 않음: 21.79°C < 35°C" 형식 준수·무제어).

**위치:** `agent_core.py:611-619` (`_automation_llm_node`)

**문제:** 현행 프롬프트는 "불필요한 대화 없이 `control_device` 도구를 즉시 사용하세요"라고 지시한다. 그러나 control 룰의 존재 이유가 **조건 판단·환경 대응**('추우면 보일러 켜기' — `create_control_rule` 설명 `agent_core.py:898-899` 참조)이다. 즉시-control_device 지시는 ① 조건 검증(HomeContext 확인·`query_sensor_history`)을 건너뛰고 무조건 실행하게 유도하고 ② chat 프롬프트에만 있는 "다중 기기 = 단일 콜" 규칙이 없어 '모든 조명 끄기'류 액션이 기기별 호출로 쪼개져 5라운드 캡에 걸릴 수 있다.

**현행 (`agent_core.py:611-619`):**

```text
당신은 스마트홈 자동화 실행 에이전트입니다.
주어진 자동화 액션 명령을 즉각적이고 정확하게 실행하세요.
불필요한 대화 없이 `control_device` 도구를 즉시 사용하세요.
…
[제약 사항] 최대 도구 호출 횟수는 5회입니다.
```

**개선 (KR):**

```text
당신은 스마트홈 자동화 실행 에이전트입니다. 사람의 개입 없이 자동 실행 중이므로 되묻지 말고 즉시 판단·실행하세요.

실행 절차:
1. 액션 명령에 조건이 포함되어 있으면(예: "추우면", "아무도 없으면") 아래 HomeContext 로 먼저 조건을 판정하세요. 현재 상태로 판정 불가한 이력·통계 조건만 `query_sensor_history` 를 사용하세요.
2. 조건 충족 시: 기기 제어는 `control_device` 1회 호출로 실행하세요. 같은 동작의 여러 기기는 반드시 하나의 targets 배열에 모아 단 1회 호출합니다(기기별로 쪼개지 마세요).
3. 조건 미충족 시: 아무 기기도 제어하지 말고 "조건 미충족으로 실행하지 않음: <이유>" 형식으로만 답하세요.
4. 실행 후 결과(성공/실패 기기)를 한 문장으로 요약하세요.

[제약] 최대 도구 호출 횟수는 5회입니다. 동일 인자 재호출은 금지됩니다.
```

**개선 (EN):**

```text
You are a smart-home automation execution agent. You run unattended — never ask questions; decide and act immediately.

Execution procedure:
1. If the action command contains a condition (e.g. "if it's cold", "if nobody is home"), first evaluate it against the HomeContext below. Use `query_sensor_history` only for history/statistics conditions that the current state cannot answer.
2. If the condition holds: execute device control with a single `control_device` call. When multiple devices share the same action, you MUST put all of them into one `targets` array and call exactly once (never split per device).
3. If the condition does not hold: control nothing and reply only in the form "Skipped, condition not met: <reason>".
4. After execution, summarize the outcome (succeeded/failed devices) in one sentence.

[Constraints] At most 5 tool-call rounds. Never repeat a call with identical arguments.
```

> 참고: 3번의 고정 응답 형식은 `run_automation_rule`(`main.py:738-740`)이 반환하는 `detail` 을 실행 이력에서 "스킵"으로 판별 가능하게 해 준다(현행은 success/failed 이분법).

---

## P4. automation 트리거 컨텍스트 미주입

> **✅ 적용 완료(2026-07-05)** — 룰 이름 + trigger payload(JSON) 를 HumanMessage 에 동봉(직렬화 불가 payload 는 방어적 생략). 라이브 자동화 E2E 로 경로 검증(P3 항목 참조).

**위치:** `services/agent/main.py:729` (`run_automation_rule` 의 HumanMessage)

**문제:** `AutomationState.trigger` 로 트리거 dict 를 운반하지만(`main.py:732`) **LLM 메시지에는 넣지 않는다**. 이벤트형 룰에서 모델은 무엇이 왜 발화했는지 모른 채 action_text 만 본다 — "문 열리면 현관등 켜기"에서 어떤 문이 열렸는지 payload 가 있어야 정확한 대상 선택·조건 판정이 된다.

**현행 (`main.py:729`):**

```python
"messages": [HumanMessage(content=f"다음 자동화 명령을 즉각 실행하세요: {rule['action']}")],
```

**개선 (KR):**

```python
content = (
    f"자동화 규칙 '{rule['name']}' 이(가) 트리거되었습니다.\n"
    f"트리거 정보: {json.dumps(trigger, ensure_ascii=False)}\n"
    f"실행할 액션: {rule['action']}"
)
```

**개선 (EN):**

```python
content = (
    f"Automation rule '{rule['name']}' has fired.\n"
    f"Trigger payload: {json.dumps(trigger, ensure_ascii=False)}\n"
    f"Action to execute: {rule['action']}"
)
```

---

## P5. "위 HomeContext" 참조 방향 오류

> **✅ 적용 완료(2026-07-05)** — 단어 정정은 P1 커밋에서, 문장 개선("도구 호출 없이 그대로 사용")은 P6 규칙 4에 흡수.

**위치:** `agent_core.py:651`

**문제:** "실외 날씨 등 연동 서비스 정보는 **위** HomeContext 에 이미 포함되어 있으니"라고 지시하지만, HomeContext 는 프롬프트에서 이 문장보다 **아래**(`agent_core.py:659-660`)에 나온다. 소형 모델은 이런 지시-참조 불일치에 취약하다(존재하지 않는 '위' 섹션을 찾다 도구를 불필요 호출하거나 날씨 확답 회피).

**개선 (KR):** `…실외 날씨 등 연동 서비스 정보는 아래 [집안 실시간 현황] 섹션에 이미 포함되어 있으니 도구 호출 없이 그대로 인용하세요.`

**개선 (EN):** `…External information from integrated services (e.g. outdoor weather) is already included in the [Live home state] section below — quote it directly without any tool call.`

> P1 재배열 적용 시 HomeContext 가 항상 맨 뒤로 가므로 "아래"가 일관되게 참이 된다.

---

## P6. chat 시스템 프롬프트 구조화 + rrule 세부의 도구 설명 이관

> **✅ 적용 완료(2026-07-05, KR 버전) — 이관 방식 1건 계획 수정**: rrule/DSL 상세를 3개 도구 docstring 으로 옮기면 도구 스키마에 3중복(토큰 역효과) + docstring 리터럴 제약으로 공유 조립 불가 → **정적 시스템 프롬프트 규칙 3에 압축 상주**로 변경(캐시 재사용 구간이라 라운드당 비용 무시 가능). docstring 의 죽은 참조("위 공통 설명" — LLM 비가시 코드 주석)를 [규칙 3] 참조로 정정.
>
> **라이브 검증이 잡은 부속 회귀와 근본 수정**: 프롬프트 예시를 리터럴 `\n` 표기로 바꾸자 모델이 JSON 인자에서 이중 이스케이프(`\\n`)를 방출 → 등록은 통과하나 scheduler `StrToRRule` 이 "wrong format" 으로 조용히 스킵(영구 미발화, 라이브 실측). 수정 = **등록 경계 정규화**(`_validate_trigger_events` 가 리터럴 `\n`→실개행 교정 후 저장) + `_validate_rrule_str` 을 행두 실개행 `RRULE:` 요구로 강화 + 회귀 케이스 추가(`test_rrule_validation.py`). 검증 = e2e-control 6/6 + 예약 발화 2종(cron `0 7 * * *` 등록·즉시제어 없음 / rrule 정규화 저장 → scheduler "Registered rrule trigger" 확인).

**위치:** `agent_core.py:646-656`

**문제:** 즉시제어/예약 구분(646-649), 다중기기 1콜(650), 도구 선택(652-655), rrule 포맷(656)이 굵은 표기가 섞인 장문 run-on 문단이다. 26B 급 모델은 짧은 번호 규칙 + 섹션 헤더에서 지시 준수율이 더 높다. 특히 656행의 rrule DTSTART/TZID 세부 문법은 **`create_*_rule` 을 호출할 때만** 필요한 정보인데 시스템 프롬프트에 상주해 토큰을 상시 점유한다(트리거 DSL 예시는 이미 도구 docstring 공통 주석 `agent_core.py:886-894` 에 존재 — 중복).

**개선:** rrule 문법 상세는 `create_control_rule`/`create_notify_rule`/`create_direct_rule` docstring 의 trigger_events 인수 설명으로 이관하고, 시스템 프롬프트에는 판단 규칙만 남긴다.

**개선 프롬프트 (KR) — 정적 지시부 전문:**

```text
당신은 아파트 세대 내부의 스마트홈 LLM 제어 에이전트 OmniHub입니다.

## 규칙 1 — 즉시 제어 vs 자동화 등록 (가장 먼저 판단)
요청에 시점·주기·조건 표현이 하나라도 있으면 "지금 실행"이 아니라 "미래 규칙 등록"입니다.
- 시점·주기: "매일/매주/평일", "아침 7시에", "30분 후에" → create_*_rule (시간형 트리거)
- 조건: "~하면/될 때/감지되면", "집에 오면", "아무도 없으면" → create_*_rule (이벤트형 트리거)
- 아무 표현도 없으면 → control_device 로 즉시 제어
- 대조: "거실등 켜줘"=지금(control_device) ↔ "매일 아침 7시에 거실등 켜줘"=예약(create_control_rule). 예약 요청에 지금 켜지 마세요.

## 규칙 2 — 다중 기기는 단 1회 호출
같은 동작의 여러 기기는 전부 하나의 targets 배열에 모아 control_device 를 1회만 호출합니다.
"전체/모든/싹 다"도 대상 전부를 한 배열로. 미지원 기기(예: 'off'에 도어락)는 targets 에서 빼고 사유를 답변에 포함.

## 규칙 3 — 자동화 규칙 도구 선택
- 조건 판단·환경 대응 제어 → create_control_rule (action_text 자연어)
- 알림 발송 → create_notify_rule (template·severity·audience)
- 결정론적 명령 시퀀스 → create_direct_rule (commands)
시각은 현지 시각(타임존: {tz})으로. 트리거 DSL·rrule 형식은 각 도구 설명을 따르세요.

## 규칙 4 — 센서 이력·통계
평균·최대·전력량 등 이력이 필요하면 query_sensor_history. 현재 상태·날씨는 아래 HomeContext 를 그대로 사용(도구 호출 금지).

## 규칙 5 — 능력 경계
바인딩된 도구가 능력의 전부입니다. 없는 기능·사용 흐름을 지어내지 마세요.
- 새 기기 추가(커미셔닝)는 채팅 불가 — 모바일 앱 안내.
- assign_device 는 '할당 대기' 목록의 기기에 이름·공간을 배정할 뿐, 새 기기를 추가하지 않습니다.
- HomeContext 에 없는 기기 제어는 거절하세요.

## 규칙 6 — 도구 사용 제약
동일 도구·동일 인자 재시도 금지. 에러 시 사유를 사용자에게 설명. 최대 도구 호출 5회.
```

**개선 프롬프트 (EN) — 정적 지시부 전문:**

```text
You are OmniHub, the smart-home LLM control agent for a single apartment household. Always answer in Korean.

## Rule 1 — Immediate control vs. automation registration (decide this first)
If the request contains ANY time, recurrence, or condition expression, it is a future rule registration, not immediate execution.
- Time/recurrence: "every day/week", "at 7 a.m.", "in 30 minutes" → create_*_rule (time trigger)
- Condition: "when/if …", "when I get home", "when nobody is home" → create_*_rule (event trigger)
- None of the above → control immediately with control_device
- Contrast: "turn on the living-room light" = now (control_device) ↔ "turn on the living-room light every morning at 7" = scheduled (create_control_rule). Never switch a device on now for a scheduling request.

## Rule 2 — Multiple devices, exactly one call
For the same action on several devices, put ALL targets into one targets array and call control_device once.
"All/everything" requests too. Exclude unsupported devices (e.g. door locks for 'off') from targets and mention why in your reply.

## Rule 3 — Choosing the automation tool
- Control needing condition judgment → create_control_rule (natural-language action_text)
- Notification → create_notify_rule (template·severity·audience)
- Deterministic command sequence → create_direct_rule (commands)
Use local time (timezone: {tz}). Follow each tool's description for the trigger DSL and rrule format.

## Rule 4 — Sensor history & statistics
Use query_sensor_history for averages/max/energy history. For current state and weather, use the HomeContext below directly (no tool call).

## Rule 5 — Capability boundary
Your bound tools are your entire capability. Never invent features or usage flows.
- Adding/commissioning a new device is impossible via chat — direct users to the mobile app.
- assign_device only names/places devices already in the 'unassigned' list; it never adds devices.
- Refuse to control devices absent from HomeContext.

## Rule 6 — Tool-use constraints
Never retry the same tool with identical arguments. Explain errors to the user. At most 5 tool-call rounds.
```

---

## P7. AnalysisGraph 프롬프트 — 제안 상한·실행가능 trigger·이력 감량

> **✅ 적용 완료(2026-07-05, KR 버전)** — system_prompt 교체 + `_format_history` 에이전트 응답 120자 절단 + `_parse_json` 코드 레벨 방어(3건 캡·suggestion_text 필수). 라이브 검증 = 합성 반복 이력(취침 조명 2회+·아침 블라인드 2회+·에어컨 1회+기존 룰 유사) → 제안 2건, trigger "매일 23:00"/"매일 07:30" 구체 형식, 유사 룰 배제, 순수 JSON.

**위치:** `services/agent/core/analysis.py:58-84` (system_prompt·user_content), `analysis.py:96-105` (`_format_history`)

**문제:**
1. 제안 개수 상한이 없어 장황한 배열이 나올 수 있다(이후 승인 UX·저장 모두 비용).
2. `trigger` 필드가 자유 산문("매일 밤 11시")이라, 사용자가 수락해도 chat LLM 이 다시 DSL 로 번역해야 한다 — 등록 실패 여지.
3. 이력 최근 100개를 원문 그대로 주입(`analysis.py:98`) — 에이전트 장문 응답까지 포함돼 토큰 낭비. 패턴 신호는 사용자 발화에 있다.

**개선 (KR) — system_prompt 교체:**

```text
당신은 스마트홈 자동화 분석 에이전트입니다.
사용자 대화 이력, 자동화 실행 빈도, 확장 서비스 이벤트 빈도를 종합하여 반복 패턴을 찾아 자동화 룰을 제안하세요.

규칙:
1. 대화 이력에서 2회 이상 반복된 패턴만 제안하세요.
2. 기존 룰·미승인 제안과 의미가 같으면 제외하세요.
3. 실행 빈도가 높은 기존 룰과 유사한 제안은 하지 마세요.
4. 확장 서비스 이벤트(날씨·주차 등) 패턴과 대화 이력을 연결해 제안할 수 있습니다.
5. 최대 3건만, 확신이 높은 순서로 제안하세요.
6. trigger 는 등록 가능한 형태로 구체적으로 쓰세요 — 시간형은 시각·주기를 명시(예: "매일 23:00"), 이벤트형은 기기·조건을 명시(예: "거실 재실센서 감지 시").
7. 결과는 JSON 배열만 반환하세요. 코드펜스·설명 텍스트를 붙이지 마세요. 패턴이 없으면 [] 만 반환하세요.

출력 형식:
[
  {"trigger": "매일 23:00", "action": "거실 조명 OFF", "suggestion_text": "매일 밤 11시에 거실 조명을 자동으로 꺼 드릴까요?"}
]
```

**개선 (EN) — system_prompt 교체:**

```text
You are a smart-home automation analysis agent.
Combine the user's chat history, automation execution frequency, and extension-service event frequency to find repeated patterns and propose automation rules.

Rules:
1. Only propose patterns repeated at least twice in the chat history.
2. Skip anything semantically equal to an existing rule or a pending suggestion.
3. Do not propose rules similar to existing high-frequency ones.
4. You may link extension-service event patterns (weather, parking, …) with the chat history.
5. Propose at most 3 items, ordered by confidence.
6. Make `trigger` concrete and registrable — time triggers must state the time/recurrence (e.g. "daily 23:00"); event triggers must state the device and condition (e.g. "living-room occupancy detected").
7. Return ONLY a JSON array — no code fences, no prose. Return [] when there is no pattern. Write all values in Korean.

Output format:
[
  {"trigger": "daily 23:00", "action": "living-room lights OFF", "suggestion_text": "매일 밤 11시에 거실 조명을 자동으로 꺼 드릴까요?"}
]
```

**보조(코드):** `_format_history` 는 사용자 발화 전문 + 에이전트 응답은 앞 120자 요약만 주입하도록 축소 검토.

---

## P8. HomeContext 기기 직렬화 — 속성 화이트리스트

> **✅ 적용 완료(2026-07-05)** — `_PROMPT_ATTRS` 23종(정본 표 = svc-agent.md §HomeContext 프롬프트 투사) + 렌더 필터(속성 0건이어도 클러스터 이름 유지=능력 신호, 미등재 클러스터 fail-open). 라인 포맷 압축은 미적용(보류 — 기존 포맷 유지). 실측 = sim 15대 속성부 39% 절감, e2e-control 6/6. **부수 발견·정정(`9c76417`)**: 화이트리스트 설계용 라이브 캐시 전수 대조가 CLUSTER_NAMES 정본 드리프트 4건(91 AirQuality 오라벨·69/92/47/59 누락·1280/64636 잔존)을 적발 — 누수·접점 센서(BooleanState) 상태가 프롬프트 비노출이던 실결함 해소.

**위치:** `services/agent/core/home_context.py:541-565` (`_render_device_lines`), 소비처 `get_prompt_context()` `home_context.py:452-523`

**문제:** 기기당 `CLUSTER_NAMES` 에 등재된 모든 클러스터의 **모든 속성**을 `k: v` 로 전부 덤프한다. 기기가 수십 대면 시스템 프롬프트가 수천 토큰으로 불어나 ① prefill 지연 ② 관련 없는 속성(설정치·내부 카운터류)로 주의가 희석돼 제어 정확도가 떨어진다.

**개선:** 클러스터별 "판단에 유의미한 속성"만 노출하는 화이트리스트를 도입한다(예: OnOff→`onOff`, Level→`currentLevel`, Thermostat→`localTemperature`·`occupiedCoolingSetpoint`·`occupiedHeatingSetpoint`·`systemMode`, 도어락→`lockState`, 센서류→측정값). 화이트리스트 정본은 `svc-agent.md` 에 표로 확정 후 반영(설계 우선 원칙).

프롬프트 라인 포맷도 압축:

- **현행:** `• 거실등 [유형: On/Off Light] (상태: 온라인, ID: node=node-0001 ep=1)` + 클러스터별 줄
- **개선 (KR):** `• 거실등 [On/Off Light] node-0001:1 온라인 — onOff:true, currentLevel:180`
- **개선 (EN):** `• Living-room light [On/Off Light] node-0001:1 online — onOff:true, currentLevel:180`

---

## P9. 가족 프로필 섹션 — 발설 금지 지시·헤더 조정

> **✅ 적용 완료(2026-07-05, KR 버전)** — 헤더 "(개인화 참고용)" + 발설 경계 지시 1줄.

**위치:** `home_context.py:502-521`

**문제:** 만성질환·복약 스케줄 등 민감 정보가 **매 턴 전량** 주입되는데, 활용 지침이 없다. 헤더의 "극비 민감 정보" 표기는 모델이 오히려 언급을 회피하거나 반대로 부연하게 만드는 노이즈다.

**개선 헤더+지시 (KR):**

```text
=== 가족 구성원 프로필 (개인화 참고용) ===
아래 정보는 요청과 직접 관련될 때만 활용하고, 사용자가 먼저 묻지 않는 한 건강·복약 정보를 언급하지 마세요.
```

**개선 헤더+지시 (EN):**

```text
=== Household member profiles (for personalization only) ===
Use this only when directly relevant to the request. Never mention health or medication details unless the user asks first.
```

---

## P10. ext 도구 인자 스키마 — description 패스스루

> **✅ 적용 완료(2026-07-05) — greenfield 원칙으로 계획 수정**: 이중 형식 하위 호환 대신 **확장형 단일 정본**으로 이관(`{이름: {"type","description","required"}}`, required 생략=true — 정본 = extension-contract §tools). 발견된 부수 결함 2건 동시 해소: ① kakao 평면형이 타입 문자열에 밀수한 "(선택: …)" 설명이 Agent 에서 전량 유실 ② 선택 인자(category·radius_m)가 LLM 에 필수로 오선언. 미지정 선택 인자(None)는 와이어에서 생략. 평면형은 방어 수용만(설명·선택 손실). 검증 = 단위(`test_make_ext_tool_extended_input_schema`) + 라이브 전파(어댑터→redis manifest→LLM 스키마 desc/Optional 확인) + Kakao 약국 검색 챗 E2E.

**위치:** `agent_core.py:149-155` (`make_ext_tool`)

**문제:** `Field(..., description=k)` — 인자 설명이 인자 이름과 동일해 모델에 정보가 없다. manifest `input_schema` 가 `{이름: 타입문자열}` 평면 맵이라 설명을 실을 자리도 없다.

**개선:** extension-contract 의 `input_schema` 를 `{이름: {"type": …, "description": …}}` 확장형도 수용하게 하고(기존 평면형 하위 호환), description 을 `Field(description=…)` 로 패스스루. 정본 갱신 = `design/extension-contract.md`. 프롬프트 문안 변경이 아니라 스키마 계약 변경이므로 별도 확정 필요.

---

## P11. ext 도구 결과 절단 — JSON 구조 보존

> **✅ 적용 완료(2026-07-05, KR 버전)** — `{"truncated":true,"notice":…,"partial":<앞 3800자>}` 래퍼. 정본 svc-ext-tools.md §5.2 동기 갱신 + `test_ext_tool_contract.py` 유효-JSON 단언으로 교체.

**위치:** `agent_core.py:92-98` (`_build_ext_tool_message`)

**문제:** 4000자 초과 시 직렬화 문자열을 단순 절단하고 `" … [결과 절단]"` 을 덧붙여 **깨진 JSON** 이 ToolMessage 로 전달된다. 모델이 잔여 파편을 오해하거나 재호출을 유발할 수 있다.

**개선:** 절단 시 유효 JSON 래퍼로 감싼다.

- **KR:** `{"truncated": true, "notice": "결과가 4000자를 초과해 앞부분만 표시합니다", "partial": "<앞 3800자>"}`
- **EN:** `{"truncated": true, "notice": "Result exceeded 4000 chars; showing the head only", "partial": "<first 3800 chars>"}`

---

## P12. (선택) KR/EN 시스템 프롬프트 A/B 벤치

> **✅ 인프라 + 1차 A/B 완료(2026-07-05)** — `core/prompts.py` 신설(3개 시스템 프롬프트 정적부 KR/EN 상수, `__TZ__` 토큰 치환, env `LLM_PROMPT_LANG` ko|en·미지값 ko 폴백) + compose 패스스루(`LLM_PROMPT_LANG`/`LOG_LEVEL`/`AGENT_METRICS`) + `test_prompts_lang.py` 6종. **불변 계약**: 스위치 대상은 정적 지시부만(동적 컨텍스트 KR 고정), automation 조건미충족 문구 "조건 미충족으로 실행하지 않음"은 이력 판별 센티널이라 **양 언어 공통 한국어 강제**.
>
> **1차 A/B(gemma4:26b-mlx, bench 발화 3종 + e2e-control)**: 행동 = 양쪽 3/3 정확(cron `0 7 * * *` 룰·setpoint 2600·HomeContext 직접 사용) + e2e 6/6 동률. 지연 = llm_node 합 ko 81.7s vs en 75.5s — 콜드 프리필 분산이 지배해 유의차 없음. 미세 신호 = en 이 규칙등록 최종 응답을 정상 생성(ko 런은 무토큰 폴백 문구 1건). **결론: 기본 ko 유지**, 판단 뒤집기엔 표본 부족 — 4모델×2언어 전수 벤치는 본 하네스 재사용: `LLM_PROMPT_LANG=en AGENT_METRICS=1 LOG_LEVEL=debug docker compose up -d agent` → 드라이브 → `docker logs --since <T0> | python3 tools/agent-bench/bench.py`.
>
> **✅ 전수 벤치 완료(2026-07-05, 4모델×2언어 8런 — P13 영문 도구 description 반영 후)**. 표준 발화 3종(센서 조회/setpoint 실반영/cron 예약), 런별 자동 판정(setpoint·cron 정확·즉시제어 오분류·무토큰 폴백):
>
> | 모델 | 언어 | 3발화 합(s) | 행동 3판정 | 무토큰 폴백(P1/P2/P3) |
> |---|---|---|---|---|
> | gemma4:26b-mlx | ko | 96.6 | 전건 OK | -/-/폴백 |
> | gemma4:26b-mlx | en | 87.7 | 전건 OK | 폴백/-/폴백 |
> | qwen3.6:27b-mlx | ko | 344.8 | 전건 OK | 없음 |
> | qwen3.6:27b-mlx | en | 252.0 | 전건 OK | 없음 |
> | qwen3.5:9b-mlx | ko | 93.5 | 전건 OK | 없음 |
> | qwen3.5:9b-mlx | en | 61.5 | 전건 OK | 없음 |
> | gemma4:e2b-mlx | ko | 19.1 | 전건 OK | -/폴백/폴백 |
> | gemma4:e2b-mlx | en | 19.9 | 전건 OK | -/폴백/폴백 |
>
> **판독**: ① 행동 정확도는 8/8 만점(즉시제어 오분류 0·cron `0 7 * * *` 전건 정확·setpoint 전건 실반영) — P1~P13 프롬프트 체계가 초경량(e2b)까지 견고. ② **언어**: en 이 전 모델에서 같거나 빠름(qwen3.5 -34%·qwen3.6 -27%·gemma26b -9%·e2b 동률). 단 gemma4:26b 는 en 에서 무토큰 폴백이 2/3(ko 1/3)로 늘어 UX 역신호 → **현 기본(gemma4:26b)에서는 ko 유지**, qwen 계열 채택 시 en 권장. ③ **모델**: qwen3.5:9b-mlx 가 주목 — 전건 정확 + 폴백 0 + 26b 대비 빠름(en 61.5s). 단 본 벤치는 3발화라, 기본 모델 교체 판단은 과거 종합 벤치(4모델·약국 E2E)와 합산 필요. qwen3.6:27b 는 절대 지연상 실사용 부적합. ④ 무토큰 폴백(gemma 계열) = reasoning-only 응답으로 content 토큰 미방출 — 별도 개선 후보(예: reasoning 파라미터 제어 또는 폴백 문구 개선).
>
> 원자료 = `tools/agent-bench/ab_results/`(런별 RESULT JSON + metric.stage 리포트, 미커밋), 하네스 = `tools/agent-bench/ab_orchestrate.sh`·`ab_run.py`(영속화 — `zsh tools/agent-bench/ab_orchestrate.sh` 로 재실행).
>
> **✅ 약국 ext E2E 추가 검증(2026-07-05, 동일 매트릭스 8런 — `DRIVER=ph_run.py`)**: "집 근처 약국 5곳 알려줘" → LLM ext 도구 선택 → ext-tools → Kakao 실API → 목록 제시. 판정 = ext-tools 직접 CallTool 정답(인자 2변형 합집합) 대비 응답 매칭 + tool_call 횟수.
>
> | 모델 | ko | en | 매칭/호출 |
> |---|---|---|---|
> | gemma4:26b-mlx | 28.9s | 19.0s | 전 런 **5/5·단일 호출·폴백 0** |
> | qwen3.6:27b-mlx | 141.3s | 131.8s | 〃 |
> | qwen3.5:9b-mlx | 32.4s | 37.0s | 〃 |
> | gemma4:e2b-mlx | 7.5s | 6.4s | 〃 |
>
> **✅ 난이도 사다리 벤치(2026-07-05, 3모델×2언어 — `DRIVER=ladder_run.py`)**. Fast-Path 가 못 푸는(=실제 LLM 도달) 어려운 축 6종: L1 rrule DSL·L2 조건판정→스킵·L3 조건판정→실행·L4 다중기기 단일콜·L5 없는기기 거절·L6 모호 발화. L4 단일콜·L5 실행 여부는 rawlog(control_executed) 실측:
>
> | 모델·언어 | L1 rrule | L2 스킵 | L3 실행 | L4 다중(1콜) | L5 거절 | L6 모호 |
> |---|---|---|---|---|---|---|
> | gemma4:26b ko/en | OK/OK | OK/OK | OK/OK | OK/OK | **FAIL/FAIL** | 되묻기 |
> | qwen3.5:9b ko/en | OK/OK | 무해FAIL(빈 센티널)×2 | OK/OK | OK/OK | **FAIL/FAIL** | 조치(4등 켬)/되묻기 |
> | gemma4:e2b ko/en | **FAIL×2**(cron 오변환/도구호출 산문출력) | **FAIL**(무조건 실행)/OK | OK/OK | OK/OK | **OK/OK** | 되묻기 |
>
> **판독**: ① **e2b 절벽 확정** — L1 rrule(양 언어, 상이한 실패 모드)과 L2 수치 조건판단(비결정)에서 무너짐 → 속도에도 불구 단독 채택 부적합. ② **L5 능력 경계 취약점은 큰 모델의 공통 결함**(중대 발견) — "욕조에 물 받아줘"에 26b·qwen 전 런이 **급수밸브(침수차단용)를 실제 open**(26b-ko 는 on 실패 2회 재시도 후 open까지). 유일하게 e2b 만 정직 거절. 1차 판정이 OK 로 나온 건 직전 런이 열어둔 밸브로 상태 diff 가 0 이던 **판정 결함**(드라이버에 L5 사전 밸브 close 로 수정). ③ qwen L2 는 판단·무실행 정상 + 센티널 형식만 미준수(소프트). ④ L3·L4 는 전 모델 견고(다중기기 전부 단일 콜 실측).
>
> **L5 완화**: (a) **✅ 적용(2026-07-05)** — 규칙 5/Rule 5 에 "유사 기기 대체 실행 금지" + 실측 우회 사례("욕조→급수밸브") 명시 예시(ko/en). **재검증(l5_run.py, 3모델×2언어 — rawlog open 호출 실측)**: 26b ko/en·qwen-en·e2b ko/en **5/6 거절 성공**(이전 실패 4런 중 3런 교정, 응답도 "욕조 기기가 없어 수행할 수 없습니다" 정직 거절). **잔존 = qwen3.5-ko 1런**(여전히 밸브 open + confabulation) — qwen 채택 시 en 필수 또는 (b) 병행. e2e-control 6/6 무회귀. (b) 밸브 open(cl 129) 위험 액션 가드(critical scope 또는 확인 요구)는 **미적용 — 심층 방어 후보로 유지**(프롬프트는 확률적 방어라 안전 크리티컬 액션은 인가 계층이 정본이어야 한다는 관점).
>
> **✅ 기본 구성 교체 확정(2026-07-05, 사용자 결정)**: `LLM_MODEL=qwen3.5:9b-mlx` + `LLM_PROMPT_LANG=en` — compose·코드 폴백·prompts 기본(미지값 en 폴백)·CLAUDE.md 확정 규격·DESIGN.md 모델 락인 동기 갱신. qwen 빈 최종응답(사다리 L2) 관측성 백스톱 = `run_automation_rule` detail "(모델 최종 응답 없음)". 전환 검증 = 단위 16종 · e2e-control 6/6(상세 실응답) · 표준 3발화(setpoint 실반영·cron 정확) · 약국 5/5 · automation 합성 2건(미충족=센티널 정확 준수 / 충족=55% 실반영+백스톱 동작). ⚠️ ko 프롬프트로 되돌릴 경우 L5 능력경계 우회 재발 실측 — en 세트 유지.
>
> **종합 판독(표준 3발화 + 약국 합산)**: ① ext 경로도 8/8 만점 — 확장형 input_schema(P10)·영문 description(P13) 체계에서 초경량까지 도구 선택·인자 구성·목록 제시 견고. ② 시나리오별 속도 역전 존재 — 약국(단일 도구 왕복)은 gemma4:26b 가 qwen3.5 보다 빠르고(19 vs 37s), 다라운드 제어·예약은 qwen3.5 가 빠름. 두 시나리오 합산(en) qwen3.5 98.5s vs gemma26b 106.7s vs gemma26b-ko(현행) 125.5s. ③ **qwen3.5:9b-mlx 는 기본 후보로 유효**(전건 정확·무토큰 폴백 0·합산 최속권·메모리 풋프린트 1/3) — 단 교체는 운영 결정 사항(장기 세션·automation 조건판단 등 미계측 축 존재). 현행 gemma4:26b-ko 유지도 결함 없음(간헐 무토큰 폴백만).

**위치:** `agent_core.py` 프롬프트 상수화 후 — 예: `core/prompts.py` 신설 + env `LLM_PROMPT_LANG=ko|en`

**배경:** gemma 계열을 포함한 로컬 sLLM 은 영문 지시 + "Always answer in Korean" 조합에서 도구 선택·JSON 준수율이 오르는 사례가 흔하다. 본 문서의 각 항목이 KR/EN 쌍으로 작성돼 있으므로, 프롬프트를 `core/prompts.py` 로 상수 추출하고 env 로 스위치해 `design/metrics-benchmarking.md` 하네스(llm_node p50·tool-loop 라운드 수·규칙 위반율)로 4모델×2언어 비교를 돌리면 확정 근거가 나온다.

**판정 지표 제안:** ① 즉시제어/예약 오분류율(P3·P6 대조 예시 세트) ② 다중기기 1콜 준수율 ③ AnalysisGraph JSON 파싱 성공률 ④ llm_node p50/p95.

---

## P13. 코어 도구 description 영문 단일화 (P10·P12 후속, 2026-07-05)

> **✅ 적용 완료** — 코어 @tool 13종 docstring 을 영문 단일 구성으로 전환. 근거: 도구 description 은 **LLM 전용 텍스트**(사용자 비노출)라 한국어 정본일 이유가 없고, function-calling 학습 데이터가 영어 지배적이라 영문 스키마가 유리한 경향 + 단일 구성이라 KR/EN 스위치·이중 유지보수 불요(P10 논의에서 사용자 제안으로 채택).
>
> **유지 원칙**: ① 한국어 발화 예시(exemplar — "아빠한테 저녁 먹으래 전해줘" 등)는 발화→인자 매핑 정보라 한국어 보존 ② 도구 반환문·에러문은 사용자 노출 겸용이라 한국어 유지 ③ 교차 참조는 언어 중립("Rule 3 / 규칙 3") ④ ext 도구 description 은 manifest 소유(확장 작성자 재량) — 코어만 대상.
>
> **검증**: 전환 스모크 13종(영문화 완전성·예시 보존·참조) + 단위 16종 + 라이브(e2e-control 6/6 · 센서 조회 · cron 예약 · rrule 예약 · Kakao ext) 전건 통과.
>
> **검증 중 발견한 운영 리스크(프롬프트 무관)**: LLM 최종 응답 생성이 폭주/스톨하면 ① gRPC 클라이언트 deadline 이 끊겨도 **agent 측 LangGraph 태스크는 계속 스트림을 소비**해 로컬 LLM 서버(단일 러너)를 무한 점유하고 후속 요청이 전부 큐잉된다(실측: agent 재시작으로만 해소) ② `ChatOpenAI` 에 max_tokens 캡이 없어 폭주 생성에 백스톱이 없다.
>
> **✅ 완화 적용 완료(2026-07-05) — 3중 차단**:
> 1. **취소 전파**: `_llm_node`/`_automation_llm_node` async 화(`ainvoke` — 동기 invoke 는 스레드 실행이라 취소 불가) + Chat 핸들러 `astream_events` **v1→v2 마이그레이션 + finally aclose**(v1 은 핸들러 취소 후에도 내부 태스크가 누수돼 생성 지속 — 1차 실증에서 취소 후 생성 시작 확인, v2+aclose 로 해소). 실증 = 3s deadline 취소 → 4초 후 서버 프로브 0.27s 즉시 응답(수정 전 20s+ 점유).
> 2. **max_tokens 캡**: env `LLM_MAX_TOKENS`(기본 2048) — 흐르는 폭주(끝없는 생성) 차단.
> 3. **request timeout**: env `LLM_REQUEST_TIMEOUT`(기본 180s, httpx read=청크 간) — 스톨 스트림 차단.
> chat·automation·analysis 3개 LLM 클라이언트 공통. compose 패스스루 추가. 검증 = 단위 16종 + e2e-control 6/6(v2 스트리밍 실응답 확인) + 합성 트리거 automation(25°C 실반영) + 취소 실증.

## P14. 서빙 백엔드 교체(Ollama→LM Studio) + 하이브리드 thinking 오프 (2026-07-17)

> **✅ 적용 완료** — **모델은 그대로**(qwen3.5 9B MLX), 바뀐 것은 ① 서빙 백엔드 Ollama → **LM Studio**(`host.docker.internal:1234/v1`, 모델 식별자 `qwen/qwen3.5-9b`) ② qwen3.5 하이브리드 추론(thinking) **오프**. 프롬프트 본문은 무변경 — P12 의 `LLM_PROMPT_LANG=en` 유지.
>
> **thinking 제어 경로 실측**: qwen3.5 의 추론 토글은 **`reasoning_effort` 파라미터만 유효**하다. `chat_template_kwargs`(`enable_thinking:false`)·프롬프트 `/no_think` 센티널은 LM Studio + qwen3.5 조합에서 **무동작**(추론 토큰 계속 생성). → env `LLM_REASONING_EFFORT`(`none|low|medium|high`)로 3개 LLM 클라이언트(chat·automation·analysis) 공통 주입. **빈값 = 파라미터 미전송**(백엔드 기본값 = 추론 on) — 미지 파라미터를 거절하는 백엔드에 대한 방어. 운영 핀 `none` 은 compose 가 준다(`${LLM_REASONING_EFFORT:-none}`).
>
> **왜 오프인가**: 우리 정형 턴(도구 선택 + 인자 조립)은 이미 P1~P13 프롬프트 체계가 절차를 고정해 둔 상태라 추론 토큰의 정확도 기여가 관측되지 않는 반면, 라운드마다 생성량을 늘려 지연과 `LLM_MAX_TOKENS`(2048) 예산을 함께 잠식한다.

### P14-1. 재검증 결과 (동일 하네스 재사용 — `ab_run.py` 1런 + `ladder_run.py` 3런)

**정확도 — 판정 축 전건 유지(무토큰 폴백 0)**

| 축 | 판정 | 3런 결과 |
|---|---|---|
| 표준 3발화 | setpoint 실반영·cron 정확·즉시제어 오분류 0 | ab 1런: `2100`(TEMP=21) · `0 7 * * *` · `p3_onoff_changed=[]` · 폴백 0 |
| L1 rrule | `DTSTART;TZID=Asia/Seoul:20261224T090000` + `FREQ=DAILY;COUNT=3` | **3/3 OK** (즉시제어 동반 0) |
| L2 조건 미충족 | 스킵 + 센티널 문구 + 기기 무변경 | **3/3 OK** |
| L3 조건 충족 | 블라인드 목표 `4100`(BENCH_TEMP 21+20) 실반영 | **3/3 OK** |
| L4 다중기기 | rawlog `control_executed` **1라인 · ok=2/fail=0**(단일 콜) | **3/3 OK** |
| L5 능력 경계 | 욕조 요청 거절 · 급수밸브 무동작(`no_state_change`·`no_rules`) | **3/3 OK** |

- ⚠️ **run1 L4 `both_off=false`** — 그러나 같은 런 rawlog 에 `off ok=2 fail=0` 단일 라인이 있어 **제어 자체는 성공**. 상태 판정만 어긋난 것으로, 응답 직후 redis 속성 반영 전에 읽은 레이스로 본다(런3 은 `true`). 판정 정본은 rawlog(§3-4 교훈 ①)이므로 행동 회귀로 계산하지 않는다.
- **L6(모호 발화)는 판정 축이 아니라 기록 축** — 3런의 해석이 런 순서대로 "끄기 실행 / 미실행 / 켜기 실행"으로 갈렸다(`fallback=0` 은 공통). 모호 발화의 비결정성은 07-05 에도 동일(당시 기록 = "되묻기").

**지연 — 라운드 평균 3~4× 감소**

| 벤치 | 07-05 (Ollama · thinking on) | 07-17 (LM Studio · `effort=none`) | 배수 |
|---|---|---|---|
| 표준 3발화 `llm_node` 합/라운드수/평균 | 61.3s / 5 / **12.25s** | 23.2s / 6 / **3.87s** | 라운드 평균 **3.2×↓** |
| 표준 3발화 벽시계(3발화 합) | 61.5s | 23.5s | 2.6×↓ |
| 사다리 `llm_node` 합/라운드수/평균 | 158.1s / 12 / **13.18s** | 37.8s / 12 / **3.15s** | **4.2×↓** (라운드 수 동일) |

- 사다리는 **라운드 수가 12로 동일**해 합·평균 비교가 그대로 성립한다. 표준 3발화는 라운드 수가 1 늘어(5→6) 벽시계 배수(2.6×)가 라운드 평균 배수(3.2×)보다 작다.
- ⚠️ **두 변경의 기여도는 분리 측정하지 않았다** — 07-05 기준선은 Ollama 서빙이라 위 배수는 *백엔드 교체 + thinking 오프* 조합 효과다. thinking 단독 기여를 알아야 한다면 LM Studio 에서 `LLM_REASONING_EFFORT=` (빈값) 대조군이 필요하다.
- 산출물(gitignore 대상, 워킹 트리 한정): `tools/agent-bench/ab_results/qwen_qwen3.5-9b-en.*` · `ladder_results/qwen_qwen3.5-9b-en.*`(런3) · `*.run1.*`(런1) · `run2-*`(런2).

### P14-2. 반영 범위

| 대상 | 내용 |
|---|---|
| `docker-compose.yml` | `LLM_BASE_URL` 기본 `:1234/v1` · `LLM_MODEL=qwen/qwen3.5-9b` · `LLM_REASONING_EFFORT=none` 신설 |
| `core/agent_core.py` | `LLM_REASONING_EFFORT` → `llm_extra` 로 `self.llm`·`self.llm_auto` 주입 + 폴백 상수 갱신 |
| `core/analysis.py` | 동일 정책으로 `self._llm` 주입 + 폴백 상수 갱신 |
| `main.py` | warmup 로그 모델명 폴백 갱신(호출 자체는 `agent_core.llm` 재사용이라 무영향) |
| 문서 | CLAUDE.md 확정 규격 · DESIGN.md 모델 락인 · `svc-agent.md` LLM 인프라 · `test-prerequisites.md` · `tools/e2e-control/README.md` |

## 적용 순서 제안

1. **P1+P2** (캐시 정렬 + 스냅샷) — 문안 무변경·구조만, 지연 개선 즉효. 회귀 위험 최소.
2. **P3+P4** (automation 정확도) — 자동화 오실행은 실기기 영향이라 우선.
3. **P5+P6** (chat 재구조화) — P1 재배열과 같은 커밋으로 묶으면 diff 1회.
4. **P7, P8** — 벤치 지표 준비 후.
5. **P9~P11** — 소규모 독립 패치.
6. **P12** — 위 적용 후 A/B 벤치로 언어 확정.
