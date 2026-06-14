# IPC 계약 명세 (Protobuf & gRPC & Redis Pub/Sub)

> 아키텍처: Redis UDS (비동기 이벤트/공유 캐시) + gRPC over UDS (동기식 RPC)  
> 관련 문서: [extension-contract.md](extension-contract.md), [db-schema.md](db-schema.md)

---

## 1. 설계 원칙

1. **gRPC 네이티브 서비스 구현**: 모든 동기 요청-응답은 gRPC 서비스 인터페이스와 Unix Domain Socket(UDS)을 연동하여 타입 안정성을 보장한다.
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

소켓 경로: `/var/run/omnihub/matter-grpc.sock`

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

message CommissionRequest  { string pairing_code = 1; }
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

소켓 경로: `/var/run/omnihub/agent-grpc.sock`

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
```

---

## 6. Gateway 서비스 규격 (`gateway.proto`)

소켓 경로: `/var/run/omnihub/gateway-grpc.sock`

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

소켓 경로: `/var/run/omnihub/ext-tools-grpc.sock`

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
| `omnihub:event:notify:dispatch` | `NotificationEvent` | Agent |
| `omnihub:event:automation:rules_updated` | `RulesUpdatedEvent` | Agent |
| `omnihub:event:automation:trigger_fired` | `TriggerFiredEvent` | Scheduler |
| `omnihub:event:ext:kma:current_updated` | `WeatherCurrentEvent` | kma 확장 (relay 경유) |
| `omnihub:event:ext:kma:forecast_updated` | `WeatherForecast` | kma 확장 (relay 경유) |
| `omnihub:event:sys:service_manifest` | 서비스명 문자열 | 코어=자기 발행 · 확장=relay(register 시) |
| `omnihub:event:sys:service_down` | 서비스명 문자열 | 코어=자기(graceful) · Tier2 확장=Supervisor(stop/reconcile) · Tier1 확장=relay(`deregister`, best-effort) — 크래시 backstop=health TTL(§8.3) |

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
  bool   success = 1;
  string node_id = 2;
  string reason  = 3;
}

// omnihub:event:home:profile_updated
// → omnihub.gateway.HomeProfileResponse를 직렬화하여 발행

// omnihub:event:notify:dispatch
message NotificationEvent {
  string target_user_id = 1;
  string message        = 2;
  string severity       = 3;  // "normal" | "critical" — Messenger 라우팅 등급
                              // normal: 재실 보류·quiet hours 존중 / critical: 전 채널 강제 방송
                              // (integration-messengers.md §6.2)
}

// omnihub:event:automation:rules_updated
message RulesUpdatedEvent {
  repeated omnihub.agent.ScheduledRule rules = 1;
}

// omnihub:event:automation:trigger_fired
message TriggerFiredEvent {
  string rule_id      = 1;
  string triggered_by = 2;  // "cron" | "datetime" | "rrule"
  string expression   = 3;  // cron 표현식 (cron 타입)
  string at           = 4;  // 단발성 실행 일시 (datetime 타입)
  string fired_at     = 5;  // 실제 발화 일시 ISO 8601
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
| `omnihub:sys:health:{service}` | 타임스탬프 문자열, **EX 15초** | **코어**(gateway·agent·matter·scheduler·ext-tools): 각자 5초 간격 SET, graceful 종료 시 DEL. **확장**(D20, Redis 미접근): **relay가 `register` 시 `omnihub:sys:health:{name}` SET**(등록=생존, self-heal 경합 차단), 이후 `relay.heartbeat()` 5초 간격 호출로 갱신(키는 토큰 신원에서 도출) | Agent(의존 게이팅), Gateway(집계) |

- **TTL 만료 = 사망**(하드 크래시 SIGKILL 포함). **graceful DEL = 즉시 신호**(TTL 백스톱).
- 대상: gateway·agent·matter·scheduler·ext-tools·확장. **확장은 self-SET 불가** → relay가 대행(키 권위=relay, `extension-lifecycle.md §5`). 코어(ext-tools 포함)는 self-SET. relay heartbeat 유실(확장 다운/연결 끊김) 시 TTL 만료로 사망 판정. 외부 auth-server·Redis 자체는 별도 판단.
- **Agent 게이팅**(B): matter↓→`control_device` 도구 제외+프롬프트 안내, scheduler↓→`create_*_rule`·`update_automation_rule`의 시간형 트리거 등록·수정에 경고. 인메모리 맵을 백그라운드 폴링으로 갱신(매 LLM 요청 Redis 조회 금지).
- **Gateway 집계**: `GET /api/health/services` — **사람 표시용**(거주자 상태판) liveness 집계. **기계 게이팅 소비자 없음**(Agent는 위 B처럼 `sys:health`를 직접 폴링; HTTP API 경유 아님). **열거 출처 = 고정 코어목록(agent·matter·scheduler) ∪ `HKEYS sys:services`**(집합 dedup) — gateway·agent는 `sys:services` 미등록(extension-contract 엣지·허브 미등록 규칙)이라 코어목록으로 보강 필수. 각 `sys:health:{name}`에 pipelined `EXISTS`, Gateway 자신은 응답 가능=`up`(self). **반환 = per-service 이진맵 + `overall` 롤업**(**필수 3종**(agent·matter·scheduler) 누락=`down` / 그 외 누락(ext-tools·확장)=`degraded` / 전부 생존=`healthy`). 롤업의 "코어"는 **criticality 필수 3종**을 가리킨다 — ext-tools는 아키텍처상 코어(Redis 직접)지만 보조 기능(webhook·검색)이라 누락 시 `degraded`(홈 제어 코어 루프는 생존, D23-5 E6). per-service degraded는 신호원(heartbeat 이진)·소비자 모두 없어 불채택.

---

## 9. gRPC 소켓 경로 요약

| 서비스 | 소켓 경로 |
|---|---|
| GatewayService | `/var/run/omnihub/gateway-grpc.sock` |
| AgentService | `/var/run/omnihub/agent-grpc.sock` |
| MatterService | `/var/run/omnihub/matter-grpc.sock` |
| ExtToolsService | `/var/run/omnihub/ext-tools-grpc.sock` |
| Redis (제어망) | `/var/run/omnihub/redis.sock` |

### 9.1 gRPC 트랜스포트 전환 (UDS / TCP)

운영 기본은 UDS이나, 개발환경 편의를 위해 엔드포인트별 환경변수로 루프백 TCP를 선택할 수 있다(CLAUDE.md IPC 예외 규약). 서버(bind)와 클라이언트(dial)가 **동일 변수를 공유**한다.

| 환경변수 | bind 주체 | dial 주체 | 미설정 기본값 |
|---|---|---|---|
| `OMNIHUB_GATEWAY_GRPC` | Gateway | Agent | `unix:<runtime>/gateway-grpc.sock` |
| `OMNIHUB_AGENT_GRPC` | Agent | Gateway, Scheduler | `unix:<runtime>/agent-grpc.sock` |
| `OMNIHUB_MATTER_GRPC` | Matter | Gateway, Agent | `unix:<runtime>/matter-grpc.sock` |

- 값 형식: `unix:/abs/path` → UDS, `host:port` → TCP (예: `127.0.0.1:50551`).
- 미설정 시 기존 UDS 소켓 경로를 그대로 사용하여 운영 동작을 보존한다.
- chmod 0770·잔존 소켓 정리 등 UDS 전용 처리는 UDS 모드에서만 수행한다.
- 동적 Ext-Tool 소켓(`make_ext_tool`, manifest 주도)은 본 전환 대상이 아니며 UDS 유지 (후속 과제).

---

## 10. 사용 예시 — 채팅 스트리밍 (D2 플로우 1)

```
① Gateway → agent-grpc.sock: AgentService.Chat(ChatRequest)

   ChatRequest {
     message    = "거실 불 꺼줘"
     user       = User { id: "user-01", name: "아빠", scopes: ["omnihub:resident"] }
     session_id = "sess-xyz"
   }

② Agent → Gateway: Server Streaming 토큰 릴레이
   ChatStreamResponse { req_id="req-123", token="거실등을" }
   ChatStreamResponse { req_id="req-123", token=" 오프합니다." }

③ Agent → matter-grpc.sock: MatterService.InvokeCommand(...)
   InvokeCommandRequest { node_id="node-0001", ep=1, cl=6, command="off" }
   InvokeCommandResponse { ok=true }

④ Agent → Gateway: 스트리밍 완료
   ChatStreamResponse { req_id="req-123", done=true }
```

---

## 11. 의사결정 기록

| # | 항목 | 결정 | 이유 |
|---|---|---|---|
| 1 | 통신 하이브리드 개편 | Redis UDS + gRPC over UDS | 비동기 상태 복잡도 제거 |
| 2 | 채팅 스트리밍 | gRPC Server Streaming | req_id 맵 메모리 누수 구조적 제거 |
| 3 | Redis 공유 상태 | Redis Hash 캐시 연동 | 자가 치유(Self-Healing) 용이성 |
| 4 | Pub/Sub Envelope 제거 | 토픽명 Discriminator 활용 | 이중 직렬화 오버헤드 제거 |
| 5 | ExtToolsService | 단일 CallTool RPC 추상화 | 어댑터 동적 등록은 manifest로, proto는 단일 진입점 유지 |
