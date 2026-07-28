# IPC 계약 명세 (Protobuf & gRPC & Redis Pub/Sub)

> 아키텍처: Redis (TCP, 비동기 이벤트/공유 캐시) + gRPC (TCP service-name:port, 동기식 RPC)  
> 관련 문서: [extension-contract.md](extension-contract.md), [db-schema.md](db-schema.md)

---

## 1. 설계 원칙

1. **gRPC 네이티브 서비스 구현**: 모든 동기 요청-응답은 gRPC 서비스 인터페이스(TCP `service-name:port`, 컨테이너 네트워크 DNS)를 통해 타입 안정성을 보장한다.
2. **gRPC Server Streaming**: Gateway ↔ Agent 간 채팅 토큰 반환은 Server Streaming으로 처리하여 인메모리 req_id 맵 수명 주기 관리를 제거한다.
3. **Redis Pub/Sub Envelope 배제**: Redis 토픽 구조(`omnihub:event:ext:{name}:{type}`)가 discriminator 역할을 수행하므로 별도 봉투 구조가 불필요하다.
4. **엄격한 스키마 공유**: `.proto` 생성 파일은 Python과 Node.js 마이크로서비스 간에 완전히 공유되며, 컴파일 타임에 데이터 정합성을 강제한다.

---

## 2. 파일 구조

```
packages/proto/
├── types.proto       ← 공통 도메인 타입 (Space, User, NodeEndpoint 등)
├── matter.proto      ← MatterService gRPC 사양
├── agent.proto       ← AgentService gRPC 사양 (Chat Server Streaming 포함)
├── gateway.proto     ← GatewayService gRPC 사양
├── events.proto      ← Redis Pub/Sub 이벤트 페이로드
└── ext-tools.proto   ← ExtToolsService gRPC 사양
```

---

## 3. 공통 도메인 타입 (`types.proto`)

```protobuf
syntax = "proto3";
package omnihub.types;

message Space {
  string id   = 1;
  string name = 2;
}

message User {
  string id   = 1;
  string name = 2;
  repeated string scopes = 3;  // auth scope (예: "omnihub:resident") — 도구 인가 판단용.
                               // 채움: 웹=Gateway(Tyk X-User-Scopes) / 메신저=S2S getUserScopes.
                               // (role 필드 제거 — 도메인 인가는 scope 기반, DESIGN.md D9)
}

message DeviceRegistration {
  string node_id     = 1;
  int32  endpoint_id = 2;
  string label       = 3;   // 미할당 시 빈 문자열
  string space_id    = 4;   // 미할당 시 빈 문자열
  int32  device_type = 5;   // Matter Device Type ID(숫자). AssignDevice 시 unassigned 카탈로그에서 스냅샷(D25 §25.3).
                            // canon(device-canon §25.4) 조회로 en(LLM 추론)/ko(UI) 획득. cluster_id 공간 아님.
}

message NodeCluster {
  int32           cl                  = 1;
  string          cl_name             = 5;   // 사람이 읽을 수 있는 클러스터 이름
  repeated string commands            = 2;
  repeated WritableAttribute writable_attributes = 3;
}

message WritableAttribute {
  string          attribute = 1;
  string          type      = 2;   // "int16" | "uint8" | "bool" | "enum"
  optional double min       = 3;
  optional double max       = 4;
  string          unit      = 5;
  repeated double values    = 6;   // enum 허용값
}

message NodeEndpoint {
  int32               ep          = 1;
  int32               device_type = 2;
  repeated NodeCluster clusters   = 3;
}

message NodeInfo {
  string vendor_name      = 1;
  string product_name     = 2;
  string firmware_version = 3;
  string serial_number    = 4;
}
```

---

## 4. Matter 서비스 규격 (`matter.proto`)

주소(TCP): `matter:50053`

```protobuf
syntax = "proto3";
package omnihub.matter;

import "types.proto";
import "google/protobuf/struct.proto";

service MatterService {
  rpc Commission(CommissionRequest) returns (CommissionResponse);
  rpc InvokeCommand(InvokeCommandRequest) returns (InvokeCommandResponse);
  rpc WriteAttribute(WriteAttributeRequest) returns (WriteAttributeResponse);
  rpc GetNodeState(GetNodeStateRequest) returns (GetNodeStateResponse);
  rpc GetNodes(GetNodesRequest) returns (GetNodesResponse);
  rpc RemoveNode(RemoveNodeRequest) returns (RemoveNodeResponse);
  rpc OpenCommissioningWindow(OpenCommissioningWindowRequest) returns (OpenCommissioningWindowResponse);
  rpc GrantGuestAccess(GrantGuestAccessRequest) returns (GrantGuestAccessResponse);   // D23-1 M7
  rpc RevokeGuestAccess(RevokeGuestAccessRequest) returns (RevokeGuestAccessResponse); // D23-1 M7
}

// 플랫폼별 credential 2종 (정본 svc-matter DM2 §1) — oneof 로 명시 분기.
// iOS(MatterSupport)는 불투명 onboarding payload, Android(Play Services)는 이미
// 분해된 (passcode, 주소) 쌍을 준다. Android 는 discriminator 를 주지 않으므로
// pairing_code 로 표현 자체가 불가능하다.
message CommissionRequest {
  string commission_id = 3;            // Gateway 생성 UUID — 결과 상관관계
  oneof credential {
    string        pairing_code = 1;    // iOS: "MT:…" QR 또는 11/21자리 매뉴얼 코드
    OnNetworkAddr on_network   = 2;    // Android: Play Services 위임
  }
}
message OnNetworkAddr {
  uint32 passcode   = 1;  // 1..99,999,998 (Matter 금지 패턴 제외)
  string ip         = 2;  // link-local(fe80::/10)·zone suffix 금지 — 앱이 필터
  uint32 port       = 3;  // matter.js knownAddress 는 port 필수
  uint32 vendor_id  = 4;  // 선택 — IP 실패 시 mDNS 폴백 필터
  uint32 product_id = 5;  // 선택
}
message CommissionResponse { bool ok = 1; }  // 결과는 Redis Pub/Sub으로 비동기 수신

message InvokeCommandRequest {
  string                 node_id        = 1;
  int32                  ep             = 2;
  int32                  cl             = 3;
  string                 command        = 4;
  google.protobuf.Struct params         = 5;
  string                 transaction_id = 6; // 트랜잭션 추적 및 순서 보장을 위한 UUID
}
message InvokeCommandResponse { bool ok = 1; string error = 2; bool queued = 3; } // queued=true: ICD/비동기 큐잉됨

message WriteAttributeRequest {
  string node_id   = 1;
  int32  ep        = 2;
  int32  cl        = 3;
  string attribute = 4;
  oneof value {
    bool   bool_val   = 5;
    int32  int32_val  = 6;
    double double_val = 7;
    string string_val = 8;  // char-string 속성 (D23-1 M8)
  }
  string transaction_id = 9;  // write→report 추적 (InvokeCommand와 대칭 — D23-1 M8)
}
message WriteAttributeResponse { bool ok = 1; string error = 2; }

// 능동 read(Read Attribute) + Redis 캐시 갱신 — 온디맨드 자가치유 (D23-1 M6)
// ep 미지정=노드 전체, 지정=해당 ep만. sleeping ICD는 도달 불가 → 캐시 last-known 반환.
message GetNodeStateRequest  { string node_id = 1; optional int32 ep = 2; }
message GetNodeStateResponse {
  string                      node_id      = 1;
  string                      availability = 2;  // "online" | "offline" | "sleeping" (노드 단위 — D23-1 M4)
  repeated omnihub.types.NodeEndpoint endpoints = 3;
}

message GetNodesRequest  {}
message GetNodesResponse { repeated NodeSummary nodes = 1; }
message NodeSummary {
  string                      node_id      = 1;
  string                      availability = 2;  // "online" | "offline" | "sleeping" (노드 단위 — D23-1 M4)
  repeated omnihub.types.NodeEndpoint endpoints = 3;
}

message RemoveNodeRequest  { string node_id = 1; }
message RemoveNodeResponse { bool ok = 1; string error = 2; }

// 게스트 시간한정 임시 출입 (D23-1 M7) — DoorLock(257) YearDayScheduleUser
// Matter가 슬롯 할당+PIN 생성(락 Min/MaxPINCodeLength 준수)+SetUser/SetCredential/SetYearDaySchedule 시퀀스 캡슐화
message GrantGuestAccessRequest {
  string node_id    = 1;
  int32  ep         = 2;
  string guest_name = 3;
  int64  start_ts   = 4;  // Epoch seconds (local offset) — YearDaySchedule localStartTime
  int64  end_ts     = 5;  // Epoch seconds (local offset) — YearDaySchedule localEndTime
}
message GrantGuestAccessResponse {
  bool   ok               = 1;
  string error            = 2;
  string pin              = 3;  // 생성된 PIN — 응답으로만 반환(평문 미보존)
  int32  user_index       = 4;
  int32  credential_index = 5;
  int32  year_day_index   = 6;
}

message RevokeGuestAccessRequest  { string node_id = 1; int32 ep = 2; int32 user_index = 3; }
message RevokeGuestAccessResponse { bool ok = 1; string error = 2; }  // ClearUser(사용자+자격증명+스케줄 일괄)

message OpenCommissioningWindowRequest {
  string node_id          = 1;
  int32  timeout_seconds  = 2;
}
message OpenCommissioningWindowResponse {
  bool   ok           = 1;
  string pairing_code = 2; // 일회용 페어링 코드/QR 문자열
  string error        = 3;
}
```

---

## 5. Agent 서비스 규격 (`agent.proto`)

주소(TCP): `agent:50052`

```protobuf
syntax = "proto3";
package omnihub.agent;

import "types.proto";

service AgentService {
  // 채팅: Server Streaming (60초 전체 deadline)
  rpc Chat(ChatRequest) returns (stream ChatStreamResponse);

  // Scheduler 기동 시 크론/타이머 규칙 일괄 동기화
  rpc GetScheduledRules(GetScheduledRulesRequest) returns (ScheduledRulesResponse);

  // 자동화 규칙 CRUD (Gateway REST → Agent gRPC 프록시)
  rpc ListAutomationRules(ListAutomationRulesRequest) returns (ListAutomationRulesResponse);
  rpc CreateAutomationRule(CreateAutomationRuleRequest) returns (AutomationRuleMsg);
  rpc UpdateAutomationRule(UpdateAutomationRuleRequest) returns (AutomationRuleMsg);
  rpc ToggleAutomationRule(ToggleAutomationRuleRequest) returns (AutomationRuleMsg);
  rpc DeleteAutomationRule(DeleteAutomationRuleRequest) returns (DeleteAutomationRuleResponse);

  // 자동화 제안 조회 / 승인 / 거절
  rpc GetPendingSuggestions(GetPendingSuggestionsRequest) returns (GetPendingSuggestionsResponse);
  rpc ApproveSuggestion(ApproveSuggestionRequest) returns (ApproveSuggestionResponse);
  rpc RejectSuggestion(RejectSuggestionRequest) returns (RejectSuggestionResponse);

  // 전달불가 critical 알림 dead-letter 기록 (Messenger → Agent, D22-8b·db-schema §3.5 X1·N5)
  // Messenger(무상태)가 poison-cap K 초과·영구 실패 critical을 Agent 단일-writer SQLite에 durable 기록.
  // Messenger는 응답 ok=true 수신 후에만 XACK(durable-write-gated ack — Agent 다운 시 PEL 잔류·재청구).
  rpc RecordDeadLetter(RecordDeadLetterRequest) returns (RecordDeadLetterResponse);
}

message ChatRequest {
  string             message    = 1;
  omnihub.types.User user       = 2;
  string             session_id = 3;
}

message ChatStreamResponse {
  string req_id = 1;
  oneof payload {
    string token = 2;  // 실시간 텍스트 토큰
    bool   done  = 3;  // 스트리밍 정상 종료 마커
    string error = 4;  // 예외 발생 시 에러 피드백
  }
}

message GetScheduledRulesRequest {}
message ScheduledRule {
  string rule_id        = 1;
  string trigger_events = 2;  // JSON 포맷 cron/datetime 규칙 목록
}
message ScheduledRulesResponse {
  repeated ScheduledRule rules = 1;
}

// Automation Rules CRUD
message AutomationRuleMsg {
  string rule_id        = 1;
  string name           = 2;
  string trigger_events = 3;
  string action         = 4;   // control: 자연어 / direct_control: 명령 시퀀스 JSON / notify: 빈 문자열
  bool   enabled        = 5;
  string source         = 6;   // "user" | "predicted" | "ext:{name}"(확장 시드)
  string created_at     = 7;
  string updated_at     = 8;
  // 액션 클래스 (db-schema.md §3.1)
  string action_type    = 9;   // "control" | "notify" | "direct_control"
  string severity       = 10;  // notify 필수 / direct_control 결과 통지(선택): "normal" | "critical"
  string audience       = 11;  // notify 필수 / direct_control 선택: "household" | "user:{user_id}"
  string dedup_field    = 12;  // notify 선택
  int32  dedup_window   = 13;  // notify 선택(초, 0=기본 60)
  string template       = 14;  // notify 필수 / direct_control 결과 통지(선택)
  string seed_key       = 15;  // 확장 시드 룰만 "{name}:{event_type}"
}

message ListAutomationRulesRequest {}
message ListAutomationRulesResponse {
  repeated AutomationRuleMsg rules = 1;
}

message CreateAutomationRuleRequest {
  string name           = 1;
  string trigger_events = 2;
  string action         = 3;  // control: 자연어 / direct_control: 명령 시퀀스 JSON / notify: 빈 값
  string action_type    = 4;  // "control"(기본) | "notify" | "direct_control"
  string severity       = 5;  // notify 필수 / direct_control 결과 통지(선택): "normal" | "critical"
  string audience       = 6;  // notify 필수 / direct_control 선택: "household" | "user:{user_id}"
  string dedup_field    = 7;  // notify 선택
  int32  dedup_window   = 8;  // notify 선택(초, 0=기본 60)
  string template       = 9;  // notify 필수 / direct_control 결과 통지(선택)
}
// 사용자 직접 notify·direct_control 룰 생성 허용 — 시드와 동등, 인가는 L2(자동화 CRUD) 매트릭스.
// 사용자 생성 룰은 source='user', seed_key 없음.
// direct_control은 생성 시점에 D5 라우터 전수 검증(미존재 기기·미지원 명령·범위 밖 값 reject — db-schema.md §3.1).

message UpdateAutomationRuleRequest {
  string rule_id = 1;                 // 필수
  // 이하 전부 선택 — 전달된 필드만 수정(부분 수정).
  // seed_key·source·action_type은 불변(클래스 변경은 삭제+재생성).
  // seed_key 보존 수정이 시드 룰 커스터마이즈의 정합 경로(extension-contract.md §3.1, 재시드 중복 방지).
  optional string name           = 2;
  optional string trigger_events = 3;
  optional string action         = 4;
  optional string severity       = 5;
  optional string audience       = 6;
  optional string dedup_field    = 7;
  optional int32  dedup_window   = 8;
  optional string template       = 9;
}

message ToggleAutomationRuleRequest {
  string rule_id = 1;
  bool   enabled = 2;
}

message DeleteAutomationRuleRequest {
  string rule_id = 1;
}

message DeleteAutomationRuleResponse {
  bool ok = 1;
}

// Automation Suggestions
message PendingSuggestionMsg {
  string id              = 1;
  string pattern_json    = 2;
  string suggestion_text = 3;
  string created_at      = 4;
  string expires_at      = 5;
}

message GetPendingSuggestionsRequest {}
message GetPendingSuggestionsResponse {
  repeated PendingSuggestionMsg suggestions = 1;
}

message ApproveSuggestionRequest {
  string suggestion_id = 1;
}
message ApproveSuggestionResponse {
  bool   ok      = 1;
  string rule_id = 2;
}

message RejectSuggestionRequest {
  string suggestion_id = 1;
}
message RejectSuggestionResponse {
  bool ok = 1;
}

message RecordDeadLetterRequest {
  string target_user_id = 1;
  string message        = 2;
  string severity       = 3;  // 사실상 'critical' 고정
  string stream_id      = 4;  // Redis Stream(stream:notify:dispatch) 엔트리 ID
  int32  delivery_count = 5;  // poison-cap K 초과 시점 누적 전달 시도
  string reason         = 6;  // 'poison_cap' | 'permanent_error' | 'no_recipient'
  string correlation_id = 7;  // trace 계승 (X5)
}
message RecordDeadLetterResponse {
  bool   ok = 1;
  string id = 2;  // 기록된 dead-letter row uuid
}
```

---

## 6. Gateway 서비스 규격 (`gateway.proto`)

주소(TCP): `gateway:50051`

```protobuf
syntax = "proto3";
package omnihub.gateway;

import "types.proto";

service GatewayService {
  // Agent 기동 시 홈 공간 및 기기 레이블 프로필 전체 동기화
  rpc GetHomeProfile(GetHomeProfileRequest) returns (HomeProfileResponse);

  // 미할당 기기 방 및 레이블 할당
  rpc AssignDevice(AssignDeviceRequest) returns (AssignDeviceResponse);
}

message GetHomeProfileRequest {}
message HomeProfileResponse {
  repeated omnihub.types.Space              spaces               = 1;
  repeated omnihub.types.DeviceRegistration device_registrations = 2;
}

message AssignDeviceRequest {
  string node_id  = 1;
  int32  ep       = 2;
  string label    = 3;
  string space_id = 4;
}
message AssignDeviceResponse { bool ok = 1; string error = 2; }
```

---

## 7. External Tools 서비스 규격 (`ext-tools.proto`)

주소(TCP): `ext-tools:50054`

```protobuf
syntax = "proto3";
package omnihub.ext_tools;

import "google/protobuf/struct.proto";

service ExtToolsService {
  // 어댑터 메서드 단일 추상화 호출 (CallTool 단일 RPC로 모든 외부 호출 처리)
  rpc CallTool(CallToolRequest) returns (CallToolResponse);
}

message CallToolRequest {
  string                 method = 1;  // 어댑터 메서드명 ("search_local_places", "mcp_brave_search" 등)
  google.protobuf.Struct args   = 2;  // 동적 인자 (Pydantic으로 서버 측 검증)
}

message CallToolResponse {
  bool                   ok     = 1;
  google.protobuf.Struct result = 2;  // 성공 시 결과 데이터. 실패 시 선택적 {"detail": ...} (필드별 사유)
  string                 error  = 3;  // 실패 시 error_code (닫힌 taxonomy — svc-ext-tools §5.1, D23-5 E2)
}
```

> `error`는 자유 문장이 아니라 닫힌 taxonomy 코드(`invalid_args`·`timeout`·`delivery_uncertain`·`rate_limited`·`auth_failed`·`blocked_url`·`unknown_method`·`upstream_*`·`unavailable`). `retriable`은 Agent가 코드에서 도출, ToolMessage `{ok,error_code,message,retriable}`로 통일 렌더(svc-ext-tools §5.1).

어댑터별 동적 Tool 노출은 서비스 Manifest(`tools[]`)로 처리한다. proto는 단일 `CallTool` 추상화이며, Agent는 manifest를 읽어 LangGraph Tool로 동적 등록한다. 상세 규칙은 [extension-contract.md](extension-contract.md)를 따른다.

---

## 8. Redis Pub/Sub 이벤트 명세 (`events.proto`)

Redis Topic 이름 자체가 이벤트 타입 식별자다.

> ⚠️ **구현 현황: kma proto 미정의** — 아래 `omnihub:event:ext:kma:current_updated`/`forecast_updated` 토픽과 `WeatherCurrentEvent` / `WeatherForecast` 메시지는 현재 `events.proto`에 정의되어 있지 않다(파일은 `TriggerFiredEvent`에서 종료). 이는 아직 proto에 반영되지 않은 **Phase-2 계획 계약**이며, 설계는 유지한다. (kma는 확장이므로 발행은 relay 경유 — `extension-lifecycle.md §5`)

### 8.1 토픽 목록

| 토픽 | 이벤트 메시지 | 발행 주체 |
|---|---|---|
| `omnihub:event:device:attribute_changed` | `AttributeChangedEvent` | Matter Service |
| `omnihub:event:device:availability` | `AvailabilityChangedEvent` | Matter Service (가용상태 정규화 3-상태 — D23-1 M4) |
| `omnihub:event:device:matter_event` | `MatterEventMsg` | Matter Service (Matter 프로토콜 Event 전량 패스스루 — D23-1 M2) |
| `omnihub:event:device:queued_result` | `QueuedCommandFailedEvent` | Matter Service (ICD 큐잉 **실패만** 발행 — D23-1 M3) |
| `omnihub:event:device:catalog` | `CatalogEvent` | Matter Service |
| `omnihub:event:device:node_removed` | `NodeRemovedEvent` | Matter Service |
| `omnihub:event:device:commissioning_result` | `CommissioningResultEvent` | Matter Service (구독: Gateway → WS push) |
| `omnihub:event:home:profile_updated` | `HomeProfileResponse` (gateway.proto 재사용) | Gateway |
| `omnihub:event:home:ws_active_changed` | `{user_id, active}` (JSON) | Gateway (**WS-active 전환** — D23-4 N6, Messenger 보류 flush) |
| `omnihub:stream:notify:dispatch` | `NotificationEvent` | Agent (**critical** — durable Stream, consumer-group ack/redeliver — D23-4 N5). 소비: Messenger(provider group)·Gateway(웹 토스트 groupless XREAD tail, N6) |
| `omnihub:event:notify:dispatch` | `NotificationEvent` | Agent (**normal** — ephemeral pub/sub, best-effort). 소비: Messenger·Gateway(웹 토스트, N6) |
| `omnihub:event:automation:rules_updated` | `RulesUpdatedEvent` | Agent |
| `omnihub:event:automation:trigger_fired` | `TriggerFiredEvent` | Scheduler |
| `omnihub:event:ext:kma:current_updated` | `WeatherCurrentEvent` | kma 확장 (relay 경유) |
| `omnihub:event:ext:kma:forecast_updated` | `WeatherForecast` | kma 확장 (relay 경유) |
| `omnihub:event:sys:service_manifest` | 서비스명 문자열 | 코어=자기 발행 · 확장=Supervisor(배포 시) |
| `omnihub:event:sys:service_down` | 서비스명 문자열 | 코어=자기(graceful) · 확장=Supervisor(stop/reconcile/크래시 감지) — 크래시 backstop=health TTL(§8.3) |
| `omnihub:event:sys:extensions_changed` | 확장명 문자열 | Supervisor(확장 라이프사이클 상태 변경 발행 → Gateway 대시보드 표시/WS 푸시 — `extension-lifecycle.md §8.4`) |

### 8.2 메시지 정의

```protobuf
syntax = "proto3";
package omnihub.events;

import "google/protobuf/struct.proto";
import "types.proto";
import "agent.proto";

// omnihub:event:device:attribute_changed
message AttributeChangedEvent {
  string ts             = 1;  // ISO 8601
  string node_id        = 2;
  int32  ep             = 3;
  int32  cl             = 4;
  string attribute      = 5;
  oneof value {
    bool   bool_val     = 6;
    int32  int32_val    = 7;
    double double_val   = 8;
    string string_val   = 11; // char-string 속성 (D23-1 M8)
  }
  string triggered_by   = 9;  // 발화 출처 ("user" | "rule:{rule_id}")
  string transaction_id = 10; // 제어 명령과의 결합을 위한 UUID 트랜잭션 ID
}

// omnihub:event:device:availability — 가용상태 정규화 3-상태 (D23-1 M4)
// svc-matter가 NodeStates + 브리지 reachable(cl57) + 브리지 캐스케이드 + ICD(cl70)를
// 종합해 산출. state HSET의 availability 필드(online·sleeping 2-불리언 통합)와 동시 발행.
message AvailabilityChangedEvent {
  string ts      = 1;  // ISO 8601
  string node_id = 2;
  int32  ep      = 3;
  string state   = 4;  // "online" | "offline" | "sleeping"
}

// omnihub:event:device:matter_event — Matter 프로토콜 Event 전량 패스스루 (D23-1 M2)
message MatterEventMsg {
  string                 ts           = 1;  // ISO 8601
  string                 node_id      = 2;
  int32                  ep           = 3;
  int32                  cl           = 4;
  string                 event        = 5;  // 이벤트명 ("operationCompletion", "lockOperation", "initialPress" 등)
  string                 priority     = 6;  // "debug" | "info" | "critical"
  uint64                 event_number = 7;  // 기기 발급 일련번호 — 재구독 시 중복 수신 dedup 기준
  google.protobuf.Struct payload      = 8;  // 이벤트 필드 전량 (스키마 무관여 — DM7)
}

// omnihub:event:device:queued_result — ICD 큐잉 명령 실패만 발행 (D23-1 M3)
// 성공은 발행하지 않는다 — attributeReport(진실의 원천 루프)가 자연 전파.
message QueuedCommandFailedEvent {
  string ts             = 1;  // ISO 8601
  string node_id        = 2;
  int32  ep             = 3;
  int32  cl             = 4;
  string command        = 5;
  string transaction_id = 6;
  string caller         = 7;  // "user" | "rule:{rule_id}"
  string reason         = 8;  // "EXPIRED"(5분 TTL 만료) | "DELIVERY_FAILED"(wake 후 전달 오류)
}

// omnihub:event:device:catalog
message CatalogEvent {
  string                      node_id      = 1;
  omnihub.types.NodeInfo      info         = 2;
  string                      availability = 3;  // "online" | "offline" | "sleeping" (노드 단위 스냅샷 — D23-1 M4)
  repeated omnihub.types.NodeEndpoint endpoints = 4;
}

// omnihub:event:device:node_removed
message NodeRemovedEvent { string node_id = 1; }

// omnihub:event:device:commissioning_result
message CommissioningResultEvent {
  bool   success       = 1;
  string node_id       = 2;
  string reason        = 3;
  string commission_id = 4;  // CommissionRequest 반향 — 동시 요청 상관관계(2026-07-28)
}

// omnihub:event:home:profile_updated
// → omnihub.gateway.HomeProfileResponse를 직렬화하여 발행

// critical → omnihub:stream:notify:dispatch (durable Stream) / normal → omnihub:event:notify:dispatch (pub/sub)
message NotificationEvent {
  string target_user_id = 1;
  string message        = 2;
  string severity       = 3;  // "normal" | "critical" — Messenger 라우팅 등급 + transport 분기(D23-4 N5)
                              // normal: pub/sub·재실 보류·quiet hours 존중 / critical: Stream(at-least-once)·전 채널 강제 방송
                              // (integration-messengers.md §2.7·§6.2)
  TraceContext trace    = 4;  // 인과 체인 trace (D23-6 X5, §8.5)
}

// omnihub:event:automation:rules_updated
// ⚠️ 현재 코드는 pull-refetch 채택: Scheduler는 이벤트를 신호로만 쓰고(페이로드 무시),
//    수신 즉시 GetScheduledRules RPC 로 Agent 에서 재동기화한다(services/scheduler/main.go:256·235).
//    따라서 아래 `rules` 필드는 미사용(legacy) — 와이어로 채워지지 않는다.
message RulesUpdatedEvent {
  repeated omnihub.agent.ScheduledRule rules = 1;  // legacy·미사용 (pull-refetch 채택)
}

// omnihub:event:automation:trigger_fired
message TriggerFiredEvent {
  string rule_id      = 1;
  string triggered_by = 2;  // "cron" | "datetime" | "rrule"
  string expression   = 3;  // cron 표현식 (cron 타입)
  string at           = 4;  // 단발성 실행 일시 (datetime 타입)
  string fired_at     = 5;  // 실제 발화 일시 ISO 8601
  TraceContext trace  = 6;  // Scheduler 발화당 root trace (D23-6 X5, §8.5)
}

// 비동기 경계 인과 체인 trace (D23-6 X5, §8.5) — events.proto 활성 필드
message TraceContext {
  string request_id     = 1;  // per-hop 물리 trace (Tyk 발급 또는 비-Tyk 기원 생성)
  string correlation_id = 2;  // end-to-end 인과 체인 (누락 시 request_id 폴백)
}

// omnihub:event:ext:kma:current_updated
message WeatherCurrentEvent {
  string   ts        = 1;  // ISO 8601
  double   temp      = 2;  // °C
  string   condition = 3;  // "구름많음" | "흐림" 등
  double   wind_mps  = 4;  // m/s
  repeated WeatherForecast forecast = 5;
}

message WeatherForecast {
  string time      = 1;  // "15:00" 등 당일 시간대 (hourly)
  double temp      = 2;  // °C
  string condition = 3;
}
```

> **WeatherForecast 주의:** 일별(`date/high/low`) 모델이 아니라 **당일 시간대별 hourly** 모델이다. `"time": "15:00"` 형식.

---

## 8.3 서비스 Liveness (self-heartbeat + 멀티 리더)

| 키 | 형식 | 쓰기 | 읽기 |
|---|---|---|---|
| `omnihub:sys:health:{service}` | 타임스탬프 문자열, **EX 15초** | **코어**(gateway·agent·matter·scheduler·ext-tools): 각자 5초 간격 SET, graceful 종료 시 DEL. **확장**(D20, Redis 미접근): 기동 후 **첫 `relay.heartbeat()` 호출로 `omnihub:sys:health:{name}` SET**(liveness 시작), 이후 5초 간격 호출로 갱신(키는 토큰 신원에서 도출) | Agent(의존 게이팅), Gateway(집계) |

- **TTL 만료 = 사망**(하드 크래시 SIGKILL 포함). **graceful DEL = 즉시 신호**(TTL 백스톱).
- 대상: gateway·agent·matter·scheduler·ext-tools·확장. **확장은 self-SET 불가** → relay가 대행(키 권위=relay, `extension-lifecycle.md §5`). 코어(ext-tools 포함)는 self-SET. relay heartbeat 유실(확장 다운/연결 끊김) 시 TTL 만료로 사망 판정. 외부 auth-server·Redis 자체는 별도 판단.
- **Agent 게이팅**(B): matter↓→`control_device` 도구 제외+프롬프트 안내, scheduler↓→`create_*_rule`·`update_automation_rule`의 시간형 트리거 등록·수정에 경고, **ext-tools↓→ext-tools 제공 도구 제외**(matter와 동형, D23-6 X3 — 코어 제어 루프는 생존). 개별 확장(kma 등)은 per-`sys:health:{ext}`로 동형 게이팅(X4). 인메모리 맵을 백그라운드 폴링으로 갱신(매 LLM 요청 Redis 조회 금지). 부분 다운 전체 거동은 §8.4.
- **확장 health-gating**(D23-6 X4, G6 이월): 개별 확장(kma 등)도 코어와 동형으로 `sys:health:{ext}`로 게이팅한다 — 확장 하드 크래시는 `service:down`을 못 내 **health TTL 만료가 유일 backstop**이기 때문(extension-lifecycle §228). **활성화 규칙 = health-alive JOIN**: Agent는 `sys:services`(manifest=무엇을) ⋈ `sys:health:{ext}`(살아있나)로, **health 키 존재 엔트리만** 그 확장의 ① 도구 노출 ② HomeContext `context_contributions` 프롬프트 주입을 활성화한다. `sys:health:{ext}` 부재(TTL 만료) 시 **도구 unregister + context 드롭**(stale-as-live 금지 — matter↓ 시 stale 기기상태 미표시와 동일 원칙). **manifest reap과 디커플**: 게이팅은 `sys:health` 기준이라 stale manifest(`sys:services` 잔존, §9 reap 전)가 있어도 health 부재면 비활성 — reap은 위생용일 뿐. **양방향**: 확장 복구(Supervisor register→manifest 재발행 + relay.heartbeat→health SET) 시 재활성. **X3와 계층**: `sys:health:ext-tools` 부재=relay 전체↓(전 확장 도구↓) / per-`sys:health:{ext}`=개별 확장↓. (svc-agent §176 "크래시 감지 시 자동 격리"를 하드 크래시 경로로 실현.)
- **crash-loop 텔레메트리 (코어+확장 통합, 설계 확정 2026-06-24 · read-only pull 구현 완료 2026-06-25)**: `sys:health`는 **liveness(up/down) 이진**만 신호하고 "thrashing(반복 크래시)"을 구분 못 한다. 재시작 횟수·마지막 실패는 **Docker `RestartCount`/exit-code/last-failed**를 ground truth로 쓴다(코어는 `restart: unless-stopped` 가산으로, 확장은 `unless-stopped`로 RestartCount 네이티브 증가). **생산자 = Supervisor**(docker.sock 보유 → 코어든 확장이든 `Inspect` 가능). **heartbeat-flap 추론 기각**: EX 15s/5s heartbeat라 ~10s 내 재시작은 키 미만료 → flap 불가시(빠른 crash-loop 누락). **전달 = on-demand RPC** `Supervisor.GetContainerStatus`(상시 채널·신규 Redis 키 없음) — `[{name, restart_count, last_exit_code, last_failed_at, state}]` 반환, 열거=compose 프로젝트 라벨 컨테이너 ∪ Supervisor ext 라벨. **소비자 = Gateway**(`/admin/system` 진단 서빙 시에만 호출 → admin 전용 표면, `frontend.md §11-8`; **구현 = `GET /api/admin/system/containers`**, admin:* · `state=="restarting"`→`crash_loop` 배지 파생 · RPC Unavailable→`supervisor_reachable:false`). **Supervisor 역할 = "확장 제어 평면" + "전 스택 컨테이너 read-only 관찰자"**: 코어를 **inspect만**(start/stop 안 함 — lifecycle 권위는 compose 불변), docker.sock 내 read-only라 신뢰 경계 추가 0. **자기관찰**: `RestartCount`가 데몬 메타데이터라 Supervisor가 **자기 컨테이너도 inspect**해 누적 카운트 보고(자기 포함, 열거에 자연 포함). Supervisor 완전 다운(RPC 불가)은 RestartCount 아닌 **liveness 문제** → `sys:health:supervisor` TTL + 본 RPC 실패로 Gateway가 "Supervisor down" 표면화(두 번째 docker.sock 보유자 불요 — 단일 감사 컴포넌트 원칙 보존). 회로차단기는 보류(가시성만). **정본 설계 = `DESIGN.md D12`(배포·프로세스 관리)** — 본 절은 그 RPC 계약면.
- **Gateway 집계**: `GET /api/health/services` — **사람 표시용**(거주자 상태판) liveness 집계. **기계 게이팅 소비자 없음**(Agent는 위 B처럼 `sys:health`를 직접 폴링; HTTP API 경유 아님). **열거 출처 = 고정 코어목록(agent·matter·scheduler) ∪ `HKEYS sys:services`**(집합 dedup) — gateway·agent는 `sys:services` 미등록(extension-contract 엣지·허브 미등록 규칙)이라 코어목록으로 보강 필수. 각 `sys:health:{name}`에 pipelined `EXISTS`, Gateway 자신은 응답 가능=`up`(self). **반환 = per-service 이진맵 + `overall` 롤업**(**필수 3종**(agent·matter·scheduler) 누락=`down` / 그 외 누락(ext-tools·확장)=`degraded` / 전부 생존=`healthy`). 롤업의 "코어"는 **criticality 필수 3종**을 가리킨다 — ext-tools는 아키텍처상 코어(Redis 직접)지만 보조 기능(webhook·검색)이라 누락 시 `degraded`(홈 제어 코어 루프는 생존, D23-5 E6). per-service degraded는 신호원(heartbeat 이진)·소비자 모두 없어 불채택.

### 8.4 서비스 부분 다운 거동 매트릭스 (D23-6 X3)

> 범위: **단일 서비스 다운**. 다중 다운은 효과의 합집합. 게이팅 정본은 §8.3(Agent-only).

**조직 원리 = 기기 제어 이중 경로**: 제어는 독립 2경로를 가진다 — **Gateway-direct REST**(`POST /api/devices/control`, Agent 우회·D21-11)와 **messenger→Agent→Matter chat**(Gateway 우회·N7 검증). 따라서 제어는 **{Gateway, Agent} 중 하나가 다운돼도 생존**한다(서로의 우회로). 단 **Matter↓는 둘 다 무력화**(Matter가 유일 actuator, 두 경로 모두 `InvokeCommand`에서 종착).

**"raw 실패 금지" 원칙**: 어떤 다운 경로도 사용자에게 날 오류를 노출하지 않는다 — **Agent 경로=선제 게이팅**(LLM이 미리 알고 설명·우회), **결정론 경로(Gateway-direct·messenger gRPC)=fail-fast→정제 오류**.

| 다운 서비스 | Chat(Agent) 경로 | Gateway-direct REST | 메신저 경로 | 자동화/알림 | 비고 |
|---|---|---|---|---|---|
| **Matter** | `control_device` 도구 **선제 제외**+프롬프트 안내(§8.3) | `InvokeCommand` **fail-fast→503**(헬스 선검사 아님 — 호출 실패가 곧 게이트, TOCTOU 회피·게이팅=Agent only 유지). **단 hung Matter는 gRPC deadline까지 대기 후 503**(dead=즉시) | (messenger도 Agent→Matter라 동일 차단) | 영향 없음(actuator만) | 가용상태 online/offline은 M4 별도 |
| **Scheduler** | 시간형 룰 생성·수정에 **경고**(§8.3). 반응형 event 룰은 Agent 평가라 **무관** | 영향 없음 | 영향 없음 | **예약 발화 정지** — 다운 중 trigger 미발화, 복구 시 S3(cron/rrule skip)·S4(datetime grace)로 경계. 반응형은 정상 | — |
| **Agent** | **차단**(messenger gRPC 호출 실패→"점검 중" 정제 메시지) | **생존**(D21-11 무LLM 직접 제어) | 인바운드 chat **차단**(정제 안내) | **자동화 + 전 notify *생산* 정지**(생산자 전원 Agent측 — notify 액션·direct_control 결과·`send_notification`, redis-keys §6). 메신저는 N5 stream에 **이미 적재된 critical만 배출**(생산 정지, 전달 인프라는 유휴) | 수동 제어(Gateway-direct)는 생존 |
| **Gateway** | WS chat·웹 토스트·REST·presence ingest **사망** | 사망(REST=Gateway) | **생존**(직접 Agent gRPC + `messenger_routing` 투영 읽기·getUserScopes S2S — Gateway 무의존). **메신저로 기기 제어도 생존**(messenger→Agent→Matter) | notify **생산·전달 생존**(Agent·Messenger). 웹 토스트만 사망 | presence ingest 정지→presence stale→`source:"home"` 자동화 degrade(X2 뉘앙스). **Redis 손상 시는 X2 재미러가 Gateway 필요**(전제: Redis 생존) |
| **ext-tools** | ext-tools 제공 도구 **제외**(`sys:health:ext-tools` 부재 게이팅 — matter/scheduler와 동형, §8.3에 추가). 코어 제어 루프 생존(E6 degraded) | 영향 없음 | 영향 없음 | 영향 없음 | **X3/X4 합성(계층적)**: `sys:health:ext-tools`=relay 전체 게이팅(X3) / per-`sys:health:{ext}`=개별 확장 게이팅(X4) |

### 8.5 Trace 전파 (정본 통합, D23-6 X5)

> `CLAUDE.md` 로깅 규격·`auth.md §1·§2.5`(Tyk 헤더)·`flow-device-event.md §3.1`(gRPC metadata)에 흩어진 trace 계약을 **정본 통합**하고 **비동기 경계**를 신설한다. **proto 필드 추가는 구현 완료** — `TraceContext` 및 `TriggerFiredEvent`/`NotificationEvent`의 `TraceContext trace` 필드가 실제 `packages/proto/events.proto`(90·105·110행)에 존재한다(D22). (context 키 채움 등 잔여 배선은 코드 진행 상태에 따른다.)

**키 2종**: `request_id`(per-hop 물리 trace, Tyk 발급 또는 비-Tyk 기원이 생성)·`correlation_id`(end-to-end 인과 체인). `correlation_id` 누락 시 `request_id`로 폴백(`auth.md §2.5`). `correlation_id`는 **관측 전용**(로그 계보·`db-schema §automation_run.correlation_id`)이며 분기·dedup·idempotency·캐시 키로 쓰지 않는다 — 따라서 per-request 폴백이 동작을 바꾸지 않는다. **web/브라우저 correlation은 opt-in**: aib-auth v0.11.0 브라우저 SDK는 correlation을 기본 미주입하고 `withTransaction()` 묶음에만 발급하므로, 평시 web 경로는 `correlation_id=request_id`로 수렴한다(raw WebSocket은 브라우저가 헤더 설정 불가라 항상 폴백 — SDK 정책과 무관).

- **동기 경계(기존·정본화)**: Tyk가 `X-Request-Id` 발급(keyless 라우트 포함 — 모든 프록시 요청에 발급) → Gateway가 `context.Context`에 보관 → 다운스트림 gRPC **metadata**로 전파(`auth.md §75` S2S 릴레이 · `flow-device-event §3.1` `caller`/`transaction_id`와 동거).
- **비동기 경계(신규)**: Redis 이벤트는 **envelope 금지**(§12.3 — 토픽=discriminator)라 **per-message `TraceContext trace` 필드**로 운반한다. **단 `event:automation:trigger_fired`·`event:notify:dispatch` 2개에만 부착**(저빈도, 인간이 디버깅하는 인과 체인 — "왜 이 룰이 새벽에?"·"알림이 왜 안 왔나"). **device 이벤트(attribute_changed·matter_event·availability·catalog…)는 미부착** — 고빈도·**물리 기원**(상류 요청 없음)이라 매 보고마다 ID 발급은 무가치하고, 반응 체인은 `rule_id`+`execution_history`(S4 `rule_name` 스냅샷)+`device_state_log`+ts로 재구성. 생산자가 자기 trace를 stamp, 소비자가 `correlation_id` 계승(+필요 시 child `request_id`).
- **루트 ID 생성(비-Tyk 기원 — 핵심 공백)**: 상류 세션이 없으면 `correlation_id = request_id`(자기 루트). ⓐ **Scheduler tick**: 발화마다 신규 root 생성→`trigger_fired.trace`. ⓑ **relay 주기 발행**(kma 등): 발행마다 신규 root. ⓒ **messenger 인바운드**: `correlation_id = chat/conversation id`(사용자 메시지 간 연속성), `request_id`=메시지당 신규 → `ChatRequest` gRPC metadata. ⓓ **presence 하트비트**: Tyk keyless도 `X-Request-Id` 발급되므로 그대로(세션 correlation 없어 폴백).
- **공유 logger ambient 컨텍스트(디버깅 가치의 실현부)**: ingress가 trace 컨텍스트를 확립하면 매 로그 라인이 이를 읽어 `trace.{request_id, correlation_id}`를 **수동 스레딩 0으로** 방출한다. 언어별 패턴 — **Go**=`context.Context` value + slog handler / **Python**=`contextvars` + structlog processor / **Node**=`AsyncLocalStorage` + pino mixin.
- **TraceContext 메시지**(구현 완료, `events.proto`): `message TraceContext { string request_id = 1; string correlation_id = 2; }` — `TriggerFiredEvent`·`NotificationEvent`에 `TraceContext trace` 필드 추가가 **실제 proto에 반영됨**(`packages/proto/events.proto` — D22 완료). gateway-code-review L1의 "context 키 미채움"(ambient 컨텍스트 실배선)은 코드 진행 상태에 따른다.

### 8.6 레이턴시 분석 규약 — span-lite duration 로깅 + dev/test 임시 분석 (OTel·상주 관측 스택 미도입)

> **결정(2026-06-18):** 분산 레이턴시 분석에 **OpenTelemetry/Jaeger/Tempo, 상주 로그집계 스택(Loki/ELK 등)은 운영에 도입하지 않는다.** OmniHub는 **단일 세대 단일 호스트 어플라이언스**라 전 서비스가 **같은 시스템 클럭**을 공유 → 서비스 간 타임스탬프가 **직접 비교 가능**(clock skew ≈ 0)하고, span 백엔드·상주 관측 스택은 홈 박스에 과중하다. 대신 **계측은 상시(로그 필드), 분석은 dev/test 때만 임시 도구로** 한다. OTel·상주 스택은 escalation 항목(아래).

**계측 (상시) = 경계 duration 로그**
- 처리 경계(Gateway 요청처리·다운스트림 gRPC 호출·Redis 쓰기·Agent LLM 호출 등)에서, §8.5 ambient 컨텍스트가 이미 방출하는 `trace.{request_id, correlation_id}` 로그 라인에 **`duration_ms`(소요)와 `hop`(경계명, 예 `gw→agent.chat`)** 필드를 더한다. 신규 인프라·신규 키 없음.
- **범위 = 저빈도 경계만**(§8.5 원칙 계승): chat·control·trigger_fired·notify_dispatch 등 인간이 디버깅하는 저빈도 경로에 한정. **device 고빈도 이벤트(attribute_changed·matter_event…)는 미부착**(폭증 회피, §8.5와 동일 경계).
- 로그 sink = **stdout JSON**(공유 logger) → 런타임 로그 드라이버/journald가 서비스별 파일로 누적(앱은 파일을 직접 쓰지 않음 — 12-factor). **상주 적재 파이프라인 없음.**

**분석 (dev/test 한정·임시) — 상주 인프라 0**
- **(권장·최경량) DuckDB가 로그 파일을 직접 질의**: `docker compose logs` 출력은 **순수 JSON이 아님**(줄마다 `서비스명 | ` 프리픽스·ANSI + 부팅 배너·스택트레이스 등 비-JSON 노이즈) → **정제 후** 질의한다.
    - **캡처(정제)**: `docker compose logs --no-color --no-log-prefix | grep '^{' > run.jsonl` — 프리픽스·색상 제거(`--no-log-prefix`/`--no-color`) + `^{` 라인만 통과(비-JSON 탈락). 서비스 구분은 JSON 내 `service` 필드로 보존(프리픽스 불요).
    - **질의**: `read_json('run.jsonl', format='newline_delimited', ignore_errors=true)` (잔여 비파싱 줄 스킵) + **기대 필드 필터**(`WHERE duration_ms IS NOT NULL` / `service IS NOT NULL`)로 "공유 logger 로그만" 스코핑. 예) 서비스/홉별 `quantile_cont(duration_ms,0.95) GROUP BY service,hop`, 단일 흐름은 `WHERE correlation_id='…' ORDER BY ts`(단일 클럭이라 hop 차감 정확).
    - **주의**: DuckDB는 "어느 줄이 우리 로그인지" 모름 → "로그만 질의"는 **① JSON 유효성(`grep '^{'`/`ignore_errors`) + ② 스키마 필드 필터** 두 스코핑으로 성립. **적재 파이프라인 불요 — 파일을 그 자리에서 읽음**. 기보유 DuckDB 재사용.
- **(시각 탐색 시) ephemeral Loki+Grafana**: **운영 compose와 분리된 debug profile**(`docker-compose.observability.yml` / `--profile debug`)로 Loki(single-binary)+Grafana(+Loki docker driver, shipper 컨테이너 불요)를 **띄웠다 내린다**. LogQL `quantile_over_time(duration_ms) by (hop)`·`correlation_id` 필터. ⚠️ `correlation_id`는 고카디널리티라 **Loki 라벨 금지**(본문 필드 필터). 분석 종료 시 `compose down` → **운영 풋프린트 0**.

**한계·경계**
- ① 경계마다 **수동 계측**(서비스 ~6개라 감당 가능) ② **자동 워터폴 UI 없음**(DuckDB 질의 / 임시 Grafana) ③ sub-operation 세분은 로그 포인트 추가 필요.
- **escalation → OTel·상주 스택**: ⓐ 다수 라이브러리 **자동 계측**, ⓑ sub-operation **span tree**, ⓒ **상시 운영 대시보드/알림**, ⓓ **다중 호스트**로 확장(시계 조율 필요) 시에만 OTel(+OTLP)·상주 Loki/Prometheus를 별도 주제로 도입한다. 현재는 불요.
- **상태**: 계측 규약 신설(본 §8.6). 코드는 X5 ambient 로깅의 연장으로 **후속**(경계별 `duration_ms`/`hop` 방출 추가) — 현 시점 미구현. 분석 도구(DuckDB 질의·debug-profile Grafana)는 dev 편의로 상시 코드에 포함하지 않음.

---

## 9. gRPC 주소 요약 (TCP `service-name:port`)

전 서비스는 컨테이너로 실행되며, 통신은 **TCP `service-name:port`**(컨테이너 네트워크 DNS)로 단일화한다. UDS는 사용하지 않는다 — 컨테이너 netns 분리로 소켓 파일 공유가 불가하고, 접근 격리는 **네트워크 세그멘테이션(`core-net`/`ext-net`)**이 담당한다(파일권한 격리 대체).

| 서비스 | 주소 (TCP) |
|---|---|
| GatewayService | `gateway:50051` |
| AgentService | `agent:50052` |
| MatterService | `matter:50053` |
| ExtToolsService | `ext-tools:50054` |
| RelayService | `relay:50055` (확장 데이터 평면 — `extension-lifecycle.md §5·§7.3`) |
| SupervisorService | `supervisor:50056` (확장 제어 평면 — Gateway 단독 호출·네트워크 격리 단독(토큰 없음)·웹 미노출, `extension-lifecycle.md §8.4`, `packages/proto/supervisor.proto`) |
| Redis (제어망) | `omnihub-redis:6379` (`REDIS_ADDR`/`REDIS_URL`) |

### 9.1 gRPC 트랜스포트 (TCP 단일 모델)

서버(bind)와 클라이언트(dial)가 **동일 환경변수를 공유**한다. 값 형식은 `host:port`(컨테이너 DNS service-name).

| 환경변수 | bind 주체 | dial 주체 | 기본값 |
|---|---|---|---|
| `OMNIHUB_GATEWAY_GRPC` | Gateway | Agent | `gateway:50051` |
| `OMNIHUB_AGENT_GRPC` | Agent | Gateway, Scheduler | `agent:50052` |
| `OMNIHUB_MATTER_GRPC` | Matter | Gateway, Agent | `matter:50053` |
| `OMNIHUB_EXT_TOOLS_GRPC` | Ext-Tools | Agent | `ext-tools:50054` |
| `OMNIHUB_SUPERVISOR_GRPC` | Supervisor | Gateway | `supervisor:50056` |

- **Scheduler는 gRPC 서버를 노출하지 않는다**(이벤트 발행 전용 — `extension-contract.md §3.2`). dial 주체로만 등장.
- **Supervisor는 Gateway만 dial**(네트워크 격리 단독·토큰 없음, option 2)하고 **웹·확장 미노출**(특권 격리, `extension-lifecycle.md §3·§8.4`). relay 와 별개 서비스(콜드패스 제어 vs 핫패스 데이터).
- **확장**의 자기 도구 gRPC는 Supervisor 할당 포트(`OMNIHUB_LISTEN_PORT`)에 TCP 바인딩하고 `sys:services`의 `sockets.grpc="{name}:{port}"`로 광고 — `extension-lifecycle.md §7.3`, `extension-contract.md §8.3`.
- **예외(UDS 유지)**: 동적 Ext-Tool 소켓(`make_ext_tool`, manifest 주도)은 ext-tools 프로세스 내부 잡-프록시 경로로 UDS 유지(후속 과제) — 서비스 간 gRPC가 아님.

---

## 10. 사용 예시 — 채팅 스트리밍 (D2 플로우 1)

```
① Gateway → agent:50052: AgentService.Chat(ChatRequest)

   ChatRequest {
     message    = "거실 불 꺼줘"
     user       = User { id: "user-01", name: "아빠", scopes: ["omnihub:resident"] }
     session_id = "sess-xyz"
   }

② Agent → Gateway: Server Streaming 토큰 릴레이
   ChatStreamResponse { req_id="req-123", token="거실등을" }
   ChatStreamResponse { req_id="req-123", token=" 오프합니다." }

③ Agent → matter:50053: MatterService.InvokeCommand(...)
   InvokeCommandRequest { node_id="node-0001", ep=1, cl=6, command="off" }
   InvokeCommandResponse { ok=true }

④ Agent → Gateway: 스트리밍 완료
   ChatStreamResponse { req_id="req-123", done=true }
```

---

## 11. 의사결정 기록

| # | 항목 | 결정 | 이유 |
|---|---|---|---|
| 1 | 통신 하이브리드 개편 | Redis(TCP) + gRPC(TCP `service-name:port`) | 비동기 상태 복잡도 제거 · 전면 컨테이너화로 UDS 폐기(네트워크 세그멘테이션이 격리 담당) |
| 2 | 채팅 스트리밍 | gRPC Server Streaming | req_id 맵 메모리 누수 구조적 제거 |
| 3 | Redis 공유 상태 | Redis Hash 캐시 연동 | 자가 치유(Self-Healing) 용이성 |
| 4 | Pub/Sub Envelope 제거 | 토픽명 Discriminator 활용 | 이중 직렬화 오버헤드 제거 |
| 5 | ExtToolsService | 단일 CallTool RPC 추상화 | 어댑터 동적 등록은 manifest로, proto는 단일 진입점 유지 |
