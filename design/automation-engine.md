# 자동화 판단 엔진 설계 (Automation Engine)

> 기술 스택: Python · Redis Pub/Sub · SQLite · DuckDB · asyncio  
> 관련 문서: [db-schema.md](db-schema.md), [svc-agent.md](svc-agent.md), [svc-scheduler.md](svc-scheduler.md), [flow-scheduling.md](flow-scheduling.md)

---

## 1. 개요

OmniHub 스마트홈의 **자동화 판단 엔진(Automation Engine)**은 집 안의 다양한 센서 변화(반응형) 및 특정 시각 도래(시간 기반)에 따라 스마트홈 환경을 동적으로 제어하는 Agent 내부의 중추 모듈입니다. 

이 엔진은 여러 채널로부터 유입되는 이벤트를 효율적으로 관리하고, **200ms Debounce** 및 **60초 Cooldown** 등의 엄격한 타이밍 제약을 적용하여 하드웨어 부하와 오작동(무한 루프)을 원천 차단하도록 설계되었습니다.

---

## 2. 자동화 이벤트 수렴 구조

자동화 엔진은 다음과 같은 세 가지 주요 비동기 이벤트 소스를 Redis Pub/Sub을 통해 단일 엔진 진입점으로 수렴시킵니다.

```mermaid
graph TD
    %% 이벤트 소스
    Matter[Matter Service] -->|Redis Pub: device:attribute_changed| EventQueue[Agent Event Queue]
    Matter -->|Redis Pub: device:matter_event evt: 트리거| EventQueue
    KMA[ext:kma 날씨] -->|Redis Pub: omnihub:event:ext:kma:current_updated| EventQueue
    Sched[Scheduler Service] -->|Redis Pub: automation:trigger_fired| EventQueue
    Ext[확장 서비스 ext:name] -->|Redis Pub: ext:name:event_type| EventQueue
    GWP[Gateway presence] -->|Redis Pub: home:presence_updated| EventQueue

    %% 엔진 처리 파이프라인
    subgraph Agent AutomationEngine
        EventQueue -->|Matter 반응형 이벤트| Debouncer{200ms Debounce}
        EventQueue -->|시간/확장 discrete 이벤트| RuleMatcher
        
        Debouncer -->|마지막 이벤트 전달| RuleMatcher[Rule Matcher & Evaluator]
        AbsenceScan[absence 스캔 루프 5분<br/>DuckDB lookback] -->|무활동 판정| RuleMatcher
        RuleMatcher --> ActionGate{액션 클래스}
        
        ActionGate -->|control: 60초 Cooldown| GraphExec[automation_graph 실행]
        ActionGate -->|notify: payload dedup| NotifyExec[notify 액션: 템플릿 렌더 + PUBLISH]
        ActionGate -->|direct_control: 60초 Cooldown| DirectExec[direct 액션: D5 검증 → Matter gRPC 직접]
    end

    %% 사후 처리
    GraphExec -->|Device Control| MatterCall[Matter gRPC Call]
    DirectExec -->|Invoke/Write Command| MatterCall
    DirectExec -.->|선택: 결과 통지 PUBLISH| MSG
    NotifyExec -->|Redis Pub: notify event| MSG[Messenger: messenger_routing 투영 해석·전송]
    GraphExec -->|History Log| SQLite[(agent.db)]
    NotifyExec -->|History Log| SQLite
    DirectExec -->|History Log| SQLite
```

---

## 3. 핵심 타이밍 조율 필터 (Debounce & Cooldown)

실제 물리 공간의 아날로그 센서 데이터는 짧은 시간 동안 여러 차례 튀거나 연속적으로 변할 수 있으며, 자동화 액션 실행 결과가 다시 센서 변화를 유도하여 **무한 연쇄 루프(Cascading Loop)**를 유발할 수 있습니다. 이를 방지하기 위해 이중 방어 필터를 탑재합니다.

### 3.1 200ms Debounce (Matter 센서 전용)
*   **대상**: Matter 센서 정보 변경 (`attribute_changed`) — `node_id:ep:attribute` 키로 debounce. (확장 이벤트(`ext:kma` 날씨 포함)는 폴링 주기 발행이라 플래핑이 없어 **debounce 미경유** — §4 단계1. Matter Event(`matter_event`, `evt:` 트리거)도 일회성 발생이므로 **debounce 미경유** — D23-1 M2.)
*   **목적**: 조도, 온도 등의 센서가 연속적으로 흔들릴 때 발생하는 과도한 중복 실행 및 LLM 추론 부하를 억제합니다.
*   **작동 로직**:
    *   특정 기기의 속성 이벤트가 들어오면 타이머 태스크를 백그라운드에 등록합니다.
    *   200ms 이내에 동일한 기기/속성의 변경 이벤트가 추가 유입되면 이전 타이머를 취소하고 새 타이머를 설정합니다.
    *   200ms 동안 추가 변경이 없을 때 비로소 데이터베이스의 자동화 트리거 규칙 대조(`Rule Evaluation`)를 시작합니다.
    *   GIL 수준에서 원자적으로 메모리 캐시(`HomeContext`)를 먼저 갱신하므로, 연산 지연 및 동시성 충돌을 예방합니다.

### 3.2 60초 Cooldown (control 액션 전용)
*   **대상**: 반응형 센서 발화 및 Scheduler 시간 발화를 포함한 **`control` 액션 규칙 실행**. **`notify` 액션은 이 cooldown을 상속하지 않는다**(아래 ⚠️).
*   **목적**: 
    1. 자동화 액션(예: "에어컨을 켬")이 센서 변화(예: "실내 소비 전력 급증")를 유발하여 자기 자신이 즉시 재진입되는 **기기 제어 캐스케이드 루프** 차단.
    2. 단시간 내에 불필요한 LLM 추론 자원 낭비 방지.
*   **작동 로직**:
    *   자동화 규칙(`rule_id`)이 평가를 마쳐 실행 대상으로 최종 판정되면, Agent 내부의 인메모리 `cooldown_cache` (dict 형태, `key=rule_id`, `value=timestamp`)를 확인합니다.
    *   `현재 시각 - 마지막 실행 시각 < 60초` 인 경우, 평가 결과가 일치하더라도 실행을 즉시 취소하고 SQLite `execution_history`에 `result="skipped_cooldown"` 이력을 기록한 뒤 반환합니다.
    *   60초가 지난 후에만 실제 실행(`automation_graph` 기동)을 허용하고 `cooldown_cache` 정보를 현재 시각으로 업데이트합니다.
*   ⚠️ **notify에 60s-by-`rule_id`를 적용하면 안 되는 이유**: 알림은 캐스케이드 루프가 없고, **서로 다른 도메인 사건(예: 다른 `plate`)은 각각 전달돼야 한다**. 단일 "입차 알림" 룰(=단일 `rule_id`)에 blanket cooldown을 걸면 30초 내 둘째 차 입차가 `skipped_cooldown`으로 묵살된다(동기 시나리오 실패). → notify는 **payload 식별자 기준 dedup**(`notify.dedup_field`, 예 `plate`)으로 `(rule_id, dedup_value)` 단위 중복만 억제하고, 발신 폭주는 이미 relay 레이트리밋(`extension-lifecycle.md §5`)이 흡수한다.

---

## 4. 자동화 실행 파이프라인

트리거 발생부터 실제 기기 제어까지의 원스톱 실행 단계는 다음과 같은 순서로 격리되어 진행됩니다.

### 단계 1: 이벤트 대조 및 활성화 평가 (Evaluation)
*   이벤트 수신 시, SQLite `automation_rules` 테이블에서 다음 조건을 만족하는 레코드를 쿼리합니다:
    *   `enabled = 1` (규칙 활성화 상태)
    *   `trigger_events`에 기록된 JSON 트리거 조건과 현재 들어온 이벤트가 매칭되는지 대조.
*   **Unified Source & Entity 평가**:
    *   `trigger_events` JSON 조건의 `source`("device" | "automation" | "home" | **`"ext:{name}"`**)와 `entity_id`를 기반으로 SQLite에서 1차 색인 선별합니다. (`home` = presence 등 Gateway 발행 홈 상태 — `entity_id` = user_id 또는 `"household"`.) (날씨=`ext:kma` — 확장은 모두 `ext:{name}`. 값 공간은 `comparison EQUAL` 매칭을 위해 폐쇄형 — `redis-keys.md §4`.)
    *   인메모리에서 `comparison` 연산자(`"EQUAL"` | `"GREATER_OR_EQUAL"` | `"LESS_OR_EQUAL"` | `"RANGE"`)를 기반으로 현재 기기/환경 수치 및 상태 값의 일치 여부를 매칭 완료합니다.
*   **확장 이벤트 매핑 (`ext:{name}`)**: 엔진은 확장 도메인을 코드로 알지 못한다 — **선언으로 일반화**한다. `attribute` 권위는 두 갈래:
    *   **이벤트-페이로드 기반**(예: `ext:parking`): `entity_id`=이벤트 `type`(`vehicle_entered`), `attribute`=**payload 필드**(`dir`), `comparison`·`value`로 필터. **권위 = `events[].payload_schema.fields[].name`**.
    *   **상태 기반**(예: `ext:kma` 날씨 "기온>30→에어컨"): 이벤트는 갱신 신호일 뿐, 룰은 HomeContext **캐시 상태값**을 평가한다. `attribute`=상태 JSON 필드(`temp`), **권위 = `context_contributions` 상태 스키마**(payload_schema 아님).
    *   두 경우 모두 룰의 `attribute`는 선언된 권위 목록에서만 온다(`extension-contract.md §3`). 이 연결이 "엔진이 임의 확장을 코드 변경 없이 평가한다"를 성립시키는 유일 근거다.
    *   확장 이벤트는 폴링/discrete 발행이라 플래핑이 없음 → Matter용 `node_id:ep:attribute` **200ms Debounce 경로를 타지 않는다**(시간 기반 discrete 이벤트와 동일하게 즉시 매칭). Debounce는 아날로그 센서 튐 전용이다.
*   **`absence` 트리거 평가 (D21-7)**: "이벤트의 부재"는 도착 기반 매칭이 불가하므로, 엔진이 **5분 주기 스캔 루프**(absence 룰 보유 시만 가동 — heartbeat·cleanup과 동일한 백그라운드 태스크 패턴)로 DuckDB `device_state_log` 마지막 이벤트를 조회(lookback — 재시작 견고)해 판정한다. 평가식·에피소드 억제(`(rule_id, 마지막 이벤트 ts)`당 1회) 규약은 `db-schema.md §3.1` 정본. 매칭 후 액션 분기(control/direct_control/notify)는 단계 1.5와 동일.

### 단계 1.5: 액션 클래스 분기 (control vs direct_control vs notify)

매칭된 룰은 **같은 Matcher**를 거치지만 `action_type`에 따라 실행·타이밍이 갈린다.

| | **`control`** | **`direct_control`** | **`notify`** |
|---|---|---|---|
| 실행 | `automation_graph`(LangGraph, **LLM**) → `control_device` | 명령 시퀀스(JSON 배열) 항목별 **D5 검증 → Matter Invoke/Write gRPC 직접**(LLM 미경유, best-effort — `db-schema.md §3.1`) | 템플릿 렌더(SafeFormatter `{field}`·1,000자 가드) → **notify 이벤트 PUBLISH**(LLM 미경유) |
| 목적 | 판단이 필요한 기기 제어 | **판단이 불필요한 결정론 제어** — 비상(features §5.4)·일상 예약. LLM 백엔드 다운에도 동작 | 거주자 알림 |
| 타이밍 | 200ms Debounce(Matter) + **60s Cooldown(`rule_id`)** | control과 동일 — 200ms Debounce(Matter) + **60s Cooldown** | Debounce 없음 + **payload dedup(`(rule_id, dedup_value)`)** |
| 거주자 매칭 | 해당 없음 | 선택 **결과 통지** — notify 컬럼(`severity`·`audience`·`template`) 재사용, 무LLM. 비워두면 통지 없음 | **Agent가 audience(`household \| user:{user_id}`)를 `profiles`로 user_id 집합 전개** → `NotificationEvent{target_user_id, message, severity}` 발행. **Messenger가 `messenger_routing 투영`로 user_id→전송수단** 해석. 확장은 사람을 모르고, Agent는 전송수단을 모른다 |

- `notify` 액션은 **Agent↔Messenger 신규 gRPC를 만들지 않는다**. `NotificationEvent{target_user_id, message, severity}`를 발행하되 **severity가 transport를 가른다**(D23-4 N5): **normal → `omnihub:event:notify:dispatch`**(pub/sub, best-effort) / **critical → `omnihub:stream:notify:dispatch`**(durable Stream, at-least-once — `redis-keys.md §6`·`integration-messengers.md §2.7`). 둘 다 Messenger 소비(다중 구성원=user_id별 N건. severity는 Messenger 라우팅 등급도 겸함 — `integration-messengers.md §6.2`). audience→user_id 전개는 **Agent**(membership 진실 = `profiles`, Gateway 소유·Agent 캐시 `DESIGN.md` line 402), user_id→전송은 **Messenger**(`messenger_routing 투영`, Messenger 소유 `DESIGN.md` line 564) — 어느 쪽도 상대 테이블을 복제하지 않는다.
- 확장 manifest `events[].notify.default=true`는 enable 시 **기본 notify 룰로 시드**된다(거주자가 비활성/커스터마이즈 가능). 시드는 `seed_key` 멱등(`ON CONFLICT DO NOTHING`)으로 재enable 시 기존 룰을 보존한다(`db-schema.md §3.1`).

> 아래 단계 2~3은 **`control` 분기**의 상세다. `notify` 분기는 단계 1.5 표대로 렌더+PUBLISH 후 단계 4(이력)로 직행하고, `direct_control` 분기는 D5 검증 → Matter gRPC 직접 실행 → (선택) 결과 통지 후 단계 4로 직행한다(LLM·단계 2~3 미경유).

### 단계 2: 상태 스냅샷 주입 (HomeContext)
*   LLM 추론 엔진인 `automation_graph`가 올바른 Context 하에 제어를 수행할 수 있도록, 현재 메모리에 올라와 있는 2단계 원자 캐시 `HomeContext`의 읽기 전용 스냅샷(`snapshot()`)을 생성하여 그래프의 `AutomationState`에 통째로 주입합니다.
*   **LLM에게 제공되는 데이터**: 공간 구조(`spaces`), 할당/미할당 기기 메타데이터(`devices`), 현재 센서 상태, kma(날씨) 및 Scheduler 연동 확장 데이터.

### 단계 3: automation_graph 실행 (LangGraph)
*   **추론 제약 조건**: 온도 0.0의 고정형(Deterministic)에 가까운 추론 모드로 실행하여 지연 시간을 최소화합니다.
*   **무한 루프 차단**: 툴 호출 횟수(`tool_call_count`)가 5회 이상 발생 시 예기치 못한 명령 반복으로 판단하여 추론을 즉각 강제 중단하고 에러 처리합니다. (chat_graph·automation_graph 공유 `_should_continue()` 기준)
*   **단일 추상화 도구 사용**: `control_device` 단일 API를 통해서만 기기 명령을 전송하여 예외 안전성을 확보합니다.

### 단계 4: 이력 기록 및 사후 복구
*   실행 결과(`success`, `skipped_cooldown`, `error`)를 SQLite `execution_history`에 즉시 인서트합니다.
*   동시에 시계열 통계 및 장기적 수동 패턴 학습(Predictive Automation)을 지원하기 위해, 자동화 결과로 인해 변경된 기기 상태값은 DuckDB `device_state_log` 테이블에 `source='rule'` 속성을 주입하여 영구 기록합니다.

---

## 5. 의사코드(Pseudocode) 기반 파이프라인 흐름

```python
class AutomationEngine:
    def __init__(self, agent_db, home_context, graph_executor):
        self.db = agent_db
        self.context = home_context
        self.executor = graph_executor
        self.cooldown_cache = {}  # dict[rule_id, float_timestamp] — control 액션 60s 캐스케이드 차단
        self.notify_dedup_cache = {} # dict[(rule_id, dedup_value), float_timestamp] — notify 동일사건 중복 억제

    async def handle_matter_event(self, event):
        # 1. HomeContext 갱신 (GIL 하에 원자적 수행)
        await self.context.update_device_state(event)
        
        # 2. 200ms Debounce 처리 (동일 디바이스/속성 변경 병합)
        await self.debounce_manager.register(
            key=f"{event.node_id}:{event.ep}:{event.attribute}",
            callback=self.evaluate_reactive_rules,
            args=(event,)
        )

    async def evaluate_reactive_rules(self, event):
        # 4. SQLite 트리거 일치 규칙 조회 (Unified 스키마 1차 매칭)
        rules = await self.db.find_matching_rules(event)
        for rule in rules:
            await self.process_rule_execution(rule, triggered_by="attribute_changed")

    async def handle_scheduler_event(self, event):
        # 5. 시간 기반 이벤트 수신
        rule = await self.db.find_rule_by_id(event.rule_id)
        if not rule or not rule.enabled:
            logger.warning(f"Rule {event.rule_id} is inactive or deleted, ignoring.")
            return
        # 5a. datetime(1회성) 원자 소비 게이트 (S4) — at-most-once, 중복 trigger_fired 흡수
        if event.triggered_by == "datetime":
            consumed = await self.db.consume_datetime_rule(event.rule_id)  # DELETE ... RETURNING, 0행=이미 소비
            if not consumed:
                logger.warning(f"datetime rule {event.rule_id} already consumed, ignoring (dup).")
                return
            await self.publish_rules_updated()  # Scheduler 인메모리 맵에서 drop
        # process_rule_execution은 실행 결과(success/partial_failure/error)와 무관하게
        #   execution_history에 rule_name 스냅샷과 함께 1행 기록한다(S4).
        await self.process_rule_execution(rule, triggered_by=event.triggered_by)

    async def handle_extension_event(self, event):
        # 5b. 확장 이벤트 (ext:{name}) — discrete·휘발성 → Debounce 미경유, 즉시 매칭.
        #     event.payload 는 manifest events[].payload_schema 기준으로 파싱됨(attribute=payload 필드).
        rules = await self.db.find_matching_rules(event)  # source=ext:{name}, entity_id=type, attribute∈payload_schema
        for rule in rules:
            await self.process_rule_execution(rule, triggered_by=f"ext:{event.service}", event=event)

    async def process_rule_execution(self, rule, triggered_by, event=None):
        now = time.time()

        # 6. 액션 클래스 분기 (control vs direct_control vs notify)
        if rule.action_type == "notify":
            # 6a. payload dedup — blanket rule_id cooldown 아님. 서로 다른 사건(다른 plate)은 각각 전달.
            dedup_val = event.payload.get(rule.dedup_field) if (event and rule.dedup_field) else None
            dkey = (rule.id, dedup_val)
            if now - self.notify_dedup_cache.get(dkey, 0) < (rule.dedup_window or 60):  # 기본 60초 — 동일 사건 중복만
                await self.db.log_execution_history(rule.id, triggered_by, result="skipped_dedup")
                return
            self.notify_dedup_cache[dkey] = now
            # 6b. 템플릿 렌더 + audience(household | user:{user_id})를 profiles로 user_id 집합 전개.
            #     Agent는 사람(user_id)까지만 안다 — 전송수단(messenger_routing 투영)은 Messenger 소유.
            message = render_template(rule.template, event.payload if event else {})  # SafeFormatter {field} 치환 + 1,000자 truncate
            user_ids = self.context.resolve_audience(rule.audience)  # profiles 캐시 기반. 미존재 user_id는 경고 후 skip
            severity = rule.severity or "normal"
            for uid in user_ids:
                # 정본 계약 NotificationEvent{target_user_id, message, severity} — 구성원당 1건.
                # severity가 transport를 가른다 (D23-4 N5, redis-keys §6):
                #   critical → durable Stream(at-least-once, consumer-group ack/redeliver)
                #   normal   → ephemeral pub/sub(best-effort, N4 손실 수용)
                evt = {"target_user_id": uid, "message": message, "severity": severity}
                if severity == "critical":
                    await self.redis.xadd("omnihub:stream:notify:dispatch", evt,
                                          maxlen=1000, approximate=True)  # 인라인 trim (Agent 소유)
                else:
                    await self.redis.publish("omnihub:event:notify:dispatch", evt)
            await self.db.log_execution_history(rule.id, triggered_by, result="notified")
            return

        # 6.5 direct_control 분기 — 무LLM 결정론 실행 (Cooldown은 control과 동일)
        if rule.action_type == "direct_control":
            if now - self.cooldown_cache.get(rule.id, 0) < 60.0:
                await self.db.log_execution_history(rule.id, triggered_by, result="skipped_cooldown")
                return
            self.cooldown_cache[rule.id] = now
            outcomes = []
            for item in json.loads(rule.action):  # [{op:"invoke"|"write", node_id, ep, cl, ...}]
                # D5 라우터 검증(HomeContext min/max/enum·오프라인 차단) → InvokeCommand/WriteAttribute gRPC.
                # 항목 실패해도 나머지 전부 시도(best-effort). 재시도는 gRPC ServiceConfig(D8)만.
                outcomes.append(await self.executor.run_direct_item(item))
            result = ("success" if all(outcomes)
                      else "error" if not any(outcomes) else "partial_failure")
            if rule.template:  # 선택 결과 통지(무LLM) — notify 컬럼 재사용, 실패 항목 포함 렌더
                await self._publish_result_notice(rule, outcomes)
            await self.db.log_execution_history(rule.id, triggered_by, result=result)
            return

        # 7. control 분기 — 60초 Cooldown 검증 (기기 제어 캐스케이드 차단)
        last_fired = self.cooldown_cache.get(rule.id, 0)
        if now - last_fired < 60.0:
            logger.info(f"Rule {rule.id} execution skipped due to cooldown.")
            await self.db.log_execution_history(rule.id, triggered_by, result="skipped_cooldown")
            return

        # 8. Cooldown 갱신 및 스냅샷 생성
        self.cooldown_cache[rule.id] = now
        home_snapshot = self.context.snapshot()

        # 9. LangGraph automation_graph 호출 (Stateless & Temp 0.0)
        state = {
            "rule_id": rule.id,
            "trigger": {"type": triggered_by, "action_desc": rule.action},
            "home": home_snapshot,
            "tool_call_count": 0
        }
        
        try:
            result = await self.executor.run_automation_graph(state)
            # 10. 이력 저장
            await self.db.log_execution_history(rule.id, triggered_by, result="success")
        except Exception as e:
            logger.error(f"Rule {rule.id} failed: {e}")
            await self.db.log_execution_history(rule.id, triggered_by, result="error")
```
