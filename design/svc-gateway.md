# Gateway 서비스 설계

> 기술 스택: Go (Golang) · 표준 `net/http` (`http.HandleFunc` 라우팅) · Gorilla WebSocket · gRPC Server/Client · go-redis  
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
  Gateway Service (Go App - Port 8081, PORT 미설정 시 기본값 — 비컨테이너 동일호스트·dev에서 Tyk 8080과 분리; 컨테이너는 namespace 격리라 8080도 무방, G8)
        │ gRPC(TCP) / Redis(TCP)
        ├──► Agent (agent:50052)
        ├──► Matter (matter:50053)
        └──► Redis (omnihub-redis:6379)
```

인증 및 Tyk 헤더 처리 상세는 [auth.md](auth.md)를 참조한다.

---

## Tyk Ingress 라우팅 토폴로지 (2026-06-22 확정 — 정본)

모든 외부 진입은 Tyk를 거치며, **첫 세그먼트로 타겟이 결정되는 disjoint 네임스페이스**다. gateway와 aib-auth(외부 IdP)가 `/api/` 네임스페이스를 공유하던 구조(longest-prefix 의존·`/api/setup/status` zigzag)를 폐기하고, aib-auth를 별도 top-level 프리픽스 **`/idp`** 로 분리했다.

> **앱 정의의 출처(2026-08-18)**: 이 표의 실체인 Tyk 앱 JSON 은 `deploy/tyk-apps/` 를 **템플릿**으로 삼아 일회성 컨테이너 `tyk-apps-render` 가 명명 볼륨 `tyk-apps` 로 렌더한 산출물이다(Tyk 는 그 볼륨만 마운트). 렌더가 하는 일은 `omnihub-gateway.json.tmpl` 의 `@FROM_PUBLIC_PEM@` → `deploy/auth/keys/public.pem` 의 base64 치환 하나 — JWT 검증 공개키를 서명키에서 파생시켜 불일치를 구조적으로 제거한다(배경·운영 절차 = `auth.md §1.1` 주석 · `CLAUDE.md` 「새 워크트리 부트스트랩」).

| listen_path | → target | Tyk 인증 | strip | 비고 |
|---|---|---|---|---|
| `/idp/*` | `auth-server:3000/` | **keyless** | true | aib-auth(IdP) 전용 단일 앱. `/idp/auth/*`·`/idp/admin/*`·`/idp/setup/*` → auth-server `/auth/*`·`/admin/*`·`/setup/*`. 토큰 발급·검증자 자신이라 keyless(auth-server 내부가 Bearer 자체 강제). 구 `auth-service`·`auth-admin`·`auth-setup` 3앱 대체 |
| `/api/*` | `gateway:8080` | **JWT (RS256)** | false | OmniHub 앱 API. gateway listen이 구 catch-all `/`에서 `/api/`로 이동(strip=false라 핸들러는 그대로 `/api/spaces` 수신). aib-auth 캐리어 carve-out이 사라져 `/api/*` 전체를 단독 소유 |
| `/api/setup/status` | `gateway:8080` | **keyless** | false | first-run 감지(토큰 전). gateway `/api/*`(JWT)의 keyless carve-out — *같은 타겟, 인증모드만 다름*. aib-auth가 `/idp/setup/`로 빠져 **구 `/api/setup/` zigzag 소멸**(D26 #7 해소). 더-구체 경로라 longest-prefix 안전 영역(역전 없음) |
| `/api/presence/heartbeat` | `gateway:8080` | **keyless** | false | 모바일 재실 보고(`X-Presence-Token` 기기 토큰, 사용자 JWT 불요 — G2·auth.md §2.4). gateway `/api/*`(JWT)의 keyless carve-out(setup/status와 동형 — `X-User-*`·`X-Client-Id` strip으로 위조 차단, `X-Presence-Token` passthrough). 더-구체 경로라 longest-prefix 안전 영역. 전용 앱 `omnihub-presence-heartbeat.json`(라이브 E2E 2026-06-23 — 누락 시 JWT 캐치올로 떨어져 400) |
| `/ws` | `gateway:8080` | keyless | false | WebSocket — in-band OTT/client 토큰 인증(§WebSocket, auth.md §2.1) |
| `/debug` | `gateway:8080` | keyless | false | 점검용 정적(`debug.html`) |
| `/` | `web`(정적) | keyless | — | **프론트 진입(디스패처)**. 아래 "프론트 진입·디스패치 계약" |

**남는 longest-prefix 의존(전부 "구체 경로가 `/` catch-all을 이긴다"는 안전 영역, 역전 zigzag 없음)**: `/idp`·`/api`·`/ws`·`/debug`(구체) vs `/`(frontend). 추가로 `/api/setup/status`·`/api/presence/heartbeat`(keyless, 더-구체)가 `/api/*`(JWT)를 이겨야 한다. Tyk OSS v5.8.14는 longest-listen-path 우선을 기본 보장하지 않을 수 있으므로(tyk.conf `enable_strict_routes` 미설정) **배포 시 1회 실측 필수** — 실패 시 `enable_strict_routes` 또는 명시 우선순위로 폴백. 이 1회 검증이 구 D26 #7(setup/status 우선순위)을 함께 close한다.

### 프론트 진입·디스패치 계약 (`/` — web 정적 컨테이너)

`/`는 단일 SPA가 아니라 **얇은 진입 디스패처**다(frontend.md:282 "단말 = 3종 별도 빌드, 런타임 분기 아님" 캐논 준수). 3종 클라이언트는 `/`와의 관계가 제각각이라 분기한다:

- **웹 #2(데스크톱 브라우저)**: `/`의 기본 서빙 대상 — 웹 빌드 로드(`/admin/*`·`/profile` 등 클라 라우트는 SPA 히스토리 폴백, nginx `try_files $uri /index.html`).
- **월패드 #1(거치 키오스크)**: 별도 빌드. **명시적 진입**(`/wallpad/` 전용 URL을 키오스크에 설정 — UA 스니핑 금지, 고정 기기 정체는 추론보다 명시가 견고하고 월패드 신원은 client 토큰으로 이미 명시적). web 컨테이너가 `/wallpad/` 빌드 디렉터리도 호스팅.
- **모바일 #3(Capacitor 네이티브)**: `/`를 셸로 로드하지 않음(앱 번들 로컬·스토어 설치, `/api/*`·`/idp/*`만 호출). 폰 *브라우저*가 `/`에 오면 **"앱 설치/열기" 인터스티셜**(딥링크/스토어)로 유도(frontend.md:434 "폰→모바일 앱 유도" 캐논).

→ `/` 디스패처의 실질 역할 = **(a) 폰 브라우저 → 앱 인터스티셜, (b) 그 외 → 웹 빌드**(월패드는 `/wallpad/` 명시 진입으로 도달). 메커니즘=nginx `map $http_user_agent`(폰↔데스크톱 coarse 분기) + 빌드별 정적 경로, 또는 얇은 JS 부트스트랩 — 둘 다 web 컨테이너 하나로 수용. **프론트 최하위 우선순위·빌드 미존재**라 현 단계는 `/` 진입 + "다중 빌드/디스패처 수용" 계약 + placeholder index만 확보, 실제 판별·빌드별 서빙은 프론트 트랙에서 구현. 라우팅 토폴로지(`/idp`·`/api`·`/ws` carve-out)와 무충돌.

---

## REST API 엔드포인트

모든 엔드포인트는 Tyk가 검증한 신뢰 헤더를 사용하며, 인가는 `X-User-Scopes`(공백 구분 문자열·verbatim — v0.15.0 RFC 정렬, auth.md §2.5)를 단일 근거로 `authorize(w, r, requiredScope)` 헬퍼가 게이팅한다(상세: [auth.md §2.5](auth.md)). 아래 표의 "요구 scope"는 의도된 설계값이다. 모든 경로는 Tyk `/api/*` 앱(JWT)을 거쳐 gateway에 도달한다(예외: keyless carve-out `/api/setup/status`·`/api/presence/heartbeat` — 위 Tyk 토폴로지 표).

> **가드레일 — gateway 관리자 엔드포인트는 path가 아니라 `admin:*` scope로 구분한다.** 관리자 전용 라우트(예: `GET /api/member-profiles`)도 경로상으론 평범한 `/api/*`이고 `admin:*`는 gateway 내부 `authorize()`가 강제한다. **`/api/admin/*` path-prefix를 gateway에 신설 금지** — aib-auth는 별도 `/idp/admin/*` 네임스페이스라 Tyk 충돌은 없으나, 관리자=scope 원칙을 흐리고 path에 인가 의미를 부여하지 않기 위함이다(member-profiles 패턴 유지).

### 세대 설정·부트스트랩 (Household / Setup — D19)

> 정본 = `DESIGN.md` D19 §3·§5. household·setup_state는 **Gateway SQLite 소유**(db-schema.md §2.6) + `state:home:household` Redis 미러. `PUT /api/household`의 Go 로직은 아래 "세대 정보 변경 시" §.

| 메서드 | 경로 | 요구 scope (의도) | 설명 |
|---|---|---|---|
| `GET` | `/api/setup/status` | **keyless** | first-run 감지 — aib-auth `/idp/setup/status`(admin 존재) + 자체 household(주소·공간) 복합 집계 → `{configured, missing:[admin\|address\|spaces], core}`(resumable, D19 §4). gateway `/api/*`(JWT)의 keyless carve-out. **aib-auth가 `/idp/setup/`로 분리돼 구 `/api/setup/` zigzag 소멸**(D26 #7 해소 — Tyk 토폴로지 표). **비게이팅 `core` health 동봉**: keyless라 **coarse `{overall}`만**(`coreHealthSummary` 공유·best-effort·nil-safe `unknown`). first-run 클라이언트가 1콜로 설정+가동 동시 파악. `configured`는 health에 미영향(온보딩 ≠ 가동). ⚠️ per-service/확장 열거(상세 `{services}`)는 **resident-gated `/api/health/services`에만**(무인증 정보노출 차단, 보안리뷰 2026-06-21) |
| `GET` | `/api/household` | `omnihub:resident` (거주자) | 세대 설정 조회(폼 prefill) — `GetHouseholdSnapshot` wrap, 확장 필드 + 파생 lat/lon 반환 (D19 §5) |
| `PUT` | `/api/household` | `omnihub:resident` (거주자) | 세대명·주소·타임존·**locale** 수용, **address 변경 시 lat/lon Kakao 서버 파생**(클라 미수용) → 결과를 응답 `geocode`(`ok`\|`skipped_no_key`\|`failed`)로 회신(비차단 안내용). HSET `state:home:household` + `household_updated` 발행(아래 §) |

### 공간 관리

| 메서드 | 경로 | 요구 scope (의도) | 설명 |
|---|---|---|---|
| `GET` | `/api/spaces` | `omnihub:resident` (거주자) | 공간 목록 조회 |
| `POST` | `/api/spaces` | `omnihub:resident` (거주자) | 공간 추가 — **`{name}`만 받고 서버가 불투명 id 생성·`{id}` 반환**(D19 §5, client-id 미수용) |
| `PUT` | `/api/spaces/{space_id}` | `omnihub:resident` (거주자) | 공간 이름 변경 |
| `DELETE` | `/api/spaces/{space_id}` | `omnihub:critical` (critical) | 공간 삭제 |

### 구성원 프로필 (Member Profiles — D19·D4)

> 프로필 정본 = **aib-auth 소유**(Gateway는 S2S proxy + `state:home:profiles` 미러). admin:* = 단일세대 caregiver(전원 열람·편집, frontend.md §11-10 M6/7·§9-B). 공용 월패드는 admin:* 구조적 제외(§9-A 마스킹 유지).
>
> **upstream = aib-auth `/internal/*` (B3, 2026-06-21 정정)**: 프로필 read/write 공히 Gateway 자체 S2S 토큰으로 `GET·PUT /internal/users/{id}/profile`를 호출한다(coarse S2S). **인가는 Gateway가 본 `/api/member-profiles/*` 라우트에서 scope(admin:*/self)로 게이팅**하고, 그 통과 후에만 S2S write를 수행 + `state:home:profiles` write-through. ⚠️ 과거 "Gateway가 aib-auth **admin API**(`/admin/*`) proxy" 서술은 **불가**(service 토큰은 `/admin/*` aud/typ 거부, `auth.md §2.9 B3`) → `/internal` write(`PUT`, aib-auth 신설 능력)로 대체. account 라이프사이클(createUser·멤버십)은 별개로 Browser SDK 직접(`admin.createUser`, frontend.md §11-12).

| 메서드 | 경로 | 요구 scope (의도) | 설명 |
|---|---|---|---|
| `PUT` | `/api/member-profiles/me` | `omnihub:resident` (거주자, owner/member) | 본인 프로필 self-service |
| `GET` | `/api/member-profiles` | `admin:*` | 전 세대원 프로필 조회(caregiver B) |
| `GET`·`PUT` | `/api/member-profiles/{user_id}` | `admin:*` / 본인=self | 타 세대원 프로필 조회·편집 — Gateway가 scope 게이트(admin:*/self) 통과 후 자체 S2S로 `/internal/users/{id}/profile` GET/PUT(B3) 호출 + write-through 미러 |

### 기기 관리

| 메서드 | 경로 | 요구 scope (의도) | 설명 |
|---|---|---|---|
| `GET` | `/api/devices` | `omnihub:resident` (거주자) | 전체 기기 목록 (할당 + 미할당) |
| `POST` | `/api/devices/control` | `omnihub:resident` (거주자) | 단일 기기 수동 제어 — Gateway가 `MatterService.InvokeCommand` **직접 호출**(Agent 미경유, `caller="user"` 주입 — flow-device-event.md §2, D21-11). Agent(LLM) 다운 시에도 동작. **Matter↓ 시: 헬스 선검사 없이 gRPC 호출 실패(`UNAVAILABLE`)→정제 `503`으로 매핑**(호출 실패가 곧 게이트, TOCTOU 회피·기계 게이팅=Agent only 유지; dead=즉시, hung=deadline까지 대기 — D23-6 X3 §8.4) |
| `POST` | `/api/devices/commission` | `omnihub:resident` (거주자) | 신규 기기 커미셔닝 시작 → `202 { commission_id, status }`. body = **credential 2종 택1**(필드 존재로 분기): iOS `{pairing_code}` / Android `{passcode, ip, port, vendor_id?, product_id?}`. **2026-06-22 critical→resident 하향**(느린·재시도 커미셔닝 vs 5분 승급 토큰 만료 — auth.md §2.5 개정) |
| `GET` | `/api/devices/commission/{commission_id}` | `omnihub:resident` (거주자) | 커미셔닝 진행 상태 조회 → `{commission_id, status: "pending"\|"ready"\|"failed", node_id?, error?}`. **REST 단독으로 실패를 관측하는 유일 경로**(WS 미사용 클라이언트=모바일 전제, 2026-07-28 신설) |
| `PUT` | `/api/devices/{node_id}/{ep}` | `omnihub:resident` (거주자) | 기기 레이블/공간 **부분 갱신**(partial, 2026-06-29) — body `{label?, space_id?}` 둘 다 선택(포인터로 미제공 구분), 미제공 필드는 기존 등록값 유지·둘 다 누락=400·빈 label=400. `{label}`=이름만(공간 미지정이어도 제어 가능)·`{space_id}`=이동(이름 유지, `""`=미지정)·둘 다=온보딩. label·space_id 독립 운영(병합은 핸들러, `AssignDeviceTx` 무변경) |
| `DELETE` | `/api/devices/{node_id}` | `omnihub:critical` (critical) | 기기 삭제 |
| `POST` | `/api/devices/{node_id}/guest-access` | `omnihub:critical` (critical) | DoorLock 게스트 시간한정 PIN 발급 → `MatterService.GrantGuestAccess`. 응답 PIN을 UI 표시 (D23-1 M7, 인가 G1) |
| `DELETE` | `/api/devices/{node_id}/guest-access/{user_index}` | `omnihub:critical` (critical) | 게스트 출입 회수 → `MatterService.RevokeGuestAccess` (D23-1 M7, 인가 G1) |

### 자동화 규칙

| 메서드 | 경로 | 요구 scope (의도) | 설명 |
|---|---|---|---|
| `GET` | `/api/automation/rules` | `omnihub:resident` (거주자) | 규칙 목록 조회 (전체 컬럼 — action_type·notify 필드·created_by/updated_by 포함) |
| `POST` | `/api/automation/rules` | `omnihub:resident` (거주자) | 규칙 생성 (`CreateAutomationRule` 프록시 — 액션 3종 전체 필드. body: name·trigger_events·action_type·action·severity·audience·dedup_field·dedup_window·template). 세션 `user_id`→`created_by` |
| `PUT` | `/api/automation/rules/{rule_id}` | `omnihub:resident` (거주자) | 규칙 **전체 편집** (`UpdateAutomationRule` 프록시 — 전달 필드만 부분수정. action_type·source·seed_key 불변). 세션 `user_id`→`updated_by` |
| `PATCH` | `/api/automation/rules/{rule_id}` | `omnihub:resident` (거주자) | **활성/비활성 토글 전용** (`ToggleAutomationRule` 프록시. body: `{enabled}`). 세션 `user_id`→`updated_by`("마지막 변경") |
| `DELETE` | `/api/automation/rules/{rule_id}` | `omnihub:resident` (거주자) | 규칙 삭제 |

> **REST 동사 분리(PUT≠PATCH)**: 전체 편집은 `PUT`(UpdateAutomationRule, 부분수정), 토글은 `PATCH`(ToggleAutomationRule)로 분리한다. Agent 검증 실패(트리거·direct_control commands·severity)는 `INVALID_ARGUMENT`→**400**, 룰 부재는 `NotFound`→**404**로 정제 매핑(`automationErrToHTTP`). **작성자 표시·감사**: POST→`created_by`, PUT/PATCH→`updated_by`에 인증 세션 `user_id` 전파(권한 분리 아님 — 단일세대 동등권). 폼(웹 `/automation`) 경로만 채워지며, chat 경로는 NULL(actor 미상 — db-schema §3.1).

### 자동화 제안

Agent가 생성한 자동화 제안(suggestion)을 조회·승인·거절한다. 모두 Agent gRPC로 프록시된다.

| 메서드 | 경로 | 요구 scope | 설명 |
|---|---|---|---|
| `GET` | `/api/automation/suggestions` | `omnihub:resident` (거주자) | 대기 중 제안 목록 조회 |
| `POST` | `/api/automation/suggestions/{id}/approve` | `omnihub:resident` (거주자) | 제안 승인 → 규칙 생성 |
| `POST` | `/api/automation/suggestions/{id}/reject` | `omnihub:resident` (거주자) | 제안 거절 |

### 대화 이력 (Chat History — D29) ✅

사용자 본인의 대화 세션·이력을 조회한다. 모두 **Agent gRPC로 프록시**(`ListChatSessions`·`GetChatHistory` — `svc-agent.md` 대화 이력). 대화는 Agent checkpoints 에만 저장되며 Gateway는 조회 릴레이만 한다.

| 메서드 | 경로 | 요구 scope | 설명 |
|---|---|---|---|
| `GET` | `/api/chat/sessions` | `omnihub:resident` (거주자) | 본인 대화 세션 목록 (`ListChatSessions` 프록시) → `[{session_id, last_active_at, preview}]`. `preview`=자동 세션 제목(마지막 메시지 요약) |
| `GET` | `/api/chat/history?session_id=…` | `omnihub:resident` (거주자) | 특정 세션 메시지 이력 (`GetChatHistory` 프록시) → `[{role, content, ts}]` |

> **본인 격리 (핵심):** `user_id`는 **클라이언트가 지정하지 않는다** — Gateway가 인증 세션의 `user.id`를 Agent 요청에 **서버측 강제 주입**한다(클라 전달값 무시). Agent `thread_id`가 `"{user.id}:{session_id}"`라 이 주입만으로 타인 이력 접근이 원천 차단된다(신규 보안 표면 없음, D29 §29.1). `session_id`는 본인 소유가 아니면 결과가 비므로 추가 검사 불요(LIKE 필터가 곧 게이트). 정본 = `DESIGN.md D29`.

### 서비스 상태

| 메서드 | 경로 | 요구 scope | 설명 |
|---|---|---|---|
| `GET` | `/api/health/services` | `omnihub:resident` (거주자) | **사람 표시용** liveness 집계(기계 게이팅 아님 — Agent는 `sys:health` 직접 폴링). 열거 = 고정 코어(agent·matter·scheduler) ∪ `HKEYS sys:services`(dedup), 각 `sys:health:{name}` pipelined `EXISTS`. 반환 = per-service 이진맵 + `overall`(**필수 3종**(agent·matter·scheduler)↓=`down` / 그 외(ext-tools·확장)↓=`degraded` / 전부=`healthy`). 상세 `ipc-contracts.md §8.3` |

### 확장 서비스 프로비저닝 (Extensions — D20·`extension-lifecycle.md §8.4`)

**Gateway = 웹 엣지·relay**(확장 입력 미소유). 정본 소유자는 **Supervisor**(카탈로그·env·라이프사이클, 자체 저장소; volume은 카탈로그 관리). Gateway는 인증(거주자; **remove만 critical**) 후 **Supervisor narrow gRPC**(`AddCatalogEntry/Provision/Enable/Disable/Remove/GetConfig`)로 relay하며, **env는 그 gRPC in-band**(Redis 미경유). 표시는 `sys:extensions` 1-hop 직독. env 값은 **일반으로 가정**해 재조회·편집(비밀/일반 미구분 — write-only 아님, `extension-lifecycle.md §7.1`).

| 메서드 | 경로 | 요구 scope | 설명 |
|---|---|---|---|
| `GET` | `/api/extensions` | `omnihub:resident` (거주자) | 라이프사이클 상태 목록(`HGETALL sys:extensions` 1-hop 직독) |
| `POST` | `/api/extensions` | `omnihub:critical` (critical) | **카탈로그 엔트리 추가**(수동 entry JSON 입력 — body=entry 객체) → `Supervisor.AddCatalogEntry`(Struct pass-through, 단독 검증·`cataloged` 적재). 구조위반→400·중복명→409. ⚠️ **수동 입력은 검증된 카탈로그 출처 인증을 우회**하므로 image allowlist 미강제 — allowlist 부재의 잔여 방어로 **critical 게이트**(임의 image_url=임의 코드 실행 도입을 홈오너 elevate 로 제한, 자녀·공용 월패드 PIN 차단; remove 와 대칭). 외부 카탈로그 URL fetch·분석은 forward-spec(`extension-lifecycle.md §8.5` divergence). |
| `GET` | `/api/extensions/{name}` | `omnihub:resident` (거주자) | 상세·수정 화면 prefill → `Supervisor.GetConfig` relay(저장된 env 값 + 카탈로그 설명·스키마·volume_spec, **값 그대로 반환** — 일반 가정) |
| `PUT` | `/api/extensions/{name}/config` | `omnihub:resident` (거주자) | env **전체 셋** 입력/회전 → `Supervisor.Provision`(재검증 + `config_version`++). in-band gRPC·**빈값=미적용**(clear 없음) |
| `POST` | `/api/extensions/{name}/enable` | `omnihub:resident` (거주자) | `Supervisor.Enable` (start). 권한 매니페스트 **비-게이팅 표시**(§4) — critical 승격·consent 없음 |
| `POST` | `/api/extensions/{name}/disable` | `omnihub:resident` (거주자) | `Supervisor.Disable` (능력 축소·안전) |
| `DELETE` | `/api/extensions/{name}` | `omnihub:critical` (critical) | `Supervisor.Remove`(teardown + Supervisor 저장소 비밀 영구 삭제·deprovision) |

### 재실 (Presence — D21-7)

| 메서드 | 경로 | 요구 인가 | 설명 |
|---|---|---|---|
| `POST` | `/api/presence/device/register` | `omnihub:resident` (거주자) | 기기 presence 토큰 발급(1회 포그라운드·홈 WiFi, 인증). Gateway가 불투명 토큰 생성·`hash→{user_id, device_id, home_bssids}` SQLite 저장·반환 (아래 기기 토큰 §). 본문에 현재 홈 BSSID(들) 동봉 |
| `POST` | `/api/presence/heartbeat` | **Tyk keyless + `X-Presence-Token`** | 모바일 앱(Capacitor) 재실 보고 — 본문 `{present: bool}`. 앱이 **현재 BSSID ∈ 등록 홈 BSSID 집합인 동안 주기적으로** `{present:true}` 보고(온넷, 프록시 IP 무관 — D23-2 G2 옵션 1 확정). Gateway가 토큰 검증→user_id 매핑 후 **단일 writer**로 `state:home:presence` HSET + 변화 시에만 `event:home:presence_updated` 발행. **외출(exit)=하트비트 침묵 last-seen TTL(기본 30분, 튜닝) 만료로 추론**(off-network exit 전송 불요 — 1차 메커니즘). **사용자 JWT 불요**(백그라운드 무재로그인). **추정 재실 등급** — 보안성 판단(빈집 전제 개방 등) 사용 금지 |

#### 재실 판정 — 홈 WiFi BSSID + TTL 추론 (D23-2 G2 · 2026-06-21 확정)

> **✅ 확정 (2026-06-21 — 옵션 1):** presence 판정 메커니즘 = **옵션 1(앱 자가보고 + TTL)**로 확정. 등뼈=앱이 홈 WiFi 접속 중 주기 하트비트, exit=하트비트 침묵 TTL 추론. 결정 근거(옵션 1 vs 2 트레이드오프·HA `device_tracker` 참조모델·exit 분석)는 `design/presence.md`(§6). 옵션 2(서버 스캐너 사이드카)는 **seam(`state:home:presence`) 덕에 생산자만 교체하는 무비용 후속 업그레이드**로 보류(presence.md §1.1·§7). 본 §가 정본.

> **이력 (지오펜스 → 홈 WiFi → BSSID 보정):** 지오펜스는 최소 반경 ~100m라 **집 단위 정밀 재실 판정이 불가**(동네 수준) → 정밀 재실 = 홈 WiFi 접속으로 전환, 지오펜스는 **iOS 백그라운드 wake 보조로만** 강등. 자가보고 식별자는 **SSID가 아니라 BSSID(집합)** — SSID는 고유하지 않아(흔한 이름 충돌·로그 AP) "진짜 우리 집"을 판정 못 한다(presence.md §5). mDNS·source IP·MAC/LAN 스캔은 미사용(앱 자가보고).

- **판정(정본) = 홈 BSSID 주기 하트비트**: 모바일 앱이 **현재 접속 AP의 BSSID가 등록된 홈 BSSID 집합에 속하는 동안 주기적으로** `/api/presence/heartbeat {present:true}`를 보낸다(전부 온넷 — 홈 WiFi라 LAN 도달, 원격 접근 불요). BSSID=접속 AP의 MAC(iOS `NEHotspotNetwork.fetchCurrent` 14+ / Android `WifiInfo.getBSSID()`, 둘 다 Location 권한 필요 — 이미 요구). 멤버십 매칭은 **앱이 로컬에서** 수행(자가보고 신뢰 모델) — 본문은 `{present}`만.
- **홈 BSSID 집합 등록**: `/api/presence/device/register`(포그라운드·인증·홈 WiFi)에서 앱이 현재 BSSID(들)를 보고 → Gateway가 `presence_devices.home_bssids`(db-schema §2.4)에 저장(앱도 로컬 보관). 메시/다중 AP·2.4G/5G로 BSSID 여럿 → **집합** 등록. 공유기 교체 → 재등록 경로. BSSID 스푸핑은 가능하나 추정 재실·저위험이라 수용.
- **외출(exit) = TTL 추론(정본)**: off-network 전환 시 exit를 "내보낼" 수 없으므로, **하트비트 침묵이 last-seen TTL(기본 30분, 튜닝 가능)을 넘으면 Gateway가 away로 판정**한다(별도 전송 불요). 위 heartbeat 행의 last-seen 만료가 **백스톱이 아니라 1차 exit 메커니즘**이 된다. (지오펜스-exit wake 시 앱이 best-effort `{present:false}`를 시도할 수 있으나 의존하지 않음.)
- **지오펜스 = iOS wake 보조(~100m)로만**: iOS는 일반 앱의 백그라운드 주기 실행을 강하게 제한하므로(유휴 시 하트비트 끊김→false-away 위험), **iOS에서만** region monitoring(OS 특권 백그라운드 wake)으로 앱을 깨워 BSSID 확인·하트비트를 촉발한다. 지오펜스는 **정밀 판정이 아니라 깨우기 용도**(반경 ~100m, 집 단위 정밀 불가). **Android는 foreground service / WorkManager(~15분)로 주기 하트비트가 가능해 지오펜스 wake 의존이 약함**.
- **홈 zone(wake용)**: 중심=`household.address` 지오코딩 또는 온보딩 1회 캡처, 반경 ~100m. 정밀 판정이 아니므로 동네 수준으로 충분.
- **앱 권한**: 백그라운드 **Location 권한**(iOS wake 보조용 + BSSID 조회에 필수 — iOS/Android 공통). BSSID 읽기는 `NEHotspotNetwork.fetchCurrent`(iOS 14+)·`WifiInfo.getBSSID()`(Android).
- **posture = best-effort 저위험(X1·X2)**: iOS 유휴 false-away는 **넉넉한 TTL + 자동화 레이어 보정**("야간 재실이면 away 전환 억제" 등)으로 감쇄·수용한다. 추정 재실이므로 보안성 판단(빈집 전제 등)엔 사용 금지.
- **서버는 클라 IP를 보지 않는다** — Gateway는 토큰→user_id로 귀속하고 보고된 flag만 신뢰(추정 재실·저위험이므로 앱 자가보고 수용).

#### 기기 presence 토큰 (D23-2 G2 — HA webhook식, Path 2)

백그라운드 하트비트가 단기 사용자 JWT(15분)나 refresh 회전(7일·실행창 의존)에 의존하지 않도록, 등록 시 발급한 **장수명 기기 토큰**을 쓴다(Home Assistant 컴패니언 `webhook_id` 패턴). aib-auth에는 장수명·좁은범위 기기 토큰 primitive가 없어(refresh/OTT/elevate뿐) Gateway가 직접 발급·검증한다.

- **등록**: `POST /api/presence/device/register`(인증 — `omnihub:resident`, 1회 포그라운드). Gateway가 256-bit 불투명 토큰 생성 → `hash(token) → {user_id, device_id, home_bssids, created_at}`를 SQLite `presence_devices`(db-schema §2.4)에 저장(**평문 미보존**) → 토큰 1회 반환(앱 보안 저장소 보관). `home_bssids`는 등록 시 보고된 홈 BSSID 집합(자가보고 매칭 기준).
- **home_bssids upsert(집합 조립 A)**: 앱이 새 홈 AP를 관측해 집합을 확장할 때(frontend.md §12-2 옵션 A), 인증된 register 호출에 **기존 `X-Presence-Token`을 동봉**하면 Gateway가 그 `token_hash`(PK) 행의 `home_bssids`만 in-place 갱신(토큰 재발급 없음 — 다중 AP 동기). 토큰 미동봉(최초 등록·재설치·분실)이면 신규 토큰 발급(새 행).
- **보고**: 백그라운드는 `X-Presence-Token` 헤더만으로 `/api/presence/heartbeat` 호출. **Tyk keyless** 라우트(WebSocket `/ws` OTT 검증과 동일 선례 — auth.md §2.1) + Gateway가 토큰 해시 조회 → user_id 결정. **만료·재로그인 무관**.
- **신원 바인딩**: 토큰이 (user_id, device)에 묶임 → presence는 user_id 키. **지오펜스는 위치만 판정**(신원 미포함) — 신원은 토큰만이 운반.
- **취소**: 로그아웃·기기 해제·사용자 요청 시 `presence_devices` 매핑 삭제(즉시 무효).
- **범위·blast radius**: presence 기록 **전용**. 유출 시 해당 사용자 재실 위조에 한정(비보안·저위험) — 전체 세션 scope인 refresh token보다 피해 범위 작음.
- **§2.4 예외**: Gateway가 좁은 device-presence 자격증명 저장소를 보유 — 사용자 auth/권한 저장소가 아닌 비보안 한정 예외(auth.md §2.4).

### 인증 관련

> **세션 킬스위치 라우트 없음.** `/api/auth/revoke/{user_id}`는 aib-auth의 S2S revoke 백채널 부재에 따라 전면 삭제되었다(DESIGN.md D9 §3).

> **OTT 발급은 Gateway가 담당하지 않는다.** WebSocket 연결용(`tmp:auth:ws:execute`) OTT 발급은 **auth-server가 직접 처리**한다(`POST /idp/auth/ott/issue`). Gateway에는 OTT 발급 핸들러(`/auth/ott`, `/auth/ws-ticket`)가 없으며, WebSocket 핸드셰이크 시점에 `s2sClient.VerifyOneTimeToken`으로 **검증(verify)만** 수행한다. (메신저 페어링은 OTT를 쓰지 않는다 — 웹 프로필 self-assert, D23-4 N1·auth.md §2.2.) 상세는 [auth.md §2.1](auth.md) 참조.

> **인가 모델 (2026-06-13, D23-2 G1 — 모델 A)**: 위 표는 정본(DESIGN.md D9 §2 — 2계층: 거주자/critical)으로 정렬된 값이다. **일반 작업=`omnihub:resident`**(전 거주자 보유), **물리·파괴적 소수(게스트 PIN·DELETE 기기/공간)=`omnihub:critical`**(커미셔닝은 2026-06-22 resident 하향 — auth.md §2.5). `omnihub-residents` 그룹은 게이팅에 쓰지 않는다(파싱만). D21-12의 "L1 그룹 / L2 owner 2방향 하향" 시정 방향은 본 개정으로 대체된다.

> **월패드 이름-선택 로스터 (name-picker 공급원, 2026-06-21 확정)**: `GET /api/wallpad/members` — **`omnihub:resident`**(월패드 익명 baseline 세션이 신원-매핑으로 보유, picker는 PIN 이전에 표시). chat 드로어의 "이름 선택"(frontend.md §2 `[💬 대화]`) 목록을 공급한다. Gateway가 `gateway-s2s` 자격으로 aib-auth `GET /internal/users/search`(**무필터 = 단일세대 전체 거주자**, `SearchS2sUsers`, `take≤50`)를 호출해 응답을 **`{id, name}`만 투영**한다 — `email`·`profile_data` 등 PII는 공용 패널에 미노출. 선택된 `id`로 PIN 위임(`POST /api/wallpad/chat-auth` → §2.9 (B), aib-auth `POST /internal/token/pin {user_id, pin}`)을 태우면 scope=(대상 user autoGrant baseline ∩ `gateway-s2s` ceiling)=**`omnihub:resident`만**·`is_elevated=false`·refresh 없음·`expires_in=600`인 **단기 기명 토큰**(sub=user)이 발급되고, 만료 시 익명 baseline로 복귀한다(critical은 천장 밖 — 별도 Elevation). 개인 단말(웹·모바일)은 개인 세션이라 picker 불요.

---

## WebSocket — 채팅 스트리밍 릴레이

Gateway는 클라이언트와 WebSocket을 유지하면서 Agent gRPC Server Streaming을 릴레이한다.

```
WebSocket 연결 + in-band 핸드셰이크 (D23-2 G4·G5 / W1 2모드 — auth.md §2.1)
  ① [사용자세션] 클라이언트: auth-server에 직접 OTT 발급 → { "token": "<OTT>" } (POST /idp/auth/ott/issue — USER 토큰 전용, Gateway 미경유)
     [월패드 baseline] OTT 없음 — 월패드는 ③에서 client 토큰(sub=wallpad-s2s 식별)을 제시(W1)
  ② 클라이언트: wss://gateway/ws 연결 (Tyk keyless, URL에 토큰 없음)
  ③ 클라이언트: 연결 직후 첫 in-band 메시지 { "type":"auth", "token":"<OTT | client 토큰>" }
       (인증 데드라인 5초 + 미인증 동시연결 상한 — 미인증 소켓 자원 소모 방어)
  ④ Gateway: 토큰 종류 판별 → 세션 바인딩
       • OTT       → auth-server S2S VerifyOneTimeToken(token,"tmp:auth:ws:execute")
                     → active, user{id,name}, user_scopes[] (roles[] 무시) + OTT 소멸 → 사용자 세션(단일콜)
       • client 토큰 → Gateway 로컬 JWT 검증(aib-auth pubkey, role=SERVICE + wallpad client_id 확인)
                     → 신원→omnihub:resident 매핑 → 기기 세션 { id:wallpad-s2s, name:"공용", scopes:[omnihub:resident], user:null } — S2S verify 불요
       → Goroutine 시작. 실패 시 연결 종료
  ⑤ 주기 재인증·승급(~15분): 앱/월패드가 새 토큰(OTT/client) 재전송 → ③ 동일 메시지 → 재바인딩
       (name·scopes·신선도 갱신, 연결 유지). 월패드 baseline→PIN-chat은 OTT 재전송으로 사용자 세션 승급(§2.9).
       세션 무효 시 재인증 실패 → 창 만료 시 close

메시지 수신 (클라이언트 → Gateway)
  → AgentService.Chat(ChatRequest) gRPC 호출 (ctx = 연결 ctx 파생)
  → Server Streaming 응답 수신:
      ChatStreamResponse.token → send 채널로 enqueue (writer goroutine이 기록)
      ChatStreamResponse.done  → 스트림 완료 알림 enqueue
      ChatStreamResponse.error → 에러 enqueue
```

**타임아웃:** Gateway → Agent Chat = **60초** (Server Streaming 전체 deadline. LLM 추론 시간 확보를 위해 단일 메시지 타임아웃이 아닌 스트림 전체 수명 기준). `DEADLINE_EXCEEDED` 시 Gateway가 클라이언트에 스트림 중단을 고지한다.

### 연결 동시성·생명주기 (D23-2 G3)

Gorilla WebSocket은 **연결당 동시 writer 1개만** 허용한다. 챗 토큰 릴레이와 브로드캐스트 push(`commissioning_result`·`node_removed`)가 한 연결에 동시 기록되면 race/panic이 발생하므로 **연결당 hub 패턴**으로 직렬화한다.

- **단일 writer goroutine + 버퍼 `send` 채널**: 모든 출력(챗 토큰·`done`/`error`·브로드캐스트)은 `send` 채널로 enqueue하고, **오직 writer goroutine만 `conn.WriteMessage`**를 호출한다. 브로드캐스트도 직접 쓰지 않고 각 연결의 `send` 채널로 투입한다(기기 커미셔닝 흐름·기기 삭제 정리 §의 "전 WS 클라 push"는 이 채널 경유).
- **read pump goroutine**: 클라이언트 챗 메시지를 수신하고 close/ping 제어프레임을 처리한다(`SetReadDeadline` + pong 핸들러). 읽기 오류·close 감지 시 **연결 ctx를 취소하고 `send` 채널을 닫아** writer를 종료시킨다.
- **Chat 취소 전파(orphan 방지)**: Chat gRPC 호출 ctx는 연결 ctx에서 파생한다. WS 종료 시 ctx가 취소되어 **Agent Chat 서버스트림이 끝나고 LLM 추론이 중단**된다(떠난 클라에 대한 추론 낭비 차단). 같은 연결에서 새 메시지가 오면 **직전 진행 턴을 취소**한다(연결당 활성 턴 1개).
- **느린 클라 backpressure**: `send` 버퍼가 한도 초과면 **해당 연결을 종료**한다(producer를 블로킹하지 않음).
- **재연결·재개 없음**: 연결 드롭 시 진행 중 부분 응답은 손실되며, 클라이언트가 새 OTT로 재연결해 재질의한다. 서버측 스트림 재개(resume)는 두지 않는다.

### WS-active 신호 + 웹 알림 토스트 (옴니채널 fabric, D23-4 N6)

§6.2 옴니채널 조율을 위해 Gateway는 **WS 연결 사실을 신호로 노출**하고 **웹 알림 토스트의 출구**가 된다. (`integration-messengers.md §6.2`가 정본 동작.)

- **WS-active 신호(소유)**: Gateway는 인증 WS 연결의 user_id별 **연결 카운트(refcount)**를 hub 레지스트리로 추적한다. 첫 연결(0→1)에서 `state:home:ws_active:{user_id}` SET(짧은 TTL ~30s), 연결 유지 중 주기 갱신(TTL refresh), 마지막 종료(1→0)에서 DEL. 전환(active↔inactive) 시 `event:home:ws_active_changed{user_id, active}` 발행. **키 존재⟺대시보드 응시**. 물리 재실 `presence`(G2 — 홈 WiFi BSSID+TTL)와 별개 — ws_active는 liveness-tied라 TTL 보유(Gateway 크래시 시 TTL 만료로 자동 inactive, stale-active 잔존 방지).
  - **용어 정정**: §6.2의 "재실/외출"은 이 **WS-active(대시보드 응시)**를 뜻하며, G2의 "재실"(홈 WiFi BSSID 기반 물리 재실)과 다른 개념이다(혼용 금지).
- **웹 알림 소비자(출구)**: Gateway가 notify를 소비해 활성 WS로 토스트를 push한다(`hub send` 채널 경유, 그 user 연결들만).
  - **normal** → `event:notify:dispatch` SUBSCRIBE. 대상 user `ws_active` 존재 시 토스트, 부재면 skip(메신저가 처리).
  - **critical** → `stream:notify:dispatch`를 **groupless `XREAD` tail(`$`부터)**로 읽음(consumer group 아님 — 항상 즉시 ack는 무의미, best-effort live toaster엔 tail이 정합). 활성 WS 있으면 토스트, 없으면 무시.
  - **웹 토스트 메시지**: `{type:"notify", message, severity}`(WS 출력 프레임). N3 채널 선택·N5 ack는 Gateway 웹 경로에 무관(웹은 자기 연결 push).
- **웹 critical = live-only, replay 없음**: 화재 1분 후 대시보드를 연 사용자는 웹에서 그 경보를 보지 못한다(critical 내구성은 메신저 stream이 보장 — N5). 알림 센터/이력 UI는 **N6 범위 밖**(향후 항목, 명시적 경계).

---

## gRPC Server — GatewayService

주소(TCP): `gateway:50051`

Agent 기동 시 홈 프로필을 동기적으로 요청하는 경우 이 소켓을 통해 응답한다.

| RPC | 설명 |
|---|---|
| `GetHomeProfile` | 전체 공간 목록 + 기기 등록 정보 반환 |
| `AssignDevice` | 미할당 기기에 레이블/공간 할당 → SQLite 저장 + Redis 캐시 갱신 + 이벤트 발행 |

---

## Redis 캐시 관리

Gateway가 SQLite 데이터를 변경하면 즉시 Redis 캐시에 미러링한다.

### 세대 정보 변경 시 (PUT /api/household — Go Logic)
*   gateway.db `household`(k/v 테이블, db-schema §2.6)에 제공 필드별 UPSERT(`household_name`·`address`·`timezone`·`locale` 키별 `ON CONFLICT(k) DO UPDATE`; tz·locale 기본값은 `DO NOTHING` set-if-missing) 후, **`address` 변경 시 Kakao 지오코딩으로 `lat`/`lon` 서버 파생**(클라 미수용·read-only, D19 §5).
*   Redis 해시 `omnihub:state:home:household`에 전체 필드(`{household_name, address, lat, lon, timezone, locale}`)를 쓰기(`HSET`)한다.
*   **파생 결과 회신(2026-08-18)**: 응답에 `geocode` = `ok` | `skipped_no_key` | `failed` 를 실어 클라가 **비차단 안내**를 띄우게 한다(저장 성공과 독립 — 어느 값이든 200). **주소를 제출한 요청에만** 실린다(미제출이면 필드 부재). 동시에 파생 실패는 `event:"household.geocode_failed"` + `reason` = `no_key` | `lookup_failed` 로 남긴다(키 부재 케이스 포함 — 과거엔 키가 없으면 로그조차 없었다).
    *   ⚠️ **degrade 는 조용해선 안 된다**: `setup/status` 의 `configured` 는 `address` 존재만 보므로, 파생 실패를 알리지 않으면 세대가 lat/lon 없이 "설정 완료"로 판정되고 날씨 격자·ext-tools "근처" 검색이 한참 뒤 원인불명으로 깨진다. 소비처 = web `setup` 스텝3 배너 · `/admin/household` 토스트(persist, 종 이력), 문구 정본 = `frontend/web/src/geocodeNotice.ts`.
*   이어서 `omnihub:event:home:household_updated` 채널로 발행한다(D23-3 S2) — **scheduler**가 타임존 재로드·타이머 Location 재초기화, **weather**가 주소 재도출(§952). HSET+PUBLISH는 MULTI/EXEC 원자 적용(G8).

### 공간 변경 시 (Go Logic)
*   Redis 해시 `omnihub:state:home:spaces`에 `space_id` $\rightarrow$ `space_name`을 쓰기(`HSET`)한다.
*   이어서 Redis Pub/Sub 채널 `omnihub:event:home:profile_updated`에 변경된 홈 프로필 바이너리 스냅샷(`HomeProfileResponse`)을 퍼블리시(`PUBLISH`)하여 동기화시킨다.

### 기기 할당 시 (Go Logic)
*   등록 정보 `{"label": label, "space_id": space_id}`를 JSON으로 마샬링하여 Redis 해시 `omnihub:state:device:reg`에 `node_id:ep` 키로 적재(`HSET`)한다.
*   공간 변경 시와 동일하게 `omnihub:event:home:profile_updated` 채널로 전체 프로필 업데이트 이벤트를 발행한다.

**상태 불일치 방지:** SQLite 쓰기 성공 후 Redis 갱신 실패 시 DB 롤백 후 HTTP 500 반환한다. Redis 갱신 타임아웃: 2초. **HSET+PUBLISH는 단일 Redis 트랜잭션(MULTI/EXEC — go-redis `TxPipeline`)으로 원자 적용**한다(D23-2 G8) — 부분 적용(HSET 성공+PUBLISH 실패로 stale HSET 잔존) 제거. 둘 다 적용 or 전무이므로, 위 "Redis 실패→DB 롤백" 규칙이 DB↔Redis 완전 정합을 보장한다(self-heal이 Redis를 정본으로 읽어도 안전).

### Redis 유실 시 재미러 (cold-start re-mirror, D23-6 X2)

위 HSET들은 **변경 시점**에만 일어난다 — 제어망 Redis가 재시작돼 전 키가 사라지면(X1: Redis 비영속), 변경이 없는 한 빈 상태가 고착된다. Gateway는 **Redis client reconnect 핸들러**로 전체 재미러를 트리거한다(프로세스 재시작과 독립, `redis-keys.md §11.6`).

*   **gateway.db 소유분(로컬·확실) = 무조건 재미러**: `state:home:spaces`·`state:home:household`·`state:device:reg`를 SQLite에서 전량 재HSET → `profile_updated`/`household_updated` PUBLISH(순서: HSET→PUBLISH, 소비자 self-heal 유도). 재미러의 `household_updated`는 **빈 신호** `"{}"`로 발행한다(`remirror.go`) — 변경 필드 페이로드가 아니라 "Redis를 재독하라"는 self-heal 트리거다(소비자는 채널 수신 즉시 `state:home:household`를 다시 읽는다). PUT 경로(§"세대 정보 변경 시")가 변경 필드 JSON을 싣는 것과 대비된다.
*   **aib-auth 미러(`profiles`·`messenger_routing`) = best-effort**: 외부 aib-auth 의존이라 복구 중 함께 down일 수 있다 → 전체 재미러를 여기에 **블로킹하지 않고**, S2S로 거주자(`omnihub-residents` 그룹 멤버) 프로필을 재조회해 재HSET하되 **aib-auth 복구 시 재시도**. (aib-auth는 **단일 세대** 거주자만 등록·관리하므로 등록 사용자 전원이 거주자다 → `SearchUsers` 전체 스캔이 곧 거주자 스캔이며, 그룹 필터는 불요하다. SearchUsers API도 그룹 서버필터를 제공하지 않는다.) 🔒 **status 게이트(불변식 — M7 delete 정합)**: `SearchUsers` 전체 스캔은 **status ∈ {ACTIVE, INACTIVE, SUSPENDED}만 채택하고 status=`DELETED`(익명화 묘비)는 제외**한 뒤 재HSET한다. M7 세대원 삭제(`admin.deleteUser`)는 **soft delete=익명화**라 행이 status=`DELETED`로 잔존하고 `SearchUsers`/`ListUsers`가 이를 미필터하므로(WHERE 없는 전량 `Find`), status 게이트 없이는 무필터 스캔이 **삭제 고스트를 `state:home:profiles`에 부활**시킨다(`DELETE /api/member-profiles/{user_id}` purge 무효화). 즉 delete 도입 후 "등록=거주자" 등식은 status 게이트와 결합해야 성립하며, **본 게이트가 그 purge의 정합 backstop**이다(`DESIGN.md D19 §5·§7`·`frontend.md §11-10 M7`). 빈 profiles는 이미 graceful(개인화 점진, `DESIGN §975`). 완료분마다 `profile_updated` PUBLISH.
*   **FLUSHALL-while-connected**(disconnect 없는 admin 조작)는 reconnect 미발화 → 수동 재시작 필요(admin-op 경계, `redis-keys.md §11.6`).

### 확장 서비스 데이터 획득 격리 (Agnostic Direct-Load)
*   **Agent 우회 배제**: Gateway는 날씨(Weather)나 공기질(Indoor-Air) 등의 확장 서비스 데이터를 획득하기 위해 Agent 서비스에 RPC를 위임하거나 의존하는 설계를 완전히 배제합니다.
*   **다이렉트 1홉 획득**: 외부 대시보드 REST API나 WebSocket 브로드캐스트 전송을 위한 확장 서비스의 상태 정보는 제어망 Redis 공유 캐시(`omnihub-redis:6379`)로부터 직접 `HGETALL`을 수행해 다이렉트 1홉으로 획득함으로써, LLM 추론 부하로부터 화면 반응성을 엄격하게 격리하고 장애 전파를 차단합니다.

---


## 기기 커미셔닝 흐름

```
POST /api/devices/commission
  body = credential 2종 택1 (필드 존재로 분기 — 정본 svc-matter DM2 §1):
      iOS     { "pairing_code": "MT:…" | "3497-011-2332" }
      Android { "passcode": 20202021, "ip": "fd12::abcd", "port": 5540,
                "vendor_id": 65521, "product_id": 32769 }        # vid/pid 는 선택
  → 두 그룹이 동시 존재하거나 둘 다 부재 → 400
  → 진행 중(pending) 커미셔닝이 있으면 → 409 (단일 in-flight)
  → Gateway 가 commission_id(UUID) 생성
  → MatterService.Commission(CommissionRequest{commission_id, credential}) gRPC 호출
  → CommissionResponse.ok = true (즉시 ACK — Matter 가 pending 기록 후 반환)
  → HTTP 202 { "commission_id":"…", "status":"commissioning_started" }   # 결과 아님

최종 판정 → 두 경로 (동등한 진실, 클라이언트가 택1):
  ① REST 폴링 (WS 미사용 클라이언트 = 모바일)
     GET /api/devices/commission/{commission_id}
     → { "commission_id":"…", "status":"pending"|"ready"|"failed",
         "node_id":"…", "error":{"code":"…","message":"…"} }
     → 404: 미지의 id 또는 TTL(10분) 만료
     Gateway 는 omnihub:state:device:commission:{id} 를 읽기만 한다(writer = Matter).

  ② WS push (웹·월패드)
     Gateway: Redis SUBSCRIBE omnihub:event:device:commissioning_result
     → CommissioningResultEvent → 전 WS 클라이언트로 push(각 연결 send 채널 경유 — G3 동시쓰기 규약):
         { "type":"commissioning_result", "success":true,  "node_id":"…", "commission_id":"…" }
         { "type":"commissioning_result", "success":false, "reason":"…",  "commission_id":"…" }

  성공 시 신규 기기는 Matter 가 이미 omnihub:state:device:unassigned 에 HSET +
  omnihub:event:device:catalog 발행 → 브라우저는 GET /api/devices 로 확인.
```

> **응답 의미론 (2026-07-28 확정):** `202` 는 **작업 접수**이며 성공이 아니다. 모바일 클라이언트가 `2xx`를 최종 성공으로 취급하면 커미셔닝 실패 시에도 OS 에 성공을 통지하게 되므로, OS 통지(Android `sendCommissioningComplete()` / iOS extension 정상 반환)는 반드시 `status:"ready"` 확인 후에만 호출한다. 권장 폴링 2~3초 간격·상한 90초(Play Services 2분 예산 내, Matter 내부 타임아웃 60초 — svc-matter DM2).

> **구현 메모:** Gateway 가 `commissioning_result` 를 구독해 WS 로 직접 push 한다(`main.go`). 성공/실패(특히 실패 사유)가 이 경로로만 사용자에게 도달한다. 과거 설계의 `unassigned_new` 간접 경로(`HSetUnassignedDevice`/`PublishUnassignedNew`)는 Matter 의 unassigned HSET + catalog 발행과 중복이라 **제거**됐다.

> **브로드캐스트 스코핑 (D23-2 G8):** 홈 전역 이벤트(`commissioning_result`·`node_removed`)는 **전 WS 클라이언트로 push**가 정본이다. OmniHub는 **단일 세대** 시스템이라 누설할 타 세대가 없고(멀티테넌시 부재), 모든 WS 연결은 동일 홈의 거주자(G5 resident scope 바인딩)다. 기기 페어링·삭제는 per-user가 아니라 **홈 공유 상태**이므로 사용자별 격리는 비해당.

## 기기 삭제 정리 (node_removed 구독 — D23-1 M5)

`state:device:reg`는 Gateway 소유 키이므로, 노드 삭제 시 그 정리도 Gateway 책임이다(소유권 준수 — Matter가 타 서비스 키를 직접 지우지 않음).

```
Gateway: Redis SUBSCRIBE omnihub:event:device:node_removed
  → NodeRemovedEvent { node_id }
  → HDEL omnihub:state:device:reg 의 node_id:* 전 필드 (해당 노드의 모든 ep 할당 제거)
  → (선택) 전 WS 클라이언트로 기기 삭제 push (각 연결 send 채널 경유 — G3)
```

Matter는 자기 소유 키(`attr`·`attr:index`·`unassigned`)만 정리한 뒤 `node_removed`를 발행한다(svc-matter.md DM5.2). DuckDB 이력은 Agent가 보존한다.

---

## 에러 처리 (D8 기준)

| 경로 | 타임아웃 | 초과 시 동작 |
|---|---|---|
| Gateway → Agent Chat | 60초 | 클라이언트에 스트림 중단 고지 |
| Gateway → Redis HSET+PUBLISH (MULTI/EXEC) | 2초 | DB 롤백 후 HTTP 500 |
| WebSocket OTT 검증 (auth-server S2S) | 2초 | 403 Forbidden 후 연결 종료 |

---

## SQLite 마이그레이션 & Pure Go 빌드 정책

1. **Pure Go SQLite 빌드 (`CGO_ENABLED=0`)**:
   * 크로스 컴파일 호환성과 배포 단일화를 위해 CGO 의존성이 없는 **`modernc.org/sqlite`** 드라이버를 기본 채택하여 정적 빌드한다.
   * 빌드 명령어: `CGO_ENABLED=0 go build -ldflags="-s -w" -o gateway main.go`
2. **마이그레이션 멱등성 보장**:
   * 기동 시 데이터베이스 연결 주입 직후, `schema_migrations` 테이블 유무 및 최종 버전을 판독하여 정렬된 SQL 마이그레이션 스크립트를 순차 적용하는 멱등성 코드를 기동 라이프사이클에 내장한다.

---

## 배포·프로세스 관리 (정본=DESIGN.md D12)

프로세스 관리 모델은 **docker-compose 단일**(2026-06-24 확정, A). gateway는 compose 서비스(`services/gateway/Dockerfile`)로 구동 — **재시작 `restart: unless-stopped`**, **기동 의존성 `depends_on: {omnihub-redis: service_healthy, auth-server: service_healthy}`**(구 systemd `Requires=`/`After=` 대체). 구 systemd unit 구성은 폐기. 상세 정본 = `DESIGN.md D12 — 배포 및 프로세스 관리`.

## 로그 레벨·이벤트 태그 정책 (2026-06-25 — ✅ 구현 완료)

> 전역 규약 = `CLAUDE.md` 로깅 규격 · 교차 서비스 비교 = `design/logging.md`. 레벨 floor = `LOG_LEVEL` env(기본 info, 공유 로거 구현 완료). 레벨 분포: info 46·warn 44·error 53·**debug 0**. 메시지 식별자 기준(줄번호 휘발).

**(1) debug 강등** (per-request/WS/RPC firehose):

| 메시지 | 위치 | 비고 |
|---|---|---|
| `REST API Request Processed` | `loggingMiddleware` | **요청마다 1회** — 최대 볼륨 |
| `WebSocket message received` | WS read loop | **WS 메시지마다 + 본문 통째** — 🔴 firehose + **본문/PII 노출**(강등 시 본문 제거/요약 동반) |
| `gRPC GetHomeProfile called by downstream service` · `gRPC AssignDevice called` | grpc_server | RPC 엔트리 트레이스 |
| `gRPC stream completed` · `gRPC Chat stream canceled externally or timed out` | stream relay | chat 턴마다 경계 |
| `WebSocket re-authenticated` | WS | 주기 재인증마다 |
| `Successfully mirrored user profileData` | auth_s2s mirror | read-path 루틴 미러 트레이스 — milestone 아님(프로필 변경은 `profile.published`가 포착), 강등(구현 시 정제·event표서 제외) |

**(2) info 유지** (lifecycle·연결 저빈도): `Configurations loaded` · `Gateway database initialized` · `Connecting to Agent/Matter/Supervisor Service` · `Bootstrapping/Successfully bootstrapped user profiles` · `Gateway HTTP/WS server listening` · `Starting/Stopping Gateway gRPC server` · `Termination signal received`·`Gateway Service terminated safely` · Redis init/connected/closing · `WebSocket client connected`/`disconnected`(연결당 1회).

**(3) 레벨 불변 + `event` 태그** (마일스톤):

| 메시지 | 레벨 | `event` |
|---|---|---|
| `presence transition` | info | `presence.changed` |
| `presence backstop expired → absent` | info | `presence.expired` |
| `Commissioning result received` | info | `commissionEvent()` 조건부 — 성공 `device.commissioned`/실패 `device.commission_failed`(성공·실패 단일 로그라 분기) |
| `Cleaned up reg fields for removed node` | info | `device.removed` |
| `HSET/HDEL Redis spaces mirror` | info | `space.mirrored`/`space.unmirrored` |
| `HSET/HDEL Redis device_regs mirror` | info | `device.mirrored`/`device.unmirrored` |
| `PUBLISH profile_updated event` | info | `profile.published` |
| `purged member mirror after account delete` | info | `member.purged` |
| `ws_active transition` | info | `service.ws_active_changed` |
| `Redis re-mirror complete`/`re-populating Gateway-owned keys` | info | `service.remirror_complete`/`service.remirror_started` |
| `MatterService.Commission gRPC call failed` | **error** | `device.commission_failed` |
| `GrantGuestAccess failed`/`RevokeGuestAccess failed` | **error** | `guest.grant_failed`/`guest.revoke_failed` |
| `CRITICAL: Failed to initialize database/Redis/start gRPC Server` | **error** | `service.startup_failed` |

**(4) 일반 warn/error**(실패 경로) 재분류 없음 — 인증/인가 거부·`*Tx failed`·`Redis mirror … failed after commit`·decode 실패·geocode degrade 등 적정 레벨.

**이미 침묵(모범)**: `writePump` 단일-writer 송신 루프·브로드캐스트·per-token write·`attribute_changed` 구독·presence heartbeat(전환 게이트) 전부 happy-path 무로그. 신규 로그는 이 게이트 패턴을 따른다.

**✅ 구현 완료(2026-06-25)**: 보안=`WebSocket message received` 본문 제거(`msg_len`). debug 강등 8(표 (1) 전부, `Successfully mirrored user profileData` 포함)·event 태그 18 + 조건부 1(`commissionEvent`). `LOG_LEVEL` 기본 info에서 강등분 평시 미출력(per-request·per-WS-msg firehose 억제). 빌드·vet·gofmt·전체 gateway 테스트 통과.
