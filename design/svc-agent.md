# Agent 서비스 설계

> 기술 스택: Python · LangGraph · gRPC Server/Client · Redis Client · SQLite · DuckDB  
> 관련 문서: [db-schema.md](db-schema.md), [ipc-contracts.md](ipc-contracts.md), [extension-contract.md](extension-contract.md)

---

## 역할

LLM 추론 엔진이자 홈 자동화 판단 주체다.

| 기능 | 설명 |
|---|---|
| gRPC Server | `AgentService` — Gateway/Scheduler의 요청 수신 |
| gRPC Client | Matter/ExtTools 호출 (Tool 실행) |
| Redis Subscriber | 기기 이벤트·프로필 갱신·확장 서비스 이벤트 수신 |
| Redis Publisher | 알림 이벤트·규칙 갱신 이벤트 발행 |
| HomeContext 관리 | 2단계 캐시 유지 + self-heal |
| AutomationEngine | 규칙 기반 자동화 판단 (60초 cooldown, 200ms debounce) |
| DuckDB 기록 | 기기 상태 로그, 확장 서비스 로그 |

---

## HomeContext — 2단계 인메모리 캐시

Agent가 매 LLM 요청 시 시스템 프롬프트에 주입하는 집의 상태 스냅샷이다.

```python
import string

class SafeFormatter(string.Formatter):
    """포맷 템플릿에 정의된 키가 딕셔너리에 없을 경우 KeyError 대신 에러 대체 문자열을 출력하여 크래시 방지"""
    def get_value(self, key, args, kwargs):
        if isinstance(key, str):
            return kwargs.get(key, f"{{N/A: {key} 누락}}")
        return string.Formatter.get_value(self, key, args, kwargs)

safe_formatter = SafeFormatter()

class HomeContext:
    def __init__(self, redis_client):
        self.redis = redis_client
        self.spaces: list[dict] = []
        # key: (node_id, ep) tuple → value: {label, space_id, availability, clusters}
        #   availability ∈ {"online","offline","sleeping"} (D23-1 M4)
        self.devices: dict[tuple, dict] = {}
        self.unassigned_devices: list[dict] = []
        # key: user_id string → value: {role_in_family, age_group, dependency_level, preferred_temp_min, ...} (aib-auth 동적 프로필 미러)
        self.user_profiles: dict[str, dict] = {}
        # key: service_name string → value: {"manifest": {...}, "cached_states": {...}}
        self.extensions: dict[str, dict] = {}
        # key: user_id → {present: bool, last_seen: ts} (추정 재실 — Gateway 단일 writer, D21-7)
        self.presence: dict[str, dict] = {}

    def build_dynamic_extension_context(self) -> str:
        """등록된 확장 서비스의 context_contributions를 읽어 100% 인메모리로 기상/환경 맥락을 안전하게 동적 조립"""
        section_lines = []
        for name, ext_info in self.extensions.items():
            # 확장 health-gating (D23-6 X4): sys:health:{name} 부재(하드 크래시 TTL 만료) 확장은
            # 컨텍스트 드롭 — stale-as-live 금지(health-alive JOIN, ipc-contracts §8.3). 도구도 동일 게이팅.
            # 미관측(아직 폴링 전)은 fail-open(True).
            if not self.service_health.get(name, True):   # 백그라운드 health 폴링 맵(코어+확장)
                continue
            manifest = ext_info.get("manifest", {})
            contribs = manifest.get("context_contributions")   # list — 다중 섹션 가능(fd84a8d)
            if not contribs or not isinstance(contribs, list):
                continue

            cached_states = ext_info.get("cached_states", {})
            for contrib in contribs:
                # cached_states 는 redis_cache_key 별로 키잉됨(fd84a8d) — 전체 dict 가 아니라 키별 추출
                cache_key = contrib.get("redis_cache_key", "")
                state_dict = cached_states.get(cache_key, {})
                template = contrib["format_template"]
                rendered_text = safe_formatter.format(template, **state_dict)

                # 1,000자 초과 방어 가드레일 (Prompt Overflow 차단)
                if len(rendered_text) > 1000:
                    rendered_text = rendered_text[:1000] + "\n... [글자 수 초과로 보안 차단 Truncated]"

                section_lines.append(f"=== {contrib['section_title']} ===")
                section_lines.append(rendered_text)

        return "\n".join(section_lines)

    async def self_heal(self):
        """기동 시 또는 유실 발생 시 Redis 캐시 전체를 조회하여 원자적으로 강제 일치"""
        spaces_raw = await self.redis.hgetall("omnihub:state:home:spaces")
        device_regs_raw = await self.redis.hgetall("omnihub:state:device:reg")
        unassigned_raw = await self.redis.hgetall("omnihub:state:device:unassigned")
        # device state는 index Set SMEMBERS → 멤버별 HGETALL 로 획득 후 devices 2단계 원자적 적재
        #   (SCAN MATCH 금지 — redis-keys §1.4·§3 SSOT, core.py:412-413)
        # unassigned_raw → self.unassigned_devices 원자적 교체
```

**이점:** Redis 메모리 정합성을 기준으로 원자적 자가 치유가 가능하다. Agent 재시작 후 1초 이내 최신 상태 복구 (R08).

**GIL 원자성 (R03):** Redis Pub/Sub 이벤트 수신 시 메모리 캐시 갱신 경로에 `await`를 두지 않아 GIL 수준에서 원자적 갱신을 보장한다.

---

### HomeContext 프롬프트 투사 — 속성 화이트리스트 (P8, 2026-07-05)

`get_prompt_context()` 는 기기당 클러스터 속성을 **화이트리스트로만** 투사한다(`_PROMPT_ATTRS`,
`core/home_context.py`). 캐시에는 clusterRevision·숫자 원시 ID·min/max 한계치 등 판단에 무의미한
필드가 다수 실려(라이브 실측: Thermostat 20필드 중 유효 4) 기기 수에 비례해 프롬프트를 부풀리고
주의를 희석한다. 클러스터 ID·표시명 정본 = svc-matter.md DM3 표(23종). **본 표가 투사 속성 정본**:

| cl | 클러스터 | 투사 속성 |
|---|---|---|
| 6 | OnOff | onOff |
| 8 | LevelControl | currentLevel |
| 768 | ColorControl | currentHue, currentSaturation, colorTemperatureMireds |
| 513 | Thermostat | localTemperature, occupiedCoolingSetpoint, occupiedHeatingSetpoint, systemMode |
| 514 | FanControl | fanMode, percentSetting |
| 516 | ThermostatUIConfig | keypadLockout |
| 59 | Switch | (이벤트 전용 — 없음) |
| 1024/1026/1029/1037/1066/1069 | 측정 센서 6종 | measuredValue |
| 1030 | OccupancySensing | occupancy |
| 69 | BooleanState | stateValue |
| 92 | SmokeCoAlarm | expressedState, smokeState, coState |
| 257 | DoorLock | lockState |
| 258 | WindowCovering | currentPositionLiftPercent100ths, targetPositionLiftPercent100ths, operationalStatus |
| 91 | AirQuality | airQuality |
| 47 | PowerSource | batPercentRemaining, wiredCurrentType |
| 144 | ElectricalPowerMeasurement | activePower, voltage, activeCurrent |
| 96 | OperationalState | operationalState, countdownTime |
| 129 | ValveConfigurationAndControl | currentState, autoCloseTime |

화이트리스트에 걸리는 속성이 없어도 **클러스터 이름 줄은 유지**한다(기기 능력 신호 —
`control_device` 대상 선택 근거). `_PROMPT_ATTRS` 미등재 클러스터는 전 속성 노출로 fail-open
(표 갱신 누락 시 정보 은닉보다 노출이 안전).

## HomeContext 갱신 흐름

### 1. Home Profile 동기화 (기동 시)

```
Agent 기동
  → Option A: GatewayService.GetHomeProfile gRPC 동기 호출
  → Option B: HGETALL omnihub:state:home:spaces + omnihub:state:device:reg (Redis self-heal)
  → spaces, devices 2단계 원자적 적재

이후 실시간 갱신:
  Redis SUBSCRIBE omnihub:event:home:profile_updated
  → HomeProfileResponse 역직렬화 및 Redis Hash `omnihub:state:home:profiles` 동기 재스캔(self_heal)
  → HomeContext.spaces, devices, user_profiles 갱신
  → device_registrations_cache DuckDB upsert (sensor_view JOIN 정합)

  Redis SUBSCRIBE omnihub:event:home:presence_updated   (D21-7)
  → HGETALL omnihub:state:home:presence → HomeContext.presence 갱신 (GIL 원자적)
  → AutomationEngine 트리거 평가 (source:"home", entity_id=user_id|"household")
```

**Redis 유실 복구 — reconnect 시 재구독+self-heal (D23-6 X2):** 위 SUBSCRIBE·self_heal은 **Agent 생명주기**(기동·이벤트)에 묶여 있어, 제어망 Redis만 재시작(Agent 생존)하면 구독이 끊기고 캐시 출처가 비는 갭이 있었다. Agent는 **Redis client reconnect 핸들러**로 복구한다(`redis-keys.md §11.6`):
```
Redis reconnect 감지
  → ① 전 채널 재SUBSCRIBE (profile_updated·presence_updated·attribute_changed·notify 등)
  → ② 그 다음 self_heal: HGETALL spaces·reg·profiles·attr → HomeContext 전면 재구축
     (순서 규칙 — SUBSCRIBE→HGETALL: 소유자 재미러보다 먼저 읽어 비어도, 이미 구독 중이라
      소유자의 post-mirror PUBLISH를 받아 재독 → 빈 HomeContext 고착 없음)
```
정본 없는 `presence`는 재미러 대상 아님 — 다음 지오펜스 전환까지 빈 상태라 그 사이 `source:"home"` 자동화가 일시 오작동 가능(추정 재실·저위험 수용, §11.6).

### 2. 기기 상태 동기화

```
Redis SUBSCRIBE omnihub:event:device:attribute_changed
  → AttributeChangedEvent { node_id, ep, cl, attribute, value }
  → HomeContext.devices[(node_id, ep)].clusters[cl][attribute] 갱신 (GIL 원자적)
  → device_state_log DuckDB 적재 (ts, node_id, endpoint_id, cluster_id, attribute, value)
  → AutomationEngine.evaluate() 트리거 (200ms debounce 적용)

Redis SUBSCRIBE omnihub:event:device:availability          # D23-1 M4
  → AvailabilityChangedEvent { node_id, ep, state }   # state ∈ online|offline|sleeping
  → HomeContext.devices[(node_id, ep)].availability 갱신 (GIL 원자적)
  → offline:  "(오프라인 - 조작 불가)" 표기 + control_device 사전 차단
     sleeping: "절전(명령 예약됨)" 표기 — 차단 안 함(제어는 ICD pending 큐로 queued:true)
     online:   격리 해제
  → AutomationEngine.evaluate() 트리거 (offline/online 전이를 트리거로 활용 가능)

Redis SUBSCRIBE omnihub:event:device:matter_event          # D23-1 M2
  → MatterEventMsg { node_id, ep, cl, event, priority, event_number, payload }
  → HomeContext 갱신 없음 (일회성 발생 — 상태 아님)
  → device_state_log DuckDB 적재 (attribute="evt:{event}", value=payload JSON, source='device')
  → AutomationEngine.evaluate() 트리거 (debounce 미경유 — 발생 자체가 의미)

Redis SUBSCRIBE omnihub:event:device:queued_result         # D23-1 M3 (ICD 큐잉 실패만 수신)
  → QueuedCommandFailedEvent { node_id, ep, cl, command, transaction_id, caller, reason }
  → caller="rule:{id}": execution_history 보정 행 추가(result='error', triggered_by='queued_result')
                        + 룰 notify 설정 시 결과 통지(D21-8 재사용)
  → caller="user":      notify:dispatch 발행(household, severity=normal,
                        "{기기}에 보낸 명령이 전달되지 못했습니다")

Redis SUBSCRIBE omnihub:event:device:catalog
  → CatalogEvent → HomeContext.unassigned_devices 추가

Redis SUBSCRIBE omnihub:event:device:node_removed          # D23-1 M5
  → NodeRemovedEvent → HomeContext.devices 또는 unassigned_devices에서 제거
  → DuckDB 이력(device_state_log·execution_history)은 보존 — node_id는 stale 참조로 남김
    (과거 통계·absence lookback 가치 유지. reg 정리는 Gateway, attr 정리는 Matter 소관)
```

### 3. 범용 확장 서비스 데이터 동기화 (Agnostic Extension Sync - 확정)

모든 확장 서비스(kma, Indoor-Air 등)는 `extension-contract`에 따른 (소비 관점) 동급 참여자로서, Agent 코드의 개별 변경 없이 아래의 범용 비동기 파이프라인을 타며 실시간 동기화됩니다.

```
Redis SUBSCRIBE omnihub:event:sys:service_manifest
  → 신규 서비스 기동 감지 및 handle_manifest() 처리
  → manifest 상의 events[] 채널 목록을 동적으로 SUBSCRIBE 등록

**events[] 소비자는 두 형식을 모두 처리한다(`derive_manifest_event_channels`, 코어·확장 공용):**
  · **코어 서비스**(matter·scheduler 등) = 완성형 전체 채널 문자열을 그대로 선언
    → `omnihub:event:{domain}:{detail}` (예: `omnihub:event:automation:trigger_fired`, `omnihub:event:device:attribute_changed`) → **verbatim 구독**.
  · **확장 서비스** = `{type}` 토큰만 선언 → `omnihub:event:ext:{name}:{type}` **도출 구독**(relay 격리, redis-keys §188).
  코어가 ext 아닌 임의 네임스페이스(`device:`·`automation:`)를 소유하므로 `{type}` 단일 포맷으론 표현 불가 — 두 형식 분기 필수.
  (회귀 이력: 9803abf 가 `{type}` 도출 전용으로 좁혀 scheduler `trigger_fired`·matter `device:*` 구독이 누락됐다. 라이브 E2E 2026-06-23 — `event:automation:trigger_fired` NUMSUB=0 → 시간 트리거 자동화 무동작 — 으로 적발·정정.)

실시간 확장 상태 이벤트 수신 시:
  Redis SUBSCRIBE omnihub:event:ext:{name}:{event_type}
  → 특정 이벤트 수신 시 즉시 manifest에 선언된 `redis_cache_key`를 타겟팅
  → Redis GET/HGETALL [redis_cache_key] 실행 (최신 캐시 로딩)
  → 읽어온 JSON 상태 데이터를 HomeContext.extensions[service_name]["cached_states"]에 GIL 원자적으로 적재 갱신
  → 크래시/연결 끊김 감지 시 extensions[service_name] 목록 자동 격리 및 복구
     · graceful = service:down 수신 → 즉시 격리(unregister)
     · 하드 크래시 = service:down 불발 → sys:health:{name} TTL 만료가 유일 신호
       → health 폴링 게이팅(X4)이 도구·context 드롭(health-alive JOIN, ipc-contracts §8.3·extension-lifecycle §228)
     · 복구 = Supervisor register(manifest 재발행) + relay.heartbeat(health SET) → 재활성
```

### 4. DuckDB device_registrations_cache 미러링

```
Agent 기동 시:
  HGETALL omnihub:state:device:reg → 파싱
  → DuckDB device_registrations_cache REPLACE ALL
  → ep(Gateway) → endpoint_id(캐시) rename 적용

profile_updated 수신 시:
  device_registrations_cache upsert
```

---

## LangGraph 그래프 설계

### 그래프 분리 규칙

| 그래프 | 진입점 | Checkpointer | 스트리밍 | temperature |
|---|---|---|---|---|
| `chat_graph` | AgentService.Chat (gRPC Streaming) | `SqliteSaver` (세션 유지) | gRPC Server Stream (`yield`) | 0.1 |
| `automation_graph` | AutomationEngine 내부 | 없음 (Stateless) | 없음 (단발성) | 0.0 |

### Tool Call 에러 피드백 및 무한 루프 차단 (R12, D4)

- `ToolNode(handle_tool_error=True)`: Tool 예외를 LLM이 `ToolMessage`로 수신하여 보완 추론 유도
- `tool_call_count` 카운터: 누적 **5회 이상** 시 추론 강제 종료 후 사용자에게 에러 메시지 반환 (Fail-Fast 정책으로 토큰 비용을 최소화하고 사용자 지연을 단축)

```python
class ChatState(TypedDict):
    messages: Annotated[list, add_messages]
    tool_call_count: int   # 5 이상이면 강제 종료
    home: str              # HomeContext 프롬프트 스냅샷(턴 시작 고정 — 라운드 간 재사용, P2 plan-agent-prompt-tuning)
    suggestions: str       # 대기 자동화 제안 블록 스냅샷(턴 시작 1회 조회 — 라운드 내 SQLite 재조회 금지)

class AutomationState(TypedDict):
    messages: Annotated[List[Any], add_messages]  # ChatState 와 동일 — 누적 필수(멀티라운드 맥락 소실 방지, 픽스 ae073c9)
    tool_call_count: int
    rule_id: str
    trigger: dict
    home: str              # HomeContext 프롬프트 스냅샷(트리거 시점 고정)
```

### LangGraph 조건부 라우팅 및 폭주 차단 상세 설계 (Fail-Safe)
LLM이 잘못된 인자로 도구를 호출해 오류를 겪을 때 최대 4회의 보완 추론(Self-Correction) 기회를 부여하고, 5회에 도달하면 즉각 강제 종료 노드로 우회합니다.

*   **조건부 라우터 함수 (`_should_continue`)**:
    ```python
    def _should_continue(state: ChatState):
        last_message = state["messages"][-1]
        tool_call_count = state.get("tool_call_count", 0)

        if tool_call_count >= 5:
            return "limit_exceeded"

        if hasattr(last_message, "tool_calls") and last_message.tool_calls:
            return "continue"

        return "end"
    ```

> **참고:** `chat_graph`·`automation_graph` 양쪽 LLM 시스템 프롬프트 모두 "최대 도구 호출 횟수는 5회입니다"로, `_should_continue()`의 `tool_call_count >= 5` 강제 종료 임계값과 정합한다(core.py:1597·1641).

#### 현 방어 보강 (2026-06-23, 구현됨)

총-라운드 cap 외에 두 가지 방어가 추가됐다:
- **tool-loop 가드** (`_tool_sig`/`_prior_tool_sigs`, `core.py`): 동일 `(도구, 인자)` 재호출을 재실행 없이 차단하고 직전 결과+중단 지시를 반환 → 폭주·물리 오작동 방어.
- **다중 기기 단일-콜 배치 강제** (시스템 프롬프트): "전체/모든 꺼줘" 등을 `control_device` 의 `targets[]` 한 배열·1콜로 처리하도록 강제 → 기기·공간 수와 무관하게 1라운드(라운드 폭증 방지). 실측(gemma4:26b): "집 안 모두 꺼줘" → count=1.

#### 후속 설계 — 무진전(no-progress) 기반 종료 (⬜ 미구현, 향후 검토)

**문제:** 고정 `tool_call_count >= 5`(총 라운드)는 **"작업 복잡도"와 "막힘(stuck)"을 한 숫자로 뭉갠다.** 정당한 다단계 작업(센서 확인→판단→다중 제어→검증)이 5라운드를 넘으면 부당하게 죽고, 반대로 폭주 루프는 5라운드를 허비한다. 기기·공간·도구가 늘어 정당한 멀티라운드가 흔해지면 이 한계가 두드러진다(예: 분할 성향 모델 + 다공간 전수 제어).

**대안:** 누적이 아닌 **연속 무진전 라운드 수**를 센다. 진전이 있으면 0으로 리셋, 진전 없는 라운드만 누적해 K회 연속(예 2) 시 중단.
- **진전(progress) 판정:** ① 새로운 `(도구, 인자)` 시그니처 호출(= `_prior_tool_sigs` 에 없던 것) **또는** ② 성공·상태변경 결과(`ok>0`) = 진전. ↔ 중복/loop-가드 차단/동일 에러 재발 = 무진전.
- **이중 상한 병행 필수:** no-progress(빠른 stuck 감지) + **높은 절대 상한**(예 25, 런어웨이·비용 백스톱). no-progress만 두면 인자를 미세 변경해 "가짜 진전"을 위장하는 루프가 무한히 돈다.
- **효과:** 정당한 작업(매 라운드 새 기기 제어 등)은 무제한 허용 → cap을 공간 수로 올릴 필요가 사라진다. 막힘만 빠르게(2라운드) 차단.
- **트레이드오프:** "진전" 정의가 느슨하면 교묘한 루프가 회피, 빡빡하면 정당한 재시도가 죽음 → 튜닝 필요. 상태(`no_progress_count`)·판정 로직 추가로 복잡도↑.
- **상태:** 현재(5공간·26b 배치 강제·tool-loop 가드)로는 불요 — 과설계 위험. 기기/공간/도구 규모 확대 시 고정 cap을 본 방식으로 교체 검토.

*   **카운팅 및 에러 핸들러 노드**:
    - `action` 노드 진입 시 `tool_call_count` 상태 변수를 1씩 누적 증가시킵니다.
    - `handle_limit_exceeded` 노드에서는 추가적인 LLM 추론을 중단하고 즉시 정중한 사용자 실패 안내문("죄송합니다. 내부 제어 명령 재시도 횟수가 초과되어 요청을 완수할 수 없습니다.")을 생성하여 대화를 즉각 종결(`END`)합니다.

---

## Tool 설계

### `control_device` 단일 추상화 (D5)

LLM에게는 단일 추상화된 `control_device(targets[], action, value)` 도구 하나만 제공한다. `targets`는 `{node_id, ep}` 배열(1~N) — 멀티 기기 발화를 1콜로 처리한다(D21-4. `tool_call_count` 5회 한도와 기기 수의 곱셈 문제 해소. 단일 기기는 길이 1 배열).

```
LLM: control_device(targets=[{node_id:"node-0001", ep:1}, {node_id:"node-0005", ep:1}],
                    action="turn_off")
                          │
                          ▼ [Agent 내부 라우터 — 항목별]
          HomeContext (Redis 캐시) 조회 + 지원 메타데이터 검증 (min/max/enum·오프라인)
                          │
           ├─ 항목 검증 실패 → 해당 항목 reject 기록 (나머지 계속 — best-effort)
           └─ 항목 검증 성공 → MatterService.InvokeCommand gRPC 호출
                          │
                          ▼ ToolMessage: 항목별 성공/실패 목록 반환
```

### `query_sensor_history` Tool — 이력·통계 단일 도구 (D21-1)

DuckDB `sensor_view`(db-schema.md §4.4 — 메트릭 11종·뷰 단 정규화)를 쿼리한다. **집계를 도구 안에 내장**해 features §5.1 원칙(DuckDB 수학 전처리 후 요약만 LLM 주입)을 충족한다. 전 파라미터 optional(조건부 필수 없음 — 단일 도구 유지).

```python
def query_sensor_history(
    metric:   str,              # "temperature"|"humidity"|"occupancy"|"power_w"|"co2"
                                # |"pm25"|"pm10"|"illuminance"|"on_off"|"lock"|"contact" (폐쇄형)
    space_id: str | None = None,    # 대상: 공간 단위
    node_id:  str | None = None, ep: int | None = None,  # 대상: 기기 단위 (미지정=전체)
    hours:    int = 24,
    agg:      str = "avg",      # "raw"|"avg"|"min"|"max"|"sum"|"last"|"kwh"|"duration_on"
    bucket:   str = "none",     # "none"|"hour"|"day"
    limit:    int = 50,         # raw 전용 가드 — 초과 시 최신 50행 + 잘림 안내
) -> list[dict]: ...
```

- **파생 통계**: `kwh` = `power_w` 샘플의 시간가중 적분(LAG 윈도우 사전 정의 SQL — 불규칙 이벤트 샘플 대응), `duration_on` = 0/1 메트릭(occupancy·on_off·lock·contact)의 상태 1 지속시간 합. **메트릭-집계 호환 검증**(kwh는 power_w 전용 등) 실패는 ToolMessage 에러.
- **반환**: 집계+bucket = `[{bucket_ts, value}]` / 집계 단일 = `[{value}]` / raw = `[{ts, node_id, ep, value}]`(limit 가드).
- **단위**: 뷰 정규화로 항상 실사용 단위(°C·%RH·W·ppm·µg/m³·0/1). illuminance만 Matter 로그스케일 원시값(도구 설명에 명시).

### 규칙 등록 도구 — `create_*_rule` 3종 (D21-2)

자동화 룰 등록은 액션 클래스별 분리 도구로 노출한다(평탄·무조건 필수 스키마 — 7B의 조건부 스키마 오류로 인한 `tool_call_count` 소모 차단).

| 도구 | 클래스 전용 파라미터 | 공통 파라미터 |
|---|---|---|
| `create_control_rule` | `action_text` (자연어 — 실행 시 automation_graph가 해석) | `name`, `trigger_events` |
| `create_notify_rule` | `template`(필수) · `severity` · `audience` · `dedup_field?` · `dedup_window?` | 〃 |
| `create_direct_rule` | `commands[]` (invoke/write 시퀀스 — db-schema.md §3.1) | 〃 |

- **trigger_events**: 정본 DSL(db-schema.md §3.1) — `type ∈ {cron, datetime, rrule}`(Scheduler 소관) / `type = event`(엔진 소관). 배열 = OR.
- **등록 시점 검증**: 폐쇄형 값(source·comparison·severity·audience) 스키마 검사 + `entity_id` 실재 검사(device는 HomeContext 조회) + `create_direct_rule`은 D5 라우터 전수 검증(미존재 기기·미지원 명령·범위 밖 값 reject). 실패는 ToolMessage 에러로 보완 추론 유도.
- **인가(L2)**: 실행 직전 `user.scopes ∋ omnihub:resident` 검사 — 미보유 시 ToolMessage 에러로 LLM이 정중히 거절 안내.
- **등록 후**: SQLite INSERT(`source='user'`) → `omnihub:event:automation:rules_updated` PUBLISH (D14 기존 경로).
- **게이팅**: scheduler 사망 시 시간형 트리거 등록·수정에 경고(ipc-contracts.md §8.3).
- **폼(웹) 경로 = 도구와 동일 정본 재사용**: gRPC `CreateAutomationRule`(웹 `/automation` POST 프록시)는 chat `create_*_rule`와 **같은** 검증·삽입 경로(`_validate_trigger_events`·`_validate_direct_commands`·`_insert_automation_rule`)를 재사용한다 — 액션 3종 전체 필드 수용·전수 검증·이중 publish 회피. `_insert_automation_rule`의 `created_by` 인자로 작성자(Gateway가 전파한 세션 user_id) 기록(권한 분리 아님 — 표시·감사 전용, db-schema §3.1). chat 도구는 `current_user_id`가 닿지 않아 NULL.

### 규칙 관리 도구 — list/update/toggle/delete (D21-3)

UI 전용이던 규칙 CRUD를 chat 도구로 대칭 노출한다. 모두 기존 gRPC CRUD와 같은 SQLite 경로를 타며, 변경 즉시 `rules_updated` PUBLISH.

| 도구 | 파라미터 | 인가 |
|---|---|---|
| `list_automation_rules` | 없음 — 룰 목록(id·name·클래스·트리거 요약·enabled) 반환 | **L1** (기존 매트릭스 "자동화 조회") |
| `update_automation_rule` | `rule_id` 필수, 나머지 전 필드 optional(부분 수정 — `UpdateAutomationRule` RPC와 동일. `seed_key`·`source`·`action_type` 불변) | L2 |
| `toggle_automation_rule` | `rule_id`, `enabled` | L2 |
| `delete_automation_rule` | `rule_id` | L2 |

- **식별 흐름**: 사용자는 rule_id를 모른다 — "22시 소등 규칙 꺼줘" → `list` 조회 → 이름·내용 매칭 → 대상 도구 호출(2콜). 유사 룰 복수 매칭 시 보완 질문.
- **삭제 안전장치(프롬프트 지침)**: 삭제는 사용자가 명시적으로 요청한 경우에만 실행하고, 대상이 모호하면 먼저 되묻고, 대안으로 비활성화(toggle)를 제안한다. 오삭제 복구는 재생성(시드 룰은 재enable 시 자동 복구).
- **시드 룰 커스터마이즈**: 수정은 반드시 `update`로 — `seed_key` 보존되어 재enable 시 중복 시드가 발생하지 않는다(삭제+재생성은 사용자 룰 전용 패턴).

### 즉석 알림 도구 — `send_notification` (D21-5)

`send_notification(target, message)` — 즉석 거주자 전언·알림("아빠한테 저녁 먹으래 전해줘")을 룰 없이 1콜로 발행한다.

- **target**: audience 어휘 재사용 — `household | user:{user_id}`. LLM이 `user_profiles` 캐시에서 이름→user_id를 해석한다. 미존재 대상은 ToolMessage 에러.
- **발행**: 정본 계약 그대로 — `omnihub:event:notify:dispatch`에 `NotificationEvent{target_user_id, message, severity:"normal"}` (`household`는 user_id별 N건, notify 룰과 동일 전개).
- **severity = `normal` 고정**: critical(전 채널 강제·quiet hours 관통) 발행은 비상 시스템(direct_control 결과 통지·notify 룰) 소관 — chat 즉석 경로에서 LLM 판단 오발사를 원천 차단한다.
- **인가 L1**(거주자 전체) — 기기 on/off와 동급 일상 기능. dedup 없음(발화당 1건).

### 기기 할당 도구 — `assign_device` (D21-10)

`assign_device(node_id, ep, label="", space_id="")` — 기기 이름/공간 **부분 갱신**(2026-06-29). label·space_id 독립: 이름만(등록 또는 rename·공간유지)·공간만(이동·이름유지)·둘 다(온보딩). 미지정 인수는 기존 등록값 병합(agent 측), 대상은 `unassigned` 또는 **이미 등록된 기기**(rename/move 허용). `GatewayService.AssignDevice` gRPC 배선(full 값 전송, 병합은 도구 내). 커미셔닝(신규 기기 추가)은 불가 — 모바일 앱 전용.

- **검증**: 대상이 `HomeContext.unassigned_devices`에 실재 + `space_id`가 `spaces`에 존재(공간 이름→id는 LLM이 HomeContext에서 해석). 실패는 ToolMessage 에러.
- **인가 거주자(`omnihub:resident`)** — 모델 A 일반 CRUD(D23-2 G1).
- **후속 흐름 무변경**: Gateway SQLite 갱신 → Redis 미러 → `profile_updated` PUBLISH → Agent self-heal → fast-path `hot_compile()`.

### 게스트 출입 도구 — `grant_guest_access` (D23-1 M7)

`grant_guest_access(node_id, ep, guest_name, start_ts, end_ts)` — DoorLock에 방문 기간 한정 임시 PIN을 발급한다("손님 방문해 — 오늘 저녁부터 내일까지"). `MatterService.GrantGuestAccess` gRPC 배선(Agent의 기존 Matter gRPC 클라이언트). 응답 PIN을 사용자에게 전달(거실 디스플레이 게스트 Wi-Fi QR과 연계 — features §3.4).

- **검증**: 대상이 DoorLock(cl 257) 보유 기기 + `availability != offline`. 시간 파싱(start/end)은 LLM이 자연어→epoch 해석.
- **인가 critical** — 물리 출입 부여는 고위험 → `user.scopes ∋ omnihub:critical`(PIN/MFA 승격) 검사. 미보유 시 ToolMessage 에러로 LLM이 승격 필요를 안내. Gateway `POST /api/devices/{node}/guest-access`와 동일 레벨(D23-2 G1 — 모델 A critical 집합).
- **만료·회수**: Matter YearDaySchedule가 윈도우 밖 PIN을 거부, 슬롯 회수는 Matter 자체 sweep(svc-matter DM5.3). Agent는 별도 타이머 불요.

### 확장 서비스 Tool (동적 등록)

Extension manifest의 `tools[]`를 읽어 LangGraph Tool로 동적 등록한다.

```python
def make_tool(tool_def: dict, service_name: str) -> BaseTool:
    def _run(**kwargs):
        return grpc_clients[service_name].CallTool(
            method=tool_def["name"], args=kwargs
        )
    return StructuredTool.from_function(_run, name=tool_def["name"],
                                        description=tool_def["description"])
```

---

## Fast-Path 바이패스 파서 (D18)

단순 1단계 기기 제어 발화(예: "거실 불 켜줘")에 대해 LLM 추론 그래프를 완전히 우회하고 Matter gRPC를 직접 호출하는 초고속 경로다.

### 동작 원리

```
사용자 발화 수신 (AgentService.Chat)
  → FastPathParser.parse(utterance) 시도
      ├─ 매칭 성공 → Matter.InvokeCommand gRPC 직접 호출 → ACK 스트림 반환 (조기 종료)
      └─ 매칭 실패 / 모호 → chat_graph Slow-Path 폴백
```

파서는 두 단계 전략으로 기기를 특정한다.

1. **정확 라벨 포함 검사 (우선)**: 발화에 HomeContext 기기 라벨명이 통째로 포함되어 있으면 즉시 단일 기기로 확정한다.
2. **컴파일된 정규식 매칭 (폴백)**: 공간명·기기 지칭어·동사를 결합한 단일 정규식으로 1홉 매칭한다.

두 경우 모두 **다중 기기 모호성 가드레일**을 통과해야 한다: 매칭 후보가 2개 이상이면 `None`을 반환하여 Slow-Path로 넘긴다.

**예약·조건·규칙 의도 가드 (선제 bypass 차단):** 발화에 예약·주기·조건·규칙 의도 표현이 있으면 즉시 제어가 아니라 자동화 규칙 등록이므로 fast-path를 **bypass하지 않고** `None`을 조기 반환해 LLM(`create_*_rule`)으로 폴백한다(`fast_path.py` `_SCHEDULE_GUARD_RE`:21-26, `parse()` 조기 반환:182-183). 가드 토큰 = 반복 주기(매일·매주·마다 등)·규칙 등록 의도(예약·자동화·규칙·루틴·스케줄·타이머)·미래 시각(`\d+시`·`\d+분`·정각 등)·조건 트리거(하면·되면·열리면·감지·들어오면 등). 라이브 E2E(2026-06-23)에서 "매일 아침 7시에 거실등 켜줘"가 즉시 제어로 새던 버그를 정정한 가드이며, 전용 테스트 `test_fast_path_schedule_guard.py`가 존재한다.

### Hot-Compile

`FastPathParser.hot_compile()`은 HomeContext의 공간·기기 목록과 `fast_path_config.json` 정적 사전을 합성하여 단일 정규식을 (재)컴파일한다. 다음 시점에 자동 실행된다.

- 서비스 기동 직후 (`serve()`에서 초기화)
- `omnihub:event:home:profile_updated` 수신 후 self-heal 완료 시
- `omnihub:event:device:catalog` 수신 후
- `omnihub:event:request:fast_path_updated` 수신 시 (Redis 커스텀 키워드 오버라이드 변경)
- 확장 서비스 manifest 처리 완료 후

### Redis 커스텀 키워드 오버라이드

`omnihub:state:request:fast_path` Redis Hash에 단어→카테고리:액션 매핑을 저장하면 `merge_redis_override()`가 정적 사전에 병합하고 `hot_compile()`이 재컴파일한다. 코드 변경 없이 사용자 정의 발화 패턴을 추가할 수 있다.

### 정적 사전 (`fast_path_config.json`)

기기 유형별 지칭 키워드와 액션 동사 목록을 관리한다. 지원 카테고리: `lighting`, `doorlock`, `valve`, `blind`. 카테고리는 **키워드 그룹·동사 매핑** 용도이며(cl 결정용 아님), 실제 cl 은 action 에서 해소한다(아래).

### 클러스터·값 추출

파서는 발화에서 수치(`\d+`)를 추출하여 `value` 필드로 전달하고, **action → cl** 단일 정본(`control_cl.ACTION_CL` — core 와 공유, D25 §25.5-c)으로 Matter 클러스터 ID를 결정한다. 기기 능력 게이트도 이 cl(예: `upOrOpen`→WindowCovering **258**)이 기기의 실제 cluster set 에 있는지로 검증한다(cat→단일 cl 가정 폐기 — 디밍 조명 등 멀티-cluster 누수 차단). 반환 페이로드: `{node_id, ep, cl, action, value, target_label}`. ⚠️ **`action` 은 matter.js 메서드명 그대로** `InvokeCommand.command` 에 실린다 — 도어락은 `lockDoor`/`unlockDoor`(구 `lock`/`unlock` 은 미존재 메서드라 바이패스·LLM 양 경로에서 늘 실패했다, 2026-08-21 정정). 어휘 정본·회귀 가드 = DESIGN.md D25 §25.5-c.

---

## AutomationEngine

### 트리거 분류

| 트리거 | 처리 위치 | 이유 |
|---|---|---|
| `type=event` (반응형 — device·home·ext, `evt:` Matter Event 포함) | Agent 내부 AutomationEngine | 이미 수신 중인 Redis 이벤트(`attribute_changed`·`matter_event`)를 직접 활용 |
| `type=absence` (무활동) | Agent 내부 5분 스캔 루프 + DuckDB lookback | 이벤트 부재는 도착 기반 매칭 불가 — 이력 조회 판정(재시작 견고). `db-schema.md §3.1` |
| `cron`, `datetime`, `rrule` (시간 기반) | Scheduler Service (외부) | 타이머 루프와 rrule 계산을 Agent 루프 밖으로 격리 |

### Cooldown & Debounce

- **60초 고정 Cooldown (R06):** 동일 규칙의 재발화를 60초 동안 차단. 센서 이벤트 및 scheduler 타이머 발화 전체에 통합 적용. 인메모리 딕셔너리로 검사 주기 통제.
- **200ms Debounce (R20):** Redis SUBSCRIBE 입구 레벨에서 동일 기기/속성에 대해 200ms 최소 간격 필터 적용. Matter 속성 폭주 시 AutomationEngine CPU 병목 방지.

```python
class AutomationEngine:
    _cooldown_map: dict[str, float] = {}  # rule_id → last_fired_ts

    async def evaluate(self, event: AttributeChangedEvent):
        rules = await self._match_rules(event)
        for rule in rules:
            if self._is_cooldown(rule.id):
                continue
            self._update_cooldown(rule.id)
            asyncio.create_task(self._run_automation(rule))

    def _is_cooldown(self, rule_id: str) -> bool:
        last = self._cooldown_map.get(rule_id, 0)
        return (time.time() - last) < 60
```

### automation_graph 실행

```python
AutomationState = {
    "rule_id": rule.id,
    "trigger": {"type": "attribute_changed", "event": event},
    "home": home_context.snapshot(),
    "tool_call_count": 0
}
# automation_graph.invoke(state, config={"temperature": 0.0})
```

`automation_graph`는 stateless이며 `SqliteSaver` checkpointer를 사용하지 않는다. 매 발화 시 독립적으로 실행된다.

---

## Startup Cleanup — 데이터 보존 정책

데이터 보존 기간 및 cleanup 대상은 **[DESIGN.md D6 — Agent DB 데이터 보존 정책](../DESIGN.md#d6--db-및-redis-스키마-설계-)** 을 단일 원천으로 관리한다.

**실행 시점:** `checkpointer.setup()` 완료 직후 (`checkpoints` 테이블 생성 보장), gRPC 서버 바인딩 전.  
**주기 실행:** 매일 03:00 KST `run_periodic_cleanup` 백그라운드 태스크.  
**실패 처리:** 정리 실패 시 경고 로그 후 기동 계속 (서비스 시작 차단 금지).

---

## gRPC Server — AgentService

주소(TCP): `agent:50052`

| RPC | 설명 |
|---|---|
| `Chat` | 채팅 요청 수신 + `chat_graph` 실행 + Server Streaming 토큰 릴레이 |
| `GetScheduledRules` | Scheduler 기동 시 cron/datetime/rrule 규칙 반환 (`_TIME_TRIGGER_TYPES`, main.py:403) |
| `ListChatSessions` | 사용자 대화 세션 목록 반환 (🚧 D29 — 미구현) |
| `GetChatHistory` | 특정 세션의 메시지 이력 반환 (🚧 D29 — 미구현) |

**Chat 타임아웃:** 60초 (Server Streaming 전체 deadline. D8).

### 대화 이력 조회 RPC (Chat History — D29) ✅

대화는 `chat_graph`의 `SqliteSaver` checkpoints 에 durable 저장된다(`thread_id = "{user.id}:{session_id}"`, `add_messages` 누적, 365일 미활동 cleanup). 이를 웹에 표출하기 위한 **읽기 전용** RPC 2종 — 기존 `extract_messages_for_user`(main.py) 로직 재사용. **저장은 `Chat` 경로 그대로**, 신규는 조회만.

| RPC | 요청 → 응답 | 구현 |
|---|---|---|
| `ListChatSessions` | `(user_id, limit)` → `[{session_id, last_active_at, preview}]` | `SELECT DISTINCT thread_id FROM checkpoints WHERE thread_id LIKE '{user_id}:%'` + `thread_registry.last_active_at` JOIN·내림차순. `preview` = 세션 마지막 메시지 요약(= **자동 세션 제목**) |
| `GetChatHistory` | `(user_id, session_id)` → `[{role, content, ts}]` | `checkpointer.aget_tuple({thread_id})` 그래프 상태의 `messages` 추출(단일 세션판). `role` ∈ `user`\|`assistant` |

- **본인 격리:** `thread_id`에 `user.id` 포함 — 호출자(Gateway)가 **토큰 `user.id`를 주입**하므로 타인 세션 접근 불가(§D29.1). Agent는 받은 `user_id`로만 `LIKE` 필터.
- **`thread_id` 분리:** `rpartition(":")`(생성 규칙 `f"{user.id}:{session_id}"`와 대칭 — `user.id` 내 `:` 안전).
- **PII:** `content`(발화 본문) 로깅 금지(`Chat` 핸들러 규약 동형 — logging.md §5-1).
- 정본: `DESIGN.md D29`. Gateway 라우트 = `svc-gateway.md` 대화 이력.

---

## LLM 시스템 프롬프트 구성 전략

매 요청 시 HomeContext 전체를 **시맨틱 필터링 및 자연어 역매핑 번역**을 적용하여 시스템 프롬프트에 직렬화해 삽입합니다. LLM은 무겁고 복잡한 Tool 왕복 없이도 즉시 집안 상황을 가독성 높은 자연어로 정확하게 파악합니다.

**현재 시각 주입 (D21-2):** 프롬프트 맨 앞에 `현재 시각: YYYY-MM-DD(요일) HH:MM, {timezone}` 한 줄을 주입한다. 타임존 출처는 `household.timezone`(D19 — HomeContext 인메모리 캐시, Redis 왕복 0). cron/datetime 트리거 생성(`create_*_rule`)과 상대 시각 발화("내일 아침 8시") 해석의 전제다.

### 1. 시맨틱 필터링 (Prompt Token Saver)
- **화이트리스트 클러스터만 노출**: 사용자가 음성/채팅으로 실제 제어해야 하는 클러스터(`cl: 6 (OnOff)`, `cl: 8 (LevelControl)`, `cl: 257 (DoorLock)` 등)와 환경 맥락 판단에 필요한 센싱 클러스터(`cl: 1026 (Temp)`, `cl: 1029 (Humid)`, `cl: 1030 (Occupancy)` 등)만 선별하여 시스템 프롬프트에 동적 노출합니다.
- **관리성 클러스터 원천 차단**: 배터리 상태(`cl: 91 - PowerSource`)나 기본 기기 메타데이터(`cl: 40 - BasicInformation`, `cl: 62 - OperationalCredentials` 등)는 토큰 낭비와 환각 방지를 위해 프롬프트 생성 시 전면 필터링하여 감춥니다. (단, 배터리가 10% 이하 등 긴급 방전 위기 시에만 자동화 룰 엔진을 통해 예외적으로 경고 주입)

### 2. 자연어 치환 역매핑 (Semantic Translation)
- 원시 숫자 클러스터 ID(예: cl=6, cl=8)를 사람이 읽기 쉬운 명칭과 제어 가능 액션 세트로 완전 치환 번역하여 LLM에게 제공합니다.

### 3. 시스템 프롬프트 직렬화 템플릿 예시

```
현재 시각: 2026-06-13(토) 14:32, Asia/Seoul

=== 현재 날씨 (extensions.kma) ===
구름많음, 18.5°C, 바람 3.2m/s
예보: 15:00 구름많음 19.0°C / 18:00 흐림 17.5°C

=== 장치 현황 (devices) ===
• 거실등 [거실] (온라인)
  - 지원 기능: OnOff (전원 스위치 제어 - turn_on/turn_off), LevelControl (밝기 디밍 제어 - set_level: 0~254)
  - 현재 상태: 전원 켜짐 (onOff: true), 밝기 수준 128 (currentLevel: 128)
  - 기기 식별자: node=node-0001 ep=1

• 안방 온습도 센서 [안방] (온라인)
  - 지원 기능: TemperatureMeasurement (실내 온도 감지), RelativeHumidityMeasurement (실내 습도 감지)
  - 현재 상태: 온도 22.5°C (measuredValue: 2250), 습도 45% (measuredValue: 4500)
  - [필터링 안내]: 배터리 정보(PowerSource)는 토큰 절약을 위해 상시 필터링 제외됨
  - 기기 식별자: node=node-0002 ep=1

• 안방 도어락 [안방] (오프라인 - 작동 불가 상태)
  - 지원 기능: DoorLock (문 열림/잠금 제어 - lock/unlock)
  - 현재 상태: 오프라인 (기기 전원 단절 또는 통신 불가)
  - [주의]: 이 기기는 오프라인 상태이므로 제어 도구(control_device)를 실행할 수 없습니다.
  - 기기 식별자: node=node-0003 ep=1

• 현관 누수센서 [주방] (절전 - 명령 예약됨)
  - 지원 기능: BooleanState (누수 접점 감지)
  - 현재 상태: 절전(ICD 배터리 기기) — 제어 시 깨어날 때까지 명령이 예약(queued)됩니다
  - 기기 식별자: node=node-0004 ep=1

=== 미할당 장치 (unassigned_devices) ===
• (참고: assign_device Tool을 사용하여 발견된 신규 매터 기기를 적절한 방과 이름으로 할당해야 합니다.)
```

**토큰 절약 필터링:** Root Node(endpoint 0) — 제어/센서 클러스터가 전혀 없는 기기 — 는 시스템 프롬프트 주입 대상에서 영구 필터링하여 비용을 최소화합니다.

---

## LLM 인프라 (D10)

- **백엔드:** OpenAI 호환 서빙이면 무엇이든(LM Studio / Ollama / vLLM / SGLang RadixAttention) — 코드는 백엔드-무관. **현행 운영 핀 = LM Studio**(호스트 실행, MLX 엔진, `:1234`). 2026-07-17 Ollama→LM Studio 전환, 모델은 동일 qwen3.5 9B MLX (근거·실측 = `plan-agent-prompt-tuning.md` §P14)
- **격리 경계:** 외부 LLM 엔진(HTTP/TCP)과의 통신은 `AgentService` 내부에서만 로컬 루프백(`127.0.0.1`)으로 제한. 타 서비스는 `agent:50052`(TCP)를 통해서만 접근.
- **호출 클라이언트:** `langchain_openai.ChatOpenAI`(OpenAI 호환 API). 인스턴스 3개 — `self.llm`(chat, temp 0.1)·`self.llm_auto`(automation, temp 0.0)·AnalysisGraph `self._llm`(temp 0.0). 정의 = `services/agent/core/agent_core.py:528-566`, `core/analysis.py:19-36`.
- **구성 env(3 클라이언트 공통, 코드 폴백 = 확정 규격 핀):**

| env | 코드 폴백 | compose 값 | 의미 |
|---|---|---|---|
| `LLM_BASE_URL` | `http://127.0.0.1:1234/v1` | `http://host.docker.internal:1234/v1` | 서빙 엔드포인트 |
| `LLM_MODEL` | `qwen/qwen3.5-9b` | 〃 | 모델 식별자(LM Studio 표기) |
| `LLM_REASONING_EFFORT` | *(빈값 = 파라미터 미전송)* | `none` | 하이브리드 thinking 제어 — `none`=오프 |
| `LLM_MAX_TOKENS` | `2048` | 〃 | 폭주 생성 캡(§P13) |
| `LLM_REQUEST_TIMEOUT` | `180` | 〃 | 스톨 스트림 캡(httpx read, §P13) |
| `LLM_PROMPT_LANG` | `en` | 〃 | 시스템 프롬프트 정적부 언어(§P12) |
| `LLM_WARMUP` | `1` | 〃 | 기동 프리로드(`main.py: warmup_llm`) |

  - `LLM_REASONING_EFFORT` 만 코드 폴백이 확정 규격(`none`)과 다르다 — **의도된 비대칭**이다. 미지 파라미터를 400 으로 거절하는 백엔드가 있어 bare 실행 기본값은 "미전송"이 안전하고, 운영 경로(compose)가 `none` 을 핀한다. `qwen3.5` 에서 `chat_template_kwargs`·`/no_think` 는 무동작 — `reasoning_effort` 가 유일한 제어 경로(§P14 실측).

### 동시 요청 처리·처리량 (운영 참고)

> **요지: 앱(agent) 계층은 동시 수신 가능, 실제 직렬화 지점은 LLM 백엔드.** "아파트 한 세대" 전제(CLAUDE.md)상 동시 사용자 수가 적어 **현재는 별도 동시성 정책 없이 백엔드 자동 큐잉에 위임**한다. 본 항목은 확정 설계 결정이 아니라 **현 동작의 서술 + 세대주 튜닝 레버** 기록이다.

**① 앱 계층 — 동시 수신은 막혀 있지 않음**
- gRPC = `grpc.aio.server()`(asyncio), `Chat`은 `async def` + `astream_events` 스트리밍(`services/agent/main.py`). → 사용자 A의 응답을 기다리는 동안 B 요청을 못 받는 구조가 **아니다.**
- **동시성 강제 장치 없음**: per-session lock·세마포어·단일 큐 미적용. 같은 `user:session_id`로 빠르게 중복 전송 시 race 여지 존재(현재 미보호).
- **✅ 해소(2026-07-05, §P13):** LLM 노드는 `async def _llm_node`(`core/agent_core.py:732`)로 전환돼 `ainvoke` 를 쓴다 — 취소 전파(클라이언트 deadline → 백엔드 점유 해제)가 목적이었고, 동시성 측면의 `.ainvoke()` 정합화도 이때 함께 이뤄졌다. 도구 실행 노드(`_action_node:784`)는 **의도적으로 sync 유지** — 아래 "반쪽 async 함정" 참조.

**② 백엔드 계층 — 멀티 요청 자체는 지원, 그러나 미설정**
- 백엔드는 호스트에서 별도 실행하므로 동시성 설정은 `docker-compose.yml` 밖이다(agent 는 HTTP 클라이언트일 뿐). LM Studio 는 서버 설정의 동시 요청/모델 인스턴스 수, Ollama 는 `OLLAMA_NUM_PARALLEL`·`OLLAMA_MAX_LOADED_MODELS` 가 해당 레버.
- **현재 우리는 어느 쪽도 조정하지 않는다** — 기본값(백엔드가 가용 메모리 기준 자동 결정)에 위임.
- 병렬 슬롯을 늘리면 KV 캐시가 슬롯 수만큼 곱해지고 단일 처리량을 나눠 쓴다 → 단일 머신·단일 세대에서는 실질적으로 **순차에 가깝게** 처리된다(9B MLX 로 내린 뒤 메모리 압박은 완화됐으나, 처리량 분할은 그대로).

**③ 세대주 튜닝 레버 (필요 시)**
| 목표 | 조치 | 트레이드오프 |
|---|---|---|
| 현 상태(권장, 단일 세대) | 무변경 — 자동 큐잉 위임 | 동시 요청은 사실상 순차 |
| 동시 응답성↑ | 백엔드 병렬 슬롯 상향(LM Studio 서버 설정 / Ollama `OLLAMA_NUM_PARALLEL=2~4`) + 메모리 확보 | 메모리↑·요청당 처리량↓ |
| 앱 병목 제거 | ✅ 완료(§P13) — `_llm_node`·`_automation_llm_node` async+`ainvoke`. 추가 레버 없음 | — |

### ainvoke 전환 시 선결 조건 (왜 한 줄 치환이 아니었나)

> **✅ 이 전환은 2026-07-05(§P13)에 완료됐다.** 아래 분석은 **왜 LLM 노드만 async 로 올리고 도구 노드는 sync 로 남겼는지**의 근거로 유효하다 — 현행 구조는 `_llm_node`(async, 순수 HTTP=httpx async) + `_action_node`(sync, 내부에 동기 gRPC) 조합이라 아래 함정을 **회피한 상태**다. 도구 노드를 async 로 올리려면 표의 동기 I/O 정리가 여전히 선결 조건이다.

`.ainvoke()`는 노드를 `async def`로 올려야 하고, 그 순간 노드 실행이 **스레드풀 → event loop**로 이동한다. 노드가 sync `def`면 LangGraph가 **스레드풀에서** 돌려 내부 blocking I/O가 loop를 안 막는다(역설적으로 안전). async화하면 노드·툴 안의 **모든 동기 I/O가 event loop를 직접 블로킹** → 부분 전환은 동시성을 오히려 악화시킨다("반쪽 async 함정"). 전환하려면 아래 동기 I/O를 **전부 `asyncio.to_thread()` 래핑 또는 async 클라이언트(`grpc.aio`)로 교체**해야 한다. (선례: `main.py` 의 직접 제어 경로가 이미 `await asyncio.to_thread(stub.InvokeCommand, ...)` — `services/agent/main.py:238`.)

위치는 모듈 분할(`core.py` → `core/*.py`) 이후 기준 — 줄번호는 표류하므로 심볼로 찾는다.

| 종류 | 위치 | 호출 |
|---|---|---|
| sync gRPC | `core/agent_core.py`: `control_device:889`·`assign_device:1253`·`grant_guest_access:1300`·`make_ext_tool:165` | `stub.*()` (channel=`grpc.insecure_channel`, 비-aio) |
| DuckDB | `core/agent_core.py`: `query_sensor_history:1335` · `core/automation_engine.py`: `_duckdb_last_event_ts:187` | `duckdb.connect/execute` |
| SQLite | `_llm_node`(제안 조회 — 정상 경로는 `main.py:287` 에서 `to_thread` 스냅샷 주입, **미주입 폴백 경로만** 노드 내 동기 조회) · `core/automation_engine.py`: `_load_active_rules:65` · `create_*_rule` · `core/agent_core.py`: `dismiss_suggestion:1448` | `sqlite3.connect/execute` |
| sync Redis | `core/agent_core.py`: `_sync_redis_publish:274` | `_redis.Redis(...).publish()` |

> **반대 논거(스레드풀 고갈):** ~~현 sync-노드 방식은 LLM이 느리면 요청당 워커 스레드를 길게 점유한다~~ → **§P13 이후 무효**. LLM 대기는 async(`ainvoke`, httpx)로 옮겨져 워커 스레드를 점유하지 않는다. 남은 스레드풀 점유는 도구 실행(`_action_node`, 수십 ms 급)뿐이라 anyio 기본 한도(~40)에 닿을 여지는 더 줄었다.

### 기존 잠재 버그 — async 함수 내 동기 I/O (ainvoke와 무관) — ✅ **해소됨**

> **⚠️ 상태 정정(2026-08-17 확인)**: 아래 본문은 "전건 미수정 — 설계 기록만"으로 서술되어 있으나 **코드에서는 B1~B24 전건이 이미 해소**됐다. 근거 = 회귀 가드 `services/agent/test_no_blocking_io_in_async.py` 의 `KNOWN_PENDING == set()` + 통과(가드 계약 = "현재 위반 == KNOWN_PENDING 정확 일치" → 현재 위반 0). 구현 트랙 `plan-async-blocking-remediation.md` 의 체크박스만 갱신되지 않은 상태다.
> 아래 표·근거·심각도 서술은 **당시 진단 기록**으로 보존한다(무엇을 왜 고쳤는지의 정본). 현행 불변식 = "`async def` 본문에 미래핑 blocking I/O 0건, 가드로 영구 강제".

`HomeContext`에 **이미 `async def`인데 동기 blocking I/O를 await/`to_thread` 없이 직접 호출**하는 3곳이 있(었)다. 단일 event loop(async gRPC 서버)를 그 호출 시간만큼 정지시킨다 — 1차 소스 검증 완료(2026-06-26).

| # | 위치(core.py) | 동기 호출 | 호출 빈도 | 블로킹 폭 | 심각도 |
|---|---|---|---|---|---|
| B1 | `self_heal:345` | `gateway_stub.GetHomeProfile(timeout=5.0)` (sync gRPC) | 기동 1회 + **Redis (재)연결마다**(`main.py:832/897/949`) | **최대 5초**(Gateway 지연/불가 시 timeout 전까지 loop 동결) | 🔴 HIGH |
| B2 | `self_heal:449~457` | `duckdb.connect`+`DELETE`+기기수만큼 `INSERT`+`commit` | B1과 동일 시점 | 기기 수 비례(세대 규모 小) | 🟠 MED |
| B3 | `_log_state_to_duckdb:568~574` | `duckdb.connect`+`INSERT`+`commit`+`close` | **firehose**(기기 attr 갱신·matter event마다, `create_task`로 발사: `core.py:555/563`) | 짧으나 빈발 → loop jitter 누적 | 🟠 MED |

**핵심:** B1이 머리. 기동 시점(서버 미서빙)엔 무해하나, **연결 끊김→재연결**은 라이브 서빙 중 발생하고 그때 self_heal이 connect_callback에서 실행되어 **진행 중인 모든 Chat 스트림·하트비트가 최대 5초 정지**한다. B3는 짧지만 센서 firehose 빈도로 loop를 잘게 끊어 지연 변동(jitter)을 만든다.

**수정 방향(저비용):** 세 곳 모두 `await asyncio.to_thread(...)`로 감싼다(라이브러리 교체 불요, `run_direct_item` 선례 동형). B1은 gRPC라 `grpc.aio` 전환도 대안이나 stub 계층 전반 변경이라 과함 — `to_thread`가 최소 변경. **단일 세대·저동시성이라 평시 체감은 작아 잠복**하지만, 재연결 폭주·센서 폭주 시 표면화 가능. ainvoke 전환과 **독립적으로** 고칠 가치가 있다(아직 미수정 — 설계 기록만, 구현은 별도 결정).

#### 전수 조사 결과 — 동일 패턴 신규 21건 (B4~B24, 2026-06-26)

`services/agent/`·`packages/shared-py/` 전 `async def` 전수 스윕 결과, B1~B3은 빙산의 일각이었고 **동일 안티패턴이 총 24건(B1~B24)**. 패턴이 단순·기계적이라(`sqlite3.connect`/`duckdb.connect`/sync stub을 async 함수 안에서 미래핑 호출) **gRPC 핸들러·자동화 엔진·배경 작업 전반에 퍼져 있다.** **B1~B24 전건 1차 소스 검증 완료(2026-06-26)** — 인클로징 함수의 `async def` 여부·동기 호출 라인·`to_thread` 부재를 코드에서 직접 확인. (sync 헬퍼 `_load_active_rules:758`·`_load_rule_by_id:770`·`_consume_datetime_rule:782`·`_log_execution_history:797`·`_duckdb_last_event_ts:879`는 모두 sync `def`인데 async 함수에서 await/`to_thread` 없이 호출됨.)

> **결정적 정황(오발 vs 의도):** 24건 모두 **누락**이지 의도된 trade-off가 아니라는 직접 증거 2개.
> - `run_periodic_analysis`(B23/B24)는 같은 함수 안에서 duckdb 읽기는 `await asyncio.to_thread(_detect_device_patterns, ...)`(`main.py:1370`)로 **올바르게** 감싸 놓고, 바로 뒤 sqlite INSERT(`:1373`)는 **맨 `sqlite3.connect`**. 한 함수 내 래핑 불일치.
> - **B6 matter_stub 주석은 "참이지만 오도".** `main.py:329` 주석(`matter_stub 은 동기 스텁이므로 await 하지 않는다`)의 사실 주장(sync 스텁·`await` 시 `TypeError`)은 **둘 다 참**이나, 결론을 맨 동기 호출로 맺어 **블로킹 버그를 해법으로 포장**. 정답은 `await asyncio.to_thread(stub.InvokeCommand, ...)` — **동일 메서드를 `run_direct_item`(`core.py:1101`)이 이미 그렇게 래핑**. 즉 `await` 제거는 의식적이나 **블로킹 수용은 비의식적**(to_thread 선례를 빠뜨린 누락). → B6도 의도된 sync가 아님.

**P0 — firehose / hot-path (단발 폭 또는 빈도 최대):**

| # | 위치 | async 함수 | 동기 호출 | 빈도 |
|---|---|---|---|---|
| B4 | `core.py:839` | `_evaluate_event` | `_load_active_rules()`→`sqlite3`(`:760`) | 기기 attr 변경마다(firehose) |
| B5 | `main.py:1169` | `start_redis_subscription` | `duckdb.connect`+INSERT(extension_log) | 확장 이벤트마다 |
| B6 | `main.py:331` | `Chat` | `matter_stub.InvokeCommand(timeout=3.0)` (sync gRPC) | Fast-Path 직접 제어(채팅 hot-path) |

**P1 — gRPC 핸들러 (요청마다, `sqlite3.connect` 직접):** B7 `GetScheduledRules:421` · B8 `ListAutomationRules:455` · B9 `CreateAutomationRule:479` · B10 `ToggleAutomationRule:502` · B11 `UpdateAutomationRule:565` · B12 `DeleteAutomationRule:593` · B13 `GetPendingSuggestions:608` · B14 `ApproveSuggestion:633` · B15 `RejectSuggestion:674` · B16 `RecordDeadLetter:691` (모두 `main.py`).

**P2 — 자동화 엔진 (규칙 실행 후·주기 루프):** B17 `process_rule_execution`→`_log_execution_history()`(`sqlite3:801`, 5곳) · B18 `_dispatch_notify`→동(2곳) · B19 `scan_absence_rules:918`→`_load_active_rules()` · B20 `scan_absence_rules:928`→`_duckdb_last_event_ts()`(`duckdb:893`) · B21 `start_redis_subscription`→`_load_rule_by_id`/`_consume_datetime_rule`(`main.py:1114/1127`, scheduler trigger 수신). B19/B20은 **5분 주기 루프**.

**P3 — 배경 작업 (저빈도):** B22 `startup_cleanup`(sqlite 5 + duckdb 2, 기동 1회) · B23/B24 `run_periodic_analysis`(sqlite, 일 1회 03:30) — 모두 `main.py`.

> **정상(래핑됨):** `run_direct_item:1101/1107` — `await asyncio.to_thread(stub.InvokeCommand/WriteAttribute, ...)`. **제외:** `@tool` 함수(`control_device` 등)는 sync `def`라 LangGraph 스레드풀 실행 → loop 비블로킹(이번 대상 아님). `shared-py/logger.py`는 async 함수 없음.

**통합 수정 방향:** 전건 `asyncio.to_thread()` 래핑이 최소·균일 해법(라이브러리 교체 불요). 본격적으로 가면 DB 접근을 `aiosqlite`/스레드풀 헬퍼로 일원화하는 게 정공법이나 범위가 큼. **현재 전건 미수정 — 설계 기록만.** 단일 세대 전제상 평시 영향은 작으나, 자동화 규칙·센서·핸들러 트래픽이 겹치면 누적 jitter로 표면화 가능. ainvoke 전환을 하든 안 하든 **이 24건은 독립 트랙으로 일괄 처리**가 합리적 — 구현 착수는 별도 설계 결정.

#### DB 쓰기 동시성 정책 — 실측 확정 (2026-06-26)

`to_thread` 병렬화는 현재 event loop가 강제하던 쓰기 직렬성을 **푼다** → DB 쓰기 경합이 새로 생길 수 있어 실측으로 정책 확정. (probe: duckdb 1.5.3=uv.lock 핀 일치, sqlite WAL+busy_timeout.)

| 백엔드·패턴 | 정책 | 실측 근거 |
|---|---|---|
| **SQLite** 전체(핸들러·규칙·제안) | WAL(파일영속) + **`busy_timeout=5000`/커넥션**(`db.connect_sqlite` 일원화). **앱 락 없음** | SQLite가 writer를 내부 직렬화 + busy_timeout이 즉시-BUSY를 투명 대기로 전환. 트랜잭션=단문. asyncio.Lock은 **중복**(이미 직렬화됨)이라 불채택 |
| **DuckDB append** = `_log_state_to_duckdb`(B3)·extension_log(B5) — **firehose** | **나이브 `to_thread`, 락·재시도 없음** | per-call connect 동시 32스레드×16000 INSERT **실패 0·전수 보존**. 전역 Lock은 throughput **7배 저하**(불채택) |
| **DuckDB mutate** = self_heal `DELETE+INSERT`(B2)·cleanup `DELETE`(B22·정기 cleanup) | **`duckdb.TransactionException` 캐치 → 소폭 재시도(≤3, 짧은 backoff)** | 같은 테이블 동시 DELETE/같은 행 UPDATE는 `Conflict on tuple deletion!`/`Conflict on update!` 발생. 단 **희소 경로**(재연결·기동·일1회)라 재시도가 락보다 단순·견고. cleanup `DELETE device_state_log` ↔ firehose `INSERT` 교차충돌도 재시도로 흡수 |
| **DuckDB read** = `_duckdb_last_event_ts`·sensor history | 그냥 `to_thread` | MVCC — 읽기는 쓰기와 비차단(혼합 RW 무경합) |

> **핵심:** 동시성-임계 경로(firehose append)는 **무락이 정답**(락이 오히려 7× 해). 처리 대상은 **희소 mutate(DELETE/같은행 UPDATE)뿐**이며 거기에만 conflict-retry. "WAL이면 다 충분"은 **SQLite 한정** 표현이었고, DuckDB는 WAL과 무관하나 **append는 무락 안전·mutate만 retry**가 실측 결론. (probe 스크립트는 일회성 — 미커밋.)

> **구현 플랜:** `design/plan-async-blocking-remediation.md` (B1~B24 일괄 해소 + 회귀 가드).

---

## 배포·프로세스 관리 (정본=DESIGN.md D12)

프로세스 관리 모델은 **docker-compose 단일**(2026-06-24 확정, A). agent는 compose 서비스(`services/agent/Dockerfile`)로 구동 — **재시작 `restart: unless-stopped`**, **기동 의존성 `depends_on: {omnihub-redis: service_healthy}`**(구 systemd `Requires=`/`After=` 대체). 구 systemd unit 구성은 폐기. 상세 정본 = `DESIGN.md D12 — 배포 및 프로세스 관리`.

## 로그 레벨·이벤트 태그 정책 (2026-06-25 — ✅ 구현 완료)

> 전역 규약 = `CLAUDE.md` 로깅 규격 · 교차 서비스 비교 = `design/logging.md`. 레벨 floor = `LOG_LEVEL` env(기본 info, `shared-py` 구현 완료). 레벨 분포: info 92·warning 47·error 71·**debug 1**.
>
> ✅ **서비스명 통일 완료(2026-06-25)**: ① 바운드명 `core.py`=`"agent-core"`·`fast_path.py`=`"agent.fast_path"` → `get_logger("agent")` 단일. ② **더 깊은 위반 동시 해소** — 확장 처리 로그 ~16곳이 `service=<확장명>` kwarg로 바운드 `service:"agent"`를 **덮어쓰던**(예 `service:"kma-ext"` 출력, 1차 실측 확인) 충돌을 **`ext=<확장명>`로 리네임**(`service`는 항상 `"agent"`, 확장 신원은 `ext` 필드로 분리). 런타임 smoke 검증.

**(1) debug 강등** (firehose/페이로드 트레이스):

| 메시지 | 위치 | 비고 |
|---|---|---|
| `Extension cached_states updated` | `_subscribe_to_control_redis` | **확장 push마다**(폴링형 weather/sensor = firehose) |
| `Agent invoking tool` | `_tool_node` | tool 트레이스 + **full `args` 페이로드**(빈도 낮으나 페이로드가 강등 결정타) |
| `Fast-Path match candidate identified` | `fast_path.parse` | 최종 해소 전 중간 트레이스 |
| `duplicate matter_event ignored` | main | **이미 debug**(유지) |

**(2) info 유지** (lifecycle·CRUD·cleanup 저빈도): `Connecting to Gateway/Matter Service` · `Initializing LangChain ChatOpenAI client` · `Async gRPC Agent Service started` · `AsyncSqliteSaver checkpointer initialized` · `Initializing Agent databases`/`Connecting to SQLite/DuckDB` · `Applying/Applied SQLite migration` · `Cleaned up …` · `Periodic … scheduled/Running` · `update/toggle/delete_automation_rule` · `query_sensor_history` · `Loaded household timezone` · `Fast-Path Bypass Regex compiled`.

**(3) 레벨 불변 + `event` 태그** (마일스톤):

| 메시지 | 레벨 | `event` |
|---|---|---|
| `Chat requested` | info | `chat.request` (페이로드=user message+scopes **축소 권고**) |
| `Fast-Path Bypass MATCHED`/`CONFIRMED` | info | `chat.fast_path_hit` |
| `Fast-Path rejected (ambiguity/no-capability)` | info/warn | `chat.fast_path_reject` |
| `event rule matched` | info | `automation.rule_matched` |
| `absence rule fired` | info | `automation.absence_fired` |
| `control rule skipped (cooldown)` | info | `automation.skipped` |
| `Time trigger fired by Scheduler` | info | `automation.trigger_fired` |
| `Stateless execution of automation action`/`completed` | info | `automation.executed` |
| `Automation/Device pattern suggestions created` | info | `automation.suggested` |
| `Suggestion dismissed/approved/rejected` | info | `automation.suggestion_resolved` |
| `create_control/notify/direct_rule created` | info | `automation.rule_created` |
| `notify dispatched`/`send_notification dispatched` | info | `notify.dispatched` |
| `control_device executed` | info | `tool.control_executed` |
| `assign_device done`/`grant_guest_access granted` | info | `device.assigned`/`device.guest_granted` |
| `matter_event processed` | info | `device.event` (프로토콜 이산 사건 — reading firehose 아님) |
| `availability updated` | info | `device.availability_changed` (ICD wake 미감지로 flap 없음, R26) |
| `presence updated` | info | `home.presence_changed` |
| `Service manifest registered`/`Extension manifest processed` | info | `service.ext_registered` |
| `Service down event received`/`Extension deregistered` | info | `service.ext_down` |
| `Dependency liveness changed` | info | `service.liveness_changed` |
| `Redis reconnect detected — self-healing` | info | `service.redis_reconnect` |
| `Critically failed to load home profile from Redis` | **error** | `service.context_load_failed` |
| `Critical error running automation action` | **error** | `automation.execution_failed` |
| `Critically failed to compile Fast-Path Bypass Regex` | **error** | `chat.fast_path_compile_failed` |
| `Tool-loop 가드 발동`/`Tool call limit reached` | **warning** | `chat.tool_loop_guard` |
| `Tool authorization denied` | **warning** | `tool.authz_denied` |
| `queued command failed` | **warning** | `device.queued_failed` |

**(4) 일반 warning/error**(실패 경로) 재분류 없음 — Protobuf 파싱·Redis 로드·RPC 실패·DuckDB write 실패 등 적정.

**이미 침묵(모범)**: LLM 스트리밍 토큰 yield·`attribute_changed` 채널(최빈 센서)·`update_device_state`/DuckDB write·`_evaluate_event`(매칭 시에만 로그)·edge-trigger liveness·heartbeat 전부 happy-path 무로그. **최대 잠재 firehose(LLM 스트리밍)가 이미 봉쇄됨.**

**✅ 구현 완료(2026-06-25)**: 프라이버시=`Chat requested` 본문→`msg_len`(scopes 보존)·`Agent invoking tool` args→`arg_keys`. debug 강등 3(`Extension cached_states updated`·`Fast-Path match candidate identified`·`Agent invoking tool`; `duplicate matter_event ignored`는 기존 debug)·event 태그 39 사이트(28 distinct). `matter_event processed`는 `event=event.event`→`matter_event=`로 리네임 후 `event="device.event"` 부여(taxonomy 충돌 회피). py_compile·tool-loop-guard 테스트 통과.
