# 자동화 판단 엔진 설계 (Automation Engine)

> 최종 업데이트: 2026-05-29  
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
    Matter[Matter Service] -->|Redis Pub: matter:attribute_changed| EventQueue[Agent Event Queue]
    Weather[Weather Service] -->|Redis Pub: weather:current_updated| EventQueue
    Sched[Scheduler Service] -->|Redis Pub: scheduler:trigger_fired| EventQueue

    %% 엔진 처리 파이프라인
    subgraph Agent AutomationEngine
        EventQueue -->|반응형 이벤트| Debouncer{200ms Debounce}
        EventQueue -->|시간 기반 이벤트| CooldownCheck{60초 Cooldown Check}
        
        Debouncer -->|마지막 이벤트 전달| RuleMatcher[Rule Matcher & Evaluator]
        RuleMatcher --> CooldownCheck
        
        CooldownCheck -->|통과| GraphExec[automation_graph 실행]
    end

    %% 사후 처리
    GraphExec -->|Device Control| MatterCall[Matter gRPC Call]
    GraphExec -->|History Log| SQLite[(agent.db)]
```

---

## 3. 핵심 타이밍 조율 필터 (Debounce & Cooldown)

실제 물리 공간의 아날로그 센서 데이터는 짧은 시간 동안 여러 차례 튀거나 연속적으로 변할 수 있으며, 자동화 액션 실행 결과가 다시 센서 변화를 유도하여 **무한 연쇄 루프(Cascading Loop)**를 유발할 수 있습니다. 이를 방지하기 위해 이중 방어 필터를 탑재합니다.

### 3.1 200ms Debounce (반응형 이벤트 전용)
*   **대상**: Matter 센서 정보 변경 (`attribute_changed`), 기상 정보 변경 (`weather_updated`) 등 반응형 이벤트.
*   **목적**: 조도, 온도 등의 센서가 연속적으로 흔들릴 때 발생하는 과도한 중복 실행 및 LLM 추론 부하를 억제합니다.
*   **작동 로직**:
    *   특정 기기의 속성 이벤트가 들어오면 타이머 태스크를 백그라운드에 등록합니다.
    *   200ms 이내에 동일한 기기/속성의 변경 이벤트가 추가 유입되면 이전 타이머를 취소하고 새 타이머를 설정합니다.
    *   200ms 동안 추가 변경이 없을 때 비로소 데이터베이스의 자동화 트리거 규칙 대조(`Rule Evaluation`)를 시작합니다.
    *   GIL 수준에서 원자적으로 메모리 캐시(`HomeContext`)를 먼저 갱신하므로, 연산 지연 및 동시성 충돌을 예방합니다.

### 3.2 60초 Cooldown (전체 공통 적용)
*   **대상**: 반응형 센서 발화 및 Scheduler 시간 발화를 포함한 **모든 자동화 규칙 실행**.
*   **목적**: 
    1. 자동화 액션(예: "에어컨을 켬")이 센서 변화(예: "실내 소비 전력 급증")를 유발하여 자기 자신이 즉시 재진입되는 루프 차단.
    2. 단시간 내에 불필요한 LLM 추론 자원 낭비 방지.
*   **작동 로직**:
    *   자동화 규칙(`rule_id`)이 평가를 마쳐 실행 대상으로 최종 판정되면, Agent 내부의 인메모리 `cooldown_cache` (dict 형태, `key=rule_id`, `value=timestamp`)를 확인합니다.
    *   `현재 시각 - 마지막 실행 시각 < 60초` 인 경우, 평가 결과가 일치하더라도 실행을 즉시 취소하고 SQLite `execution_history`에 `result="skipped_cooldown"` 이력을 기록한 뒤 반환합니다.
    *   60초가 지난 후에만 실제 실행(`automation_graph` 기동)을 허용하고 `cooldown_cache` 정보를 현재 시각으로 업데이트합니다.

---

## 4. 자동화 실행 파이프라인

트리거 발생부터 실제 기기 제어까지의 원스톱 실행 단계는 다음과 같은 순서로 격리되어 진행됩니다.

### 단계 1: 이벤트 대조 및 활성화 평가 (Evaluation)
*   이벤트 수신 시, SQLite `automation_rules` 테이블에서 다음 조건을 만족하는 레코드를 쿼리합니다:
    *   `enabled = 1` (규칙 활성화 상태)
    *   `trigger_events`에 기록된 JSON 트리거 조건과 현재 들어온 이벤트가 매칭되는지 대조.
*   **Unified Source & Entity 평가**:
    *   `trigger_events` JSON 조건의 `source`("matter" | "weather" | "system" | "agent")와 `entity_id`를 기반으로 SQLite에서 1차 색인 선별합니다.
    *   인메모리에서 `comparison` 연산자(`"EQUAL"` | `"GREATER_OR_EQUAL"` | `"LESS_OR_EQUAL"` | `"RANGE"`)를 기반으로 현재 기기/환경/가상 센서 수치 및 상태 값의 일치 여부를 매칭 완료합니다.

### 단계 2: 상태 스냅샷 주입 (HomeContext)
*   LLM 추론 엔진인 `automation_graph`가 올바른 Context 하에 제어를 수행할 수 있도록, 현재 메모리에 올라와 있는 2단계 원자 캐시 `HomeContext`의 읽기 전용 스냅샷(`snapshot()`)을 생성하여 그래프의 `AutomationState`에 통째로 주입합니다.
*   **LLM에게 제공되는 데이터**: 공간 구조(`spaces`), 할당/미할당 기기 메타데이터(`devices`), 현재 센서 상태, Weather 및 Scheduler 연동 확장 데이터, 그리고 Agent 자체의 시맨틱 분석 컨텍스트 상태.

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
        self.cooldown_cache = {}  # dict[rule_id, float_timestamp]
        self.last_semantic_states = {} # dict[attribute, value] 무한루프 방지 상태 천이 감지용

    async def handle_matter_event(self, event):
        # 1. HomeContext 갱신 (GIL 하에 원자적 수행)
        await self.context.update_device_state(event)
        
        # 2. 200ms Debounce 처리 (동일 디바이스/속성 변경 병합)
        await self.debounce_manager.register(
            key=f"{event.node_id}:{event.ep}:{event.attribute}",
            callback=self.evaluate_reactive_rules,
            args=(event,)
        )

    async def handle_agent_semantic_event(self, event):
        # 3. 에이전트 자체 시맨틱 컨텍스트 변경 수신 (상태 천이 감지 필터)
        last_val = self.last_semantic_states.get(event.attribute)
        if last_val == event.value:
            # 동일 상태 유지 시 무한루프 차단을 위해 중복 발송 무시
            return
            
        self.last_semantic_states[event.attribute] = event.value
        await self.context.update_agent_state(event)
        
        # 에이전트 상태 변경에 대한 즉각적인 규칙 대조 시작
        rules = await self.db.find_matching_rules(event)
        for rule in rules:
            await self.process_rule_execution(rule, triggered_by="agent_semantic")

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
        await self.process_rule_execution(rule, triggered_by=event.triggered_by)

    async def process_rule_execution(self, rule, triggered_by):
        now = time.time()
        
        # 6. 60초 Cooldown 검증
        last_fired = self.cooldown_cache.get(rule.id, 0)
        if now - last_fired < 60.0:
            logger.info(f"Rule {rule.id} execution skipped due to cooldown.")
            await self.db.log_execution_history(rule.id, triggered_by, result="skipped_cooldown")
            return

        # 7. Cooldown 갱신 및 스냅샷 생성
        self.cooldown_cache[rule.id] = now
        home_snapshot = self.context.snapshot()

        # 8. LangGraph automation_graph 호출 (Stateless & Temp 0.0)
        state = {
            "rule_id": rule.id,
            "trigger": {"type": triggered_by, "action_desc": rule.action},
            "home": home_snapshot,
            "tool_call_count": 0
        }
        
        try:
            result = await self.executor.run_automation_graph(state)
            # 9. 이력 저장
            await self.db.log_execution_history(rule.id, triggered_by, result="success")
        except Exception as e:
            logger.error(f"Rule {rule.id} failed: {e}")
            await self.db.log_execution_history(rule.id, triggered_by, result="error")
```
