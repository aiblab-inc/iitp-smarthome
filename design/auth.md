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

Tyk Gateway가 `auth-server`의 JWKS 엔드포인트(`/idp/auth/.well-known/jwks.json`)에서 RS256 공개키를 실시간 폴링하여 JWT 서명을 검증한다.

> **Tyk ingress 토폴로지(정본 = `svc-gateway.md` "Tyk Ingress 라우팅 토폴로지").** aib-auth(IdP)는 별도 top-level 프리픽스 **`/idp/*`** 로 분리돼 gateway `/api/*`와 disjoint다(2026-06-22). 따라서 브라우저용 aib-auth 경로는 전부 `/idp/...`(`/idp/auth/login`·`/idp/auth/token`·`/idp/admin/users/...`·`/idp/auth/.well-known/jwks.json`)이며, gateway가 auth-server를 부르는 **S2S 백채널은 Tyk 미경유 직결**(`AUTH_SERVER_URL`+`/auth/*`·`/setup/status`·`/internal/*`, `/idp` 프리픽스 없음)이다.
>
> ⚠️ **JWKS 폴링 vs 정적 키 정합(2026-06-22 발견 → 2026-08-18 부분 해소).** 위 "JWKS 실시간 폴링" 서술과 달리 `jwt_source`는 **정적 base64 PEM 공개키**다(라이브 JWKS URL 아님).
>
> - **해소된 것 — 수동 갱신·불일치 위험 제거.** 앱 정의를 템플릿화(`deploy/tyk-apps/omnihub-gateway.json.tmpl` 의 `@FROM_PUBLIC_PEM@`)하고, 일회성 컨테이너 `tyk-apps-render` 가 매 기동 `deploy/auth/keys/public.pem` 에서 base64 를 렌더해 명명 볼륨 `tyk-apps` 에 쓴다(Tyk 는 그 볼륨만 읽음). 공개키가 **커밋된 상수에서 파생 산출물로 강등**되어, 서명키와 검증키가 어긋난 상태 자체가 표현 불가능하다. 계기 = 2026-08-18 실사고(미커밋 `*.pem` 이 새 워크트리에서 자동 재생성 → 커밋된 `jwt_source` 와 불일치 → 전 인증 API 가 Tyk 단계 `403 Key not authorized`, gateway 로그 무흔적). 실측 검증: 키를 삭제해 auth-server 가 새 키쌍을 만들게 한 뒤 커밋 파일 무수정으로 전 경로 200.
> - **남은 것 — 여전히 JWKS 아님.** 렌더는 **Tyk·auth-server 가 같은 호스트에서 키 디렉터리를 공유**한다는 전제 위에서만 성립한다. 다중 호스트 배포의 정답은 라이브 JWKS(`/idp/auth/.well-known/jwks.json`)이나 **aib-auth 가 해당 엔드포인트를 제공하지 않는다**(2026-08-18 확인: `/.well-known/jwks.json`·`/api/.well-known/jwks.json`·`/jwks.json` 모두 404). 전환은 aib-auth 측 기능 선행 필요.
> - 운영 주의: 템플릿·키 변경 반영은 **2단계** — `up -d`(렌더 재실행) + `restart tyk`(스펙 재적재). 정본 = `CLAUDE.md` 「새 워크트리 부트스트랩」.

### 1.2 위조 헤더 제거 및 신뢰 헤더 주입

- 외부에서 인입된 `X-User-*` 헤더를 즉시 제거한다.
- JWT 검증 성공 시 Tyk가 신뢰 헤더를 주입하여 내부망으로 릴레이한다.

| 헤더 | 값 |
|---|---|
| `X-User-Id` | 사용자 고유 ID (JWT `sub` 클레임) |
| `X-User-Username` | 로그인 아이디 (JWT `username` 클레임, aib-auth v0.17.0 식별자 — 주입·위조제거만 하고 **gateway 미소비**(2026-07-04 확정): 백엔드 신원은 `sub`(id) 단일 기준, username 은 웹 표시용) |
| `X-User-Name` | 사용자 표시 이름 (Tyk가 해석 가능 시 주입, 선택적) |
| `X-User-Role` | 표시용 신원 레이블 (JWT `role` 클레임) — **인가 미사용** |
| `X-User-Email` | 사용자 이메일 (JWT `email` 클레임) |
| `X-User-Groups` | 사용자 소속 그룹 목록 (JWT `groups` 배열 클레임 → Tyk **콤마 결합·URL 인코딩** — §2.5 와이어 포맷) |
| `X-User-Scopes` | 사용자 보유 scope 목록 (JWT `scope` 클레임, **공백 구분 문자열·verbatim** — §2.5 와이어 포맷) — **인가 판단의 단일 근거** |
| `X-Request-Id` | Tyk 발급 물리 Trace ID |

> **인가 근거는 scope:** OmniHub의 인가는 `X-User-Scopes` 헤더(공백 구분 문자열·verbatim, §2.5)를 단일 근거로 한다. `X-User-Role`은 표시용 신원 레이블로 전달되나(aib-auth 역할은 표시 목적, 고정 enum 폐지) **인가 판단의 기준이 아니다**. 권한 게이팅은 §2.5의 scope 모델(`omnihub:resident` / `omnihub:critical`)을 따른다.

> **중요:** Tyk 헤더 주입은 **Tyk를 경유하는 웹/모바일 클라이언트 경로에 한정**된다. Telegram/Discord 메신저 봇은 Tyk를 거치지 않으므로 인바운드 경로에 `X-User-*` 헤더가 존재하지 않는다. 메신저 봇 신원 확인은 §2.3을 참조한다.

---

## 2. AIBLab Zero-Trust Auth Platform (`aib-auth`) 연동

OmniHub는 자체 JWT 발급 및 서명 관리를 배제하고, `aib-auth` 플랫폼의 `auth-server` 서비스와 백채널로 연동한다.

> **aib-auth 경로 규약 (D23-2 검토):** 엔드포인트는 그룹별 top-level — `/auth/*`(사용자 인증·OTT 발급·elevate)·**`/internal/*`(S2S 백채널 — `/auth/*`의 형제, 중첩 아님)**·`/admin/*`·`/setup/*`. 예: OTT 검증=`/internal/ott/verify`, 프로필=`/internal/users/{id}/profile`, scope=`/internal/users/{id}/scopes`. 배포 시 **BASE_PATH(Tyk target_url 정렬)가 접두**된다(본 문서는 `/api` 기준 표기). S2S 인증=**Client Credentials Bearer**(X-Service-Key 폐기 확정).

### 2.1 S2S 백채널 수동 연동 규격

`aib-auth` 플랫폼의 공식 서버 간(S2S) 백채널 SDK는 **Node.js (`@aiblab/auth-backend-sdk-node`)**와 **Java (`com.aiblab:auth-server-sdk-java`)** 진영만 공식 배포 패키지를 제공한다.

**Go(Gateway) 환경은 공식 SDK 미지원 타언어 영역**으로 분류된다. **Gateway(Go)에만 단일하게 수동 S2S 연동을 직접 이식(Custom Implementation)**하여, 외부 `auth-server` 연동 채널을 단일화하고 획득한 프로필 데이터를 제어망 Redis 공유 캐시에 미러링한다. **Python(Agent)은 S2S Client 구현 대상에서 완전 배제**되어 외부망 연결 종속성을 배방한다.

#### S2S 인증: Client Credentials Flow

모든 S2S 백채널 호출은 `X-Service-Key` 마스터 키 방식이 **보안 청산되어 제거**됐다. 반드시 OAuth 2.0 Client Credentials Flow로 Bearer 토큰을 발급받아 사용해야 한다.

```
POST /idp/auth/token
Content-Type: application/json

{ "grant_type": "client_credentials", "client_id": "<S2S_CLIENT_ID>", "client_secret": "<S2S_CLIENT_SECRET>" }

→ 200 OK: { "access_token": "eyJ...", "token_type": "Bearer", "expires_in": 3600 }
```

이후 Gateway가 수행하는 모든 S2S 내부 API 요청에 `Authorization: Bearer <access_token>` 헤더를 주입한다. Gateway(Go)는 토큰을 Thread-safe하게 캐싱하며, 만료 10초 전 동기식으로 재발급한다.

#### 월패드 baseline = Gateway 신원-매핑 (2026-06-21 확정 — aib-auth 무변경)

**aib-auth는 `/internal/*`를 Tyk로 노출하지 않으므로(내부망 전용 백채널), 월패드가 그것을 직접 호출하면 토폴로지 구멍이 된다.** 따라서 월패드는 **`/internal`에 일절 닿지 않고**, 자신을 식별하는 평범한 `client_credentials` 토큰(`sub=wallpad-s2s`, `role=SERVICE`) **하나**로 Tyk/Gateway 공개 경로만 사용한다. 인가는 **Gateway가 단일 정책지점**으로서 수행한다:

- **baseline 보기/제어·실시간**: Gateway가 auth 경계에서 **월패드 client 신원**(Tyk 주입 `X-User-Role=SERVICE` + 알려진 `wallpad-s2s` client_id; WS는 in-band 토큰을 Gateway가 로컬 검증)을 인식해 **세션 scope `omnihub:resident`를 주입(매핑)**한다(1개소). 이후 다운스트림 인가는 전부 기존 scope 게이팅 그대로(균일). critical·admin은 매핑에 **미포함** → 공용 월패드 구조적 제외 불변식(§9, `frontend.md §11-10`) 자동 충족.
- **PIN 위임(chat)**: Gateway 중개(§2.9 (B)). 월패드는 Gateway PIN 라우트만 호출하고, `/internal/token/pin`은 **Gateway가 자기 S2S 자격으로** 대행한다.

> **월패드 client 토큰 부트스트랩 = Gateway 네트워크-게이트 브로커(2026-06-30 확정):** 월패드는 **공용 브라우저 빌드라 `client_secret`을 번들에 담지 않는다**(서빙 JS 평문 노출 회피). 대신 Gateway가 **키리스 브로커 `GET /api/wallpad/bootstrap-token`**을 제공한다 — secret은 **Gateway 서버측 env(`WALLPAD_S2S_CLIENT_SECRET` — auth-server 가 `wallpad-s2s` 를 시드한 동일 `.env` 값이어야 함)에만** 두고, Gateway가 client_credentials 교환(`POST {AUTH_SERVER_URL}/auth/token`, 내부 직접)을 **대행**해 **그 결과 client JWT만** 브라우저에 반환한다. 반환 토큰은 **aib-auth가 발급한 진짜 `wallpad-s2s` client JWT 그대로**라 이후 REST(Tyk `X-User-Role=SERVICE` 신원-매핑)·WS(`VerifyServiceToken` ④[B]) 검증 경로는 **무변경**(D26 #2·#3) — 부트스트랩 *출처*만 바뀐다(브라우저 직접 → Gateway 대행). **게이트 = 신뢰 네트워크 한정**(브라우저에 자격 없음 → 임의 호출자의 월패드 토큰 탈취를 네트워크 경계로 차단): Gateway가 `WALLPAD_BOOTSTRAP_TRUSTED_CIDR`(env, **쉼표구분 CIDR 목록** — 컨테이너=Docker 사설망·비컨테이너 dev=loopback 동시 수용; 미설정·전부오설정=fail-closed 500)에 대해 호출자 IP를 검사하고 미스 시 403(또는 동등하게 Tyk IP allowlist). 단일세대 LAN=신뢰경계 전제이며, 잔여 위험(같은 LAN 악성기기)은 월패드 매핑이 resident baseline뿐이라 폭발반경이 제한된다(§9). **per-device 자격은 도입하지 않는다**(단일 `wallpad-s2s` 기기-신원 모델 보존). 구 "월패드 브라우저가 직접 `client_credentials` 호출"(아래 §4·`frontend.md §4`) 서술은 본 브로커로 정정한다.
>
> **Tyk 1차 게이트 구현(2026-06-30, 라이브 실증):** 키리스 라우트는 전용 Tyk 앱 `deploy/tyk-apps/omnihub-wallpad-bootstrap.json`(`use_keyless:true`, listen_path `/api/wallpad/bootstrap-token`)으로 노출한다(`/api/*`는 기본 JWT 게이트라 미등록 시 Tyk가 400 차단 — `omnihub-setup-status.json` 패턴 동일). 이 앱은 **inbound `X-Forwarded-For`를 strip**(`global_headers_remove`)하고 X-User-*/X-Client-Id 도 strip(신원 스푸핑 차단)한다 → Tyk가 재주입하는 **실 클라이언트 IP만** gateway에 도달하므로 XFF first-hop 스푸핑이 **무력화**된다(라이브 검증: 임의 XFF 헤더 무시, gateway가 실 IP 관측). 이로써 §의 "XFF 스푸핑 잔여 위험"은 **Tyk 계층에서 1차 차단**된다(gateway CIDR 체크는 defense-in-depth·dev 게이트). 잔여 배포 전제 = gateway 포트 비직접노출(compose는 Tyk만 8080 퍼블리시·gateway는 내부망 전용으로 충족)·prod CIDR을 키오스크 서브넷으로 한정.

> **per-client scope·audience 분리(구 D-1)는 폐기(2026-06-21)**: aib-auth에 표준 per-client scope를 (재)도입하는 대신, **Gateway 신원-매핑**으로 동일 효과를 달성한다 — aib-auth 표면을 늘리지 않고(외부 의존 무변경), 복잡도를 통제 쉬운 우리 코드(Gateway)에 둔다. 월패드 토큰은 scope·audience 분리 불요.

> **Tyk·Gateway 신원-매핑 배선(확정 2026-06-21, D26 #2 구현)**: 월패드 client 토큰과 사용자 토큰은 **둘 다 동일 RS256 키 서명 JWT**라 단일 `omnihub-gateway.json`(`/`)이 양쪽을 검증한다 — 별도 Tyk 앱 불요(공유 경로는 토큰 종류로 이중 라우팅 불가하므로 분리 자체가 불가). 차이는 클레임뿐이며 **1차 소스로 확정**: client 토큰은 `role`(단수)=`SERVICE`(`auth-server-go token.go:248`)·사용자 토큰은 `roles`(복수)이고 `role` 단수는 **없음**(`token.go:509`). 따라서 Tyk `X-User-Role ← jwt_claims_role`(단수) 주입은 **사용자=빈 값·월패드=`SERVICE`** → 그 자체로 service 토큰 판별자다.
>   - **Tyk 변경 = `X-Client-Id ← jwt_claims_client_id` 주입 1줄 + `global_headers_remove`에 동일 추가**(안티-스푸핑). `X-User-Role`·기타 헤더는 무변경. aud 미강제(user 토큰은 `role≠SERVICE`로 Gateway가 거부, `gateway-s2s`는 Tyk ingress 미도달 → 정책지점은 Gateway 단일; aud 강제는 #8식 config drift 위험만 더함).
>   - **Gateway 분기**(`authenticate()`, AND 결합): `X-User-Role=="SERVICE" && X-Client-Id==WALLPAD_S2S_CLIENT_ID` → `omnihub:resident` 기기 세션 합성(`user=null`, `IsWallpad=true`). `SERVICE`이지만 비-월패드 client_id는 공개 경로 신원 없음 → **401 fail-closed**. scope는 코드 합성(service 토큰엔 scope 클레임 없음, coarse)이라 critical·admin 미포함 → 공용 월패드 구조적 제외(§9) 자동.
>   - **`WALLPAD_S2S_CLIENT_ID`** = 공개 식별자(비밀 아님), 평문 config, 기본 `wallpad-s2s`(seed 정본값). **배포 검증**: 신규 client_id 주입이 작동하려면 client 토큰의 `policy` 클레임이 `omnihub-gateway-api`에 바인딩된 유효 Tyk 정책에 매핑돼야 함(아니면 Gateway 도달 전 401) — 배포 시 실측.

#### Gateway S2S 구현 요구사항

1. **Trace ID Relay**: 수신한 `X-Request-Id` 및 `X-Correlation-Id`를 비동기 컨텍스트(`context.Context`)에 보관하고, 아웃바운드 S2S 호출 시 두 헤더를 릴레이 주입한다. `X-Correlation-Id` 누락 시 `X-Request-Id` 값으로 폴백. (이는 **동기 경계** 부분 — trace 전파 전체 정본 계약[비동기 경계·루트 ID 생성·공유 logger]은 `ipc-contracts.md §8.5`, D23-6 X5.)
2. **인메모리 ETag 캐시**: 단일 사용자 프로필 조회 API(`GET /api/internal/users/{id}/profile`) 호출 시 TTL 60초 + `If-None-Match` / `304 Not Modified` 조건부 캐싱을 Go Gateway에 Thread-safe하게 구현한다.
3. **Redis 프로필 캐시 미러링**: Gateway가 조회/갱신한 사용자의 동적 프로필(`profile_data`) 데이터를 제어망 Redis Hash `omnihub:state:home:profiles`에 `[user_id] -> JSON string` 형태로 즉각 미러링 적재한다. Agent 및 타 마이크로서비스는 오직 제어망 Redis 캐시를 조회하여 사용자 프로필 상태를 획득한다.

#### WebSocket 핸드셰이크 흐름

브라우저 표준 WebSocket API는 커스텀 헤더 주입이 불가능하다. JWT를 Query Parameter에 실으면 로그·히스토리에 노출되고, OTT를 쿼리에 실어도 OTT가 URL에 남는다. 따라서 **연결은 keyless로 열고, 인증은 연결 후 in-band 메시지로 인증 토큰**(사용자=OTT / 월패드 baseline=client 토큰, ④)을 전달한다(URL에 비밀 0). 핸드셰이크와 주기 재인증이 동일 메커니즘으로 통일된다(D23-2 G4·G5).

```
[A] 사용자 세션 (웹/모바일, 또는 월패드 PIN-chat) — OTT 경로
① [Browser / Mobile / 월패드(PIN 위임 후)] → auth-server (직접)
   POST /idp/auth/ott/issue
   Authorization: Bearer <사용자 JWT>        ← USER 토큰 전용 (IssueOTT=authenticateUser, S2S/기기 토큰 거부)
   { "scope":"tmp:auth:ws:execute", "token_type":"UUID", "ttl_seconds":60 }
   → 201: { "token": "<OTT>" }
   ※ OTT 발급은 auth-server가 직접 처리. Gateway는 ③의 검증(verify)만 담당.

[B] 월패드 baseline 세션 (무PIN) — client 토큰 경로 (W1, 2026-06-21)
   OTT 없음. 월패드는 ③에서 자신의 client 토큰(sub=wallpad-s2s 식별, scope·user 없음)을 제시 → Gateway가 신원→omnihub:resident 매핑(④[B]).

② [Browser / Wallpad] → Tyk Gateway
   wss://gateway/ws                    ← keyless 연결 (URL에 토큰 없음)

③ [Browser / Wallpad] → Gateway (연결 직후 첫 in-band 메시지)
   { "type":"auth", "token":"<OTT | client 토큰>" }
   ※ 인증 데드라인(예: 5초) 내 유효 auth 메시지가 없으면 Gateway가 연결 종료.
     미인증 동시연결 상한으로 자원 소모 방어.

④ [Gateway] 토큰 종류 판별 → 세션 바인딩
   • OTT        → auth-server S2S VerifyOneTimeToken(token,"tmp:auth:ws:execute")
                  → user{id,name}·user_scopes[] (roles[] 무시) + OTT 즉시 소멸 → 사용자 세션 바인딩(단일콜)
   • client 토큰 → Gateway 로컬 JWT 검증(aib-auth pubkey, role=SERVICE + wallpad client_id 확인)
                  → 신원→omnihub:resident 매핑 → 기기 세션 바인딩(scopes=[omnihub:resident], user=null) — S2S verify 불요
   → 이후 chat·device_state는 바인딩 scope로 인가(Agent 도구). 실패 시 연결 종료

⑤ 주기 재인증 (in-band, ~15분 창) = **같은 신원 토큰 갱신만**: 앱/월패드가 같은 신원의 새 토큰
   (OTT/client) 재전송 → ③ 동일 메시지 → Gateway 재바인딩(name·scopes·신선도 갱신, **연결 유지·끊김 없음**).
   동일-세션 가드(`id==기존 userID`)로 신원 교체는 거부 → **신원 전환은 ⑤이 아니라 재연결**이다(아래).
   • 세션 무효(로그아웃/만료/기기 비활성화) 시 재인증 누락 → 창 만료 시 Gateway close
```

> **신원 전환 = 재연결(끊김 없음 아님), single-use OTT 강제 (확정 2026-06-21).** OTT는 verify 시 **원자적 1회 소비**(`ott.go` VerifyInternal)이므로 *기존 소켓에 OTT를 ⑤ 재전송*하면 OTT가 소비된 뒤 id-불일치로 close되어 **그 OTT로 재연결도 불가**하다. 따라서 신원 전환(월패드 baseline↔PIN-chat, frontend 재로그인)은 전부 **새 WS 연결 + first-auth(③④)** 로 한다 — 단일 WS는 한 신원만 건다.
>   - **월패드 baseline→PIN-chat 승급**: §2.9로 OTT 획득 → **새 user WS** first-auth. 기존 device WS에 재전송 금지.
>   - **PIN-chat→baseline 강등**: PIN 사용자 토큰은 600s·refresh 없음이라 신선도 만료 시 user WS가 close된다 → 월패드는 상시 보유한 client 토큰으로 baseline 복귀(client 토큰은 PIN 세션과 독립·불멸).
>   - **권장 월패드 클라이언트 패턴 = baseline device WS 상시 + PIN-chat user WS 임시 오버레이**: 같은 `/ws` endpoint에 두 연결을 운용한다(둘 다 `wsClients` 등록·`broadcastToAll` 수신·id별 `ws_active` refcount 분리). chat 만료 시 **user WS만 닫히고 device WS는 무중단** → device_state·baseline 화면이 깜빡임 없이 유지되고 chat 패널만 "PIN 재입력"으로 복귀한다. (단일-소켓 재연결도 동작하나 잠깐 끊김 — 오버레이가 우월.) **endpoint 분리 아님**: 연결 수는 클라이언트 선택이고 Gateway는 무변경으로 지원한다.

> **verify 응답 (aib-auth — 정본 스펙 `0.0.0-dev`, 버전 핀 없이 능력 기준 의존; `swagger.json` 대조 검증 v0.11.0 2026-06-18, user 객체 `username` 가산 v0.17.0 2026-07-04):** `{ active, user:{id, username, email, name}, roles[], groups[], user_scopes[], scope, metadata }` (**v0.11.0 와이어 전면 snake_case** — `userScopes`→`user_scopes`. **v0.17.0**: 로그인 식별자 email→`username`(불변), user 응답 객체·JWT 클레임에 `username` 가산 — email 은 연락·복구 앵커로 존속). OmniHub는 `user.{id,name}` + `user_scopes[]`(active 권한)만 쓰고 `roles[]`는 무시(인가=scope). **verify가 name+user_scopes를 포함하므로 WS 경로의 별도 scope 조회는 불요**(단일콜). `omnihub:critical`은 elevatable이라 verify.user_scopes(active)엔 미포함 — `/internal/users/{id}/scopes`는 `{ user_id, active[], elevatable[] }`로 분리 반환(critical=elevatable)하며, 승격(`/auth/token/elevate`) 후 토큰에 반영되어 재인증 시 바인딩. **월패드 2모드 (W1, 2026-06-21 정정)**: baseline 보기/제어·실시간 `device_state`는 **Gateway가 월패드 client 신원→`omnihub:resident` 세션 scope로 매핑**해 동작한다(REST=Tyk 경유 식별·WS=in-band client 토큰 Gateway 로컬 검증, ④[B]) — **사용자 없음(기기 신원)·aib-auth scope 무관**. **chat은 사용자 PIN 위임(Gateway 중개, §2.9 (B))**으로 실사용자 신원을 바인딩한다. ⚠️ 과거 "device login 시 `auto_grant`로 대표거주자 `omnihub:resident` 주입(Verify)" 서술은 **aib-auth 미실재 동작이라 폐기**(2026-06-21 1차소스 검증): ① client-credentials 토큰엔 `scopes` 클레임 자체가 없고(`token.go` issueClientToken), ② `IssueOTT`는 `authenticateUser`로 **USER 토큰 전용**(S2S 거부)이며 요청 구조체에 `auto_grant` 필드가 없고 OTT는 항상 호출 USER에 바인딩(`ott.go`·`helpers.go`), ③ `auto_grant`는 RoleScope→USER 속성이지 client 주입 기능이 아니다. 표준 OAuth **per-client scope(D-1)**로 대체.

> **④[B] client 토큰 로컬 검증 = aib-auth 공식 절차 (정본 `s2s_manual_integration_guide §5`, v0.14.0).** keyless WS는 **게이트웨이 우회 경로**(Tyk 헤더 주입 없음)이므로 Gateway가 in-band client 토큰을 **스스로 무상태 검증**한다. 이는 aib-auth가 공식 문서화한 "수신 client token 로컬 검증"이며, 공식 Node/Java SDK의 **`verifyServiceToken()`/`requireServiceToken()`** 와 동일 계약(서버 `utils.VerifyServiceToken`+`S2sAuthMiddleware` 미러)이다. **introspection 엔드포인트는 aib-auth가 명시 기각**(v0.14.0 `s2s_sdk_local_verification_design` — 검증마다 auth-server per-request 의존/SPOF, 단명(15분)·폐기범위 밖 토큰엔 실시간 폐기 이득 없음) → **위임검증이 아니라 로컬 검증이 정본**.
>
> **검증 계약 (§5①~⑥, fail-closed)**: ① **JWKS** `GET <AUTH_SERVER_URL>/auth/.well-known/jwks.json`(표준 JWK `kty=RSA·n·e·kid·alg=RS256·use=sig`, `Cache-Control: max-age=60`+ETag) → **kid별 메모리 캐시·동시조회 합치기·unknown-kid 시에만 refetch**; ② `alg==RS256` **강제**(`none`·`HS*` 즉시 거부 — alg confusion 방지), header `kid`로 키 선택(없으면 거부); ③ RS256 **서명** 검증; ④ **표준 클레임**: `iss==urn:aiblab:auth`(JWTIssuer) + `aud ⊇ urn:aiblab:internal`(JWTInternalAudience — **user audience 토큰 거부**) + `exp` 필수·미만료(시계오차 ~30초 허용); ⑤ **용도 클레임**: `typ=="ServiceAccessToken"` + `role=="SERVICE"`; ⑥ 통과 시 `client_id`로 호출 서비스 식별. 검증 불가(JWKS 조회 실패·unknown kid·임의 실패)는 **수용 말고 401 거부**(RFC 6750 `WWW-Authenticate: Bearer error="invalid_token"`). → `client_id == 월패드(wallpad-s2s)`이면 `omnihub:resident` **기기 세션(user=null)** 매핑. service 토큰엔 scope 클레임이 없어(coarse) scope는 매핑 상수다.
>
> **구현(완료 2026-06-21, D26 #3) = §5③ 권장 라이브러리**(Go: `golang-jwt/jwt/v5` + `MicahParks/keyfunc/v3`(JWKS)). §5는 "서명·JWKS·키회전·동시성을 직접 구현하면 보안 결함이 생기기 쉽다"며 **hand-roll을 명시 금지** — `auth_s2s/verify.go` `VerifyServiceToken`이 §5①~⑥을 fail-closed로 처리한다.
>   - **WS 배선**(`gateway/main.go`): 공유 헬퍼 `resolveWSToken`(first-auth·재인증 ⑤ 양쪽 호출)이 in-band 토큰을 판별한다 — `looksLikeJWT`(2 dots=client JWT / 0=OTT UUID) → [B]면 `VerifyServiceToken` + `client_id==WALLPAD_S2S_CLIENT_ID` → `omnihub:resident` 기기 세션(`id=client_id`, user=null), 아니면 [A] `VerifyOneTimeToken`. 비-월패드 SERVICE·위조·만료는 close.
>   - **chat 게이트(불변식)**: 월패드 baseline 기기 세션은 **보기(sync)·제어(control)만** 허용하고 **chat은 `pin_required`로 거부**한다 — chat은 `user`(scopes)를 Agent로 넘겨 도구를 호출하므로, 기기 신원(합성 resident)으로 통과시키면 PIN 없는 권한 우회가 된다. 실사용자 바인딩은 PIN 위임(§2.9) 후에만(승급 = OTT 재인증). prefetch도 실사용자만(기기엔 aib-auth 프로필 없음). 일반 control(`InvokeCommand`)은 REST `handleControl`와 동일하게 **resident 레벨**이라 기기 세션 허용이 정상(승격 아님).
>   - **§9 critical 제외가 성립하는 근거(load-bearing)**: 월패드 critical 제외는 (a) 신원-매핑에 `omnihub:critical` 미포함 + (b) **WS 메시지 타입에 critical-op이 부재**(guest-access·삭제는 critical-게이트된 REST 전용 라우트, WS 루프는 auth·sync·control·chat뿐)에 의존한다. ⚠️ **향후 WS에 guest-access/delete류 메시지 타입을 추가하면 반드시 해당 경로를 `omnihub:critical`로 scope-gate**해야 이 불변식이 유지된다. (커미셔닝은 2026-06-22 resident로 하향돼 critical-제외 집합에서 빠짐 — 월패드의 *기기 추가*는 허용·수용, §2.5 개정 노트.)
>   - **승급 = 재연결(transition 아님)**: baseline→PIN-chat 승급은 재인증 ⑤이 아니라 **새 WS first-auth**로 한다(위 "신원 전환 = 재연결" 참조). 동일-세션 가드는 같은 소켓의 신원 교체를 거부해 이를 강제한다. OTT 출처 = `/api/wallpad/chat-auth`(#4, 구현 완료). 권장 클라이언트 = baseline device WS 상시 + chat user WS 오버레이.

> **보안 이점:** OTT는 60초 TTL + 1회 소멸이므로 탈취해도 재사용 불가. Replay Attack 원천 차단.

> **aib-auth WS 가이드와의 차이 (D23-2 G4):** aib-auth `websocket_grpc_integration_guide`는 query-param 토큰(`?token=`) + 핸드셰이크 1회 인증(이후 Tyk JWT 만료에만 의존)을 기본 패턴으로 제시한다. OmniHub는 이를 넘어 **keyless 연결 + in-band OTT + 주기 재인증**을 채택했다 — ① URL 토큰 노출 제거, ② 세션 신선도 15분 상한 확보. verify(`/internal/ott/verify`)는 OTT 전달 방식과 무관하게 동작하므로 aib-auth와 완전 호환된다(OmniHub 측 강화).

### 2.2 OTT (One Time Token) 기반 운용 Scope

`auth-server` OTT 엔진은 **토큰 단위로 용도를 격리**한다. scope 불일치 시 `403 Forbidden`, 이미 소모된 토큰은 `410 Gone`을 반환하여 Replay Attack을 원천 차단한다.

#### ① `tmp:auth:ws:execute` — WebSocket 연결 티켓

```
발급: POST /idp/auth/ott/issue
      { "scope": "tmp:auth:ws:execute", "token_type": "UUID", "ttl_seconds": 60 }
검증: POST /api/internal/ott/verify
      { "token": "<OTT>", "expected_scope": "tmp:auth:ws:execute" }
```

#### ② 메신저 봇 페어링 — OTT 폐기, 프로필 self-assert (D23-4 N1 해소)

> ✅ **갭 해소 (D23-2 이월 → D23-4 N1):** `device_pairing`/`messenger_pairing`은 둘 다 aib-auth OTT scope enum에 없었다. **OTT 페어링 자체를 폐기**한다 — 메신저 봇 신원 바인딩은 OTT가 아니라 **로그인 사용자가 웹 프로필에 메신저 ID를 self-assert**하는 방식으로 만든다(`integration-messengers.md §2.3`). 따라서 메신저용 OTT scope는 불필요하다(WS 경로 OTT `tmp:auth:ws:execute`는 그대로 유효). 바인딩 정본=aib-auth 평탄 키 `account_telegram`·`account_discord`(2026-06-29 평탄화), 역조회는 §2.3.

### 2.3 메신저 봇 신원 조회 — aib-auth 프로필 바인딩 (D23-4 N1)

메신저 봇 경로는 Tyk를 거치지 않는다. 신원 바인딩(`externalId → user_id`)의 정본은 **aib-auth profile definition 의 평탄 스칼라 키 `account_telegram`·`account_discord`**다(2026-06-29 — 구 중첩 `profile_data.accounts` 객체에서 평탄화: profile-definitions.json 에 OBJECT fieldType 이 없어 다른 필드와 동일하게 STRING 정의로 다루고, S2S search 가 flat key 만 매칭하는 제약도 해소). Gateway 가 PUT write-through 시 이 평탄 키들을 **민감정보 제외 투영** `omnihub:state:home:messenger_routing` 의 nested `accounts:{telegram,discord}` 형태로 **조립**해 미러링한다(`auth_s2s.projectMessengerRouting`). Messenger 는 이 투영의 로컬 역색인으로 양방향을 해석하는 **무상태** 서비스다(`messenger_links` 폐기). 역조회가 S2S로 필요하면 aib-auth `GET /internal/users/search?profileKey=account_telegram&profileValue=...`(flat key 매칭, 이제 정합)도 가능하나, 평시엔 투영 미러로 per-message 호출을 피한다.

상세 인바운드/아웃바운드(채널 선택·quiet)는 `integration-messengers.md §2.1·§2.2`.

### 2.4 `users` 테이블 완전 제거

OmniHub Gateway SQLite에 `users` 테이블을 두지 않는다.

- **인가**: Tyk 주입 헤더(`X-User-Scopes`, 공백 구분 문자열·verbatim — §2.5)를 신뢰하여 scope 기반으로 즉각 수행한다(§2.5). 별도 권한 테이블을 두지 않는다.
- **메신저 페어링 정보**: **aib-auth profile 평탄 키 `account_telegram`·`account_discord`가 정본**(D23-4 N1, 2026-06-29 평탄화). Gateway가 nested `accounts`로 조립해 민감정보 제외 투영 `messenger_routing`으로 미러링하고 Messenger는 무상태로 소비. `gateway.db`·Messenger SQLite(`messenger_links`)에 두지 않는다.

> **좁은 예외 (D23-2 G2):** 모바일 백그라운드 재실 하트비트용 **기기 presence 토큰**은 Gateway SQLite `presence_devices`(db-schema §2.4, 해시→user_id)에 보관한다. aib-auth에 장수명 기기 토큰 primitive가 없어 Gateway가 발급·검증(HA webhook식). 이는 **사용자 auth/권한 저장소가 아니라** presence 기록 전용·비보안·저위험 device 자격증명이며, 위 "권한 테이블 없음" 원칙의 명시적 한정 예외다.

### 2.5 Scope 기반 인가 모델 (D9 — 확정)

인가는 Tyk가 주입한 `X-User-Scopes` 헤더(JWT `scope` 클레임)를 단일 근거로 한다. Gateway는 각 엔드포인트마다 `authorize(w, r, requiredScope)` 헬퍼로 게이팅한다. `role` 헤더는 신원 표시 용도로만 남으며 인가에 사용하지 않는다.

> **와이어 포맷 (aib-auth v0.15.0 정합 2026-06-23 — scope 클레임 RFC 정렬):** `X-User-Scopes`와 `X-User-Groups`는 **포맷이 서로 다르다.** aib-auth v0.15.0이 scope 클레임을 RFC 정렬(RFC 9068 §2.2.3.2 / RFC 8693 §4.2)하면서 갈라졌다.
> - **scope (문자열):** aib-auth가 JWT 배열 클레임 `scopes` → **단수·공백 구분 문자열 `scope`** 로 변경. Tyk는 문자열 클레임을 **verbatim(인코딩 없음)** 통과시킨다. `scope "admin:* omnihub:resident"` → `X-User-Scopes: admin:* omnihub:resident`. Tyk 매핑 우변도 `jwt_claims_scopes` → `jwt_claims_scope`로 정렬(좌변 헤더명 `X-User-Scopes`는 유지).
> - **groups/roles (배열):** aib-auth가 **배열 유지**(RFC 9068 §7.2.1 / SCIM). Tyk가 `$tyk_context.jwt_claims_groups`로 배열을 헤더에 렌더할 때 **콤마 결합 + URL 인코딩**이 발생한다. `groups ["omnihub-residents"]` → `X-User-Groups: omnihub-residents`(단일 값은 괄호·콤마 없음), `["a:b","c:d"]` → `a%3Ab,c%3Ad`.
>
> **배경:** v0.15.0 이전엔 scope도 배열이라 Tyk가 콜론을 URL이스케이프(`admin:*`→`admin%3A%2A`)해 모든 scope-게이팅 `/api/*`가 깨졌다(월패드·MockAuth는 코드 합성이라 예외). RFC 8693 §4.2가 `scope`를 *space-separated* 문자열로 규정하므로, aib-auth가 scope 클레임을 단수 공백 구분 문자열로 발급해 근본 해소했다. roles/groups는 표준상 배열이라 그대로다.
>
> Gateway는 **포맷별로 파서를 분리**한다: `parseScopeHeader`(X-User-Scopes — `strings.Fields`로 공백 분리·**디코드 없음**, verbatim) / `parseTykHeaderList`(X-User-Groups — **콤마 분리 후 토큰별 URL 디코드**, 배열 클레임용). 회귀 가드 = `TestParseScopeHeader`(공백 구분·verbatim) + `TestParseTykHeaderList`(콤마+URL 인코딩 배열), 핸들러 테스트는 `tykScopes()`(공백 join)·`tykGroups()`(콤마+인코딩) 헬퍼로 각 헤더의 Tyk 실포맷을 주입한다(과거 JSON 리터럴 주입이 이 버그를 가렸다).

#### Scope 종류

| Scope | 의미 | 부여 방식 |
|---|---|---|
| `omnihub:resident` | 거주자 baseline — **모든 보호 라우트의 단일 게이트**(조회·제어·일반 CRUD). 전 거주자가 보유 | aib-auth seed가 전 거주자에게 부여 (로그인 JWT 항시 포함). 역할 `resident`는 표시용 레이블일 뿐 인가 미사용 |
| `omnihub:critical` | 고위험 승격 — 게스트 도어 PIN·파괴적 삭제·확장 remove(deprovision, D20) | PIN/MFA 승격 5분 단기 토큰 |

#### `authorize()` 게이팅 (2계층 — 단일 멤버십 검사)

`authorize(w, r, requiredScope)`는 다음 순서로 검증한다(모델 A — 2계층, D23-2 G1).

1. **신원 검증**: `authenticate()`로 Tyk 주입 헤더에서 세션을 추출한다. 실패 시 `401 Unauthorized`.
2. **요구 scope 멤버십 단일 검사**: `requiredScope`(라우트별 `omnihub:resident` 또는 `omnihub:critical`)의 보유 여부 **하나만** 판단한다 — `containsString(session.Scopes, requiredScope)`. 미보유 시 `403 Forbidden: insufficient scope`. (`services/gateway/main.go:787-802`.)

> **⚠️ 보안 노트 — baseline 독립강제는 미구현(방어심도 갭):** 위 검증은 **요구 scope 멤버십 단일 검사**일 뿐, critical 라우트가 `omnihub:resident` baseline을 **독립적으로 추가 강제하지 않는다**. 즉 코드에는 "①신원 → ②resident baseline 강제 → ③critical 추가요구"의 별도 3-step이 존재하지 않는다. **실무상 무해**한 근거는 **승급 토큰이 `omnihub:resident`와 `omnihub:critical` 두 scope를 동시 운반**한다는 점이며, 이는 **1차 소스로 검증됨(2026-06-23)**: elevate 토큰 scope = `autoGrant(baseline) ∪ requested(critical)`(aib-auth `token.go` ElevateToken 477-485 — auto-grant role scope를 먼저 채운 뒤 requested를 합집합) + 시드에서 `omnihub:resident` `auto_grant:true` / `omnihub:critical` `auto_grant:false`(elevatable)(`deploy/auth/config/omnihub-seed.json:12-13`). 따라서 **critical 단독·resident 누락 토큰은 정상 발급 불가**(월패드 경로도 `impersonation_ceiling:["omnihub:resident"]`로 critical 자체 차단, §2.9). 잔여 위험은 **정상 운영 밖**뿐 — JWT 위조(서명 침해) 또는 시드 오설정(resident를 `auto_grant:false`로 변경). baseline 독립강제(②)는 그 비정상 케이스(JWT 위조·시드 오설정)만 추가 방어하는데, 검증된 토큰 불변식상 실효가 낮아 **의도적 미적용 결정(2026-06-23)** — 적용하지 않는다. (위조·오설정은 JWT 서명 무결성·시드 관리라는 별도 통제 영역.)

인가는 정본 매트릭스(DESIGN.md D9 §2 — 2계층)를 따른다: **일반 작업(조회·제어·일반 CRUD·커미셔닝)** 은 `omnihub:resident`(전 거주자 보유)로, **고위험 소수(게스트 도어 PIN·DELETE 기기/공간)** 와 **확장 remove(deprovision)**(D20)는 `omnihub:critical`로 게이팅한다. `omnihub-residents` 그룹은 파싱만 하며 게이팅에 쓰지 않는다(§2.6). 킬스위치는 제거됨(elevation 메커니즘 보존).

#### 엔드포인트별 요구 인가 (정본 매트릭스 정렬 — D21-12)

| 분류 | 해당 엔드포인트 | 요구 인가 |
|---|---|---|
| **읽기** | GET `/api/spaces`, `/api/devices`, `/api/automation/rules`, `/api/automation/suggestions`, `/api/health/services` | `omnihub:resident` (거주자) |
| **기기 제어** | POST `/api/devices/control`(Gateway→Matter 직접, D21-11) · WebSocket chat 경유 | `omnihub:resident` (거주자) — WS는 in-band OTT 핸드셰이크의 verify가 반환하는 `user_scopes`로 scope 바인딩(§2.1, D23-2 G5) |
| **기기 presence 토큰 발급** | POST `/api/presence/device/register` | `omnihub:resident` (거주자) |
| **재실 하트비트** | POST `/api/presence/heartbeat` | **Tyk keyless + `X-Presence-Token`** (기기 토큰 — §2.4 예외, G2). 사용자 JWT 불요 |
| **공간 변경** | POST `/api/spaces`, PUT `/api/spaces/{id}` | `omnihub:resident` (거주자) |
| **기기 할당** | PUT `/api/devices/{node_id}/{ep}` | `omnihub:resident` (거주자) |
| **기기 추가(커미셔닝)** | POST `/api/devices/commission` | `omnihub:resident` (거주자) — **2026-06-22 critical→resident 하향**(아래 개정 노트) |
| **자동화 편집** | POST `/api/automation/rules`, PATCH/DELETE `/api/automation/rules/{id}` | `omnihub:resident` (거주자) |
| **자동화 제안 처리** | POST `/api/automation/suggestions/{id}/approve` · `/reject` | `omnihub:resident` (거주자) |
| **파괴적 작업** | DELETE `/api/devices/{node_id}`, DELETE `/api/spaces/{id}` | `omnihub:critical` (critical) |
| **게스트 도어 PIN** | POST/DELETE `/api/devices/{node_id}/guest-access` | `omnihub:critical` (critical) |

> **인가 모델 개정 (2026-06-13, D23-2 G1 — 모델 A):** `omnihub:resident`가 전 거주자 공통 부여라 "그룹 L1 / owner L2" 분리가 성립하지 않으므로 **단일 거주자 계층 + critical 승격**으로 정합화했다. 일반 작업=`omnihub:resident`, 물리·파괴적 소수(게스트 PIN·DELETE 기기/공간)=`omnihub:critical`. 그룹 게이팅은 폐기(파싱만). D21-12의 "조회=그룹 게이팅·CRUD=owner 2방향 하향" 시정 방향은 본 개정으로 대체된다(정본: DESIGN.md D9 §2).

> **개정 (2026-06-22 — 커미셔닝 critical→resident 하향):** 기기 추가(커미셔닝)를 `omnihub:critical`에서 `omnihub:resident`로 내린다. **근거**: critical은 PIN/MFA 승격 **5분 단기 토큰**(§2.5 표)인데, Matter 커미셔닝은 **느리고(PASE·네트워크) 실패-재시도가 빈번**해 승급 토큰이 커미셔닝 도중 만료→재승급 강요되는 실패 모드가 실재한다. 커미셔닝은 *additive*(물리 Matter 기기+페어링 코드+온넷 필요)라 파괴적/프라이버시 op(DELETE 기기·공간, 게스트 도어 PIN, 확장 deprovision)보다 위험이 낮아 거주자 계층이 적정하다. **나머지 4종은 critical 유지**(느리지 않아 승급 실용적·월패드 경계 실질 보호). **여파**: 공용 월패드(resident 매핑)가 *기기 추가*는 가능해진다(수용) — 단 삭제·도어코드·deprovision은 여전히 구조적 제외(§9·§148 불변식 유지). 모바일 커미셔닝(#3)도 승급 불요로 단순화.

### 2.6 Groups 기반 권한 세분화 — 확장 포인트 (미구현)

Groups는 scope와 직교하는 수평적 권한 그룹이다. Tyk가 JWT `groups` 클레임을 `X-User-Groups` 헤더로 주입하면 Gateway Go 코드에서 직접 파싱하여 활용한다. OPA 불필요. 현재는 파싱만 하며 인가 게이팅에는 사용하지 않는다.

> 현재 단계에서 Groups 기반 게이팅은 구현하지 않는다. §2.5의 2단계 scope 모델(`omnihub:resident` / `omnihub:critical`)이 단일 세대 규모에 충분하다. 향후 게스트 모드 등 수평 권한이 필요해지면 Group을 확장 포인트로 도입한다. 관리 UI 설계 시 그룹 배정 화면을 예약해둔다.

### 2.7 세션 킬스위치 — 제거됨

aib-auth S2S API에 토큰 revoke 백채널이 부재하여 킬스위치는 전면 제거되었다 — `/api/auth/revoke/` 라우트, `RevokeUserSessions`, S2S `revokeToken` 호출 모두 삭제. 가능한 세션 폐기 수단(`/auth/logout`, 관리자 계정 비활성화 등)과 재도입 조건은 DESIGN.md D9 §3 참조. L3 elevation 메커니즘은 보존되며, 소비자는 게스트 도어 PIN·DELETE 기기/공간·확장 remove(deprovision, D20)다(커미셔닝은 2026-06-22 resident로 하향, §2.5).

### 2.8 동적 프로필 (Dynamic Profile) 연동 규격

가족 구성원의 신원 정보뿐만 아니라 **스마트홈 전용 정보, 극비 민감 정보(건강 상태, 복약 정보, 인지/의존 수준) 및 자동화 선호도 설정(선호 온/습도, 조도, 시간 주기)**까지 모두 `aib-auth` v0.5.0의 동적 프로필(`profile_data`)로 전면 이관하여 일원화 관리한다.

#### ① 동적 프로필 정의 스펙 (`config/profile-definitions.json`)
가입 및 개인정보 수정 단계의 사전 유효성 검증(Validation) 및 동적 UI 렌더링에 사용된다. 5초 주기로 파일 mtime을 대조하여 무중단(Hot-Reload)으로 투영된다.
- **수집 필드 (핵심 속성)** — ⚠️ 2026-06-29 dead 필드 제거: `birthdate`·`gender`·`emergency_contacts`(어느 소비자도 미독)를 정의·폼에서 삭제. 재추가는 소비부 도입과 동시에.
  - **역할 및 신체 제약**: 가족 역할(`role_in_family`), 연령대(`age_group`), 의존도 수준(`dependency_level`), 신체 이동성(`mobility`), 인지 수준(`cognitive_level`), 만성 질환 목록(`chronic_conditions`), 복약 스케줄(`medications`)
  - **선호도 및 스케줄**: 최소 선호 온도(`preferred_temp_min`), 최대 선호 온도(`preferred_temp_max`), 선호 작업 조도(`preferred_lux`), 기상 시각(`wake_time`), 취침 시각(`sleep_time`), 방해금지 시작 시각(`quiet_start`), 방해금지 종료 시각(`quiet_end`), 주거 공간 ID(`primary_space`)
  - **메신저 연동**: `account_telegram`·`account_discord` (STRING, provider별 외부 계정 ID) — **정의된 평탄 필드**(다른 필드와 동일). Gateway 가 PUT write-through 시 nested `accounts:{telegram,discord}` 로 조립해 `state:home:messenger_routing` 투영(민감정보 제외)→messenger 가 `(provider,external_id)→user` 역색인 재구성.
- **주요 검증 및 정규식 제약**:
  - `role_in_family`: 정규식 `^(parent|child|grandparent|other)$` 검증
  - `age_group`: 정규식 `^(infant|child|teen|adult|senior)$` 검증
  - `dependency_level`: 정규식 `^(independent|assisted|dependent)$` 검증
  - `mobility`: 정규식 `^(normal|limited|wheelchair)$` 검증
  - `cognitive_level`: 정규식 `^(normal|mild|moderate)$` 검증
  - `wake_time` / `sleep_time` / `quiet_start` / `quiet_end`: 정규식 `^(0[0-9]|1[0-9]|2[0-3]):[0-5][0-9]$` (24시간제 HH:MM 형식 제한). ⚠️ `quiet_start`/`quiet_end` 는 소비자(Gateway·messenger) 직독 키 — 구 `notification_quiet_*` 에서 개명(2026-06-29).
  - `chronic_conditions` / `medications` (자유 텍스트): `STRING` 데이터타입. Agent `core.py` 가 프로필 블록에 직독.

#### ② S2S 프로필 연동 및 Redis 공유 캐싱
- **API Endpoints**: `GET /api/internal/users/{id}/profile` (S2S 전용, Client Credentials Bearer 토큰 인증 필수, Go Gateway 주도로만 호출)
- **프로필 write (B3, 2026-06-21 — aib-auth 능력 요구)**: `PUT /api/internal/users/{id}/profile` (S2S 전용, coarse — 유효 service 토큰이 grant, 기존 `/internal` 읽기 모델과 동일). caregiver(admin:*)의 타 세대원 프로필 편집은 **Gateway가 admin:* 게이트 통과 후 자체 S2S 토큰으로 본 엔드포인트 호출 + `state:home:profiles` write-through 미러**(svc-gateway.md 구성원 프로필). aib-auth `/admin/*`는 USER admin 토큰 전용(service 토큰 aud/typ 거부)이라 Gateway S2S로 호출 불가 → 본 `/internal` write로 해소. ⚠️ coarse write는 service 토큰 보유 서비스 전원에 write 권한 → OmniHub S2S client는 gateway+wallpad 고정 집합이라 수용(blast radius 한정).
- **ETag 조건부 캐시**:
  - 동적 프로필 데이터는 DB JSON 타입으로 인덱스가 생성되지 않으므로 잦은 조회 시 성능 저하 방지를 위해 Go Gateway 단에서 **60초 TTL 인메모리 캐싱**과 서버가 내려주는 **ETag 값 기반의 `If-None-Match` 조건부 304 Not Modified** 처리를 강제한다.
  - S2S 사용자 검색(`/api/internal/users/search`) 사용 시 인덱스 부재 리스크가 있으므로 단일 세대 규모에 충분한 **`take` 최대 50 이하 제한**을 준수한다.
- **SQLite 로컬 캐시 제거 및 Redis 단일 정합**: 모든 영구 프로필 데이터가 aib-auth에 존재하므로, OmniHub Agent는 별도의 SQLite `member_profiles` 영속 테이블을 운용하지 않는다. 대신 Gateway가 S2S 쿼리로 가져온 데이터를 제어망 Redis Hash `omnihub:state:home:profiles`로 Mirroring 적재해 줌으로써, Agent 및 기타 마이크로서비스는 세션 구동 시 단일 Redis Hash 쿼리로 즉시 전체 홈 컨텍스트를 로딩한다.
- **동적 프로필 갱신 전파 (옵션 A - 확정)**:
  - 사용자가 동적 프로필을 변경하여 Gateway가 Redis Hash `omnihub:state:home:profiles`를 갱신할 때마다, 즉각 기존 통합 프로필 갱신 채널인 **`omnihub:event:home:profile_updated`**로 변경 이벤트를 발행(`PUBLISH`)합니다.
  - 이를 수신하는 타 마이크로서비스(특히 Agent)는 공간/기기 변경 이벤트와 동일하게 즉각 `self_heal()`을 가동하여 `omnihub:state:home:profiles` 전체를 메모리 캐시로 동기적으로 재스캔/재정렬하여 극단적으로 단순하면서도 원자적인 정합성을 보장합니다.

### 2.9 aib-auth v0.11.0 와이어 규약 (정합 — 2026-06-18)

aib-auth v0.11.0이 와이어 계약을 전면 정리했다. OmniHub 연동의 정합 규약:

- **와이어 필드 = snake_case (바디 한정):** 모든 요청/응답 **JSON 바디** 필드는 snake_case다(`user_scopes`·`profile_data`·`expected_scope`·`token_type`·`ttl_seconds`·`auto_grant`·`access_token`·`mfa_token`·`is_elevated`·`updated_at`·`total_pages`·`user_id`. ~~`refresh_token`~~ — v0.17.0 에서 바디 폐지, httpOnly 쿠키 이관 §2.10). **단 쿼리 파라미터는 camelCase 유지**(`/internal/users/search?profileKey=...&profileValue=...`) — 바디와 구분한다. Go S2S 클라이언트(`packages/shared-go/auth_s2s`)의 JSON 태그가 정본이며 회귀는 `client_test.go`가 가드한다.
- **JWT access-token의 scope claim = 단수 `scope` 공백 구분 문자열 (v0.15.0):** Tyk 인가 경로 매핑이 `X-User-Scopes ← $tyk_context.jwt_claims_scope`로 정렬됐다(v0.15.0 RFC 정렬, 구 배열 클레임 `scopes` 폐지 — §2.5 와이어 포맷). 좌변 헤더명 `X-User-Scopes`는 유지. 주입 **포맷**은 공백 구분 문자열·verbatim(인코딩 없음)이라 Gateway `parseScopeHeader`가 공백 분리(`strings.Fields`)로 디코드 없이 파싱한다. snake_case 전환(v0.11.0)은 **S2S 백채널 바디**에만 영향하고 Tyk 헤더 경로와 무관. roles/groups는 배열 유지(§2.5).
- **에러 envelope (M11):** S2S 에러 응답은 공통 `{ "error": "<머신코드 snake_case>", "message": "<i18n 메시지>" }`(ErrorResponse). OAuth2 토큰 엔드포인트(`/auth/token`)만 RFC 6749 형식 `{ "error": ..., "error_description": ... }`(OAuthErrorResponse). Gateway S2S는 비-200을 이 형태로 해석한다.
- **S2S 인증 = Client Credentials Bearer:** `X-Service-Key` 폐기 확정(§2.1). `POST /auth/token`(grant_type=client_credentials) → `access_token` Bearer.

#### step-up acr 정책 (현행 유지 — acr 미강제)

v0.11.0은 elevate/PIN 위임 토큰에 `acr`(aal1/aal2/aal3)를 각인한다. **OmniHub는 critical 라우트에 특정 acr 레벨을 강제하지 않는다** — `omnihub:critical` scope 보유만 게이팅한다(§2.5). acr는 전달되나 인가 판단 기준이 아니다(결정 2026-06-18).

#### PIN 위임 토큰 (`/internal/token/pin`) — 도입 확정 (2026-06-18 · 발급주체 **Gateway 중개**로 재확정 2026-06-21)

v0.11.0 primitive. 위임 인가된 S2S 클라이언트(`ImpersonationCeiling` 설정)가 사용자 PIN을 검증해 그 사용자 명의 단기 토큰(sub=대상자, acr=aal1, scope = 대상자 baseline ∩ 천장, refresh 없음)을 발급한다.

**용처 = 공용 월패드 chat의 발화자 식별.** 공용 월패드 baseline은 Gateway 신원-매핑 `omnihub:resident`로 동작하므로(§2.1 — **기기 신원, 사용자 없음**) chat에서 "누가 말하는지"를 모른다. PIN 위임으로 chat을 **실제 사용자**에 바인딩해 개인화·도구 인가·attribution을 정확히 한다. (게스트 도어 PIN은 별개 — `omnihub:critical` elevation 유지.)

**발급 주체 = Gateway 중개 (재확정 2026-06-21).** aib-auth `/internal/*`는 **Tyk 미노출 내부망 백채널**이라 월패드가 직접 호출하면 ① 토폴로지 구멍(§2.1)이고 ② 직접 호출에 필요한 **사칭 가능 secret이 공용 기기에 상주**한다. 따라서 월패드는 **Gateway PIN 라우트만 호출**하고, `/internal/token/pin`은 **Gateway가 자기 S2S 자격으로 대행**한다. **`ImpersonationCeiling`은 `gateway-s2s` 클라이언트에 부여**(`SEED_FILE`, `impersonation_ceiling: ["omnihub:resident"]`). 천장 = **거주자 baseline** → PIN-chat 사용자는 `omnihub:critical` 획득 불가(천장 밖, critical=elevatable·승격 전용 경계 유지). **✅ 보안 이점**: 사칭 가능 자격이 **공용 월패드에 부재** — impersonation 능력은 백엔드(`gateway-s2s`)에만 상주하고, Gateway가 PIN 라우트를 **월패드 client 신원으로 게이팅** + PIN은 aib-auth가 검증(lockout). 침해된 월패드의 blast radius = baseline + PIN-게이트 위임 요청뿐.

**흐름 (Gateway 중개 + keyless+in-band+verify 재사용):**
```
① 월패드: 가족 목록에서 본인 선택(user_id) + PIN 입력
② 월패드 →(Bearer: 월패드 client 토큰)→ Gateway: POST /api/wallpad/chat-auth {user_id, pin}
   Gateway: 호출자=월패드 client 신원 확인(X-User-Role=SERVICE + wallpad client_id)
③ Gateway(S2S, gateway-s2s ImpersonationCeiling) → aib-auth: IssuePinToken(user_id, pin)
   → 사용자 명의 UserAccessToken(sub=user, baseline∩천장, 600s, refresh 없음)
④ Gateway → aib-auth: POST /auth/ott/issue (Bearer=사용자 토큰, scope "tmp:auth:ws:execute") → OTT
   → Gateway가 OTT만 월패드에 반환(사용자 토큰은 Gateway가 즉시 폐기, 미반환)
⑤ 월패드 → **새 WS 연결** + first-auth { type:"auth", token:OTT } (§2.1 W1 ②③; 권장: 기존 device WS는
   유지한 채 user WS를 오버레이로 추가). ⚠️ OTT는 single-use라 **기존 device WS에 ⑤ 재전송 금지**(소비+close).
⑥ Gateway WS verify(OTT) → 실제 사용자 신원·user_scopes 바인딩 → chat 동작
   (PIN 사용자 토큰 600s·refresh 없음 → 신선도 만료 시 user WS close → client 토큰으로 baseline 복귀)
```
③④의 사용자 토큰·OTT는 **Gateway가 캐시 금지**(대상 사용자 자격증명; `IssuePinToken` 안전제약 — 세션 종료 시 폐기, §2 ephemeral PIN-identity). 사용자 토큰은 OTT 발급 즉시 폐기하고 월패드엔 **OTT만 반환**. PIN 오류(`401 invalid_pin`·`403 pin_locked` 등)는 `AsS2sError` 코드로 그대로 월패드에 전파(재시도 금지 — lockout 카운터 보호).

**구현**: Gateway가 **`POST /api/wallpad/chat-auth` 라우트 제공**(월패드 client 신원 게이트) → ③ `IssuePinToken`은 **`gateway-s2s` S2S 자격**으로(`packages/shared-go/auth_s2s`), ④ `/auth/ott/issue`는 **③이 발급한 PIN UserAccessToken을 user `Bearer`로** 호출한다(④는 S2S가 아니라 사용자 토큰 대리 호출이라 `auth_s2s` 밖 — Gateway에 user-token HTTP 헬퍼 1개 신규). **`SEED_FILE`의 `gateway-s2s` serviceClient에 `impersonation_ceiling: ["omnihub:resident"]` 정의**(런타임 admin 호출 아님 — SEED_FILE 사전 프로비저닝, D19; 정본 seed = `deploy/auth/config/omnihub-seed.json`). `IssuePinToken` Go S2S 클라이언트(`packages/shared-go/auth_s2s`, 안전제약 내장)는 Gateway가 사용. 기기 기본 보기/제어는 Gateway 신원-매핑(`omnihub:resident`)·REST resident 게이팅으로 동작한다(§2.1·§2.5). **월패드는 `/internal`에 일절 닿지 않는다.**

**소스 검증 + 강등 (2026-06-21 확정 · Option A).** 위 흐름의 aib-auth 프리미티브를 1차 소스로 전수 검증: ③ PIN 토큰은 `typ=UserAccessToken`·`aud`=일반 user audience(`token.go` `IssuePinToken`)라 ④ `IssueOTT`의 `authenticateUser`(=`VerifyAccessToken`, typ∈{Access,UserAccess}) 게이트를 통과하며, `tmp:auth:ws:execute`는 유효 OTT scope(`ott.go`)다 → A는 **현 설계 그대로 성립**(앱 WS 경로와 동일 OTT→`VerifyOneTimeToken`, WS 코드 분기 추가 없음). **강등(기명→익명 baseline)은 클라이언트 구동·재연결**: 드로어 닫힘·무활동·PIN 토큰(600s) 신선도 만료 시 월패드가 client 토큰으로 baseline에 복귀한다 — 권장 오버레이 모델에선 user WS만 닫고 상시 device WS가 baseline을 무중단 유지(§2.1 W1 ⑤), 단일-소켓 모델에선 client 토큰으로 새 WS 재연결(별도 서버 강등 타이머 불요). **핵심 — 기명 세션 scope = baseline `omnihub:resident`로 동일**(차이는 attribution·개인화뿐, 권한 상승 아님)이라, 강등이 누락돼도 잔존 위험은 권한이 아니라 귀속에 국한된다(공용 단말 critical은 §2.9 말미 경계대로 애초에 부재).

**PIN ≠ 승격(elevate), 공용 월패드 critical 경계 (2026-06-18 확정):** aib-auth PIN은 위임·신원 전용이며 **`/auth/token/elevate`(PASSWORD/MFA/PASSKEY)에 쓸 수 없다**(swagger). PIN 위임 토큰 scope = baseline ∩ 천장이라 `omnihub:critical`(elevatable) 미포함. 따라서 **공용 월패드는 critical을 지원하지 않는다** — baseline 보기/제어 · **본인 PIN 신원으로 본인 민감정보만 열람**(identity-gated, `frontend.md §9`) · chat 전용. 고위험 critical(파괴적/물리: DELETE 기기·공간, 게스트 도어 PIN)은 **개인 모바일 앱(Passkey)·관리자 웹(PASSWORD/MFA) elevate**로만 수행한다(공용 단말 신뢰 경계). (커미셔닝은 2026-06-22 resident로 하향 — 공용 월패드도 *기기 추가* 가능, §2.5 개정 노트.) 타 세대원 민감정보 열람은 §2.6 groups 확장으로 이연.

### 2.10 aib-auth v0.17.0 정합 (2026-07-04) — username 로그인 식별자 + refresh httpOnly 쿠키

auth-server `auth-server/v0.17.0` · 브라우저 SDK `sdk-browser/v0.17.0` 정합. sdk-node·backend S2S 는 refresh 미사용이라 무영향.

- **로그인 식별자 = `username` (email 로그인 폐지).** `POST /auth/login`=`{username, password}`, 패스키 `login/initiate`도 username. `register`·`setup/bootstrap`·`POST /admin/users`(admin.createUser)에 username 필수. **username 은 가입 시 확정·불변**(셀프·관리자 편집 API 없음, 형식 3–30자 `[a-z0-9._-]`·소문자 정규화·유일). **email 은 연락·복구 앵커로 존속**(가입 OTP·비번 재설정은 email 기준 유지, admin `updateUserEmail` 도 유지). JWT 에 `username` 클레임 가산 → Tyk `X-User-Username` 주입+위조제거(§1 표) — **Gateway 는 미소비**(신원=`sub` 단일 기준, username 은 웹 표시용 — 확정 2026-07-04). 시드 계정 username = email 로컬파트(`deploy/seeds/home.json` — dad·mom; **예약어 denylist 주의**: `admin`·`root`·`system`·`support`·`security`·`null` 정확일치 차단이라 시드 admin 계정은 `dad`).
- **refresh token = httpOnly 쿠키 (body/localStorage 전면 폐지, clean cut).** 로그인 계열 5종+refresh 응답 바디에서 `refresh_token` 제거, `Set-Cookie: refresh_token=<JWT>; HttpOnly; Path; SameSite; [Secure]` 로만 발급. `POST /auth/refresh`·`/auth/logout`은 쿠키만 소비(바디 빈 `{}`, logout 멱등 200). 죽은 세션 401/403 에 쿠키 삭제 동봉. **웹은 Tyk/Vite 프록시로 항상 same-origin**(`/idp` 상대경로)이라 `SameSite=Lax` 로 동작하고 CORS credentials 는 개입하지 않는다. SDK 는 `withCredentials`+스토리지 refresh 제거, **부팅 세션 복원 = `restoreSession()`**(silent-refresh 서버 왕복 — 스토리지로 쿠키 생사 판정 불가; `AuthContext`·`/setup` 게이트 채택). access token(15분)·프로필 캐시는 종전대로 SDK localStorage.
- **운영 env (`docker-compose.yml` auth-server, 확정 2026-07-04):** `REFRESH_COOKIE_PERSISTENT=false`(**세션 쿠키 — 브라우저 종료 시 로그아웃**, 구 localStorage 유지-로그인 UX 의도적 폐지) · `REFRESH_COOKIE_PATH=/idp`(브라우저 가시 경로 기준 — Tyk 프리픽스) · `REFRESH_COOKIE_SAMESITE=lax` · `REFRESH_COOKIE_SECURE=false`(dev http, prod HTTPS 에서 `.env` 로 true) · `SESSION_ABSOLUTE_EXPIRY=30d`(절대 수명 상한 — sliding 7d 와 별개, 도달 시 재로그인) · `CORS_ALLOWED_ORIGIN=<origin 콤마 목록>`(v0.17.0 의미 확장 — credentials CORS, `*` 는 쿠키 흐름 불가).
- **로그인 MFA 게이트 기본 제거**: TOTP 는 step-up 전용 자격이 되고, `MFA_TOTP_REQUIRED=true`(opt-in) 배포에서만 로그인 202 MFA 챌린지 발생(§5.3). OmniHub 는 `false` — 평시 로그인은 단일 단계.
- **무영향 경계**: S2S client_credentials·PIN 위임 토큰·월패드 client 토큰·OTT(refresh 개념 없음), Gateway(refresh 미취급)·member-profiles 미러(id 키). MembersAdmin 의 name·email 편집·PIN 초기화(v0.16.0)도 그대로.
- **SDK 타입 정정 동반**: `setupMFAVerify` 응답 = `{message}`(백업 코드 프리미티브는 aib-auth 에 부재 — 웹의 backupCodes 표시 제거), `AdminUser` 타입엔 username 미노출(서버 응답엔 실림 — 웹 로컬 보강 `MemberUser`, aib-auth 타입 갭 리포트 대상).

Tyk/인증망이 침해당해도 스마트홈 제어망을 보호하기 위해 Redis를 **별도 인스턴스 + 별도 네트워크**로 격리한다.

| 구분 | 바인딩 (TCP) | 네트워크 | 용도 |
|---|---|---|---|
| **인증망 Redis** | `auth-redis:6379` | auth 네트워크(Tyk·auth-core 전용) | Tyk Gateway 세션, Rate Limiting, auth-core 토큰 |
| **제어망 Redis** | `omnihub-redis:6379` | `core-net`(OmniHub 백엔드 전용) | OmniHub 서비스 간 이벤트 Pub/Sub + 공유 캐시 |

- **격리 기제 = 네트워크 세그멘테이션**: 두 Redis는 **별도 인스턴스**이고 **서로 다른 네트워크**에 속한다 — Tyk/인증망 컴포넌트는 `core-net`에 합류하지 않아 제어망 Redis에 **라우트 자체가 없다**. 확장(`ext-net`)도 마찬가지로 도달 불가(`extension-lifecycle.md §7.3`).
- 두 인스턴스를 별도 `redis-server` 프로세스로 운영한다 (`redis-omnihub.conf` / `redis-auth.conf`).
- **방어심도 변경**: 전면 컨테이너화로 UDS(`port 0`·파일권한)를 폐기하고 격리를 네트워크 멤버십에 위임한다(전 서비스 공통 — `ipc-contracts.md §9`). 따라서 `core-net` 세그멘테이션 정확성이 보안 경계의 정본이다(런타임 능력 검증 = `extension-lifecycle.md §337` "core-net 우회 노출 점검").

---

## 4. 네트워크 세그멘테이션 격리 (서비스 간 경계)

전면 컨테이너화로 **UDS 파일권한 격리를 폐기**하고, 서비스 간 통신 경계를 **컨테이너 네트워크 멤버십**으로 강제한다(`ipc-contracts.md §9` TCP 단일 모델 · `extension-lifecycle.md §7.3` 토폴로지).

| 네트워크 | 멤버 | 격리 효과 |
|---|---|---|
| **auth 네트워크** | Tyk · auth-core · `auth-redis` | 인증 도메인 폐쇄 — `core-net`에 라우트 없음 |
| **`core-net`** | `gateway`·`agent`·`matter`·`scheduler`·`ext-tools`·`relay`·`omnihub-redis` | 제어망 데이터 평면. 외부·인증망·확장에서 도달 불가 |
| **`ext-net`** | 확장 컨테이너 + `relay`·`agent`(듀얼홈) + 인터넷 NAT | 확장 격리 — 코어 서비스(특히 Redis)에 라우트 없음 |

- **경계 강제 = 멤버십**: 다른 네트워크 컨테이너끼리는 기본 라우트가 없다(방화벽/프록시 불요). 제어망 Redis·코어 gRPC는 `core-net` 전용이라 인증망·확장에서 **이름조차 못 댐**.
- **코어-코어 gRPC = 네트워크 격리 단독(토큰 없음)**: Gateway↔Supervisor 포함 코어 간 gRPC는 별도 S2S 토큰 인증을 두지 않고 **내부망 세그멘테이션 격리**에 의존한다(균일 모델 — gateway→agent/matter 와 동일 insecure dial; option 2, 2026-06-20). Supervisor 인가(Remove=critical 등)는 **Gateway가 웹 인증·elevate로 집행**하고 Supervisor는 그 결정을 신뢰(Supervisor는 사용자 인가 주체 아님). "Gateway만 호출"은 네트워크 도달성·관례이며 암호적 강제가 아니다(잔여 위험=침해된 타 코어 서비스의 core-net 도달 — 단일 세대 단순성과 맞바꿈; 필요 시 전용 네트워크 세그먼트로 강제). 확장→Redis 쓰기는 relay 신원 토큰으로 게이팅(`extension-lifecycle.md §5` — 이건 신뢰경계가 다름: 비특권 데이터평면이 확장 신원을 도출).
- **검증 의존**: 이 격리는 `core-net`이 host-gateway 우회 등으로 확장·외부에 노출되지 않음을 전제한다 — 런타임 능력 스파이크에서 확인(`extension-lifecycle.md §337`).

---

## 5. 가입 및 인증 플로우

### 5.1 일반 에디션 가입 (`AUTH_EDITION=general`)

```
사용자: POST /idp/auth/register { username, email, ... } → auth-server → 이메일 OTP 발송
사용자: POST /idp/auth/verify-email { code } → PENDING → ACTIVE
사용자: POST /idp/auth/login { username, password }   (§2.10 — email 로그인 폐지)
                                        │
                                        ▼ access_token(바디) + refresh_token(httpOnly 쿠키) 발급
                                  Tyk Gateway (8080): JWT RS256 검증 + X-User-* 주입
                                        │
                                        ▼
                                  OmniHub Gateway: X-User-Scopes 헤더로 scope 기반 인가 (§2.5)
```

### 5.2 기업 에디션 가입 (`AUTH_EDITION=enterprise`)

이메일 인증 후 상태가 `PENDING_ADMIN`으로 전환되며, `SYSTEM_ADMIN`이 `/idp/admin/users/:id/approve`로 승인해야 `ACTIVE`가 된다. OmniHub 신규 가족 구성원 추가 시 이 흐름을 따른다.

### 5.3 MFA / 패스키

v0.17.0 부터 로그인 MFA 게이트는 기본 제거(TOTP=step-up 전용) — **`MFA_TOTP_REQUIRED=true`(opt-in) 배포에서만** 로그인 시 202 응답과 `mfa_token`(3분 유효)이 반환되고 `/idp/auth/login/verify-mfa`로 TOTP 코드를 추가 검증해야 최종 JWT가 발급된다(OmniHub 는 `false` — 평시 미발생, 웹 /login 의 MFA 분기는 opt-in 대비 유지). 패스키(WebAuthn)는 `MFA_PASSKEY_ENABLED=true` 환경에서 HTTPS 필수로 동작한다.

OmniHub는 자체 가입 화면을 소유하지 않고, `aib-auth` 플랫폼의 가입 파이프라인에 의존한다.
