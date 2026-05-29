# 인증 & 보안 설계

> 최종 업데이트: 2026-05-26  
> 관련 문서: [svc-gateway.md](svc-gateway.md), [integration-messengers.md](integration-messengers.md)

---

## 1. 최전방 API 게이트웨이 (Tyk Gateway) 경계 보안

모든 외부 클라이언트 요청(HTTPS/WSS)은 최전방의 **Tyk API Gateway**를 거치도록 통제한다. `auth-core`와 OmniHub 내부 서비스들은 외부망에 직접 노출되지 않는다.

```
[ 외부 클라이언트 (웹/모바일 앱) ]
         │ HTTPS / WSS
         ▼
  Tyk API Gateway (Port 8080)
         │ RS256 JWT 검증 + X-User-* 헤더 주입
         ▼
  OmniHub Gateway Service
```

### 1.1 RS256 JWT 서명 검증

Tyk Gateway가 `auth-core`의 JWKS 엔드포인트(`/api/auth/.well-known/jwks.json`)에서 RS256 공개키를 실시간 폴링하여 JWT 서명을 검증한다.

### 1.2 위조 헤더 제거 및 신뢰 헤더 주입

- 외부에서 인입된 `X-User-*` 헤더를 즉시 제거한다.
- JWT 검증 성공 시 Tyk가 신뢰 헤더를 주입하여 내부망으로 릴레이한다.

| 헤더 | 값 |
|---|---|
| `X-User-Id` | 사용자 고유 ID |
| `X-User-Role` | `owner` \| `member` |
| `X-User-Email` | 사용자 이메일 |

> **중요:** Tyk 헤더 주입은 **Tyk를 경유하는 웹/모바일 클라이언트 경로에 한정**된다. Telegram/Discord 메신저 봇은 Tyk를 거치지 않으므로 인바운드 경로에 `X-User-*` 헤더가 존재하지 않는다. 메신저 봇 신원 확인은 §2.3을 참조한다.

---

## 2. AIBLab Zero-Trust Auth Platform (`aib-auth`) 연동

OmniHub는 자체 JWT 발급 및 서명 관리를 배제하고, `aib-auth` 플랫폼의 `auth-core` 서비스와 백채널로 연동한다.

### 2.1 S2S 백채널 신원 검증 및 수동 연동 규격

`aib-auth` 플랫폼의 공식 서버 간(S2S) 백채널 SDK는 **Node.js (`@aiblab/auth-backend-sdk-node`)**와 **Java (`com.aiblab:auth-server-sdk-java`)** 진영만 공식 배포 패키지를 제공한다. 

따라서 **Python(Agent)과 Go(Gateway) 환경은 모두 공식 SDK 미지원 타언어 영역**으로 분류된다. 두 서비스는 **[수동 S2S 통합 연동 가이드]** 명세를 바탕으로 다음과 같은 공통 연동 규격을 직접 이식(Custom Implementation)하여 연동한다.

1. **공통 HTTP 보안**: 모든 S2S HTTP 백채널 요청 시 `Content-Type: application/json`과 `X-Service-Key: <마스터_보안키>` 헤더를 반드시 주입한다.
2. **분산 트레이싱 전파 (Trace ID Relay)**: 수신한 `X-Request-Id` 및 `X-Correlation-Id`를 비동기 컨텍스트(Python: `contextvars`, Go: `context.Context` 전파)에 보관하고, 아웃바운드 API 호출 시 릴레이한다.
3. **인메모리 ETag 기반 캐시 최적화**: 호출 빈도가 가장 높은 단일 사용자 프로필 조회 API(`GET /api/auth/internal/users/{id}/profile`)는 **TTL 60초 및 ETag `If-None-Match` 조건부 캐싱 루프(304 Not Modified 연산)**를 클라이언트 단에 직접 스레드 안전(Thread-safe)하게 이식하여 서버 부하를 최소화한다.

```
[WebSocket 연결 요청 + AccessToken]
  → Gateway: 수동 이식된 S2S Client.verifyUser(token) 호출
  → 검증 성공: WebSocket 연결 허용
  → 검증 실패: 401 Unauthorized
```

### 2.2 OTT (One Time Token) 기반 메신저 페어링

Telegram/Discord 연동을 위한 페어링 흐름을 `auth-core` OTT 엔진으로 처리한다.

```
① 사용자 → Gateway 웹 UI: OTT 발급 요청
② Gateway → auth-core: OTT 생성 (64-bit 엔트로피, 5분 유효)
③ 사용자 → 메신저 봇: OTT 코드 전송
④ 봇 → auth-core S2S API: POST /api/auth/ott/internal/verify
   → 검증 성공: 사용자 외부 ID 페어링 + OTT 즉시 소멸 (Single-use)
   → 검증 실패: 거부
```

OTT 소멸 처리: `auth-core` 내부에서 검증 직후 폐기한다. OmniHub는 별도 OTP 생성/관리 로직을 갖지 않는다.

### 2.3 메신저 봇 신원 조회 — Messenger 서비스 로컬 SQLite

메신저 봇 경로는 Tyk를 거치지 않으므로, Messenger 서비스가 자체 SQLite `messenger_links` 테이블로 `externalId → user_id` 매핑을 관리한다. auth-core S2S API에는 외부 ID 역조회 API가 없다.

#### 인바운드 (메신저 → Agent)

```
telegramId / discordId 수신
  → Messenger SQLite: SELECT user_id, role FROM messenger_links
                       WHERE provider=? AND external_id=?
  → 미등록: 거부 ("등록되지 않은 사용자입니다.")
  → 성공:   ChatRequest{message, user: User{id, role}, session_id}
           → AgentService.Chat gRPC 호출
```

#### 아웃바운드 (알림 → 메신저)

```
Redis SUBSCRIBE omnihub:event:agent:notification
  → NotificationEvent{target_user_id, message}
  → Messenger SQLite: SELECT external_id FROM messenger_links
                       WHERE provider=? AND user_id=?
  → 미조회: 경고 로그 후 skip
  → 성공:   Telegram/Discord API로 발송
```

### 2.4 `users` 테이블 완전 제거

OmniHub Gateway SQLite에 `users` 테이블을 두지 않는다.

- **인가**: Tyk 주입 헤더(`X-User-Role`)를 100% 신뢰하여 즉각 수행한다.
- **메신저 페어링 정보** (`telegramId`, `discordId`): Messenger 서비스 자체 SQLite `messenger_links` 테이블에서 관리. auth-core 프로필에 저장하지 않는다.

### 2.5 가족 역할(Role) 정의

| 역할 | 권한 |
|---|---|
| `owner` | 공간 관리, 기기 할당, 자동화 규칙 CRUD, 사용자 추가/삭제, 강제 세션 폐기 |
| `member` | 실시간 기기 제어, 기기/자동화 조회, UI 브로드캐스트 수신 |

### 2.6 세션 킬스위치 (Session Killswitch)

단말 분실이나 구성원 자격 박탈 시 `owner`가 즉각 물리적 제어를 실행할 수 있다.

```
owner: [구성원 강제 로그아웃] → Gateway → auth-core S2S API: POST /api/auth/internal/token/revoke
  → Tyk API Gateway: 해당 사용자 모든 AccessToken 즉시 거부 (401)
```

---

## 3. 이중 Redis 물리 격리

Tyk/인증망이 침해당해도 스마트홈 제어망을 보호하기 위해 Redis 프로세스를 물리적으로 격리한다.

| 구분 | 바인딩 | 용도 |
|---|---|---|
| **인증망 Redis** | `127.0.0.1:6379` (TCP 루프백) | Tyk Gateway 세션, Rate Limiting, auth-core 토큰 |
| **제어망 Redis** | `/var/run/omnihub/redis.sock` (UDS) | OmniHub 서비스 간 이벤트 Pub/Sub + 공유 캐시 |

- **제어망 Redis**: `port 0`으로 TCP 바인딩 전면 비활성화. `omnihub` Unix 그룹 소유(`chmod 770`).
- 두 인스턴스를 별도 `redis-server` 프로세스로 운영한다 (`redis-omnihub.conf` / `redis-auth.conf`).

---

## 4. UDS 파일 수준 OS 보안 격리

```
/var/run/omnihub/
├── redis.sock           (srwxrwx--- root:omnihub)
├── gateway-grpc.sock    (srwxrwx--- omnihub:omnihub)
├── agent-grpc.sock      (srwxrwx--- omnihub:omnihub)
├── matter-grpc.sock     (srwxrwx--- omnihub:omnihub)
└── ext-tools-grpc.sock  (srwxrwx--- omnihub:omnihub)
```

- **전용 Unix 그룹 `omnihub`**: 모든 서비스 프로세스를 이 그룹으로 구동.
- **setgid 권한**: `/var/run/omnihub/`에 `chmod 2770`을 설정하여 생성되는 소켓 파일이 그룹 보안을 상속.

---

## 5. 가입 및 인증 플로우

```
사용자: 가입 요청 → auth-core (Port 3000) → 이메일 OTP 검증 → ACTIVE 상태
                                                   │
                                                   ▼ JWT 발급 및 클라이언트 전달
                                             Tyk Gateway 최전방 통제
                                                   │
                                                   ▼ JWT 검증 + X-User-* 헤더 주입
                                             OmniHub Gateway (헤더로 즉각 권한 인가)
```

OmniHub는 자체 가입 화면을 소유하지 않고, `aib-auth` 플랫폼의 가입 파이프라인에 의존한다.
