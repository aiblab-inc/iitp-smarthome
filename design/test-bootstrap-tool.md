# 테스트 부트스트랩 툴 설계 (`home-seed`) — (B) 하이브리드

> **목적**: 풀 통합 테스트의 수동 선결 단계(`test-prerequisites.md §6`)를 **멱등 자동화**하는 백엔드 init 툴. 프론트엔드 무관(REST/WS만).
> **본질 = setup 마법사의 헤드리스 재실행**: bootstrap·createUser(aib-auth)와 household·spaces(OmniHub Gateway)를 하나로 엮은 흐름은 이미 **DESIGN D19 §4 first-run 마법사 ①~⑤**(정본 오케스트레이션)로 설계돼 있고 `frontend §11-12`가 그 UI 실현이다. `home-seed`는 **그 마법사의 UI 없는 쌍둥이**(D19 ①~⑤ 재실행) + 테스트 fixture(다수 거주자·전원 PIN·presence). 새 흐름 발명이 아니다 → 마법사와 `home-seed`는 **D19 §4를 단일 정본**으로 공유(언어가 달라 코드 공유 불가하므로 동일 시퀀스를 각자 구현, 드리프트는 D19 참조로 방지).
> **전략 = (B) 하이브리드**: MOCK_AUTH는 **단위 테스트용으로 잔존**(드리프트 보정), **통합/E2E는 본 툴이 실 aib-auth+Tyk 스택을 자동 부트스트랩**.
> **선례**: `tools/ext-seed`(확장 시드 init 컨테이너) — 동일 형태. 작성 2026-06-21.
>
> ⚠️ **SUPERSEDED 전제(2026-06-22 Tyk ingress 재설계).** 본 문서의 핵심 제약이었던 *"`/setup`·`/admin`은 Tyk 미노출 → home-seed는 compose 내부 init 컨테이너여야 한다"*(§1 결론·§2·미결1·`AUTH_DIRECT_URL`)는 **더는 성립하지 않는다.** 새 토폴로지(`svc-gateway.md` "Tyk Ingress 라우팅 토폴로지")에서 aib-auth 전부가 `/idp/*`(keyless)로 Tyk 노출된다 — `/idp/auth/*`·**`/idp/setup/*`·`/idp/admin/*` 모두 도달 가능**. 따라서 home-seed는 **순수 외부 클라이언트로 구현 가능**(init 컨테이너 강제 해소, `AUTH_DIRECT_URL` 불요 — `TYK_URL` 단일 진입). 본문의 경로는 구 `/api/auth|setup|admin` → **`/idp/auth|setup|admin`** 으로 읽고, "Tyk 미노출/3계층/오라우팅" 서술은 무시한다. **#9 구현 착수 시 본문 전수 정정**(post-MVP라 지금은 노트만).

---

## 1. 형태·위치

| 항목 | 값 |
|---|---|
| 경로 | `tools/home-seed/` (Go, `main.go` + `Dockerfile` — `ext-seed` 형제) |
| 실행 | one-shot. ① docker-compose init 컨테이너(`depends_on` auth-server+gateway healthy) ② 또는 `SEED_FILE=… go run` (호스트/CI) |
| 입력 | `SEED_FILE`(JSON, 선언형) + env(URL·옵션) |
| 통신 | **Tyk 단일 ingress(`:8080`)로 REST만** — `/internal` 미사용(공개 경로만, 외부 클라이언트처럼 동작·이식성) |
| 멱등 | 재실행 안전(check-then-create) |

---

## 2. 라우팅·인증 모델 (2026-06-21 Tyk 설정 실측 반영)

**Tyk 앱 매핑 실측**: `/api/auth/`만 aib-auth로 프록시(`auth-service` 앱, `use_keyless`, Authorization **미제거=pass-through**). **`/setup`·`/admin`은 Tyk 미노출** — catch-all `/`(keyless=False)로 빠져 **Gateway로 오라우팅**된다. 따라서 호출은 **3계층**:

| 호출 | 경유 | 토큰 |
|---|---|---|
| `login` · `me/pin`(setPin) | **Tyk `/api/auth/*`** → aib-auth(`/auth` 그룹, `me/pin`도 여기 포함 확인) | keyless / 유저 Bearer(pass-through) |
| household · spaces · presence | **Tyk catch-all `/`**(keyless=False → JWT 검증·`X-User-*` 주입) → Gateway | 유저 Bearer |
| `setup/bootstrap` · `admin/users`(createUser) | **aib-auth 직접**(`AUTH_DIRECT_URL`, 내부망) — **Tyk 미노출** | keyless / admin Bearer(aib-auth 자체 `RequireAdminAuth` 검증) |
| `setup/status` 확인 | **aib-auth 직접**(`AUTH_DIRECT`) → `{bootstrapped}` — Gateway 집계 미구현(§10-3) | keyless |

> 🔑 **결론**: `home-seed`는 **compose 내부 init 컨테이너**여야 한다(`/setup`·`/admin` 직접 도달). 순수 외부 클라이언트로 만들려면 **starter-kit Tyk에 `/api/setup/`·`/api/admin/` 앱을 추가**해야 한다(admin 웹·setup 마법사도 동일 경로가 필요하므로 **권장 — 별도 보강 항목**).

- **토큰 캐시**: admin 1개 + 거주자별 1개(login 결과 메모리 보관).
- **`accounts`(메신저 ID)는 `createUser`의 `profile_data`에 포함**(1콜) — `/internal`(B3)·직접경로 불요.

---

## 3. SEED 파일 스키마 (선언형)

```json
{
  "household": {
    "household_name": "테스트 세대",
    "address": "서울特별市 …",
    "timezone": "Asia/Seoul",
    "locale": "ko"
  },
  "spaces": [ { "name": "거실" }, { "name": "안방" }, { "name": "주방" } ],
  "admin": { "email": "admin@omnihub.test", "password": "Passw0rd!", "name": "관리자(대표거주자)" },
  "residents": [
    {
      "email": "mom@omnihub.test", "password": "Passw0rd!", "name": "엄마",
      "pin": "1234",
      "profile_data": {
        "birthdate": "1985-03-01", "role_in_family": "parent", "age_group": "adult",
        "preferred_temp_min": 21, "preferred_temp_max": 24, "wake_time": "06:30",
        "accounts": { "telegram": "111111111" }
      },
      "presence_device": { "home_bssids": ["aa:bb:cc:dd:ee:ff", "11:22:33:44:55:66"] }
    }
  ]
}
```

- 모든 `profile_data` 키는 `profile-definitions.json` 18필드 규칙 준수(특히 **flat `preferred_temp_min/max`**, enum 정규식). `accounts`는 자유 키(검증 미적용).
- `admin`은 **대표거주자 겸용** — bootstrap이 `__admin__`(admin:*) 부여, 활성화 시 `resident` role(omnihub:resident)도 부여되는지 P1에서 확인.

---

## 4. 실행 단계 (멱등)

```
P0 health-wait        : auth-server + Gateway readiness 폴링(타임아웃)
P1 bootstrap  (D19 ①) : GET /setup/status(AUTH_DIRECT) → {bootstrapped}? skip   (Gateway 집계 미구현 §10-3)
                        : else POST /setup/bootstrap {admin:{email,password,name}} (AUTH_DIRECT, keyless, pw≥8·no +addr, 1회성)
P2 admin login(D19 ②) : POST /api/auth/login {admin} (Tyk) → admin_token  ※ JWT에 omnihub:resident 포함(D19②/G1) → ③④ 게이트 통과
P3 household  (D19 ③) : PUT /api/household {...} (admin Bearer, Tyk→Gateway, upsert=멱등)
P4 spaces     (D19 ④) : GET /api/spaces → 누락분만 POST /api/spaces {name} (Tyk→Gateway)
P5 residents  (D19 ⑤) : email 존재? skip : else POST /admin/users {email,password,name,profile_data} (admin Bearer, AUTH_DIRECT)
P6 PINs  [테스트 fixture]: resident별 login(Tyk) → PUT /api/auth/me/pin {current_password, new_pin}(4~6자리) (user Bearer, self·멱등)
                       ※ 마법사 스텝5(본인·선택)를 넘어 **전원 PIN** 강제(월패드 PIN-chat 테스트 전제)
P7 presence[테스트 fixture]: presence_device resident → POST /api/presence/device/register {home_bssids} (user Bearer)
                       ⚠️ 재등록 = 새 토큰 → 멱등 위해 "등록 마커" 체크 또는 SEED_PRESENCE_RESET
P8 (범위 밖)          : Matter 커미셔닝 · 확장(ext-seed) → §6
```

각 단계 결과(생성/스킵)와 토큰을 구조화 로그로 출력. 비-멱등 실패는 명확한 exit code.

---

## 5. 멱등성 규칙

| 대상 | 멱등 처리 |
|---|---|
| bootstrap | `setup/status.bootstrapped` 선검사 → skip |
| household | `PUT` upsert(자연 멱등) |
| spaces | 이름 기준 diff 후 누락분만 생성 |
| createUser | email 존재 검사 → skip(또는 409 graceful) |
| setPin | 덮어쓰기(자연 멱등) |
| presence register | **비멱등**(매 호출 새 토큰) → 등록 마커로 skip 또는 명시 `--reset` |

---

## 6. 범위 경계 (이 툴이 하지 않는 것)

- **Matter 기기 커미셔닝**: `matter-sim`(`:5600` 페어링 코드) + matter 서비스 자동 발견 영역 → 별도(또는 `home-seed`에 옵션 Phase 추가 시 matter 서비스 커미셔닝 트리거 필요).
- **확장(KMA·입차)**: 기존 **`ext-seed`**(`deploy/seeds/*.json`)가 담당 → 중복 안 함.
- **월패드 신원-매핑·`/api/wallpad/chat-auth`·B3 caller**: Gateway **코드 미구현**(이번 세션 설계분). 본 툴은 이들 플로우의 **데이터(거주자·PIN·프로필)만 준비** — 플로우 실행 테스트는 Gateway 구현 후 별도 하네스.

---

## 7. 헤드리스 보강 (프론트 없이)

| 항목 | 처리 |
|---|---|
| Passkey | **스킵**(setup 선택 단계) — 헤드리스 미사용 |
| MFA(TOTP) | 필요 시 `POST /api/auth/login/mfa-setup/initiate` → secret 받아 **OTP 코드 계산**(`github.com/pquerna/otp` 등) → verify. 테스트 기본은 password-only로 단순화 |
| critical 승격 | password elevate 또는 TOTP — 스크립트화 |
| 검사 콘솔 | 기존 **`/debug`(debug.html)** 활용 — UI 개발 불요 |

---

## 8. (B) 하이브리드 — MOCK_AUTH 보정 (툴과 별개, 소규모 코드 변경)

단위 테스트가 caregiver/admin 경로를 탈 수 있도록 mock 세션 드리프트 보정:

- `services/gateway/main.go:678`(REST `authenticate`)·`:1363`(WS) 의 mock scopes
  `["omnihub:resident","omnihub:critical"]` → **`admin:*` 추가**, 또는
- **`MOCK_AUTH_SCOPES` env**로 설정 가능화(기본은 resident+critical+admin:*; 테스트별 축소 가능).

> MOCK_AUTH는 **제거하지 않음**(단위·격리 dev 유지, `decoupled-development-strategy.md §2`). 통합/E2E만 `home-seed` 실스택.

---

## 9. 설정(env)

| env | 기본 | 용도 |
|---|---|---|
| `SEED_FILE` | (필수) | 시드 JSON 경로 |
| `TYK_URL` | `http://tyk:8080` | 공개 ingress 베이스 |
| `AUTH_DIRECT_URL` | `http://auth-server:3000/api` | **필수**(현 Tyk 설정) — `/setup`·`/admin`이 Tyk 미노출이라 aib-auth 직접(내부망). Tyk에 `/api/setup/`·`/api/admin/` 앱 추가 시 불요 |
| `SEED_PRESENCE_RESET` | `false` | presence 재등록 강제 |
| `HEALTH_TIMEOUT` | `60s` | P0 대기 상한 |

compose(full) init 컨테이너:
```yaml
home-seed:
  build: { context: ., dockerfile: tools/home-seed/Dockerfile }
  environment:
    SEED_FILE: "/seeds/home.json"
    TYK_URL: "http://tyk:8080"                       # /api/auth/* + Gateway 라우트
    AUTH_DIRECT_URL: "http://auth-server:3000/api"   # /setup·/admin (Tyk 미노출)
  volumes: ["./deploy/seeds:/seeds:ro"]
  depends_on:
    tyk: { condition: service_started }
    auth-server: { condition: service_healthy }
    gateway: { condition: service_healthy }
  restart: "no"   # one-shot
```

---

## 10. 구현 선결·검증 항목

1. ✅ **해소(2026-06-21 실측)**: Tyk는 `/api/auth/`만 프록시(Authorization pass-through), `me/pin`은 `/auth` 그룹이라 커버. **`/setup`·`/admin`은 Tyk 미노출** → aib-auth 직접(`AUTH_DIRECT_URL`) 또는 Tyk 앱 추가(§2). 이 사실이 **init-컨테이너 형태를 강제**한다.
2. ✅ **확정(소스 대조 2026-06-21)**: `POST /api/auth/login` 응답 = `{access_token, refresh_token, user{...}}`(바디·snake_case, `access_token` 직독 — auth.go:279). `createUser` 요청 = `{email, password, name, status?, profile_data}`(admin.go:712; `status:"ACTIVE"`로 즉시 활성).
3. 🔴 **발견 — Gateway `/api/setup/status` 미구현**: Gateway 코드에 라우트/핸들러 없음(`setup_state` 테이블만, db.go:125). DESIGN D19 §4의 `{configured, missing[]}` **집계는 미구현 설계 항목**. → 툴은 **aib-auth `GET /setup/status`(AUTH_DIRECT) → `{bootstrapped}`**(setup.go:44)로 P1 판정(툴의 멱등은 phase별 자체 검사라 집계 불요). **별도 항목**: 프론트 first-run 감지(D19)도 이 Gateway 집계 구현 필요.
4. ✅ **확정**: `PUT /auth/me/pin` 바디 = **`{current_password, new_pin}`**(4~6자리, auth.go:773) — 구 추정 `{pin, password}` **정정**. `bootstrap` 바디 = `{admin:{email, password, name}}`(pw≥8·sub-addressed(+) 금지, setup.go:66).
5. ✅ **해소(D19 ②/G1)**: bootstrap admin은 P2 로그인 JWT에 `omnihub:resident`를 포함한다(DESIGN D19 §4 ②가 ③ 전에 부여, G1=`DESIGN §1208`이 이 순서 성립 확정) → P3·P4 Gateway 게이트 통과. **P1.5 불요.**

---

## 부록 — 참조

| 항목 | 위치 |
|---|---|
| 선례(init seed 툴) | `tools/ext-seed/main.go` · `deploy/seeds/*.json` |
| 수동 단계(자동화 원본) | `design/test-prerequisites.md §6` |
| Gateway 대상 라우트 | `services/gateway/main.go:450·460·461`(spaces·household·presence) |
| aib-auth 라우트 | `services/auth-server-go/cmd/auth-server/main.go`(`/setup/bootstrap`·`/auth/login`·`/admin/users`·`/me/pin`) |
| 프로필 18필드 | `starter-kit/config/profile-definitions.json` |
| MOCK_AUTH 처리 | `services/gateway/{config.go, main.go:370·384·672·1360·1461, remirror.go:58}` |
