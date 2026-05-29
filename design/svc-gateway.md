# Gateway 서비스 설계

> 최종 업데이트: 2026-05-26  
> 기술 스택: Python · FastAPI · WebSocket · gRPC Server/Client · Redis Client  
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

**단일 워커 제약 (R21):** Uvicorn은 반드시 `--workers 1`로 구동한다. 멀티 프로세스 구동 시 인메모리 상태 파편화가 발생한다.

---

## 네트워크 경계

```
[ 외부 클라이언트 ]
        │ HTTPS / WSS
        ▼
  Tyk API Gateway (Port 8080)
        │ RS256 JWT 검증 + X-User-* 헤더 주입
        ▼
  Gateway Service (Python FastAPI)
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
| `POST` | `/spaces` | owner | 공간 추가 |
| `PUT` | `/spaces/{space_id}` | owner | 공간 이름 변경 |
| `DELETE` | `/spaces/{space_id}` | owner | 공간 삭제 |

### 기기 관리

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| `GET` | `/devices` | member+ | 전체 기기 목록 (할당 + 미할당) |
| `POST` | `/devices/commission` | owner | 신규 기기 커미셔닝 시작 |
| `PUT` | `/devices/{node_id}/{ep}` | owner | 기기 레이블/공간 할당 |
| `DELETE` | `/devices/{node_id}` | owner | 기기 삭제 |

### 자동화 규칙

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| `GET` | `/automation/rules` | member+ | 규칙 목록 조회 |
| `POST` | `/automation/rules` | owner | 규칙 생성 |
| `PUT` | `/automation/rules/{rule_id}` | owner | 규칙 수정 |
| `DELETE` | `/automation/rules/{rule_id}` | owner | 규칙 삭제 |

### 인증 관련

| 메서드 | 경로 | 권한 | 설명 |
|---|---|---|---|
| `POST` | `/auth/ott` | member+ | 메신저 페어링용 OTT 발급 |
| `POST` | `/auth/revoke/{user_id}` | owner | 특정 사용자 세션 강제 폐기 |

---

## WebSocket — 채팅 스트리밍 릴레이

Gateway는 클라이언트와 WebSocket을 유지하면서 Agent gRPC Server Streaming을 릴레이한다.

```
WebSocket 연결
  → auth-core S2S SDK.verifyUser(AccessToken) 검증
  → 성공: WebSocket 연결 허용

메시지 수신 (클라이언트 → Gateway)
  → AgentService.Chat(ChatRequest) gRPC 호출
  → Server Streaming 응답 수신:
      ChatStreamResponse.token → WebSocket 즉시 릴레이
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

### 공간 변경 시

```python
await redis.hset("omnihub:spaces", space_id, space_name)
await redis.publish("omnihub:event:gateway:profile_updated",
                    HomeProfileResponse.SerializeToString())
```

### 기기 할당 시

```python
reg_json = json.dumps({"label": label, "space_id": space_id})
await redis.hset("omnihub:device_regs", f"{node_id}:{ep}", reg_json)
await redis.publish("omnihub:event:gateway:profile_updated",
                    HomeProfileResponse.SerializeToString())
```

**상태 불일치 방지:** SQLite 쓰기 성공 후 Redis 갱신 실패 시 DB 롤백 후 HTTP 500 반환한다. Redis 갱신 타임아웃: 2초.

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
| WebSocket 핸드셰이크 verifyUser | 5초 | 401 Unauthorized |

---

## SQLite 마이그레이션 전략 (R14)

Alembic을 사용하지 않는다. `schema_migrations` 버전 제어 테이블과 기동 시 실행되는 `apply_migrations(conn)` 멱등성 스크립트로 관리한다.

```python
def apply_migrations(conn):
    current = get_schema_version(conn)
    for version, sql in MIGRATIONS[current:]:
        conn.execute(sql)
        conn.execute("INSERT INTO schema_migrations VALUES (?, ?)",
                     [version, datetime.utcnow().isoformat()])
    conn.commit()
```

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
ExecStart=uv run uvicorn gateway.main:app --host 127.0.0.1 --port 8000 --workers 1
Restart=on-failure
RestartSec=5
```
