# 테스트 부트스트랩 툴 설계 (`home-seed`) — (B) 하이브리드

> **목적**: 풀 통합 테스트의 수동 선결 단계(`test-prerequisites.md §6`)를 **멱등 자동화**하는 백엔드 init 툴. 프론트엔드 무관(REST/WS만).
> **본질 = setup 마법사의 헤드리스 재실행**: bootstrap·createUser(aib-auth)와 household·spaces(OmniHub Gateway)를 하나로 엮은 흐름은 이미 **DESIGN D19 §4 first-run 마법사 ①~⑤**(정본 오케스트레이션)로 설계돼 있고 `frontend §11-12`가 그 UI 실현이다. `home-seed`는 **그 마법사의 UI 없는 쌍둥이**(D19 ①~⑤ 재실행) + 테스트 fixture(다수 거주자·전원 PIN·presence). 새 흐름 발명이 아니다 → 마법사와 `home-seed`는 **D19 §4를 단일 정본**으로 공유(언어가 달라 코드 공유 불가하므로 동일 시퀀스를 각자 구현, 드리프트는 D19 참조로 방지).
> **전략 = (B) 하이브리드**: MOCK_AUTH는 **단위 테스트용으로 잔존**(드리프트 보정), **통합/E2E는 본 툴이 실 aib-auth+Tyk 스택을 자동 부트스트랩**.
> **선례**: `tools/ext-seed`(확장 시드 init 컨테이너) — 동일 형태. 작성 2026-06-21 · **본문 전수 정정 2026-06-22**(Tyk `/idp/*` 토폴로지 반영 + P7 정본화 + 갭C 선결 추가).

---

## 0. 선결 조건 (구현 착수 전 충족 필수)

| 선결 | 상태 | 비고 |
|---|---|---|
| 갭A `GET /api/household` 신설 | ✅ 완료 | D19 §5 |
| 갭B `POST /api/spaces` 서버-id 전환(`{name}`만) | ✅ 완료(2026-06-22) | frontend.md §11-10 M3 |
| **갭C presence register 정본화** | ✅ **완료(2026-06-22)** | `home_bssids` 컬럼(db v9) + 바디 + `X-Presence-Token` upsert. §11 |

> 갭A·갭B·갭C 선결 모두 충족 → **#9 착수 가능**.

---

## 1. 형태·위치

| 항목 | 값 |
|---|---|
| 경로 | `tools/home-seed/` (Go, `main.go` + `Dockerfile` — `ext-seed` 형제) |
| 실행 | one-shot. ① `docker-compose.full.yml` `profiles:[seed]` 일회성 서비스(`depends_on` auth-server+gateway healthy) ② 또는 `SEED_FILE=… go run` (호스트/CI) |
| 입력 | `SEED_FILE`(JSON, 선언형) + env(URL·옵션) |
| 통신 | **Tyk 단일 ingress(`:8080`)로 REST만** — `TYK_URL` 단독 진입. `/internal` 미사용(공개 경로만, 순수 외부 클라이언트) |
| 멱등 | 재실행 안전(check-then-create) |

> **순수 외부 클라이언트**: 구 설계는 `/setup`·`/admin`이 Tyk 미노출이라 init 컨테이너(`AUTH_DIRECT_URL` 내부망 직결)를 강제했으나, 2026-06-22 Tyk 토폴로지(`svc-gateway.md` 정본)에서 aib-auth 전부가 **`/idp/*`(keyless)**로 노출돼 **init 컨테이너 강제·`AUTH_DIRECT_URL` 모두 소멸**. compose 서비스든 호스트 `go run`이든 `TYK_URL` 하나로 동작.

---

## 2. 라우팅·인증 모델 (2026-06-22 Tyk `/idp/*` 토폴로지)

**Tyk 네임스페이스(첫 세그먼트 disjoint, `svc-gateway.md` 정본)**: `/idp/*` → auth-server(keyless, 자체 Bearer 강제), `/api/*` → gateway(JWT 검증·`X-User-*` 주입), `/api/setup/status` → gateway(keyless carve-out). 따라서 호출은 **2 타겟**:

| 호출 | 경유 | 토큰 |
|---|---|---|
| `bootstrap` · `setup/status`(aib-auth) · `admin/users`(createUser) | **Tyk `/idp/setup/*`·`/idp/admin/*`** → auth-server | keyless / admin Bearer(auth-server 자체 `RequireAdminAuth`) |
| `login` · `me/pin`(setPin) | **Tyk `/idp/auth/*`** → auth-server | keyless / 유저 Bearer |
| household · spaces · presence/device/register | **Tyk `/api/*`**(JWT 검증·`X-User-*` 주입) → Gateway | 유저 Bearer |
| `setup/status`(집계) | **Tyk `/api/setup/status`**(keyless carve-out) → Gateway → `{configured, missing[]}` | keyless |

> 🔑 **결론**: `home-seed`는 **순수 외부 클라이언트**로 충분하다(`TYK_URL` 단독). 모든 경로가 Tyk를 통해 도달하므로 내부망 직결·init 컨테이너 강제가 불요하다.

- **토큰 캐시**: admin 1개 + 거주자별 1개(login 결과 메모리 보관) + presence_token(device별, 멱등 재등록용).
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
      "presence_device": { "device_id": "mom-phone", "home_bssids": ["aa:bb:cc:dd:ee:ff", "11:22:33:44:55:66"] }
    }
  ]
}
```

- `spaces`는 **`{name}`만**(갭B — 서버가 불투명 `space-<uuid>` 생성).
- 모든 `profile_data` 키는 `profile-definitions.json` 18필드 규칙 준수(특히 **flat `preferred_temp_min/max`**, enum 정규식). `accounts`는 자유 키(검증 미적용).
- `presence_device`는 **`{device_id, home_bssids[]}`**(갭C 정본 register 바디). `home_bssids`=등록 홈 BSSID 집합(db-schema §2.4).
- `admin`은 **대표거주자 겸용** — bootstrap이 `__admin__`(admin:*) + `resident` role 부여(D19 ②/G1, P2 로그인 JWT에 `omnihub:resident` 포함).

---

## 4. 실행 단계 (멱등)

```
P0 health-wait        : auth-server + Gateway readiness 폴링(타임아웃)
P1 bootstrap  (D19 ①) : GET /idp/setup/status → {bootstrapped}? skip
                        : else POST /idp/setup/bootstrap {admin:{email,password,name}} (keyless, pw≥8·no +addr, 1회성)
P2 admin login(D19 ②) : POST /idp/auth/login {admin} → admin_token  ※ JWT에 omnihub:resident 포함(D19②/G1) → ③④ 게이트 통과
P3 household  (D19 ③) : PUT /api/household {...} (admin Bearer, Tyk→Gateway, upsert=멱등)
P4 spaces     (D19 ④) : GET /api/spaces → 이름 누락분만 POST /api/spaces {name} (Tyk→Gateway, 갭B)
P5 residents  (D19 ⑤) : email 존재? skip : else POST /idp/admin/users {email,password,name,status:"ACTIVE",profile_data} (admin Bearer)
P6 PINs  [테스트 fixture]: resident별 login → PUT /idp/auth/me/pin {current_password, new_pin}(4~6자리) (user Bearer, self·멱등)
                       ※ 마법사 스텝5(본인·선택)를 넘어 **전원 PIN** 강제(월패드 PIN-chat 테스트 전제)
P7 presence[테스트 fixture]: presence_device resident → POST /api/presence/device/register {device_id, home_bssids} (user Bearer, 갭C)
                       ※ 멱등: presence_token 캐시 보유 시 X-Presence-Token 동봉 재등록 → home_bssids in-place 갱신(토큰 재발급 없음)
P8 (범위 밖)          : Matter 커미셔닝 · 확장(ext-seed) → §6
```

각 단계 결과(생성/스킵)와 토큰을 구조화 로그로 출력. 비-멱등 실패는 명확한 exit code.

> **P1 판정 선택지**: 위는 aib-auth `/idp/setup/status`(`{bootstrapped}`)로 bootstrap만 본다(툴의 멱등은 phase별 자체검사라 충분). gateway `/api/setup/status`(`{configured, missing:[admin|address|spaces]}`, **구현 완료**)를 쓰면 P1~P4를 1콜 resumable로 묶을 수 있으나 residents/PIN/presence는 어차피 phase별이라 **기본은 per-phase 자체검사 유지**(집계는 선택적 최적화).

---

## 5. 멱등성 규칙

| 대상 | 멱등 처리 |
|---|---|
| bootstrap | `/idp/setup/status.bootstrapped` 선검사 → skip |
| household | `PUT` upsert(자연 멱등) |
| spaces | 이름 기준 diff 후 누락분만 생성(append-only라 클라 reconcile 책임) |
| createUser | email 존재 검사 → skip(또는 409 graceful) |
| setPin | 덮어쓰기(자연 멱등) |
| presence register | **`X-Presence-Token` 동봉 재등록 → home_bssids in-place 갱신**(갭C 정본, 토큰 재발급 없음). 토큰 미캐시(최초) → 신규 행. `SEED_PRESENCE_RESET` **불요·삭제** |

---

## 6. 범위 경계 (이 툴이 하지 않는 것)

- **Matter 기기 커미셔닝**: `matter-sim`(`:5600` 페어링 코드) + matter 서비스 자동 발견 영역 → 별도(또는 `home-seed`에 옵션 Phase 추가 시 matter 서비스 커미셔닝 트리거 필요).
- **확장(KMA·입차)**: 기존 **`ext-seed`**(`deploy/seeds/*.json`)가 담당 → 중복 안 함.
- **월패드 신원-매핑·`/api/wallpad/chat-auth`·B3 caller**: Gateway 구현 영역. 본 툴은 이들 플로우의 **데이터(거주자·PIN·프로필)만 준비** — 플로우 실행 테스트는 Gateway 구현 후 별도 하네스.

---

## 7. 헤드리스 보강 (프론트 없이)

| 항목 | 처리 |
|---|---|
| Passkey | **스킵**(setup 선택 단계) — 헤드리스 미사용 |
| MFA(TOTP) | 필요 시 `POST /idp/auth/login/mfa-setup/initiate` → secret 받아 **OTP 코드 계산**(`github.com/pquerna/otp` 등) → verify. 테스트 기본은 password-only로 단순화 |
| critical 승격 | password elevate 또는 TOTP — 스크립트화 |
| 검사 콘솔 | 기존 **`/debug`(debug.html)** 활용 — UI 개발 불요 |

---

## 8. (B) 하이브리드 — MOCK_AUTH 보정 (툴과 별개, 소규모 코드 변경)

단위 테스트가 caregiver/admin 경로를 탈 수 있도록 mock 세션 드리프트 보정:

- **`MOCK_AUTH_SCOPES` env**(✅ 구현 완료, 커밋 f5c2312) — 기본 `omnihub:resident omnihub:critical admin:*`, 테스트별 축소 가능. mock 분기 단일 소스.

> MOCK_AUTH는 **제거하지 않음**(단위·격리 dev 유지, `decoupled-development-strategy.md §2`). 통합/E2E만 `home-seed` 실스택.

---

## 9. 설정(env)

| env | 기본 | 용도 |
|---|---|---|
| `SEED_FILE` | (필수) | 시드 JSON 경로 |
| `TYK_URL` | `http://tyk:8080` | **단일 진입**(`/idp/*` + `/api/*` 전부) |
| `HEALTH_TIMEOUT` | `60s` | P0 대기 상한 |

> `AUTH_DIRECT_URL`·`SEED_PRESENCE_RESET` **삭제**(전자=`/idp/*` 노출로 불요, 후자=갭C 정본 upsert로 불요).

`docker-compose.full.yml` 일회성 서비스(`profiles:[seed]`):
```yaml
home-seed:
  build: { context: ., dockerfile: tools/home-seed/Dockerfile }
  profiles: ["seed"]
  environment:
    SEED_FILE: "/seeds/home.json"
    TYK_URL: "http://tyk:8080"
  volumes: ["./deploy/seeds:/seeds:ro"]
  depends_on:
    tyk: { condition: service_started }
    auth-server: { condition: service_healthy }
    gateway: { condition: service_healthy }
  restart: "no"   # one-shot
```

---

## 10. 구현 선결·검증 항목

1. ✅ **해소(2026-06-22 Tyk 토폴로지)**: aib-auth 전부 `/idp/*`(keyless) 노출 → `home-seed`는 순수 외부 클라이언트(`TYK_URL` 단독). 구 "init 컨테이너 강제·`AUTH_DIRECT_URL`·Tyk 앱 추가 보강" **전부 소멸**.
2. ✅ **확정(소스 대조 2026-06-21)**: `POST /idp/auth/login` 응답 = `{access_token, refresh_token, user{...}}`(바디·snake_case, `access_token` 직독 — auth.go:279). `createUser` 요청 = `{email, password, name, status?, profile_data}`(admin.go:712; `status:"ACTIVE"`로 즉시 활성).
3. ✅ **해소(구현 확인 2026-06-22)**: Gateway `/api/setup/status` 집계(`{configured, missing[]}`)는 **구현 완료**(`main.go:466·885`). 구 "🔴 미구현" 폐기. P1은 aib-auth `/idp/setup/status`(`{bootstrapped}`) 또는 gateway 집계 중 택일(§4 노트).
4. ✅ **확정**: `PUT /idp/auth/me/pin` 바디 = **`{current_password, new_pin}`**(4~6자리, auth.go:773). `bootstrap` 바디 = `{admin:{email, password, name}}`(pw≥8·sub-addressed(+) 금지, setup.go:66).
5. ✅ **해소(D19 ②/G1)**: bootstrap admin은 P2 로그인 JWT에 `omnihub:resident`를 포함한다 → P3·P4 Gateway 게이트 통과. **P1.5 불요.**
6. ✅ **갭C 완료(2026-06-22)**: presence register 정본화(§11) — P7의 `home_bssids` 충족·멱등 upsert 전제 해소.

---

## 11. 갭C — presence register 정본화 (✅ 완료 2026-06-22)

**불일치(2026-06-22 발견)**: BSSID 보정은 2026-06-21 G2에서 정본에 추가됐으나(svc-gateway §186-187, db-schema §74-80, DESIGN G2), presence 코드 구현은 그 이전(2026-06-15 D23-2 step4)이라 **back-implement가 누락**. 구 코드(`presence.go`·`db.go` v4)는 `device_id`만 받고 `home_bssids` 컬럼·upsert 경로가 없었다 → 갭C로 정본화.

| 변경 | 형태 | 상태 |
|---|---|---|
| **db 마이그레이션 Version 9** | `ALTER TABLE presence_devices ADD COLUMN home_bssids TEXT NOT NULL DEFAULT '[]'` (JSON 배열 문자열). v1 baseline 동결 불변 + Version 7 `ALTER ADD COLUMN` 선례와 동형(가산 마이그레이션) | ✅ `db.go` |
| **register 바디** | `{device_id, home_bssids []string}` — JSON 직렬화 저장(nil→`[]`) | ✅ `presence.go` |
| **멱등 upsert(정본 §187)** | `X-Presence-Token` 헤더 동봉 + 그 해시가 **본인(`session.ID`) 행**으로 풀리면 → `UPDATE presence_devices SET home_bssids=? WHERE token_hash=?`(in-place, 토큰 재발급 없음·기존 토큰 200). 미동봉·무효·타인 소유 → 신규 토큰(새 행) | ✅ `presence.go` |
| heartbeat | 무변경(멤버십 매칭은 앱 로컬) | — |

> 정본: svc-gateway 기기토큰 §186-187 · db-schema §2.4 §74-80. 추가 설계 결정 없이 정본 그대로 구현. 테스트 6(home_bssids 저장·본인토큰 in-place·무토큰 신규행·타인토큰 신규·device_id누락400·405) + 빌드·vet·전체 회귀 통과(`presence_test.go`).

---

## 부록 — 참조

| 항목 | 위치 |
|---|---|
| 선례(init seed 툴) | `tools/ext-seed/main.go` · `deploy/seeds/*.json` |
| 수동 단계(자동화 원본) | `design/test-prerequisites.md §6` |
| Tyk 토폴로지 정본 | `design/svc-gateway.md` "Tyk Ingress 라우팅 토폴로지" |
| Gateway 대상 라우트 | `services/gateway/main.go`(`/api/household`·`/api/spaces`·`/api/presence/device/register`·`/api/setup/status`) |
| aib-auth 라우트(Tyk `/idp/*`) | auth-server `/setup/bootstrap`·`/auth/login`·`/admin/users`·`/auth/me/pin`·`/setup/status` |
| 프로필 18필드 | `starter-kit/config/profile-definitions.json` |
| presence 정본(갭C) | `services/gateway/{presence.go, db.go}` · `design/svc-gateway.md` §186-187 · `design/db-schema.md` §2.4 |
| MOCK_AUTH 처리 | `services/gateway/{config.go, main.go}` · `MOCK_AUTH_SCOPES`(커밋 f5c2312) |
