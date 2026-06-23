# 기기 제어 및 실시간 상태 동기화 피드백 루프 (Device Control & Event Loop)

> 기술 스택: Node.js (Matter) · Python (Agent, Gateway) · gRPC(TCP) · Redis Pub/Sub · SQLite · DuckDB  
> 관련 문서: [db-schema.md](db-schema.md), [svc-matter.md](svc-matter.md), [svc-agent.md](svc-agent.md), [svc-gateway.md](svc-gateway.md), [ipc-contracts.md](ipc-contracts.md)

---

## 1. 개요

OmniHub 스마트홈에서 **기기 제어(Control Command)**와 **상태 변경(Event Propagation)**은 엄격한 피드백 루프 모델에 기반하여 동작합니다. 

이 문서는 사용자의 웹 UI 요청 및 Agent의 자동화 명령이 하드웨어(Matter 기기)로 전달되는 경로와, 물리적인 상태 변화가 다시 백엔드 캐시(Redis, HomeContext) 및 시계열 데이터베이스(DuckDB)에 어떻게 정합성을 보장하며 동기화되는지 다룹니다.

---

## 2. 엄격한 피드백 루프 및 상태 동기화 흐름

물리 기기의 오프라인, 패킷 누수 등으로 인한 데이터 불일치를 원천 차단하기 위해, **백엔드는 실제 물리 기기의 동작 완료 이벤트만 진실의 원천(Source of Truth)**으로 삼습니다.

```mermaid
sequenceDiagram
    autonumber
    participant UI as Vite Web UI
    participant GW as Gateway Service
    participant AG as Agent Service
    participant REDIS as Redis (TCP)
    participant MAT as Matter Service
    participant DEV as Thread / Matter Device

    %% 제어 명령 전파
    Note over UI: 사용자 스위치 클릭 ON
    UI->>UI: 낙관적 UI 업데이트 (ON 화면 즉시 변경)<br/>(2초 롤백 타이머 기동)
    UI->>GW: REST: POST /api/v1/devices/control<br/>(node_id, ep, action="turn_on")
    GW->>MAT: gRPC Call: MatterService.InvokeCommand(node_id, ep, cl, command)<br/>[Metadata Header: caller="user"] (Agent 미경유 — D21-11)
    MAT->>DEV: Matter Protocol: ON Command
    DEV-->>MAT: ACK (하드웨어 레벨 완료)
    MAT-->>GW: gRPC Response: Success
    GW-->>UI: REST Response: 200 OK
    Note over GW,MAT: UI 수동 제어는 결정론 명령 — Agent(LLM) 다운 시에도 동작

    %% 비동기 텔레메트리 루프 (진실의 원천)
    Note over DEV: 물리적 스위치 릴레이 작동 완료 (ON)
    DEV->>MAT: 속성 변경 알림 (attributeReport)
    MAT->>REDIS: PUBLISH omnihub:event:device:attribute_changed<br/>{node_id, ep, cl=6, attr="onOff", value=true, triggered_by="user"}
    
    par Agent 캐시 갱신 및 시계열 로깅
        REDIS->>AG: Event 수신
        AG->>AG: HomeContext.devices[(node_id, ep)] ON 갱신 (원자적)
        AG->>AG: DuckDB device_state_log 적재 (source="user")
    and Gateway 및 실시간 UI 갱신
        REDIS->>GW: Event 수신
        GW->>UI: WebSocket BROADCAST: device_state_changed (ON)
        Note over UI: 2초 롤백 타이머 해제 및 상태 고정
    end
```

### 2.1 낙관적 UI 및 2초 롤백 정책 (Optimistic UI & Rollback)
1. **낙관적 업데이트**: 사용자가 웹 UI에서 기기를 토글하면, 네트워크 지연으로 인한 답답함을 방지하기 위해 화면 상태를 **즉시 제어 목표값**으로 변경하고 2초 타이머를 켭니다.
2. **백엔드 무결성**: 백엔드(Gateway/Agent)는 제어 성공 API 응답을 줄 때 절대 Redis나 로컬 캐시를 선제적으로 갱신하지 않습니다.
3. **비동기 이벤트 대기**: 기기로부터 실제 물리 동작 완료 후 발화된 `attribute_changed` 이벤트가 Redis $\rightarrow$ Gateway WebSocket을 통해 UI로 전달되는 시점에 화면 상태가 최종적으로 확정됩니다.
4. **2초 롤백**: 만약 기기 장애, 네트워크 단절 등으로 인해 2초 이내에 실제 기기의 피드백 이벤트가 도달하지 않으면, 웹 UI는 화면을 이전 상태로 롤백하고 사용자에게 토스트 알림으로 제어 실패를 알립니다.

---

## 3. gRPC Context 전파 기반 시계열 데이터 적재 (source='user' vs 'rule')

DuckDB 시계열 로그(`device_state_log`)는 자동화 제안(Predictive Analysis)의 품질을 결정하는 가장 핵심적인 원본 데이터입니다. 사용자가 **직접 기기를 조작한 동작(`'user'`)**과 **자동화 시스템에 의해 실행된 동작(`'rule'`)**을 정밀하게 구분하여 적재해야 합니다.

### 3.1 gRPC Metadata를 통한 Context 전파 규약
Matter Service는 비동기식 Thread 네트워크 특성상 명령 요청 시점과 기기 상태 변경 보고 시점(`attributeReport`)이 단절되어 있습니다. 이를 추적하기 위해 gRPC Metadata를 통한 Context 흐름을 확립합니다.

1. **호출 정보 주입 (gRPC Metadata)**:
   * 호출자가 Matter Service의 `InvokeCommand` gRPC를 호출할 때(Gateway=UI 수동 제어, Agent=chat·자동화 — D21-11), 누구인지 메타데이터 헤더에 실어 보냅니다:
     ```grpc
     # Metadata Headers
     caller: "user"                 # 사용자가 직접 UI/메신저로 명령을 내린 경우
     caller: "rule:{rule_id}"       # 특정 자동화 규칙에 의해 실행된 경우
     ```
2. **트랜잭션 ID (UUID) 및 FIFO 제어 큐 관리**:
   * 동시 제어 명령이 빠르게 연속 유입될 때 식별이 꼬이는 것을 완벽히 방지하기 위해, 호출자가 명령 시 랜덤 UUID 형태의 `transaction_id`를 생성하여 gRPC 헤더 또는 요청 파라미터에 탑재합니다.
   * Matter Service는 명령 수신 시 `(node_id, endpoint_id, cluster_id, attribute)` 단위로 FIFO(선입선출) 성격의 **제어 트랜잭션 큐**를 운용하여, `[transaction_id, caller, timestamp]` 정보를 푸시합니다. 큐 내의 아이템은 **20초**(명령 타임아웃 15초 + 5초 마진 — D23-1 M3 정렬, 기존 5초는 타임아웃보다 짧아 `triggered_by` 소실) 적용 후 자동 소멸(누수 방지)됩니다. ICD 큐잉(`queued: true`) 명령은 이 큐가 아닌 **pending 큐**(svc-matter.md DM5.1)가 caller를 보관하며, 기기 wake 후 전달 시점에 FIFO 큐로 재주입되어 attributeReport와 결합됩니다.
3. **비동기 텔레메트리 피드백 결합 (Redis Event)**:
   * Thread 디바이스로부터 실제 상태 변화 알림(`attributeReport`)이 도달하면, 해당 기기/속성의 FIFO 큐 최상단에서 트랜잭션 정보를 Pop하여 호출자 식별값(`triggered_by`)을 Redis `attribute_changed` 채널에 함께 실어 퍼블리시합니다. 이를 통해 동시 요청 상황에서도 Race Condition 없이 정합성을 유지합니다.
4. **DuckDB 정합 적재**:
   * Agent가 이 이벤트를 수신하여 DuckDB에 쌓을 때 `triggered_by` 정보를 기반으로 `source` 필드를 다음과 같이 분류하여 적재합니다.
     * `"user"` $\rightarrow$ `source="user"`
     * `"rule:*"` $\rightarrow$ `source="rule"`

> ✅ **구현 현황: 구현 완료** — 위 §3.1에서 설계된 `caller` gRPC Metadata 기반 호출자 추적·FIFO 제어 큐·`triggered_by` 분류는 모두 코드에 반영되어 있습니다(`services/matter/index.js`). 실제 동작은 다음과 같습니다.
>
> - Matter Service의 RPC 이름은 `control_device`가 아닌 `InvokeCommand`입니다(`matter.proto` 기준). `InvokeCommandRequest`에는 `transaction_id: string`(필드 번호 6) proto 필드가 있어 호출자가 생성한 UUID를 요청 본문에 함께 실어 보냅니다.
> - **caller 메타데이터 추출**: 호출자는 gRPC metadata 헤더 `caller`(`"user"` | `"rule:{id}"`)를 실어 보내며, Matter Service는 `callerOf()`(index.js:528-531)로 이를 읽습니다. 미전달 시 device-origin(`"device"`)으로 남깁니다.
> - **FIFO 제어 트랜잭션 큐**: `controlTracking` Map 기반 인메모리 FIFO 큐(index.js:436-456)가 `(node_id, endpoint_id, cluster_id, attribute)` 단위로 `{tx, caller, ts}`를 push/pop하며, TTL 20초로 만료 청소합니다. 키잉은 WriteAttribute=정확(attr 포함)·InvokeCommand=cluster-level(명령 시점에 결과 attribute 미상)이며 pop은 정확→cluster 순입니다.
> - **`triggered_by` 결합**: `attributeReport` 도달 시 FIFO 큐 최상단을 pop하여 caller를 `triggered_by`로 발행합니다(index.js:652-653). 큐가 비면 device-origin(`"device"`)으로 발행됩니다. ICD `queued:true` 명령은 pending 큐(svc-matter.md DM5.1)가 caller를 보관했다가 wake 전달 시 FIFO 큐로 재주입됩니다(index.js:521).
> - **`source` 분류**: Agent가 이벤트 수신 시 `triggered_by`(`"user"`→`source="user"`, `"rule:*"`→`source="rule"`)를 기준으로 DuckDB에 적재합니다(§3.1-4).
>
> 한계(best-effort, TTL 20s): 물리/주기 report가 추적 창 내 도착하면 stale caller를 pop해 오태깅될 수 있습니다.

---

## 4. 기동 시 상태 동기화 및 온디맨드 자가 치유 (On-demand Self-Healing)

시스템 재부팅(Cold Start) 또는 특정 마이크로서비스 크래시 복구 시, 실제 물리 기기 상태와 가상 캐시 상태 간의 불일치를 실시간으로 탐지하고 해결하는 2단계 복구 프로토콜을 구현합니다.

```mermaid
graph TD
    %% 복구 프로토콜 1단계
    Start[Matter Service 기동 / 재접속 완료]
    Start -->|1단계: 기기 상태 전체 쿼리| MatterScan[Matter Controller Active Scan]
    MatterScan -->|2단계: Redis 캐시 강제 갱신| RedisUpdate[HSET omnihub:state:device:attr:*]
    RedisUpdate -->|3단계: 카탈로그 이벤트 퍼블리시| PubCatalog[Redis PUBLISH omnihub:event:device:catalog]
    
    %% 복구 프로토콜 2단계
    PubCatalog -->|Agent 수신| SelfHeal[Agent HomeContext.self_heal 실행]
    
    %% 복구 프로토콜 3단계 (실시간 예외 복구)
    Runtime[런타임 기기 제어 실패 / 타임아웃 감지]
    Runtime -->|Agent -> Matter gRPC 호출| ScanAPI[gRPC GetNodeState node_id, ep]
    ScanAPI -->|물리 상태 직접 강제 리프레시| MatterQuery[Read Attribute request to Node]
    MatterQuery -->|Redis & Memory 캐시 즉시 리셋| ForceSync[Redis/HomeContext 강제 자가 치유 완료]
```

### 4.1 1단계: Matter Service 기동 시 전체 활성 스캔 (Active Scan)
*   **동작 시점**: Matter Service 프로세스 시작 시 또는 네트워크 컨트롤러 어댑터가 재연결되었을 때.
*   **복구 로직**: Matter Controller가 페어링된 모든 활성 노드들로부터 현재 속성값들을 일시에 쿼리하여 Redis 캐시(`omnihub:state:device:reg` 및 개별 기기 캐시)를 최신 상태로 덮어씁니다.
*   갱신 완료 후 Redis `omnihub:event:device:catalog` 이벤트를 발행하여 Agent와 Gateway가 로컬 메모리 캐시를 원자적으로 강제 자가 치유(`self_heal()`)하도록 유도합니다.
*   **Redis 유실 vs Matter 재시작 비용 분리 (D23-6 X2)**: 위 물리 Active Scan(전 노드 쿼리, 기기 I/O)은 **Matter 자기 프로세스 시작·기기-네트워크 컨트롤러 재연결**(인메모리 상태도 소실)에만 쓴다. **제어망 Redis만 재시작**(Matter 생존)한 경우는 matter.js 구독이 attribute 값을 인메모리로 보유하므로 — Matter의 **Redis-reconnect 핸들러**가 그 **인메모리 상태에서 `attr:*`·`reg`를 재HSET**(기기 I/O 없음, 저비용)한 뒤 `catalog` PUBLISH한다(순서 규칙: HSET→PUBLISH). Redis 재미러 일반 계약은 `redis-keys.md §11.6`.

### 4.2 2단계: Agent 온디맨드 복구 (gRPC GetNodeState)
*   **동작 시점**: 런타임 제어 실패, 타임아웃이 연속 감지되거나 특정 디바이스의 데이터 불일치가 의심될 때.
*   **복구 로직**: Agent가 Matter Service에 동기식 gRPC 호출인 `GetNodeState(node_id, ep)`를 요청합니다(선택 `ep`로 단일 endpoint 범위 지정).
*   Matter Service는 해당 기기 속성을 직접 강제 읽기(Read Attribute)하여 리프레시된 실제 값을 반환하고 Redis 캐시를 `HSET` 갱신합니다(`attribute_changed` 미발행 — caller가 응답으로 자기 상태 동기화). 이를 통해 폴링 부하 없이 불일치 상황을 온디맨드로 자가 치유합니다.
*   **sleeping ICD**: 도달 불가하므로 force-read 대신 캐시 last-known + `availability="sleeping"`을 반환합니다(블로킹 회피).

> **D23-1 M6 통합:** 구 설계의 `ScanDeviceState(node_id, ep)`는 기존 `GetNodeState`와 의미가 중복되어 **폐기**하고, `GetNodeState`에 선택 `ep`를 추가해 통합했다. `GetNodeState`는 캐시 조회가 아닌 능동 read+캐시 갱신으로 정의된다(ipc-contracts §4·svc-matter DM5). M6는 신규 RPC를 추가하지 않았다(이후 M7이 게스트 출입 RPC 2개를 별도 신설 — DM5.3).
