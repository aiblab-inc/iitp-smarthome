# 인증 & 보안 설계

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

Tyk Gateway가 `auth-server`의 JWKS 엔드포인트(`/api/auth/.well-known/jwks.json`)에서 RS256 공개키를 실시간 폴링하여 JWT 서명을 검증한다.

### 1.2 위조 헤더 제거 및 신뢰 헤더 주입

- 외부에서 인입된 `X-User-*` 헤더를 즉시 제거한다.
- JWT 검증 성공 시 Tyk가 신뢰 헤더를 주입하여 내부망으로 릴레이한다.

| 헤더 | 값 |
|---|---|
| `X-User-Id` | 사용자 고유 ID (JWT `sub` 클레임) |
| `X-User-Name` | 사용자 표시 이름 (Tyk가 해석 가능 시 주입, 선택적) |
| `X-User-Role` | 표시용 신원 레이블 (JWT `role` 클레임) — **인가 미사용** |
| `X-User-Email` | 사용자 이메일 (JWT `email` 클레임) |
| `X-User-Groups` | 사용자 소속 그룹 목록 (JWT `groups` 클레임, JSON 배열) |
| `X-User-Scopes` | 사용자 보유 scope 목록 (JWT `scopes` 클레임, **JSON 배열**) — **인가 판단의 단일 근거** |
| `X-Request-Id` | Tyk 발급 물리 Trace ID |

> **인가 근거는 scope:** OmniHub의 인가는 `X-User-Scopes` 헤더(JSON 배열)를 단일 근거로 한다. `X-User-Role`은 표시용 신원 레이블로 전달되나(aib-auth 역할은 표시 목적, 고정 enum 폐지) **인가 판단의 기준이 아니다**. 권한 게이팅은 §2.5의 scope 모델(`omnihub:resident` / `omnihub:critical`)을 따른다.

> **중요:** Tyk 헤더 주입은 **Tyk를 경유하는 웹/모바일 클라이언트 경로에 한정**된다. Telegram/Discord 메신저 봇은 Tyk를 거치지 않으므로 인바운드 경로에 `X-User-*` 헤더가 존재하지 않는다. 메신저 봇 신원 확인은 §2.3을 참조한다.

---

## 2. AIBLab Zero-Trust Auth Platform (`aib-auth`) 연동

OmniHub는 자체 JWT 발급 및 서명 관리를 배제하고, `aib-auth` 플랫폼의 `auth-server` 서비스와 백채널로 연동한다.

> **aib-auth v0.9.0 경로 규약 (D23-2 검토):** 엔드포인트는 그룹별 top-level — `/auth/*`(사용자 인증·OTT 발급·elevate)·**`/internal/*`(S2S 백채널 — `/auth/*`의 형제, 중첩 아님)**·`/admin/*`·`/setup/*`. 예: OTT 검증=`/internal/ott/verify`, 프로필=`/internal/users/{id}/profile`, scope=`/internal/users/{id}/scopes`. 배포 시 **BASE_PATH(Tyk target_url 정렬)가 접두**된다(본 문서는 `/api` 기준 표기). S2S 인증=**Client Credentials Bearer**(X-Service-Key 폐기 확정).

### 2.1 S2S 백채널 수동 연동 규격

`aib-auth` 플랫폼의 공식 서버 간(S2S) 백채널 SDK는 **Node.js (`@aiblab/auth-backend-sdk-node`)**와 **Java (`com.aiblab:auth-server-sdk-java`)** 진영만 공식 배포 패키지를 제공한다.

**Go(Gateway) 환경은 공식 SDK 미지원 타언어 영역**으로 분류된다. **Gateway(Go)에만 단일하게 수동 S2S 연동을 직접 이식(Custom Implementation)**하여, 외부 `auth-server` 연동 채널을 단일화하고 획득한 프로필 데이터를 제어망 Redis 공유 캐시에 미러링한다. **Python(Agent)은 S2S Client 구현 대상에서 완전 배제**되어 외부망 연결 종속성을 배방한다.

#### S2S 인증: Client Credentials Flow

모든 S2S 백채널 호출은 `X-Service-Key` 마스터 키 방식이 **보안 청산되어 제거**됐다. 반드시 OAuth 2.0 Client Credentials Flow로 Bearer 토큰을 발급받아 사용해야 한다.

```
POST /api/auth/token
Content-Type: application/json

{ "grant_type": "client_credentials", "client_id": "<S2S_CLIENT_ID>", "client_secret": "<S2S_CLIENT_SECRET>" }

→ 200 OK: { "access_token": "eyJ...", "token_type": "Bearer", "expires_in": 3600 }
```

이후 Gateway가 수행하는 모든 S2S 내부 API 요청에 `Authorization: Bearer <access_token>` 헤더를 주입한다. Gateway(Go)는 토큰을 Thread-safe하게 캐싱하며, 만료 10초 전 동기식으로 재발급한다.

#### Gateway S2S 구현 요구사항

1. **Trace ID Relay**: 수신한 `X-Request-Id` 및 `X-Correlation-Id`를 비동기 컨텍스트(`context.Context`)에 보관하고, 아웃바운드 S2S 호출 시 두 헤더를 릴레이 주입한다. `X-Correlation-Id` 누락 시 `X-Request-Id` 값으로 폴백.
2. **인메모리 ETag 캐시**: 단일 사용자 프로필 조회 API(`GET /api/internal/users/{id}/profile`) 호출 시 TTL 60초 + `If-None-Match` / `304 Not Modified` 조건부 캐싱을 Go Gateway에 Thread-safe하게 구현한다.
3. **Redis 프로필 캐시 미러링**: Gateway가 조회/갱신한 사용자의 동적 프로필(`profileData`) 데이터를 제어망 Redis Hash `omnihub:state:home:profiles`에 `[user_id] -> JSON string` 형태로 즉각 미러링 적재한다. Agent 및 타 마이크로서비스는 오직 Redis UDS 캐시를 조회하여 사용자 프로필 상태를 획득한다.

#### WebSocket 핸드셰이크 흐름

브라우저 표준 WebSocket API는 커스텀 헤더 주입이 불가능하다. JWT를 Query Parameter에 실으면 로그·히스토리에 노출되고, OTT를 쿼리에 실어도 OTT가 URL에 남는다. 따라서 **연결은 keyless로 열고, 인증은 연결 후 in-band 메시지로 OTT를 전달**한다(URL에 비밀 0). 핸드셰이크와 주기 재인증이 동일 메커니즘으로 통일된다(D23-2 G4·G5).

```
① [Browser] → auth-server (직접)
   POST /api/auth/ott/issue
   Authorization: Bearer <JWT>        ← 일반 REST 헤더 경로 (안전)
   { "scope": "tmp:auth:ws:execute", "tokenType": "UUID", "ttlSeconds": 60 }
   → 201: { "ticket": "<OTT UUID>" }
   ※ OTT 발급은 auth-server가 직접 처리. Gateway는 ③의 검증(verify)만 담당.

② [Browser] → Tyk Gateway
   wss://gateway/ws                    ← keyless 연결 (URL에 토큰 없음)

③ [Browser] → Gateway (연결 직후 첫 in-band 메시지)
   { "type":"auth", "token":"<OTT>" }
   ※ 인증 데드라인(예: 5초) 내 유효 auth 메시지가 없으면 Gateway가 연결 종료.
     미인증 동시연결 상한으로 자원 소모 방어.

④ [Gateway] → auth-server S2S
   s2sClient.VerifyOneTimeToken(token, "tmp:auth:ws:execute")
   → active: true, user { id, name }, userScopes[]  (roles[]는 무시 — 인가 미사용) + OTT 즉시 소멸
   → 세션에 { id, name, scopes = userScopes } 바인딩  (v0.9.0 verify가 name+userScopes 직접 반환 → 별도 getUserScopes 불요, 단일콜)
   → 이후 chat 메시지는 바인딩 scope로 인가(Agent 도구). 실패 시 연결 종료

⑤ 주기 재인증 (in-band, ~15분 창): 앱이 새 OTT 발급(silent refresh) → ③ 동일 메시지 재전송
   → Gateway 재verify → name·userScopes·신선도 갱신 (연결 유지, 끊김 없음)
   → 세션 무효(로그아웃/만료) 시 새 OTT 발급 실패 → 재인증 누락 → 창 만료 시 Gateway close
```

> **verify 응답 (aib-auth v0.9.0):** `{ active, user:{id, email, name}, roles[], groups[], userScopes[], scope, metadata }`. OmniHub는 `user.{id,name}` + `userScopes[]`(active 권한)만 쓰고 `roles[]`는 무시(인가=scope). **v0.9.0이 verify에 name+userScopes를 포함하므로 WS 경로의 별도 `getUserScopes` 호출은 불요**(단일콜). `omnihub:critical`은 elevatable이라 verify.userScopes(active)엔 미포함 — 승격(`/auth/token/elevate`) 후 토큰에 반영되어 재인증 시 바인딩.

> **보안 이점:** OTT는 60초 TTL + 1회 소멸이므로 탈취해도 재사용 불가. Replay Attack 원천 차단.

> **aib-auth WS 가이드와의 차이 (D23-2 G4):** aib-auth `websocket_grpc_integration_guide`는 query-param 토큰(`?token=`) + 핸드셰이크 1회 인증(이후 Tyk JWT 만료에만 의존)을 기본 패턴으로 제시한다. OmniHub는 이를 넘어 **keyless 연결 + in-band OTT + 주기 재인증**을 채택했다 — ① URL 토큰 노출 제거, ② 세션 신선도 15분 상한 확보. verify(`/internal/ott/verify`)는 OTT 전달 방식과 무관하게 동작하므로 aib-auth와 완전 호환된다(OmniHub 측 강화).

### 2.2 OTT (One Time Token) 기반 운용 Scope

`auth-server` OTT 엔진은 **토큰 단위로 용도를 격리**한다. scope 불일치 시 `403 Forbidden`, 이미 소모된 토큰은 `410 Gone`을 반환하여 Replay Attack을 원천 차단한다.

#### ① `tmp:auth:ws:execute` — WebSocket 연결 티켓

```
발급: POST /api/auth/ott/issue
      { "scope": "tmp:auth:ws:execute", "tokenType": "UUID", "ttlSeconds": 60 }
검증: POST /api/internal/ott/verify
      { "token": "<OTT>", "expectedScope": "tmp:auth:ws:execute" }
```

#### ② `device_pairing` — 메신저 봇 페어링

> ⚠️ **미해소 갭 (D23-2 검토, D23-4 이월):** `device_pairing`은 **aib-auth v0.9.0 OTT scope enum에 존재하지 않는다**(실재: `tmp:auth:ws:execute`·`tmp:auth:file:execute`·`tmp:auth:password:execute`·`tmp:auth:account:execute`). 아래 흐름의 scope는 유효 scope로 교체 필요(후보: 계정 연결 작업으로 보고 `tmp:auth:account:execute` 재사용). **메신저 페어링 플로우 전면 정합은 D23-4(메신저 점검)에서 messenger SQLite·인바운드/아웃바운드와 함께 확정**한다.

Telegram/Discord 연동을 위한 페어링 흐름을 처리한다.

```
① 사용자 → Gateway 웹 UI: OTT 발급 요청
② Gateway → auth-server: POST /api/auth/ott/issue
   { "scope": "device_pairing", "tokenType": "UUID", "ttlSeconds": 300 }
   → 201: { "token": "<UUID>", "expiresAt": "..." }
③ 사용자 → 메신저 봇: OTT 코드 전송
④ 봇 → auth-server S2S API: POST /api/internal/ott/verify
   { "token": "<UUID>", "expectedScope": "device_pairing" }
   → 검증 성공: { "active": true, "user": { "id": ..., "role": "USER" } } + OTT 즉시 소멸
   → 검증 실패: 410 Gone (이미 소모) / 403 Forbidden (scope 불일치)
```

OTT 소멸 처리: `auth-server` 내부 원자적 트랜잭션으로 검증 직후 `isUsed=true` 마킹. OmniHub는 별도 OTP 생성/관리 로직을 갖지 않는다.

### 2.3 메신저 봇 신원 조회 — Messenger 서비스 로컬 SQLite

메신저 봇 경로는 Tyk를 거치지 않으므로, Messenger 서비스가 자체 SQLite `messenger_links` 테이블로 `externalId → user_id` 매핑을 관리한다. auth-core S2S API에는 외부 ID 역조회 API가 없다.

#### 인바운드 (메신저 → Agent)

```
telegramId / discordId 수신
  → Messenger SQLite: SELECT user_id FROM messenger_links
                       WHERE provider=? AND external_id=?
  → 미등록: 거부 ("등록되지 않은 사용자입니다.")
  → 성공:   S2S getUserScopes(user_id)로 scopes 획득
           → ChatRequest{message, user: User{id, scopes}, session_id}
           → AgentService.Chat gRPC 호출
```

#### 아웃바운드 (알림 → 메신저)

```
Redis SUBSCRIBE omnihub:event:notify:dispatch
  → NotificationEvent{target_user_id, message, severity}
  → Messenger SQLite: SELECT external_id FROM messenger_links
                       WHERE provider=? AND user_id=?
  → 미조회: 경고 로그 후 skip
  → 성공:   Telegram/Discord API로 발송
```

### 2.4 `users` 테이블 완전 제거

OmniHub Gateway SQLite에 `users` 테이블을 두지 않는다.

- **인가**: Tyk 주입 헤더(`X-User-Scopes`, JSON 배열)를 신뢰하여 scope 기반으로 즉각 수행한다(§2.5). 별도 권한 테이블을 두지 않는다.
- **메신저 페어링 정보** (`telegramId`, `discordId`): Messenger 서비스 자체 SQLite `messenger_links` 테이블에서 관리. auth-core 프로필에 저장하지 않는다.

> **좁은 예외 (D23-2 G2):** 모바일 백그라운드 재실 하트비트용 **기기 presence 토큰**은 Gateway SQLite `presence_devices`(db-schema §2.4, 해시→user_id)에 보관한다. aib-auth에 장수명 기기 토큰 primitive가 없어 Gateway가 발급·검증(HA webhook식). 이는 **사용자 auth/권한 저장소가 아니라** presence 기록 전용·비보안·저위험 device 자격증명이며, 위 "권한 테이블 없음" 원칙의 명시적 한정 예외다.

### 2.5 Scope 기반 인가 모델 (D9 — 확정)

인가는 Tyk가 주입한 `X-User-Scopes` 헤더(JWT `scopes` 클레임, JSON 배열)를 단일 근거로 한다. Gateway는 각 엔드포인트마다 `authorize(w, r, requiredScope)` 헬퍼로 게이팅한다. `role` 헤더는 신원 표시 용도로만 남으며 인가에 사용하지 않는다.

#### Scope 종류

| Scope | 의미 | 부여 방식 |
|---|---|---|
| `omnihub:resident` | 거주자 baseline — **모든 보호 라우트의 단일 게이트**(조회·제어·일반 CRUD). 전 거주자가 보유 | aib-auth seed가 전 거주자에게 부여 (로그인 JWT 항시 포함). 역할 `resident`는 표시용 레이블일 뿐 인가 미사용 |
| `omnihub:critical` | 고위험 승격 — 게스트 도어 PIN·파괴적 삭제·커미셔닝·확장 최초 enable consent(D20) | PIN/MFA 승격 5분 단기 토큰 |

#### `authorize()` 게이팅 (2계층 — 3-step 검증)

`authorize(w, r, requiredScope)`는 다음 순서로 검증한다(모델 A — 2계층, D23-2 G1).

1. **신원 검증**: `authenticate()`로 Tyk 주입 헤더에서 세션을 추출한다. 실패 시 `401 Unauthorized`.
2. **거주자 확인**: `omnihub:resident` scope 보유를 강제한다. 미보유 시 `403 Forbidden: not a registered resident`. 모든 보호 엔드포인트의 단일 baseline 게이트다.
3. **고위험 승격 확인**: `requiredScope == "omnihub:critical"`인 라우트는 해당 scope를 추가로 요구한다. 미보유 시 `403 Forbidden: insufficient scope`.

인가는 정본 매트릭스(DESIGN.md D9 §2 — 2계층)를 따른다: **일반 작업(조회·제어·일반 CRUD)** 은 `omnihub:resident`(전 거주자 보유)로, **고위험 소수(게스트 도어 PIN·DELETE 기기/공간·커미셔닝)** 와 **확장 최초 enable consent**(D20)는 `omnihub:critical`로 게이팅한다. `omnihub-residents` 그룹은 파싱만 하며 게이팅에 쓰지 않는다(§2.6). 킬스위치는 제거됨(elevation 메커니즘 보존).

#### 엔드포인트별 요구 인가 (정본 매트릭스 정렬 — D21-12)

| 분류 | 해당 엔드포인트 | 요구 인가 |
|---|---|---|
| **읽기** | GET `/api/spaces`, `/api/devices`, `/api/automation/rules`, `/api/automation/suggestions`, `/api/health/services` | `omnihub:resident` (거주자) |
| **기기 제어** | POST `/api/devices/control`(Gateway→Matter 직접, D21-11) · WebSocket chat 경유 | `omnihub:resident` (거주자) — WS는 in-band OTT 핸드셰이크의 verify가 반환하는 `userScopes`로 scope 바인딩(§2.1, D23-2 G5·v0.9.0) |
| **기기 presence 토큰 발급** | POST `/api/presence/device/register` | `omnihub:resident` (거주자) |
| **재실 하트비트** | POST `/api/presence/heartbeat` | **Tyk keyless + `X-Presence-Token`** (기기 토큰 — §2.4 예외, G2). 사용자 JWT 불요 |
| **공간 변경** | POST `/api/spaces`, PUT `/api/spaces/{id}` | `omnihub:resident` (거주자) |
| **기기 할당** | PUT `/api/devices/{node_id}/{ep}` | `omnihub:resident` (거주자) |
| **자동화 편집** | POST `/api/automation/rules`, PATCH/DELETE `/api/automation/rules/{id}` | `omnihub:resident` (거주자) |
| **자동화 제안 처리** | POST `/api/automation/suggestions/{id}/approve` · `/reject` | `omnihub:resident` (거주자) |
| **기기 추가(커미셔닝)** | POST `/api/devices/commission` | `omnihub:critical` (critical) |
| **파괴적 작업** | DELETE `/api/devices/{node_id}`, DELETE `/api/spaces/{id}` | `omnihub:critical` (critical) |
| **게스트 도어 PIN** | POST/DELETE `/api/devices/{node_id}/guest-access` | `omnihub:critical` (critical) |

> **인가 모델 개정 (2026-06-13, D23-2 G1 — 모델 A):** `omnihub:resident`가 전 거주자 공통 부여라 "그룹 L1 / owner L2" 분리가 성립하지 않으므로 **단일 거주자 계층 + critical 승격**으로 정합화했다. 일반 작업=`omnihub:resident`, 물리·파괴적 소수(게스트 PIN·DELETE 기기/공간·커미셔닝)=`omnihub:critical`. 그룹 게이팅은 폐기(파싱만). D21-12의 "조회=그룹 게이팅·CRUD=owner 2방향 하향" 시정 방향은 본 개정으로 대체된다(정본: DESIGN.md D9 §2).

### 2.6 Groups 기반 권한 세분화 — 확장 포인트 (미구현)

Groups는 scope와 직교하는 수평적 권한 그룹이다. Tyk가 JWT `groups` 클레임을 `X-User-Groups` 헤더로 주입하면 Gateway Go 코드에서 직접 파싱하여 활용한다. OPA 불필요. 현재는 파싱만 하며 인가 게이팅에는 사용하지 않는다.

> 현재 단계에서 Groups 기반 게이팅은 구현하지 않는다. §2.5의 2단계 scope 모델(`omnihub:resident` / `omnihub:critical`)이 단일 세대 규모에 충분하다. 향후 게스트 모드 등 수평 권한이 필요해지면 Group을 확장 포인트로 도입한다. 관리 UI 설계 시 그룹 배정 화면을 예약해둔다.

### 2.7 세션 킬스위치 — 제거됨 (v0.8.0)

aib-auth v0.8.0 S2S API에 토큰 revoke 백채널이 부재하여 킬스위치는 전면 제거되었다 — `/api/auth/revoke/` 라우트, `RevokeUserSessions`, S2S `revokeToken` 호출 모두 삭제. 가능한 세션 폐기 수단(`/auth/logout`, 관리자 계정 비활성화 등)과 재도입 조건은 DESIGN.md D9 §3 참조. L3 elevation 메커니즘은 보존되며, 현재 유일 소비자는 확장 최초 enable consent다(D20).

### 2.8 동적 프로필 (Dynamic Profile) 연동 규격

가족 구성원의 신원 정보뿐만 아니라 **스마트홈 전용 정보, 극비 민감 정보(건강 상태, 복약 정보, 인지/의존 수준) 및 자동화 선호도 설정(선호 온/습도, 조도, 시간 주기)**까지 모두 `aib-auth` v0.5.0의 동적 프로필(`profileData`)로 전면 이관하여 일원화 관리한다.

#### ① 동적 프로필 정의 스펙 (`config/profile-definitions.json`)
가입 및 개인정보 수정 단계의 사전 유효성 검증(Validation) 및 동적 UI 렌더링에 사용된다. 5초 주기로 파일 mtime을 대조하여 무중단(Hot-Reload)으로 투영된다.
- **수집 필드 (총 18개 핵심 속성)**:
  - **신원 및 역할**: 생년월일(`birthdate`), 성별(`gender`), 가족 역할(`role_in_family`), 연령대(`age_group`)
  - **신체 제약 및 극비 민감**: 의존도 수준(`dependency_level`), 신체 이동성(`mobility`), 인지 수준(`cognitive_level`), 만성 질환 목록(`chronic_conditions`), 복약 스케줄(`medications`)
  - **선호도 및 스케줄**: 최소 선호 온도(`preferred_temp_min`), 최대 선호 온도(`preferred_temp_max`), 선호 작업 조도(`preferred_lux`), 기상 시각(`wake_time`), 취침 시각(`sleep_time`), 방해금지 시작 시각(`notification_quiet_start`), 방해금지 종료 시각(`notification_quiet_end`), 비상 연락처 목록(`emergency_contacts`), 주거 공간 ID(`primary_space`)
- **주요 검증 및 정규식 제약**:
  - `birthdate`: 정규식 `^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$` (YYYY-MM-DD 포맷) 및 `DATE` 형식 검증
  - `role_in_family`: 정규식 `^(parent|child|grandparent|other)$` 검증
  - `age_group`: 정규식 `^(infant|child|teen|adult|senior)$` 검증
  - `gender`: 정규식 `^(male|female|other)$` 검증
  - `dependency_level`: 정규식 `^(independent|assisted|dependent)$` 검증
  - `mobility`: 정규식 `^(normal|limited|wheelchair)$` 검증
  - `cognitive_level`: 정규식 `^(normal|mild|moderate)$` 검증
  - `wake_time` / `sleep_time` / `notification_quiet_start` / `notification_quiet_end`: 정규식 `^(0[0-9]|1[0-9]|2[0-3]):[0-5][0-9]$` (24시간제 HH:MM 형식 제한)
  - `chronic_conditions` / `medications` / `emergency_contacts` (복합 JSON 배열/객체): `STRING` 데이터타입으로 지정하되, 클라이언트와 Agent 단에서 안전하게 JSON 직렬화/역직렬화하여 연동한다.

#### ② S2S 프로필 연동 및 Redis 공유 캐싱
- **API Endpoints**: `GET /api/internal/users/{id}/profile` (S2S 전용, Client Credentials Bearer 토큰 인증 필수, Go Gateway 주도로만 호출)
- **ETag 조건부 캐시**:
  - 동적 프로필 데이터는 DB JSON 타입으로 인덱스가 생성되지 않으므로 잦은 조회 시 성능 저하 방지를 위해 Go Gateway 단에서 **60초 TTL 인메모리 캐싱**과 서버가 내려주는 **ETag 값 기반의 `If-None-Match` 조건부 304 Not Modified** 처리를 강제한다.
  - S2S 사용자 검색(`/api/internal/users/search`) 사용 시 인덱스 부재 리스크가 있으므로 단일 세대 규모에 충분한 **`take` 최대 50 이하 제한**을 준수한다.
- **SQLite 로컬 캐시 제거 및 Redis 단일 정합**: 모든 영구 프로필 데이터가 aib-auth에 존재하므로, OmniHub Agent는 별도의 SQLite `member_profiles` 영속 테이블을 운용하지 않는다. 대신 Gateway가 S2S 쿼리로 가져온 데이터를 제어망 Redis Hash `omnihub:state:home:profiles`로 Mirroring 적재해 줌으로써, Agent 및 기타 마이크로서비스는 세션 구동 시 단일 Redis Hash 쿼리로 즉시 전체 홈 컨텍스트를 로딩한다.
- **동적 프로필 갱신 전파 (옵션 A - 확정)**:
  - 사용자가 동적 프로필을 변경하여 Gateway가 Redis Hash `omnihub:state:home:profiles`를 갱신할 때마다, 즉각 기존 통합 프로필 갱신 채널인 **`omnihub:event:home:profile_updated`**로 변경 이벤트를 발행(`PUBLISH`)합니다.
  - 이를 수신하는 타 마이크로서비스(특히 Agent)는 공간/기기 변경 이벤트와 동일하게 즉각 `self_heal()`을 가동하여 `omnihub:state:home:profiles` 전체를 메모리 캐시로 동기적으로 재스캔/재정렬하여 극단적으로 단순하면서도 원자적인 정합성을 보장합니다.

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

### 5.1 일반 에디션 가입 (`AUTH_EDITION=general`)

```
사용자: POST /api/auth/register → auth-server → 이메일 OTP 발송
사용자: POST /api/auth/verify-email { code } → PENDING → ACTIVE
                                        │
                                        ▼ JWT(accessToken + refreshToken) 발급
                                  Tyk Gateway (8080): JWT RS256 검증 + X-User-* 주입
                                        │
                                        ▼
                                  OmniHub Gateway: X-User-Scopes 헤더로 scope 기반 인가 (§2.5)
```

### 5.2 기업 에디션 가입 (`AUTH_EDITION=enterprise`)

이메일 인증 후 상태가 `PENDING_ADMIN`으로 전환되며, `SYSTEM_ADMIN`이 `/api/admin/users/:id/approve`로 승인해야 `ACTIVE`가 된다. OmniHub 신규 가족 구성원 추가 시 이 흐름을 따른다.

### 5.3 MFA / 패스키

`MFA_TOTP_ENABLED=true` 환경에서 로그인 시 202 응답과 `mfaToken`(3분 유효)이 반환되며, `/api/auth/login/verify-mfa`로 TOTP 코드를 추가 검증해야 최종 JWT가 발급된다. 패스키(WebAuthn)는 `MFA_PASSKEY_ENABLED=true` 환경에서 HTTPS 필수로 동작한다.

OmniHub는 자체 가입 화면을 소유하지 않고, `aib-auth` 플랫폼의 가입 파이프라인에 의존한다.
