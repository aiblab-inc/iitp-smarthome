---
title: "OmniHub 인터페이스·데이터 설계서"
doc_no: OMNI-DE02
---

## 1. 개요

### 1.1 목적

본 문서는 OmniHub를 구성하는 서비스 사이의 **인터페이스**(외부 API, 내부 RPC, 이벤트, 확장 계약)와 **데이터**(저장소 소유권, 스키마, 보존·복구 정책)를 기술한다. 시스템 설계서(OMNI-DE01)의 구성을 전제로 하며, 서비스 간 계약을 구현자가 문서만으로 확인할 수 있게 하는 것을 목표로 한다.

### 1.2 범위

- 구현·검증이 끝난 인터페이스와 스키마만 기술한다.
- 모바일 앱 클라이언트와 메신저 토큰 동적 프로비저닝은 구현 현황 보고서(OMNI-RP01)의 잔여 과제로 다루며 본 문서에서 제외한다. 평면도 작도 템플릿과 기기 아이콘 세트도 같다.
- 와이어 포맷의 정본은 저장소의 `packages/proto/*.proto`(gRPC)와 `design/redis-keys.md`(Redis 키)이며, 본 문서는 심사용으로 요약한 것이다.

### 1.3 인터페이스 방식 요약

| 구분 | 방식 | 주 용도 | 정본 |
|---|---|---|---|
| 클라이언트 ↔ 시스템 | REST(HTTPS), WebSocket(WSS) | 화면 조회·조작, 대화 스트리밍, 기기 상태 푸시 | Gateway 라우트 |
| 서비스 ↔ 서비스(동기) | gRPC over TCP | 대화, 기기 제어, 규칙 관리, 확장 제어 | `packages/proto` |
| 서비스 ↔ 서비스(비동기) | Redis Pub/Sub, Stream, Hash | 상태 변경 전파, 알림, 공유 캐시 | `design/redis-keys.md` |
| 시스템 ↔ 외부 | HTTP(S) | LLM 추론, 인증 플랫폼, 메신저, 지오코딩, 기상 | 각 외부 서비스 규격 |
| 시스템 ↔ 확장 | relay gRPC(쓰기), 공통 도구 gRPC(호출) | 외부 도메인 연동 | manifest 계약 |

### 1.4 인터페이스 맵

```mermaid
graph LR
  CLI["웹 · 월패드"]
  MSGR["Telegram / Discord"]
  EXT["확장 (KMA 등)"]
  GW["Gateway"]
  AG["Agent"]
  MAT["Matter Hub"]
  SUP["Supervisor"]
  MSG["Messenger"]
  SCH["Scheduler"]
  RLY["relay"]
  LLM["LM Studio"]
  CLI -->|REST · WebSocket| GW
  MSGR -->|S2S HTTP| MSG
  GW -->|gRPC| AG
  GW -->|gRPC| MAT
  GW -->|gRPC| SUP
  AG -->|gRPC| MAT
  MSG -->|gRPC| AG
  SCH -->|gRPC| AG
  AG -->|HTTP| LLM
  EXT -->|gRPC| RLY
```

*그림 1. 서비스 간 동기 호출 맵*

화살표는 호출 방향이다. 클라이언트와 메신저 외부 서비스의 요청은 Gateway 또는 Messenger로만 들어온다.

```mermaid
graph LR
  P1["Matter Hub"] -->|기기 이벤트| R[("Redis")]
  P2["Scheduler"] -->|트리거 발화| R
  P3["Agent"] -->|규칙 변경 · 알림| R
  P4["Gateway"] -->|프로필 · 재실 · 접속| R
  P5["relay"] -->|확장 상태 · 이벤트| R
  R -->|기기 · 트리거 · 프로필 · 확장| C1["Agent"]
  R -->|기기 · 확장 · 알림| C2["Gateway"]
  R -->|알림 · 접속| C3["Messenger"]
  R -->|규칙 · 세대 변경| C4["Scheduler"]
```

*그림 2. Redis를 통한 비동기 이벤트 흐름*

Redis는 서비스 사이의 직접 호출을 대신하는 신호 전달과 공유 캐시 계층이다. 구체적인 채널과 키는 4장에서 기술한다.

---

## 2. 외부 인터페이스

### 2.1 인증·인가 규약

모든 외부 요청은 Tyk API Gateway를 거친다. Tyk는 RS256 JWT 서명을 검증하고, 외부에서 들어온 `X-User-*`, `X-Request-Id` 헤더를 제거한 뒤 신뢰 헤더를 주입한다. Gateway는 이 헤더만 신뢰한다.

| 항목 | 내용 |
|---|---|
| 주입 헤더 | `X-User-Id`, `X-User-Username`, `X-User-Role`, `X-User-Email`, `X-User-Scopes`, `X-Request-Id` |
| 인가 scope | `omnihub:resident`(거주자 기본), `omnihub:critical`(고위험 승격). 관리 화면용 `admin:*` |
| 고위험(critical) 동작 | 기기 삭제, 공간 삭제, 게스트 출입 PIN 발급·회수, 확장 카탈로그 추가·제거 |
| 인증 없이 열린 경로(keyless) | `/ws`(연결 후 in-band 인증), `/api/setup/status`, `/api/presence/heartbeat`(기기 토큰 검증) |
| 추적 ID | `X-Request-Id`는 Tyk가 요청마다 발급. `X-Correlation-Id`는 있으면 전달하고 없으면 request ID로 대체한다. 두 값을 gRPC 메타데이터로 하위 서비스에 전달한다 |

### 2.2 REST API

기본 경로는 `/api/*`이며 JSON을 사용한다. 권한 열의 "거주자"는 `omnihub:resident`, "critical"은 `omnihub:critical`이다.

**세대 설정·부트스트랩**

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| GET | `/api/setup/status` | 없음(keyless) | 최초 설정 상태(관리자·주소·공간 유무) 조회 |
| GET | `/api/household` | 거주자 | 세대 정보 조회 |
| PUT | `/api/household` | 거주자 | 세대명·주소·타임존·언어 저장. 주소가 바뀌면 서버가 좌표를 지오코딩으로 파생한다(클라이언트 입력 불가) |

**공간·기기**

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| GET | `/api/spaces` | 거주자 | 공간 목록 |
| POST | `/api/spaces` | 거주자 | 공간 추가(이름만 받고 서버가 ID 생성) |
| PUT | `/api/spaces/{space_id}` | 거주자 | 공간 이름 변경 |
| DELETE | `/api/spaces/{space_id}` | critical | 공간 삭제. 배정된 기기가 있으면 409로 거부한다 |
| GET·PUT·DELETE | `/api/floorplan` | 거주자 | 세대 평면도(벽, 문, 방 영역의 JSON 문서) 조회·저장·삭제. 저장하면 변경 신호를 보낸다 |
| GET | `/api/placements` | 거주자 | 전체 기기 핀 좌표. 평면도와 분리해 핀만 갱신할 수 있게 한다 |
| PUT·DELETE | `/api/devices/{node_id}/placement` | 거주자 | 기기 핀 좌표 지정·제거. 기기의 공간은 바꾸지 않는다 |
| GET | `/api/devices` | 거주자 | 기기 목록(할당·미할당 포함) |
| POST | `/api/devices/control` | 거주자 | 기기 수동 제어. Agent를 거치지 않고 Matter Hub를 직접 호출한다 |
| POST | `/api/devices/commission` | 거주자 | 신규 기기 커미셔닝 시작(202 응답, `commission_id` 반환) |
| GET | `/api/devices/commission/{commission_id}` | 거주자 | 커미셔닝 진행 상태(`pending`/`ready`/`failed`) |
| PUT | `/api/devices/{node_id}/{ep}` | 거주자 | 기기 이름·공간 부분 갱신 |
| DELETE | `/api/devices/{node_id}` | critical | 기기 삭제 |
| POST | `/api/devices/{node_id}/guest-access` | critical | 도어락 게스트 임시 PIN 발급 |
| DELETE | `/api/devices/{node_id}/guest-access/{user_index}` | critical | 게스트 출입 회수 |

**자동화·대화**

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| GET | `/api/automation/rules` | 거주자 | 규칙 목록 |
| POST | `/api/automation/rules` | 거주자 | 규칙 생성(제어·직접 제어·알림 3종) |
| PUT | `/api/automation/rules/{rule_id}` | 거주자 | 규칙 편집 |
| PATCH | `/api/automation/rules/{rule_id}` | 거주자 | 활성/비활성 토글 |
| DELETE | `/api/automation/rules/{rule_id}` | 거주자 | 규칙 삭제 |
| GET | `/api/automation/suggestions` | 거주자 | 대기 중인 자동화 제안 |
| POST | `/api/automation/suggestions/{id}/approve` | 거주자 | 제안 승인(규칙 생성) |
| POST | `/api/automation/suggestions/{id}/reject` | 거주자 | 제안 거절 |
| GET | `/api/chat/sessions` | 거주자 | 본인 대화 세션 목록 |
| GET | `/api/chat/history?session_id=` | 거주자 | 본인 세션의 메시지 이력 |

**구성원·월패드**

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| GET | `/api/member-profiles` | `admin:*` | 전체 세대원 프로필 |
| GET·PUT | `/api/member-profiles/{user_id}` | `admin:*` 또는 본인 | 프로필 조회·편집 |
| GET | `/api/wallpad/members` | 거주자 | 월패드 이름 선택 목록(ID·이름만 노출) |
| POST | `/api/wallpad/chat-auth` | 거주자 | PIN 위임 인증으로 사용자 세션 승급 |
| GET | `/api/wallpad/bootstrap-token` | 네트워크 게이트 | 월패드 기기 토큰 발급 |

**확장·운영·재실**

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| GET | `/api/extensions` | 거주자 | 확장 목록과 생명주기 상태 |
| POST | `/api/extensions` | critical | 카탈로그 엔트리 추가 |
| GET | `/api/extensions/{name}` | 거주자 | 확장 상세·설정값 |
| PUT | `/api/extensions/{name}/config` | 거주자 | 확장 환경 변수 입력·회전 |
| POST | `/api/extensions/{name}/enable` | 거주자 | 확장 활성화 |
| POST | `/api/extensions/{name}/disable` | 거주자 | 확장 비활성화 |
| DELETE | `/api/extensions/{name}` | critical | 확장 제거 |
| GET | `/api/extensions/{name}/ui` | 거주자 | 확장 전용 화면의 선언 + 슬롯 데이터 |
| GET | `/api/health/services` | 거주자 | 서비스 생존 상태 집계 |
| GET | `/api/admin/system/containers` | `admin:*` | 컨테이너 재시작 횟수·crash-loop 표시 |
| POST | `/api/presence/device/register` | 거주자 | 재실 기기 토큰 발급 |
| POST | `/api/presence/heartbeat` | 기기 토큰 | 재실 보고(모바일 앱 연동은 잔여 과제) |

**오류 처리 원칙.** 하위 서비스 장애를 날 오류로 노출하지 않는다. 결정론적 경로(기기 수동 제어 등)는 하위 호출이 실패하면 즉시 정제된 오류(예: Matter Hub 정지 시 503)를 반환한다. 단일 커미셔닝만 동시에 허용하며 진행 중 재요청은 409로 응답한다.

### 2.3 WebSocket

단일 엔드포인트 `/ws`로 대화 스트리밍과 실시간 푸시를 함께 처리한다.

**연결 절차**
1. 클라이언트가 인증 서버에서 일회용 토큰(OTT)을 발급받는다(월패드 기기 세션은 client 토큰을 사용).
2. `wss://…/ws`로 연결한다. URL에는 토큰을 싣지 않는다.
3. 연결 직후 첫 메시지로 `{"type":"auth","token":"…"}`를 보낸다. 5초 안에 인증하지 않으면 연결을 닫는다.
4. Gateway가 토큰을 검증해 세션(사용자, scope)을 바인딩한다. OTT는 한 번 쓰면 소멸한다.
5. 약 15분마다 새 토큰을 같은 방식으로 재전송해 재인증한다(월패드는 이 경로로 PIN 인증 후 사용자 세션으로 승급).

**메시지 유형**

| 방향 | 유형 | 설명 |
|---|---|---|
| 클라이언트 → 서버 | `auth` | 세션 인증·재인증 |
| 클라이언트 → 서버 | `chat` | 대화 요청. Agent의 `Chat` RPC로 중계한다 |
| 서버 → 클라이언트 | 대화 토큰 / 완료 / 오류 | LLM 응답을 토큰 단위로 스트리밍. 완료 프레임에 인라인 카드 정보(대상 기기, 자동화 제안)를 담는다 |
| 서버 → 클라이언트 | `device_state` | 기기 속성 변경 |
| 서버 → 클라이언트 | `device_registry_changed` | 기기 등록·삭제 변경 |
| 서버 → 클라이언트 | `floorplan_changed` | 평면도 또는 기기 핀 변경 신호. 범위(`geometry`, `placement`)에 따라 클라이언트가 필요한 데이터만 다시 조회한다 |
| 서버 → 클라이언트 | `commissioning_result` | 커미셔닝 결과 |
| 서버 → 클라이언트 | `automation_rules_changed` | 자동화 규칙 변경 신호 |
| 서버 → 클라이언트 | `extensions_changed`, `ext_state_changed` | 확장 상태·데이터 변경 신호(화면이 다시 조회) |
| 서버 → 클라이언트 | `notify` | 알림 토스트 |

**동시성·수명 규약**
- 연결당 쓰기 goroutine을 하나로 직렬화하고, 대화 토큰과 푸시를 같은 송신 채널로 보낸다.
- 같은 연결에서 새 대화 메시지가 오면 직전 진행 턴을 취소한다. 연결이 끊기면 Agent 스트림과 LLM 추론을 함께 중단한다.
- 송신 버퍼가 가득 차는 느린 클라이언트는 연결을 종료한다(다른 연결을 막지 않는다).
- 끊긴 연결의 부분 응답은 재개하지 않는다. 클라이언트가 재연결해 다시 질의한다.

### 2.4 외부 시스템 연동

| 대상 | 방식 | 용도 |
|---|---|---|
| LM Studio | OpenAI 호환 HTTP(`:1234/v1`) | LLM 추론. Agent의 드라이버만 호출한다 |
| aib-auth | S2S HTTP, JWKS | 사용자 인증, 일회용 토큰 검증, 프로필 조회·갱신 |
| Telegram / Discord | 봇 API (Messenger 경유) | 원격 대화, 알림 전달 |
| Kakao 지도 API | HTTPS | 주소에서 좌표 파생 |
| 기상청 API | HTTPS (KMA 확장 경유) | 날씨 상태 공급 |

---

## 3. 내부 인터페이스 (gRPC)

### 3.1 서비스 구성

모든 gRPC는 컨테이너 네트워크 안의 TCP `service-name:port`로 호출한다. 정의 파일은 `packages/proto`에 있다.

| 서비스 | 주소 | RPC 수 | 주 호출자 |
|---|---|---|---|
| AgentService | `agent:50052` | 13 | Gateway, Scheduler, Messenger |
| GatewayService | `gateway:50051` | 2 | Agent |
| MatterService | `matter:50053` | 9 | Agent, Gateway |
| ExtToolsService | `ext-tools:50054` | 1 | Agent |
| RelayService | `relay:50055` | 3 | 확장 |
| SupervisorService | (코어망) | 7 | Gateway |

### 3.2 RPC 목록

**AgentService** — 대화, 자동화, 이력

| RPC | 유형 | 설명 |
|---|---|---|
| `Chat` | Server Streaming | 대화. 전체 deadline 60초. 응답은 토큰, 완료, 오류 중 하나 |
| `GetScheduledRules` | Unary | Scheduler가 기동 시 시간형 규칙을 일괄 동기화 |
| `ListAutomationRules`, `CreateAutomationRule`, `UpdateAutomationRule`, `ToggleAutomationRule`, `DeleteAutomationRule` | Unary | 규칙 CRUD(Gateway REST의 프록시) |
| `GetPendingSuggestions`, `ApproveSuggestion`, `RejectSuggestion` | Unary | 자동화 제안 처리 |
| `ListChatSessions`, `GetChatHistory` | Unary | 대화 이력 조회(읽기 전용, 본인 것만) |
| `RecordDeadLetter` | Unary | 전달 불가 critical 알림을 감사 기록(Messenger가 호출) |

**MatterService** — 기기

| RPC | 설명 |
|---|---|
| `Commission` | 신규 기기 커미셔닝(60초 제한) |
| `InvokeCommand` | 기기 명령 실행 |
| `WriteAttribute` | 속성 쓰기(설정 온도, 팬 모드 등) |
| `GetNodeState`, `GetNodes` | 기기 상태·목록 조회 |
| `RemoveNode` | 기기 제거 |
| `OpenCommissioningWindow` | 다른 플랫폼과 기기를 공유하기 위한 Multi-Admin 창 개방 |
| `GrantGuestAccess`, `RevokeGuestAccess` | 도어락 게스트 임시 출입 발급·회수 |

**그 밖의 서비스**

| 서비스 | RPC | 설명 |
|---|---|---|
| GatewayService | `GetHomeProfile` | 전체 공간·기기 등록 정보(Agent 기동 시 동기화) |
| GatewayService | `AssignDevice` | 미할당 기기에 이름·공간 할당 |
| ExtToolsService | `CallTool` | 도구 호출. 확장이 구현하는 공통 인터페이스이기도 하다 |
| RelayService | `PublishState`, `EmitEvent`, `Heartbeat` | 확장의 상태 갱신, 이벤트 발행, 생존 신호 |
| SupervisorService | `AddCatalogEntry`, `Provision`, `Enable`, `Disable`, `Remove`, `GetConfig` | 확장 생명주기 제어 |
| SupervisorService | `GetContainerStatus` | 전 컨테이너 재시작·실패 상태(읽기 전용) |

### 3.3 공통 규약

- **사용자 신원 전달**: 모든 요청은 `User{id, name, scopes}`를 함께 전달하고, 도구 인가는 scope로 판단한다. 대화 이력 RPC는 Gateway가 토큰의 사용자 ID를 주입하므로 본인 이력만 조회된다.
- **재시도**: gRPC 클라이언트에 서비스 설정(`serviceConfig`)의 재시도 정책과 연결 재생성 헬퍼를 둔다. 서비스 재기동 중 `UNAVAILABLE`이 나도 호출자가 투명하게 복구한다.
- **타임아웃**: 대화는 스트림 전체 60초, 커미셔닝은 60초이며 그 밖의 호출은 호출별 deadline을 둔다.
- **추적**: `x-request-id`, `x-correlation-id`를 gRPC 메타데이터로 전파한다.
- **확장 호출 경계**: 확장이 구현하는 인터페이스는 공통 도구 proto의 `CallTool` 하나다. 확장은 서비스별 `.proto`를 만들지 않는다.

---

## 4. 이벤트 인터페이스 (Redis)

### 4.1 키 명명 규칙

```text
omnihub:{kind}:{domain}:{detail}
```

`kind`는 운영 정책으로 구분하는 일곱 종류다.

| kind | 용도 | TTL | 비고 |
|---|---|---|---|
| `state` | 현재값(권위 있는 캐시) | 금지 | 정본은 DB. 유실 시 재구축 |
| `event` | 신호 전파(Pub/Sub) | 해당 없음 | 그 순간만 의미가 있다 |
| `stream` | 내구 전달(consumer group) | 금지(길이 상한) | critical 알림 |
| `cache` | 재계산 가능한 파생 | 필수 | |
| `lock` | 조정·임대 | 필수 | |
| `audit` | 감사 | 금지 | 정본은 DB sink |
| `sys` | 서비스 등록·생존·확장 상태 | health만 | |

`domain`은 의미 영역(`home`, `device`, `automation`, `notify`, `request`, `ext:{name}`, `sys`)이다. 열거가 필요한 키는 `SCAN` 대신 해시 필드 목록(`HKEYS`)이나 인덱스 Set으로 읽는다.

### 4.2 이벤트 채널

| 채널 | 발행 | 구독 | 용도 |
|---|---|---|---|
| `event:device:attribute_changed` | Matter Hub | Agent, Gateway | 기기 속성 변경 |
| `event:device:availability` | Matter Hub | Agent | 가용상태(`online`/`offline`/`sleeping`) |
| `event:device:matter_event` | Matter Hub | Agent | Matter 프로토콜 이벤트(트리거 평가·이력 적재) |
| `event:device:queued_result` | Matter Hub | Agent | 저전력 기기 큐잉 명령의 실패 통지 |
| `event:device:commissioning_result` | Matter Hub | Gateway | 커미셔닝 결과(WebSocket으로 푸시) |
| `event:device:node_removed` | Matter Hub | Gateway | 기기 삭제 후 정리 |
| `event:automation:trigger_fired` | Scheduler | Agent | 시간형 트리거 발화 |
| `event:automation:rules_updated` | Agent | Scheduler | 스케줄 재로드 |
| `event:home:profile_updated` | Gateway | Agent | 프로필·기기 등록 변경 |
| `event:home:household_updated` | Gateway | Scheduler | 타임존·주소 변경 |
| `event:home:presence_updated` | Gateway | Agent | 재실 전환 |
| `event:home:ws_active_changed` | Gateway | Messenger | 사용자의 대시보드 접속 전환 |
| `event:notify:dispatch` | Agent | Messenger, Gateway | 일반 알림 |
| `stream:notify:dispatch` | Agent | Messenger, Gateway | critical 알림(내구 전달) |
| `event:ext:{name}:{type}` | relay | Agent, Gateway | 확장 이벤트·상태 갱신 신호 |
| `event:sys:service_manifest`, `event:sys:service_down` | 각 서비스, Supervisor | Agent | 서비스 등록·종료 |
| `event:sys:extensions_changed` | Supervisor | Gateway | 확장 생명주기 변경 |

### 4.3 공유 상태 키

| 키 | 구조 | 소유(쓰기) | 내용 |
|---|---|---|---|
| `state:home:spaces` | Hash {공간 ID → 이름} | Gateway | 공간 목록 |
| `state:home:household` | Hash {필드 → 값} | Gateway | 주소, 타임존, 좌표 |
| `state:home:profiles` | Hash {사용자 ID → JSON} | Gateway | 인증 플랫폼 프로필의 미러 |
| `state:home:messenger_routing` | Hash | Gateway | 메신저 계정 매핑(민감정보 제외 투영) |
| `state:home:presence` | Hash {사용자 ID → JSON} | Gateway | 재실 추정값 |
| `state:home:ws_active:{user_id}` | String, TTL 약 30초 | Gateway | 대시보드 접속 중 여부 |
| `state:device:reg` | Hash {노드:엔드포인트 → 이름·공간} | Gateway | 기기 등록 |
| `state:device:attr:{node}:{ep}` | Hash + 인덱스 Set | Matter Hub | 실시간 클러스터 속성 |
| `state:device:unassigned` | Hash | Matter Hub | 미할당 기기 카탈로그 |
| `state:device:commission:{id}` | String, TTL 10분 | Matter Hub | 커미셔닝 진행 상태 |
| `state:device:guest_credential` | Hash | Matter Hub | 게스트 출입 기록(PIN 평문 제외) |
| `sys:services` | Hash {서비스 → manifest} | 각 서비스 | 서비스 디스커버리 |
| `sys:health:{service}` | String, TTL 15초 | 각 서비스(확장은 relay) | 생존 신호 |
| `sys:extensions` | Hash {확장 → JSON} | Supervisor | 확장 생명주기 상태(비밀 값 없음) |
| `state:ext:{name}:{slot}` | Hash | relay | 확장 상태 스냅샷 |

각 키에는 쓰기 서비스가 하나뿐이다(단일 writer). 읽기는 여러 서비스가 할 수 있다.

### 4.4 중요 알림의 전달 보장

알림은 중요도(severity)에 따라 전달 수단이 다르다.

- **일반(normal)**: Pub/Sub로 보낸다. 구독자가 없으면 유실을 허용한다(방송형).
- **critical**: Redis Stream(`stream:notify:dispatch`)에 한 번 기록하고, 서비스별 consumer group(Telegram, Discord)이 각자 소비한다. 소비 후 확인(ACK)해야 완료되며, 소비자가 내려가 있는 동안 쌓인 알림은 복귀 후 전달한다.
- **재전달**: 확인되지 않은 알림은 주기적으로 다시 청구해 재시도한다. 전달 횟수가 상한(K회)을 넘으면 더 시도하지 않고 Agent의 `agent.db`(`notification_dead_letter`)에 기록한 뒤 확인 처리한다. 감사 기록의 정본은 Redis가 아니라 DB다.
- **보장 범위**: "소비자(메신저) 재시작에 대한 무손실"이다. 제어망 Redis는 의도적으로 비영속이므로 Redis 자체가 유실되면 이 범위를 벗어난다(§6.6).

### 4.5 서비스 생존 신호와 장애 거동

각 코어 서비스는 5초마다 `sys:health:{name}`을 갱신한다(TTL 15초). 정상 종료하면 키를 즉시 삭제하고, 비정상 종료는 TTL 만료로 감지한다. 확장은 Redis에 접근할 수 없으므로 `Heartbeat` RPC를 relay가 대신 기록한다.

Agent는 이 신호를 메모리 맵으로 폴링해 LLM 도구를 사전에 제한한다. 이렇게 해서 사용자에게 날 오류가 노출되지 않게 한다.

| 정지한 서비스 | 대화(Agent) 경로 | 수동 제어(Gateway 직접) | 자동화·알림 |
|---|---|---|---|
| Matter Hub | `control_device` 도구 제외 + 안내 | 503 반환 | 영향 없음 |
| Scheduler | 시간형 규칙 등록 시 경고 | 영향 없음 | 예약 발화 정지. 복구 후 규칙별 경계 정책으로 재개 |
| Agent | 차단("점검 중" 안내) | **정상 동작** | 자동화·알림 생산 정지 |
| Gateway | WebSocket·REST 정지 | 정지 | 알림 생산·전달은 유지. 메신저로는 기기 제어 가능 |
| ext-tools | 해당 도구 제외 | 영향 없음 | 영향 없음 |

기기 제어는 Gateway 직접 경로와 메신저→Agent→Matter 경로로 이중화되어 둘 중 하나가 정지해도 제어가 유지된다. Matter Hub가 정지하면 두 경로 모두 막힌다.

---

## 5. 확장 인터페이스

### 5.1 manifest

확장은 manifest로 자기 기능을 선언하고, Supervisor가 이름·주소를 부여해 `sys:services`에 등록한다.

| 블록 | 내용 |
|---|---|
| `tools[]` | LLM이 호출할 도구의 이름, 설명, 인자 스키마(`type`, `description`, `required`) |
| `events[]` | 발행 이벤트 유형, 페이로드 스키마, 자동화 트리거 소스(`ext:{name}`), 기본 알림 규칙 |
| `context_contributions[]` | LLM 프롬프트에 주입할 상태 슬롯, 섹션 제목, 렌더링 템플릿 |
| `ui` | 확장 전용 화면 선언(위젯 `text`·`stat`·`list`·`chart`). 렌더링 코드는 1st-party만 사용 |

### 5.2 개발 계약(3축)

확장이 알아야 할 인터페이스는 세 가지뿐이다. 확장은 Redis와 코어 서비스를 직접 알지 못한다.

| 축 | 방향 | 내용 |
|---|---|---|
| ① 주입 환경 변수 | 읽기 | `OMNIHUB_EXT_TOKEN`(신원 토큰), `OMNIHUB_RELAY_GRPC`(relay 주소), `OMNIHUB_LISTEN_PORT`(바인딩 포트), 사용자 입력 env |
| ② relay gRPC | 확장 → relay | `PublishState`(상태 스냅샷 전체 교체), `EmitEvent`, `Heartbeat`. 모든 호출에 `x-ext-token` 메타데이터를 첨부한다 |
| ③ 공통 도구 gRPC | Agent → 확장 | `ExtToolsService.CallTool` 하나만 구현한다 |

- 신원 토큰은 Supervisor가 발급하는 Ed25519 서명 토큰이며, 토큰의 `service_name` 클레임이 키 prefix를 결정한다. 확장이 페이로드에 다른 이름을 적어도 relay는 무시하므로, 확장은 자기 네임스페이스 밖에 쓸 수 없다.
- relay는 페이로드를 64 KiB로 제한하고 `slot`의 문자 집합을 검사한다.
- 확장 전용 화면은 표시 전용이다. 화면에서 확장의 도구를 직접 실행할 수 없다.

### 5.3 확장 생명주기 상태

`cataloged → provisioned → validated → enabled → running` 순으로 진행하며, 검증 실패(`validation_failed`)나 실행 실패(`failed`)로 갈 수 있다. 설치·활성화·비활성화는 거주자, 제거는 critical 권한이 필요하다. 사용자 입력 환경 변수는 Supervisor의 저장소에만 두고 Redis를 거치지 않는다.

---

## 6. 데이터 설계

### 6.1 저장소 소유권

각 데이터는 한 서비스가 정본을 소유한다. 다른 서비스는 gRPC로 요청하거나 Redis 미러를 읽기만 한다.

```mermaid
graph TB
  GW["Gateway"] --> G[("gateway.db")]
  AG["Agent"] --> A[("agent.db")]
  AG --> D[("agent.duckdb")]
  MAT["Matter Hub"] --> M[("matter.db")]
  SUP["Supervisor"] --> S[("supervisor.db")]
```

*그림 3. 저장소 소유권*

Redis는 위 DB를 원천으로 만든 파생 캐시이므로 도식에서 제외했다.

| 저장소 | 소유 서비스 | 내용 |
|---|---|---|
| `gateway.db` (SQLite) | Gateway | 공간, 기기 등록, 세대 설정, 재실 기기 토큰, 평면도와 기기 핀 좌표 |
| `agent.db` (SQLite) | Agent | 자동화 규칙, 실행 이력, 대화 체크포인트, 제안, dead-letter |
| `agent.duckdb` (DuckDB) | Agent | 기기 상태 시계열, 확장 로그, 센서 뷰 |
| `matter.db` | Matter Hub | Matter 패브릭·기기 스토리지 |
| `supervisor.db` (SQLite) | Supervisor | 확장 카탈로그·설정·비밀, 서명 키 |
| Redis (제어망) | — | 공유 캐시·이벤트 전송. 모두 재구축 가능한 파생 데이터 |

- Messenger는 저장소가 없는 무상태 서비스다. 신원 매핑은 인증 플랫폼 프로필이 정본이고 Gateway가 투영한 Redis 키를 읽는다.
- 사용자·가족 정보는 인증 플랫폼이 정본이며 OmniHub에는 `users` 테이블이 없다. 중복 소유와 동기화 오류를 원천 차단하기 위한 결정이다.
- 영속 파일은 컨테이너의 named volume(`gateway-data`, `agent-data`, `matter-data`, `supervisor-data`)에 보관한다.

### 6.2 Gateway 스키마 (`gateway.db`)

| 테이블 | 주요 컬럼 | 설명 |
|---|---|---|
| `spaces` | `id`(PK), `name` | 공간(거실, 안방 등) |
| `device_registrations` | `node_id`, `ep`(복합 PK), `label`, `space_id` | 기기 이름·공간. 미할당은 빈 문자열 |
| `floorplan` | `id`(=1), `data`, `version`, `updated_at` | 세대당 한 장의 평면도 JSON 문서(좌표 단위 미터). 없으면 클라이언트가 그리드로 대체한다 |
| `device_placement` | `node_id`(PK), `x`, `y` | 기기 핀 좌표(미터). 기기와 방의 정본 관계는 `space_id`이고 핀은 시각 오버레이다 |
| `household` | `k`(PK), `v` | 세대 설정 key-value(세대명, 주소, 위도, 경도, 타임존, 언어) |
| `setup_state` | `id`(=1), `setup_completed` | 최초 설정 완료 래치 |
| `presence_devices` | `token_hash`(PK), `user_id`, `device_id`, `home_bssids`, `created_at` | 재실 기기 토큰. 토큰은 SHA-256 해시만 저장한다 |
| `schema_migrations` | `version`, `applied_at` | 기동 시 멱등 마이그레이션 이력 |

### 6.3 Agent 스키마 (`agent.db`)

| 테이블 | 설명 |
|---|---|
| `automation_rules` | 자동화 규칙. 트리거(JSON), 액션 유형, 알림 설정, 활성 여부, 출처, 작성·변경자 |
| `execution_history` | 규칙 실행 이력(6개월). 규칙이 삭제돼도 이력은 남기며 `rule_name`을 스냅샷으로 저장한다 |
| `thread_registry` | 대화 스레드(`{user_id}:{session_id}`)의 마지막 활동 시각. 정리 기준 |
| `checkpoints`, `writes` | LangGraph 대화 상태(1년, 미활동 스레드는 매일 정리) |
| `pending_suggestions` | 자동화 제안 대기(30일) |
| `notification_dead_letter` | 전달 불가 critical 알림 감사 기록 |

`automation_rules`의 핵심 컬럼은 다음과 같다.

| 컬럼 | 설명 |
|---|---|
| `trigger_events` | 트리거 DSL(JSON 배열). 배열 원소는 OR로 결합한다 |
| `action_type` | `control`(LLM이 자연어 지시를 해석), `direct_control`(검증된 명령 시퀀스, 무LLM), `notify`(템플릿 알림) |
| `severity`, `audience`, `template` | 알림 중요도, 대상(`household` 또는 `user:{id}`), 메시지 템플릿 |
| `source` | `user`, `predicted`, `ext:{name}` |

**트리거 DSL 예시**

```json
[
  { "type": "cron",     "expression": "0 18 * * 1-5" },
  { "type": "datetime", "at": "2026-06-01T08:00:00", "grace_period_minutes": 15 },
  { "type": "event",    "source": "device", "entity_id": "node-0001:1",
    "attribute": "onOff", "comparison": "EQUAL", "value": true },
  { "type": "event",    "source": "ext:kma", "entity_id": "current",
    "attribute": "temp", "comparison": "GREATER_OR_EQUAL", "value": 30 },
  { "type": "absence",  "source": "device", "entity_id": "node-0009:1",
    "attribute": "occupancy", "window_minutes": 240, "active_window": "08:00-22:00" }
]
```

- `cron`, `datetime`, `rrule`은 Scheduler가, `event`, `absence`는 Agent의 자동화 엔진이 처리한다.
- `source`는 `device`, `automation`, `home`, `ext:{name}` 중 하나다.
- 이벤트 트리거는 200ms debounce, 모든 트리거는 60초 cooldown을 적용한다.

### 6.4 시계열 스키마 (`agent.duckdb`)

| 객체 | 설명 | 보존 |
|---|---|---|
| `device_state_log` | 기기 속성 변경 로그(append-only) | 365일 |
| `extension_log` | 확장 이벤트 통합 로그 | 180일 |
| `device_registrations_cache` | 기기 등록 미러(JOIN용 파생 데이터) | 재생성 |
| `sensor_view` (뷰) | 위 테이블을 조인해 센서 값을 11개 메트릭(온도, 습도, 재실, 전력, CO₂, PM2.5, PM10, 조도, 켜짐, 잠금, 접점)으로 정규화한 뷰 | — |

LLM은 `query_sensor_history` 도구로 평균·최소·최대·합계·마지막 값, 전력량(kWh), 켜짐 지속시간을 시간 또는 일 단위로 집계한 요약만 받는다. 원시 시계열을 프롬프트에 넣지 않아 토큰 소비를 줄인다.

### 6.5 Supervisor 스키마 (`supervisor.db`)

| 테이블 | 설명 |
|---|---|
| `extensions` | 확장 카탈로그(이미지, 버전, env 스키마, manifest), 사용자 설정값(`env_json`), 설정 버전, 희망 상태(`desired`), 현재 상태(`state`) |
| `signing_keys` | 확장 신원 토큰 서명 키(Ed25519). 개인키는 이 DB에만 있고, 공개키만 `sys:supervisor:signing_key`로 발행한다 |

### 6.6 정합성·수명·복구 정책

| 항목 | 정책 |
|---|---|
| 정본과 파생 | 정본은 SQLite/DuckDB. Redis와 DuckDB `device_registrations_cache`는 정본에서 만든 파생 캐시이며 Agent가 직접 수정하지 않는다 |
| Redis 비영속 | 제어망 Redis는 AOF/RDB 없이 구동한다. 영속 파일 쓰기와 플래시 마모를 줄이고, 정본이 DB에 있기 때문이다 |
| Redis 유실 복구 | Gateway와 Matter Hub가 재연결 시 DB 정본에서 소유 키를 멱등하게 다시 기록한다(재미러). Agent는 재기동 시 Redis·DB에서 HomeContext를 복구한다 |
| 정본이 없는 데이터 | critical 알림 Stream은 소비자 재시작에 대해서만 무손실이다. Redis 자체가 유실되면 진행 중인 비상은 Matter Hub의 기기 재스캔으로 다시 발화되고, 그 사이 일시 알림만 손실을 수용한다 |
| 마이그레이션 | 기동 시 `schema_migrations` 기반 멱등 마이그레이션. 컬럼 추가는 가산(`ALTER TABLE ADD COLUMN`)으로 기존 데이터를 보존한다 |
| 백업 | 핵심 SQLite를 매일 무중단 백업(`sqlite3 .backup`)하고 7일 보존한다. DuckDB는 재생성 가능하다 |
| 민감 정보 | 재실 토큰은 해시만, 게스트 PIN은 평문을 저장하지 않는다. 확장 비밀은 Redis에 두지 않는다 |

---

## 부록 A. 용어

| 용어 | 설명 |
|---|---|
| OTT | 일회용 토큰(One-Time Token). WebSocket 인증에 쓴다 |
| Matter | 스마트홈 기기 표준 프로토콜 |
| relay | 확장의 Redis 쓰기를 중계하는 서비스 |
| manifest | 서비스·확장이 자기 도구·이벤트·상태를 선언한 문서 |
| consumer group | Redis Stream을 여러 소비자가 각자 독립적으로 소비하는 단위 |
