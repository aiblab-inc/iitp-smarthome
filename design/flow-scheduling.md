# 예약 및 자동화 데이터 흐름 (Flow & Scheduling)

> 기술 스택: Python · Redis Pub/Sub · gRPC(TCP) · SQLite  
> 관련 문서: [db-schema.md](db-schema.md), [svc-scheduler.md](svc-scheduler.md), [svc-agent.md](svc-agent.md), [automation-predictive.md](archive/automation-predictive.md)

---

## 1. 개요

OmniHub 스마트홈의 **시간 기반 자동화(예약, 캘린더, cron)**는 데이터 소유권의 일관성과 타이머 프로세스의 안정적 격리를 위해 **Agent(데이터 소유/판단)**와 **Scheduler(시간 감시/이벤트 생성)**의 협업으로 동작합니다. 

이 문서는 자동화 규칙이 등록되는 3가지 경로와, 지정된 시간에 실제로 동작이 발화되어 실행되는 전체 데이터 흐름을 다룹니다.

---

## 2. 시스템 아키텍처 및 역할 관계

```mermaid
graph TD
    subgraph UI / Frontend
        UI[웹 대시보드 / 모바일 UI]
        Chat[사용자 대화 / 메신저]
    end

    subgraph "Gateway Service (Port / IPC)"
        GW[Gateway Service]
    end

    subgraph "Agent Service (State & Logic)"
        AG[Agent Service]
        DB[(Agent SQLite: agent.db)]
        DDB[(Agent DuckDB)]
        AE[AutomationEngine / Graph]
    end

    subgraph "Scheduler Service (State-free Timer)"
        SCH[Scheduler Service]
        Scan[10s Tick Polling sync.Map Scan]
    end

    UI -->|REST/WS| GW
    Chat -->|gRPC(TCP)| GW
    GW -->|gRPC(TCP)| AG
    AG <--->|Read/Write| DB
    AG <--->|Read/Write| DDB
    
    %% 동기화 경로
    AG -->|gRPC: GetScheduledRules| SCH
    AG -->|Redis Pub: automation:rules_updated| SCH
    SCH -->|Timer Fired Redis Pub: trigger_fired| AE
    AE -->|Execute Automation| AG
```

| 서비스 | 주요 역할 | 상태 및 데이터 소유 여부 |
|---|---|---|
| **Agent** | 자동화 규칙의 생성/수정/삭제(CRUD) 처리 및 영구 보관. 타이머 발화 시 실행 판단. | **Stateful** (SQLite `automation_rules` 테이블 소유) |
| **Scheduler** | 시간 트리거(`cron`, `datetime`, `rrule`) 감시 및 10초 틱 폴링(`sync.Map` 전체 스캔, svc-scheduler §8) 구동. | **Stateless** (기동 및 갱신 시 Agent로부터 메모리 적재) |
| **Gateway** | 사용자의 직접 제어 요청 및 REST API 입력을 Agent로 라우팅. | **Stateless** (공간/기기 정본 SQLite 별도 소유) |

---

## 3. 3대 규칙 등록/관리 경로

자동화 규칙(`automation_rules`)은 등록 주체와 시나리오에 따라 세 가지 경로로 안전하게 데이터베이스에 삽입되고 Scheduler와 실시간 동기화됩니다.

### 경로 A. 사용자의 직접 등록 (웹 UI)
사용자가 예약 대시보드나 전용 캘린더 화면을 통해 시간/반복 동작을 명시적으로 등록할 때의 정방향 흐름입니다.

```
[사용자 UI] ──(1) 규칙 등록/수정 요청──> [Gateway Service]
                                             │
                                     (2) Get/Set gRPC
                                             ▼
                                      [Agent Service]
                                             │
                                     (3) SQLite INSERT/UPDATE (source='user')
                                             ▼
                                   [(agent.db) automation_rules]
                                             │
                                     (4) Redis PUBLISH (omnihub:event:automation:rules_updated)
                                             ▼
                                     [Scheduler Service] ──(5) 인메모리 규칙 맵 전체 재설정──> [Memory Rules Map]
```

---

### 경로 B. 사용자의 자연어 발화 등록 (Agent Chat)
사용자가 챗봇이나 음성 인식을 통해 자연어로 예약을 지시할 때 LLM이 의도를 추출하여 등록하는 흐름입니다.

```
[사용자 발화] ──"매일 밤 10시에 안방 불 꺼줘"──> [Gateway]
                                                      │
                                               (1) Chat gRPC
                                                      ▼
                                                [Agent Service]
                                                      │
                                               (2) chat_graph 구동 (LangGraph)
                                                      │
                                               (3) LLM Intent Analysis & Tool Call
                                                      ▼
                                          [create_*_rule Tool (클래스별 3종)]
                                                      │
                                               (4) SQLite INSERT (source='user')
                                                      ▼
                                           [agent.db & Redis Pub]
                                                      │
                                               (5) Rules Sync Event
                                                      ▼
                                              [Scheduler Service]
```

---

### 경로 C. 행동 패턴 분석 기반 자동 등록 (Predictive Automation)
사용자의 기기 조작 시계열 데이터를 백그라운드로 분석하여, 자주 관찰되는 패턴을 자동화 규칙으로 제안하고 승인받아 등록하는 경로입니다.

```
[사용자 기기 수동 조작] ──> [Matter Service] ──> [Redis Pub] ──> [Agent Service] ──(1) 적재──> [DuckDB device_state_log]
                                                                                                      │
                                                                                           (2) 매주 일요일 패턴 쿼리 트리거
                                                                                                      ▼
                                                                                           [PredictiveAnalysis Task]
                                                                                                      │
                                                                                           (3) 규칙 후보(pending) 생성
                                                                                                      ▼
[사용자 UI / 메신저] <──(5) 제안 발송 ("매일 밤 11시 소등 규칙을 만들까요?") ── [LLM 제안 문장 생성 (automation_graph)]
       │
   (6) 승인 (Approve)
       ▼
 [Gateway API] ──(7) Approve API 호출──> [Agent Service] ──(8) SQLite INSERT (source='predicted')
                                                                   │
                                                               (9) Redis PUBLISH
                                                                   ▼
                                                          [Scheduler Service]
```

---

## 4. 시간 발화 및 실행 흐름

Scheduler에 의해 특정 시간이 도래하여 실제 자동화 동작이 실행될 때의 상세 흐름입니다.

```mermaid
sequenceDiagram
    autonumber
    participant SCH as Scheduler Service
    participant REDIS as Redis (TCP)
    participant AG as Agent (AutomationEngine)
    participant DB as SQLite (agent.db)
    participant MAT as Matter Service

    Note over SCH: 10초 틱 폴링 주기 도달 및<br/>occurrence 인스턴트가 발화 창에 듦<br/>(반복=(lastScan, now], datetime=[at, at+grace], §8.1)
    SCH->>REDIS: PUBLISH omnihub:event:automation:trigger_fired<br/>(rule_id, triggered_by="cron", fired_at)
    REDIS->>AG: event 수신
    
    rect rgb(240, 248, 255)
        Note over AG: Graceful Ignore 검증 단계
        AG->>DB: rule_id로 automation_rules 조회
        DB-->>AG: 규칙 존재 여부 및 enabled 필드 확인
        Note over AG: 1. 규칙이 삭제되었거나 disabled(0)인 경우 경고 로그 후 소급 없이 종료<br/>2. 자동화 Cooldown(60초 이내 중복 실행 방지) 검증
    end

    Note over AG: automation_graph (LLM/Deterministic) 구동
    AG->>MAT: gRPC Call: control_device(targets=[{node_id, ep}], action="turn_off")
    MAT-->>AG: 응답 (성공/실패)
    
    AG->>DB: INSERT INTO execution_history (rule_id, triggered_by="cron", result="success")
```

1. **시간 도달**: Scheduler 내부의 10초 틱 폴링(Tick Polling) 루프가 메모리 맵을 전체 스캔하여, occurrence 인스턴트가 발화 창(반복 트리거=`(lastScan, now]`, datetime=`[at, at+grace]`, svc-scheduler §8·§8.1)에 드는 규칙을 발견하면 즉시 이벤트를 발행합니다. 발화 판정은 벽시계 분-문자열 일치가 아니라 occurrence-window 매칭이므로 틱이 목표 분에 정확히 착지할 필요가 없습니다(틱 지연 시 다음 틱의 창이 경과 구간을 포함).
2. **이벤트 전파**: `omnihub:event:automation:trigger_fired` 토픽으로 `TriggerFiredEvent` 프로토콜 버퍼 메시지를 발행합니다. **발행 실패(Redis 끊김) 시 Scheduler는 중복억제 캐시를 마킹하지 않아 다음 10초 틱이 같은 발화 창에서 자동 재시도합니다(S5).** cron/rrule은 분을 넘기면 영구 스킵(S3), datetime은 `grace_period` 내내 재시도하여 Redis 복구 즉시 발화합니다(svc-scheduler §9). 재시도로 중복 발행이 생겨도 멱등은 하위단(datetime=DELETE-게이트 S4, control=Cooldown, notify=dedup)이 보장합니다.
3. **Agent 수신**: Agent 내부의 `AutomationEngine`이 해당 이벤트를 구독하여 즉시 수신합니다.
4. **정합성 및 상태 검증 (Graceful Ignore)**: 
   * Agent는 `agent.db` SQLite를 조회해 해당 `rule_id`를 가진 자동화 규칙이 실제로 **존재하는지**와 **활성화(`enabled=1`) 상태인지** 확인합니다.
   * 이미 삭제된 규칙이거나 비활성화된 규칙이라면 시스템 리소스를 낭비하지 않고 소급 처리 없이 경고 로그를 남긴 후 실행을 종료합니다(이력 미기록 — 행위 없음).
   * 60초 이내에 동일 규칙이 실행된 적이 없는지 Cooldown 검증을 수행합니다(스킵 시 `result='skipped_cooldown'` 기록).
   * **datetime(1회성) 원자 소비 게이트 (S4)**: datetime은 `DELETE FROM automation_rules WHERE id=? AND <datetime> RETURNING`으로 **원자 소비**한다. **1행=최초 소비→실행 진행, 0행=이미 소비(중복 trigger_fired)→무시**(at-most-once). 이 DELETE가 영속 idempotency 토큰이라 Scheduler 재시작 re-fire·중복 전달을 흡수한다(Scheduler `firedCache`는 intra-process best-effort일 뿐). 소비 후 `rules_updated` 발행 → Scheduler 맵에서 drop. (cron/rrule은 반복이라 소비 없음 — S3 no-catch-up이 중복 차단.)
5. **실행 (LangGraph)**: 검증을 통과하면 `automation_graph`를 구동하여 최종 기기 제어 명령을 호출합니다.
6. **기기 제어**: Matter Service(`matter:50053`) 등에 gRPC를 통해 실제 디바이스 제어 명령(`control_device`)을 전송합니다.
7. **이력 기록**: 실행이 일어난 경우 **결과와 무관하게**(success·partial_failure·error) `execution_history`에 1행 영구 저장한다(`rule_name` 스냅샷 포함 — 소비된 datetime도 가독, FK 아님이라 규칙 삭제와 독립, S4). 소비 게이트 0행·Graceful Ignore는 행위가 없으므로 기록하지 않는다.

---

## 5. 자가 치유(Self-Healing) 및 예외 복구 시나리오

시간 기반 자동화 서비스는 단일 PC 내 마이크로서비스 격리 환경에서 발생할 수 있는 크래시 및 재시작 상황에 유연하게 대응합니다.

### 5.1 Scheduler 프로세스 비정상 종료 후 복구 (Cold Start)
Scheduler 서비스가 예기치 않게 종료된 후 Docker Compose 또는 프로세스 매니저에 의해 재기동될 때, 인메모리 규칙 맵을 안전하게 자가 복구하는 흐름입니다.

1. **이벤트 유실 방지 선-구독**: Scheduler가 기동되는 즉시 Redis의 `omnihub:event:automation:rules_updated` 채널을 먼저 `SUBSCRIBE` 하여 초기화 진행 중에 발생하는 갱신 이벤트의 누락을 방지합니다.
2. **Agent gRPC 동기화**: `AgentService.GetScheduledRules` gRPC 인터페이스를 호출하여 Agent SQLite에 보관된 최신 예약 목록을 동기식으로 일시에 가져옵니다.
3. **인메모리 규칙 맵 구성**: 수신한 규칙 목록을 바탕으로 인메모리 맵을 구성하고 10초 틱 폴링 스캔 루프를 구동합니다.
4. **과거 예약 소급 유예 처리 (Grace Period)**: `datetime` 형태의 일회성 캘린더 규칙 중 예약 시각(`at`)이 현재 시각 이전(`at < now`)인 과거 데이터가 존재하더라도, 규칙의 `grace_period_minutes`로 지정된 유예 시간 범위 내(즉, `at + grace_period_minutes >= now`)에 있는 경우라면 1회 소급하여 즉시 발화 이벤트를 발행합니다. 만약 유예 시간을 초과한 오래된 과거 데이터라면 중복 오작동을 차단하기 위해 경고 로그 처리 후 스킵합니다.
