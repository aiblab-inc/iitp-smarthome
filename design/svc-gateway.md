# Gateway 서비스 설계

> 최종 업데이트: 2026-05-29  
> 기술 스택: Go (Golang) · chi / gin · Gorilla WebSocket · gRPC Server/Client · go-redis  
> 관련 문서: [auth.md](auth.md), [db-schema.md](db-schema.md), [ipc-contracts.md](ipc-contracts.md)

---

## 역할

외부 클라이언트(웹/모바일)와 OmniHub 내부망 사이의 단일 진입점이다.

| 기능 | 설명 |
|---|---|
| REST API | 공간·기기·자동화 규칙 CRUD |
| WebSocket | 채팅 스트리밍 릴레이 (클라이언트 ↔ Agent gRPC) |
| gRPC Server | `GatewayService` — Agent의 홈 프로필 조회 요청 처리 |
| gRPC Client | Agent에 채팅 요청, Matter에 기기 커미셔닝 요청 |
| Redis Publisher | 데이터 변경 시 캐시 갱신 + 이벤트 발행 |
| SQLite 관리 | `spaces`, `device_registrations` 영속 DB 단독 소유 |

**고동시성 고루틴 처리 및 스레드 안전성 (Thread-safety):**
Go의 Goroutine과 Channel 네트워크 서빙 구조를 채택하여 프로세스 수준의 복잡한 워커 제약이 필요 없습니다. 대신, 동시 요청에 따른 경쟁 상태(Race Condition)를 예방하기 위해 SQLite의 Write-Ahead Logging(WAL) 동기화 모드를 사용하며, 맵이나 인메모리 캐시 접근 시 `sync.Mutex` 또는 `sync.Map`을 적용해 완전히 스레드 안전하게 코딩합니다.

---

## 네트워크 경계

```
[ 외부 클라이언트 ]
        │ HTTPS / WSS
        ▼
  Tyk API Gateway (Port 8080)
        │ RS256 JWT 검증 + X-User-* 헤더 주입
        ▼
  Gateway Service (Go App - Port 8081)
        │ gRPC / Redis UDS
        ├──► Agent (agent-grpc.sock)
        ├──► Matter (matter-grpc.sock)
        └──► Redis (/var/run/omnihub/redis.sock)
```

인증 및 Tyk 헤더 처리 상세는 [auth.md](auth.md)를 참조한다.

---

## REST API 엔드포인트

모든 엔드포인트는 Tyk가 검증한 신뢰 헤더(`X-User-Id`, `X-User-Role`)를 사용한다.

### 공간 관리

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| `GET` | `/spaces` | member+ | 공간 목록 조회 |
| `POST` | `/spaces` | SYSTEM_ADMIN | 공간 추가 |
| `PUT` | `/spaces/{space_id}` | SYSTEM_ADMIN | 공간 이름 변경 |
| `DELETE` | `/spaces/{space_id}` | SYSTEM_ADMIN | 공간 삭제 |

### 기기 관리

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| `GET` | `/devices` | member+ | 전체 기기 목록 (할당 + 미할당) |
| `POST` | `/devices/commission` | SYSTEM_ADMIN | 신규 기기 커미셔닝 시작 |
| `PUT` | `/devices/{node_id}/{ep}` | SYSTEM_ADMIN | 기기 레이블/공간 할당 |
| `DELETE` | `/devices/{node_id}` | SYSTEM_ADMIN | 기기 삭제 |

### 자동화 규칙

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| `GET` | `/automation/rules` | member+ | 규칙 목록 조회 |
| `POST` | `/automation/rules` | SYSTEM_ADMIN¹ | 규칙 생성 |
| `PUT` | `/automation/rules/{rule_id}` | SYSTEM_ADMIN¹ | 규칙 수정 |
| `DELETE` | `/automation/rules/{rule_id}` | SYSTEM_ADMIN¹ | 규칙 삭제 |

> ¹ **위임 가능 (미구현):** `automation_editors` Group 도입 시 해당 그룹 구성원도 허용. 상세 근거는 [auth.md §2.6](auth.md) 참조.

### 인증 관련

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| `POST` | `/auth/ott` | member+ | 메신저 페어링용 OTT 발급 (`device_pairing` scope) |
| `POST` | `/auth/ws-ticket` | member+ | WebSocket 연결용 단기 OTT 발급 (`websocket_handshake` scope, TTL 60초) |
| `POST` | `/auth/revoke/{user_id}` | SYSTEM_ADMIN | 특정 사용자 세션 강제 폐기 |

---

## WebSocket — 채팅 스트리밍 릴레이

Gateway는 클라이언트와 WebSocket을 유지하면서 Agent gRPC Server Streaming을 릴레이한다.

```
WebSocket 연결 요청 (OTT ticket)
  ① 클라이언트: POST /auth/ws-ticket → { "ticket": "<OTT>" } 수신
  ② 클라이언트: wss://gateway/ws?ticket=<OTT> 요청
  ③ Gateway → auth-server S2S: POST /api/auth/ott/internal/verify
            { "token": "<OTT>", "expectedScope": "websocket_handshake" }
            → 200: user { id, role }  + OTT 즉시 소멸
            → 실패(410/403): 401 반환 후 연결 종료
  ④ 성공: user 정보를 WebSocket 세션 컨텍스트에 바인딩 (Goroutine 시작)

메시지 수신 (클라이언트 → Gateway)
  → AgentService.Chat(ChatRequest) gRPC 호출
  → Server Streaming 응답 수신:
      ChatStreamResponse.token → WebSocket 즉시 릴레이 (Goroutine Write)
      ChatStreamResponse.done  → WebSocket 스트림 완료 알림
      ChatStreamResponse.error → WebSocket 에러 전달
```

**타임아웃:** Gateway → Agent Chat = **60초** (Server Streaming 전체 deadline. LLM 추론 시간 확보를 위해 단일 메시지 타임아웃이 아닌 스트림 전체 수명 기준). `DEADLINE_EXCEEDED` 시 Gateway가 클라이언트에 스트림 중단을 고지한다.

---

## gRPC Server — GatewayService

소켓 경로: `/var/run/omnihub/gateway-grpc.sock`

Agent 기동 시 홈 프로필을 동기적으로 요청하는 경우 이 소켓을 통해 응답한다.

| RPC | 설명 |
|---|---|
| `GetHomeProfile` | 전체 공간 목록 + 기기 등록 정보 반환 |
| `AssignDevice` | 미할당 기기에 레이블/공간 할당 → SQLite 저장 + Redis 캐시 갱신 + 이벤트 발행 |

---

## Redis 캐시 관리

Gateway가 SQLite 데이터를 변경하면 즉시 Redis 캐시에 미러링한다.

### 공간 변경 시 (Go Logic)
*   Redis 해시 `omnihub:spaces`에 `space_id` $\rightarrow$ `space_name`을 쓰기(`HSET`)한다.
*   이어서 Redis Pub/Sub 채널 `omnihub:event:gateway:profile_updated`에 변경된 홈 프로필 바이너리 스냅샷(`HomeProfileResponse`)을 퍼블리시(`PUBLISH`)하여 동기화시킨다.

### 기기 할당 시 (Go Logic)
*   등록 정보 `{"label": label, "space_id": space_id}`를 JSON으로 마샬링하여 Redis 해시 `omnihub:device_regs`에 `node_id:ep` 키로 적재(`HSET`)한다.
*   공간 변경 시와 동일하게 `omnihub:event:gateway:profile_updated` 채널로 전체 프로필 업데이트 이벤트를 발행한다.

**상태 불일치 방지:** SQLite 쓰기 성공 후 Redis 갱신 실패 시 DB 롤백 후 HTTP 500 반환한다. Redis 갱신 타임아웃: 2초.

### 확장 서비스 데이터 획득 격리 (Agnostic Direct-Load)
*   **Agent 우회 배제**: Gateway는 날씨(Weather)나 공기질(Indoor-Air) 등의 확장 서비스 데이터를 획득하기 위해 Agent 서비스에 RPC를 위임하거나 의존하는 설계를 완전히 배제합니다.
*   **다이렉트 1홉 획득**: 외부 대시보드 REST API나 WebSocket 브로드캐스트 전송을 위한 확장 서비스의 상태 정보는 제어망 Redis UDS 공유 캐시로부터 직접 `HGETALL`을 수행해 다이렉트 1홉으로 획득함으로써, LLM 추론 부하로부터 화면 반응성을 엄격하게 격리하고 장애 전파를 차단합니다.

---


## 기기 커미셔닝 흐름

```
POST /devices/commission { pairing_code }
  → MatterService.Commission(CommissionRequest) gRPC 호출
  → CommissionResponse.ok = true (즉시 ACK)
  → HTTP 202 Accepted 반환

비동기 결과 수신:
  Redis SUBSCRIBE omnihub:event:matter:commissioning_result
  → CommissioningResultEvent.success:
      true  → omnihub:event:gateway:unassigned_new 발행 + Redis 캐시 갱신
      false → 실패 로그 기록
```

---

## 에러 처리 (D8 기준)

| 경로 | 타임아웃 | 초과 시 동작 |
|---|---|---|
| Gateway → Agent Chat | 60초 | 클라이언트에 스트림 중단 고지 |
| Gateway → Redis HSET/PUBLISH | 2초 | DB 롤백 후 HTTP 500 |
| WebSocket OTT 검증 (auth-server S2S) | 2초 | 401 Unauthorized 후 연결 종료 |

---

## SQLite 마이그레이션 & Pure Go 빌드 정책

1. **Pure Go SQLite 빌드 (`CGO_ENABLED=0`)**:
   * 크로스 컴파일 호환성과 배포 단일화를 위해 CGO 의존성이 없는 **`modernc.org/sqlite`** 드라이버를 기본 채택하여 정적 빌드한다.
   * 빌드 명령어: `CGO_ENABLED=0 go build -ldflags="-s -w" -o gateway main.go`
2. **마이그레이션 멱등성 보장**:
   * 기동 시 데이터베이스 연결 주입 직후, `schema_migrations` 테이블 유무 및 최종 버전을 판독하여 정렬된 SQL 마이그레이션 스크립트를 순차 적용하는 멱등성 코드를 기동 라이프사이클에 내장한다.

---

## systemd 구성 (D12 기준)

```ini
[Unit]
Description=OmniHub Gateway Service
After=network.target omnihub-redis.service
Requires=omnihub-redis.service

[Service]
Type=simple
User=omnihub
Group=omnihub
RuntimeDirectory=omnihub
RuntimeDirectoryPreserve=yes
WorkingDirectory=/opt/omnihub/services/gateway
ExecStart=/opt/omnihub/services/gateway/gateway
Restart=on-failure
RestartSec=5
```
