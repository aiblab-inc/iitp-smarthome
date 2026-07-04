# 테스트 부트스트랩 툴 설계 (`home-seed`) — (B) 하이브리드

> **목적**: 풀 통합 테스트의 수동 선결 단계(`test-prerequisites.md §6`)를 **멱등 자동화**하는 백엔드 init 툴. 프론트엔드 무관(REST/WS만).
> **본질 = setup 마법사의 헤드리스 재실행**: bootstrap·createUser(aib-auth)와 household·spaces(OmniHub Gateway)를 하나로 엮은 흐름은 이미 **DESIGN D19 §4 first-run 마법사 ①~⑤**(정본 오케스트레이션)로 설계돼 있고 `frontend §11-12`가 그 UI 실현이다. `home-seed`는 **그 마법사의 UI 없는 쌍둥이**(D19 ①~⑤ 재실행) + 테스트 fixture(다수 거주자·전원 PIN·presence). 새 흐름 발명이 아니다 → 마법사와 `home-seed`는 **D19 §4를 단일 정본**으로 공유(언어가 달라 코드 공유 불가하므로 동일 시퀀스를 각자 구현, 드리프트는 D19 참조로 방지).
> **전략 = (B) 하이브리드**: **단위 테스트는 Tyk 주입 신원 헤더(`X-User-*`)를 직접 모사**(MOCK_AUTH bypass는 2026-06-24 폐지 — 인증은 항상 실 경로), **통합/E2E는 본 툴이 실 aib-auth+Tyk 스택을 자동 부트스트랩**.
> **선례**: `tools/ext-seed`(확장 시드 init 컨테이너) — 동일 형태. 작성 2026-06-21 · **본문 전수 정정 2026-06-22**(Tyk `/idp/*` 토폴로지 반영 + P7 정본화 + 갭C 선결 추가).

---

## 0. 선결 조건 (구현 착수 전 충족 필수)

| 선결 | 상태 | 비고 |
|---|---|---|
| 갭A `GET /api/household` 신설 | ✅ 완료 | D19 §5 |
| 갭B `POST /api/spaces` 서버-id 전환(`{name}`만) | ✅ 완료(2026-06-22) | frontend.md §11-10 M3 |
| **갭C presence register 정본화** | ✅ **완료(2026-06-22)** | `home_bssids` 컬럼(db v9) + 바디 + `X-Presence-Token` upsert. §11 |
| **갭D commission 게이트 `critical→resident`** | ✅ **완료(2026-06-22)** | `handleCommission` `omnihub:critical→omnihub:resident`. 테스트 3(resident충분·비-resident403·405) + 빌드·vet·전체 회귀 통과(`main.go`·`commission_test.go`). §12 |
| **(동반) agent `MOCK_MATTER` 제거** | ✅ **완료(2026-06-22)** | `core.py`(run_direct_item·control_device)·`main.py`(fast-path)·`apply_optimistic_state` 제거 + `control_cl.py` docstring. py_compile·fast_path 테스트 통과. dev 전략 문서(decoupled·test-prereq)도 matter-sim 경유로 정합. §12-4 |

> 갭A·갭B·갭C·갭D ✅ 충족 + MOCK_MATTER 제거 ✅. **#9 home-seed 툴 착수만 남음** — P8 매터 시드(커미셔닝+할당) 포함.

---

## 1. 형태·위치

| 항목 | 값 |
|---|---|
| 경로 | `tools/home-seed/` (Go, `main.go` + `Dockerfile` — `ext-seed` 형제) |
| 실행 | one-shot. ① `docker-compose.yml` `profiles:[seed]` 일회성 서비스(`depends_on` auth-server+gateway healthy) ② 또는 `SEED_FILE=… go run` (호스트/CI) |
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
- **프로필(메신저 ID 포함)은 P6 가 self `PUT /api/member-profiles/me`로 시드**(B3 write-through → aib-auth + gateway 미러 `state:home:profiles` + `messenger_routing` 투영). ⚠️ **`createUser`의 `profile_data`만으로는 gateway 미러·messenger_routing 이 비어**(createUser=aib-auth만 기록, 미러는 gateway 소유) remirror 전까지 메신저 라우팅이 끊긴다(2026-06-30 갭 정정) → P5 는 **minimal 생성**, 프로필은 P6 가 단일 권위 write. 메신저 키 = **flat `account_telegram`/`account_discord`**(projectMessengerRouting canon, nested `accounts` 아님).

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
  "spaces": [ { "name": "거실", "sim_space": "living" }, { "name": "안방", "sim_space": "bedroom" }, { "name": "주방", "sim_space": "kitchen" } ],
  "admin": { "username": "dad", "email": "dad@omnihub.test", "password": "Passw0rd!", "name": "관리자(대표거주자)" },  // "admin"=aib-auth 예약어(차단)
  "residents": [
    {
      "username": "mom", "email": "mom@omnihub.test", "password": "Passw0rd!", "name": "엄마",
      "pin": "1234",
      "profile_data": {
        "role_in_family": "parent", "age_group": "adult",
        "preferred_temp_min": 21, "preferred_temp_max": 24, "wake_time": "06:30",
        "account_telegram": "111111111"
      },
      "presence_device": { "device_id": "mom-phone", "home_bssids": ["aa:bb:cc:dd:ee:ff", "11:22:33:44:55:66"] }
    }
  ]
}
```

- `spaces`는 **`{name}`만** 서버로 전송(갭B — 서버가 불투명 `space-<uuid>` 생성). **`sim_space`(선택)**는 매터 시드(P8) 전용 로컬 노브 — 서버 미전송, home-seed가 sim 기기의 `space`(5종 `living/bedroom/kitchen/entrance/bathroom`)를 이 키와 매칭해 해당 공간의 `space_id`로 할당(매핑 방식 (i), §12). `sim_space` 없는 공간엔 자동 할당 없음.
- 모든 `profile_data` 키는 `profile-definitions.json` 규칙 준수(특히 **flat `preferred_temp_min/max`·`account_telegram`**, enum 정규식). 비-canon 키(`birthdate`·`gender` 등)는 소비자(agent·gateway 투영)가 안 읽으므로 넣지 않는다. **`primary_space`(agent 미소비·UI 표시 전용)·`account_discord`(텔레그램만 라이브 E2E)는 시드에서 제외**(2026-06-30) — canon 정의엔 존재하나 시드 fixture 가 안 채움.
- `presence_device`는 **`{device_id, home_bssids[]}`**(갭C 정본 register 바디). `home_bssids`=등록 홈 BSSID 집합(db-schema §2.4).
- `admin`은 **대표거주자 겸용** — bootstrap이 `__admin__`(admin:*) + `resident` role 부여(D19 ②/G1, P2 로그인 JWT에 `omnihub:resident` 포함). **스키마는 `resident`와 동형**(pin·profile_data·presence_device 보유) — bootstrap 바디엔 `{email,password,name}`만 보내고 PIN·프로필·presence 는 P6/P7 이 admin 토큰으로 시드(전원 동일 처리). 단, 본인 프로필 편집은 `/profile` self(§9-B).
- `floorplan`(선택)은 `{width, height, points{id:{x,y}}, rooms:[{id, space, corners[]}]}` — `rooms[].space`=공간 **이름**(런타임 `space_id` 해석, walls/doors 는 P4b 가 빈 배열로 채움). 있으면 평면도 E2E(웹·월패드 렌더, P8 기기 배치)까지 시드, 없으면 그리드 폴백.

---

## 4. 실행 단계 (멱등)

```
P0 health-wait        : auth-server + Gateway readiness 폴링(타임아웃)
P1 bootstrap  (D19 ①) : GET /idp/setup/status → {bootstrapped}? skip
                        : else POST /idp/setup/bootstrap {admin:{username,email,password,name}} (keyless, pw≥8·no +addr, 1회성 — username 필수 v0.17.0)
P2 admin login(D19 ②) : POST /idp/auth/login {username,password} → admin_token (v0.17.0 — email 로그인 폐지)  ※ JWT에 omnihub:resident 포함(D19②/G1) → ③④ 게이트 통과
P3 household  (D19 ③) : PUT /api/household {...} (admin Bearer, Tyk→Gateway, upsert=멱등)
P4 spaces     (D19 ④) : GET /api/spaces → 이름 누락분만 POST /api/spaces {name} (Tyk→Gateway, 갭B)
P4b floorplan [선택]   : seed.floorplan 있으면 rooms.space(이름)→space_id 해석 후 PUT /api/floorplan
                       {width,height,points,walls:[],doors:[],rooms:[{id,space_id,corners}]} (admin Bearer).
                       space_id→centroid(corner 평균) 맵 산출 → P8 배치에 사용. 없으면 그리드 폴백(평면도 E2E 생략).
P5 residents  (D19 ⑤) : username/email 존재? skip : else POST /idp/admin/users {username,email,password,name,status:"ACTIVE"} (admin Bearer, minimal — profile_data 는 P6)
P6 profile+PIN[fixture]: **admin(대표거주자) 포함 전원** 처리(admin 토큰=P2 재사용, residents 만 login) →
                       (a) PUT /api/member-profiles/me {profile_data} (user Bearer, self·멱등 — gateway 미러+messenger_routing 투영. 메신저 라우팅 동작 전제)
                           ※ profile_data 는 canon 키 시드(민감 레이어⑤·quiet·preferred_* 포함). `primary_space`(agent 미소비)·`account_discord`(텔레그램만 E2E)는 제외(2026-06-30).
                       (b) PUT /idp/auth/me/pin {current_password, new_pin}(4~6자리) (user Bearer, self·멱등)
                       ※ 마법사 스텝5(본인·선택)를 넘어 **전원 PIN** 강제(월패드 PIN-chat 테스트 전제)
P7 presence[테스트 fixture]: **admin 포함 전원** presence_device → POST /api/presence/device/register {device_id, home_bssids} (user Bearer, 갭C)
                       ※ 프로세스내 토큰캐시 보유 시 X-Presence-Token 동봉 → home_bssids in-place 갱신(토큰 재발급 없음).
                       ⚠️ cross-run 비멱등(라이브 E2E 2026-06-23 실측): `--rm` 시드는 토큰 미보존 → 별도 실행 P7은
                       무토큰 등록 → 신규 presence_devices 행(갭C `TestPresence_ReregisterWithoutTokenNewRow` 설계 의도).
                       또한 선형 P7은 기기당 1회라 토큰캐시 in-place 경로는 단일실행 내에선 미발화. 누적 행은 동일
                       owner/device/bssids라 presence 해석 무해(게이트웨이 버그 아님·갭C token-keyed 재설치 모델 귀결).
                       클린 멱등 = `down -v` 리셋(매터 orphan과 동일 계약, §12).
P8 matter[fixture]    : sim /devices(SIM_URL:5600) 읽어 [{id,label,space,type,pairing_code}]. **기기별 직렬 처리**(상관·멱등):
                       라벨이 이미 assigned(GET /api/devices)면 skip
                       : else POST /api/devices/commission {pairing_code} (admin resident Bearer, 갭D) → 202
                       : GET /api/devices 폴링 — 새 미할당 노드 등장까지(직렬이라 1개) → 그 노드 = 해당 sim 기기
                       : 카탈로그 endpoints[].ep 추출 → ep별 PUT /api/devices/{node_id}/{ep} {label: sim.label, space_id: map(sim.space)} (resident)
                       ※ map: sim.space ⟶ spaces[].sim_space 일치 공간의 space_id (§12). 미매칭 sim.space=미할당+로그
                       ※ 순수 REST 폴링 상관(Redis/WS 미구독 — 외부 클라이언트 원칙). 직렬이라 미할당 diff=1개로 명확
                       : (평면도 시드 시) PUT /api/devices/{node_id}/placement {x,y} — P4b centroid[space_id]에 핀 배치
                         (노드당 1회·방별 3-wide 격자 오프셋으로 겹침 방지). 웹 그리드⇄평면도 토글·월패드 1차뷰 E2E 가시화.
P9 (범위 밖)          : 확장(ext-seed) → §6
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
| createUser | username/email 존재 검사 → skip(또는 409 graceful) |
| setPin | 덮어쓰기(자연 멱등) |
| presence register | **`X-Presence-Token` 동봉 재등록 → home_bssids in-place 갱신**(갭C 정본, 토큰 재발급 없음). 토큰 미캐시(최초) → 신규 행. `SEED_PRESENCE_RESET` **불요·삭제** |
| matter commission+assign | **라벨 기준 skip** — sim 라벨 15종 전부 고유(거실등·도어락…)라 멱등 키로 사용. assigned 집합에 그 라벨 있으면 commission·assign 모두 skip. assign 은 `(node_id, ep)` 자연 멱등. ⚠️ 크래시로 commissioned-but-unassigned orphan 발생 시(좁은 창) 재실행이 재커미셔닝 시도→matter "이미 등록" 에러: 로그 후 운영자가 `docker volume rm matter-data sim-data`로 리셋(테스트 툴 허용 한계, §12) |

---

## 6. 범위 경계 (이 툴이 하지 않는 것)

- **Matter 기기 커미셔닝·할당**: ✅ **범위 안으로 변경(2026-06-22)** — P8이 matter-sim 기기를 커미셔닝하고 시드 공간에 할당한다(§12). 구 "범위 밖" 폐기.
- **확장(KMA·입차)**: 기존 **`ext-seed`**(`deploy/seeds/*.json`)가 담당 → 중복 안 함.
- **월패드 신원-매핑·`/api/wallpad/chat-auth`·B3 caller**: Gateway 구현 영역. 본 툴은 이들 플로우의 **데이터(거주자·PIN·프로필)만 준비** — 플로우 실행 테스트는 Gateway 구현 후 별도 하네스.

---

## 7. 헤드리스 보강 (프론트 없이)

| 항목 | 처리 |
|---|---|
| Passkey | **스킵**(setup 선택 단계) — 헤드리스 미사용 |
| MFA(TOTP) | 필요 시 `POST /idp/auth/login/mfa-setup/initiate` → secret 받아 **OTP 코드 계산**(`github.com/pquerna/otp` 등) → verify. 테스트 기본은 password-only로 단순화 |
| critical 승격 | **불요** — home-seed 경로(commission 포함)는 전부 `omnihub:resident`. commission은 2026-06-22 resident 하향(갭D, §12). 시드는 DELETE·게스트PIN·deprovision(critical 잔존)을 호출하지 않음 |
| 검사 콘솔 | 기존 **`/debug`(debug.html)** 활용 — UI 개발 불요 |

---

## 8. (B) 하이브리드 — 단위 테스트 인증 = Tyk 헤더 직접 주입

단위 테스트가 resident/critical/admin 경로를 타도록, **Tyk가 주입하는 신원 헤더를 테스트가 직접 모사**한다(MOCK_AUTH bypass 폐지로 인증은 항상 실 경로):

- **`X-User-Id` + `X-User-Scopes`**(`tykScopes(...)` 헬퍼 = space-separated wire 포맷, `header_parse_test.go`) 를 요청에 set → `authenticate()`의 실 헤더 경로를 그대로 통과. S2S가 필요한 테스트는 **httptest 페이크 aib-auth 서버**(`auth_test.go`·`wallpad_members_test.go`·`setup_status_test.go`)로 대체.

> MOCK_AUTH는 **2026-06-24 제거**(`decoupled-development-strategy.md §3`: Gateway 격리 스위치 없음). 단위 격리는 Tyk 헤더 모사 + 페이크 auth 서버로, 통합/E2E는 `home-seed` 실스택으로 달성한다.

---

## 9. 설정(env)

| env | 기본 | 용도 |
|---|---|---|
| `SEED_FILE` | (필수) | 시드 JSON 경로 |
| `TYK_URL` | `http://tyk:8080` | **단일 진입**(`/idp/*` + `/api/*` 전부) |
| `SIM_URL` | `http://matter-sim:5600` | P8 매터 시드 — sim `/devices`(페어링 코드·space·label) 조회 |
| `HEALTH_TIMEOUT` | `60s` | P0 대기 상한 |

> `AUTH_DIRECT_URL`·`SEED_PRESENCE_RESET` **삭제**(전자=`/idp/*` 노출로 불요, 후자=갭C 정본 upsert로 불요).

`docker-compose.yml` 일회성 서비스(`profiles:[seed]`):
```yaml
home-seed:
  profiles: [seed]                                   # ext-seed 선례 동형 — `docker compose run --rm home-seed`
  build: { context: ., dockerfile: tools/home-seed/Dockerfile }
  environment:
    SEED_FILE: "/seeds/home.json"
    TYK_URL: "http://tyk:8080"                        # auth-net 도달
    SIM_URL: "http://matter-sim:5600"                 # core-net 도달
  volumes: ["./deploy/seeds:/seeds:ro"]
  depends_on:                                         # 기동 순서만 — 실 readiness는 P0 health-wait가 폴링
    tyk: { condition: service_started }
    auth-server: { condition: service_healthy }       # auth-server만 healthcheck 보유
    gateway: { condition: service_started }           # ⚠️ gateway엔 healthcheck 없음 → started + P0 폴링
    matter: { condition: service_started }
    matter-sim: { condition: service_started }
  networks: [auth-net, core-net]                      # Tyk(auth-net) + matter-sim(core-net) 양 평면 브리지(gateway 동형)
```

> **gateway healthcheck 부재**: 현 compose의 `gateway` 서비스엔 `healthcheck`가 없어 `service_healthy` 의존 불가 → `service_started`로 두고 **P0 health-wait가 gateway `/api/setup/status`(keyless) 폴링으로 실 readiness 게이팅**. (원하면 gateway에 healthcheck 추가도 가능하나, 앱-레벨 폴링이 더 견고하므로 P0 위임이 기본.)
>
> **`MATTER_SIM_SPACES` 정렬**: matter-sim은 기동 시 `MATTER_SIM_SPACES`(compose env)로 spawn 공간을 필터한다(현재 `"living"`만). 완결 fixture를 위해 이 값을 **시드 `spaces[].sim_space` 합집합과 일치**시킨다(예: `"living,bedroom,kitchen"`). home-seed는 sim `/devices`가 실제 반환한 집합만 처리하므로, 불일치 시(시드에 매핑 없는 sim 공간) 해당 기기는 미할당+로그로 안전 degrade.

---

## 10. 구현 선결·검증 항목

1. ✅ **해소(2026-06-22 Tyk 토폴로지)**: aib-auth 전부 `/idp/*`(keyless) 노출 → `home-seed`는 순수 외부 클라이언트(`TYK_URL` 단독). 구 "init 컨테이너 강제·`AUTH_DIRECT_URL`·Tyk 앱 추가 보강" **전부 소멸**.
2. ✅ **확정(소스 대조 2026-06-21 · v0.17.0 개정 2026-07-04)**: `POST /idp/auth/login` 요청 = `{username, password}`(email 로그인 폐지), 응답 = `{access_token, user{...}}`(바디·snake_case, `access_token` 직독 — **`refresh_token`은 바디에서 제거, httpOnly 쿠키 발급**·비브라우저 시드 툴은 미사용). `createUser` 요청 = `{username, email, password, name, status?, profile_data}`(`status:"ACTIVE"`로 즉시 활성).
3. ✅ **해소(구현 확인 2026-06-22)**: Gateway `/api/setup/status` 집계(`{configured, missing[]}`)는 **구현 완료**(`main.go:466·885`). 구 "🔴 미구현" 폐기. P1은 aib-auth `/idp/setup/status`(`{bootstrapped}`) 또는 gateway 집계 중 택일(§4 노트).
4. ✅ **확정**: `PUT /idp/auth/me/pin` 바디 = **`{current_password, new_pin}`**(4~6자리, auth.go:773). `bootstrap` 바디 = `{admin:{username, email, password, name}}`(pw≥8·sub-addressed(+) 금지·username 필수 v0.17.0).
5. ✅ **해소(D19 ②/G1)**: bootstrap admin은 P2 로그인 JWT에 `omnihub:resident`를 포함한다 → P3·P4 Gateway 게이트 통과. **P1.5 불요.**
6. ✅ **갭C 완료(2026-06-22)**: presence register 정본화(§11) — P7의 `home_bssids` 충족·멱등 upsert 전제 해소.
7. ✅ **갭D 완료(2026-06-22)**: commission 게이트 `critical→resident`(§12) — P8 매터 시드가 승급 없이 동작. 테스트 3 통과. 잔여 동반: agent `MOCK_MATTER` 제거.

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

## 12. 매터 기기 시드 — 커미셔닝 + 공간 연결 (P8, 2026-06-22 확정)

**목표**: matter-sim 가상 기기를 stack에 커미셔닝하고 시드 공간에 할당해, E2E가 실제 기기·공간 위에서 돌게 한다(통합 충실도).

### 12-1. 실측 전제 (코드 대조 2026-06-22)
- matter 컨트롤러 **`autoConnect:false`**(`services/matter/index.js:682`) — 자동 발견 없음. 기기 진입은 **`Commission` gRPC**(pairing_code)뿐. 커미셔닝 결과는 `matter.db`(영속 볼륨 `matter-data`)에 저장→재시작 복원. ("matter-sim 자동연결"의 실체 = commission-once + 볼륨 영속, 별도 자동 메커니즘 부재.)
- 미할당 카탈로그(`state:device:unassigned`)는 **matter 소유**(`index.js:880`, 커미셔닝 시점 기록) — **device_type·클러스터만 담고 sim의 space/label 힌트 없음**. → 공간 매핑은 **커미셔닝 시점에 상관**해야 한다(post-hoc 복원 불가).
- sim `/devices`(`:5600`)는 기기별 **`{id, label, space, type, pairing_code}`** 반환(15종, 5 space=`living/bedroom/kitchen/entrance/bathroom`, 라벨 전부 고유). `MATTER_SIM_SPACES` env로 spawn 필터.

### 12-2. 흐름 (P8 — 기기별 직렬, 순수 REST 폴링)
sim `/devices`(= `[{id,label,space,type,port,pairing_code}]`) 순회, **기기별로 commission→할당을 원자적으로** 처리(상관 보존·크래시 시 깨끗한 prefix). **Redis/WS 미구독** — 외부 클라이언트 원칙대로 `GET /api/devices` 폴링으로 상관:
1. 라벨이 이미 assigned(`GET /api/devices` 의 `assigned[].label`) → **skip**(멱등 키 = 고유 라벨).
2. `POST /api/devices/commission {pairing_code}`(admin **resident** Bearer — 갭D) → 202.
3. **`GET /api/devices` 폴링**(타임아웃·간격) — `unassigned` 집합이 직전 대비 새 `node_id` 1개 등장할 때까지(직렬이라 정확히 1개) → 그 노드 = 방금 커미셔닝한 sim 기기.
4. 그 노드의 카탈로그(`unassigned[].metadata.endpoints[].ep`) 추출 → ep별 `PUT /api/devices/{node_id}/{ep} {label: sim.label, space_id: map(sim.space)}`(resident).
   - **map (방식 (i))**: `sim.space` == 시드 `spaces[].sim_space`인 공간의 `space_id`. 미매칭 → 미할당 + 로그(안전 degrade).

**응답 형태(구현 참조)**: `GET /api/devices` → `{assigned:[{node_id,ep,label,space_id,device_type}], unassigned:[{node_id, metadata:{node_id,info,availability,endpoints:[{ep,device_type,clusters:[{cl,...}]}]}}]}`. sim `/devices` → `[{id,label,space,type,port,pairing_code}]`. commission → `202`. assign(PUT) → `200`.

### 12-3. 선결 — 갭D: commission 게이트 `critical→resident` ✅ 완료(2026-06-22)
**변경**: `services/gateway/main.go` `handleCommission` 의 `authorize(w, r, "omnihub:critical")` → `"omnihub:resident"`. 테스트 3(resident충분=503 matter-nil로 authz 통과·비-resident 403·405, `commission_test.go`) + 빌드·vet·전체 회귀 통과.
**근거(정본 반영 완료)**: critical=5분 단기 승급 토큰인데 커미셔닝은 느리고 재시도 빈번 → 토큰 만료 실패 모드. 커미셔닝은 additive(저위험)라 resident 적정. **나머지 4종(DELETE 기기·공간·게스트PIN·deprovision)은 critical 유지**. 정본: `auth.md §2.5`(매트릭스·§148 load-bearing·§196·§206·§234·§309 갱신) · `DESIGN.md D9 §2`(매트릭스+개정 노트). 여파: 월패드 *기기 추가* 허용(수용), 삭제·도어코드 제외 불변식 유지.

### 12-4. 동반 정리 — agent `MOCK_MATTER` 제거 ✅ 완료(2026-06-22)
`MOCK_MATTER`(제어 InvokeCommand 드라이런 우회)는 **기기를 주입하지 않는다**(목록·클러스터는 matter가 채움) → "기기 없이 mock" 경로가 아니다. E2E는 **실 sim 기기 + 실 제어**로 통일하므로 분기를 제거했다. **제거 내역**: `core.py` `run_direct_item`·`control_device`의 mock 분기 + 그 분기 전용 `apply_optimistic_state` 함수(호출자 0) + `main.py` fast-path if/else 붕괴(실-매터 단일 경로) + `control_cl.py` docstring. py_compile·`test_fast_path.py` 통과. dev 전략 문서(`decoupled-development-strategy.md §2.2·§3`·`test-prerequisites.md`)도 **matter-sim+matter 경유**로 정합(tier-A compose가 이미 둘 다 보유). (auth와 별개 — MOCK_AUTH는 2026-06-24 제거(단위는 Tyk 헤더 주입, §8), 여기선 matter만 full-real 전환.)

### 12-5. 한계
- 커미셔닝은 자연 멱등 아님(고정 페어링 코드 재커미셔닝 시 matter 충돌 가능) → §5의 라벨-skip로 회피. 크래시 orphan(commissioned-but-unassigned)은 좁은 창의 알려진 한계 → 볼륨 리셋으로 복구(테스트 툴 허용).
- ICD/슬리핑 기기 커미셔닝 타이밍은 sim 특성에 의존 — 직렬 + 결과 대기로 흡수(commission-all.sh의 delay 선례).

### 12-6. 게이트웨이 의존 — `devicesCache` 무효화 (P8 폴링 전제, 선재 버그 수정 2026-06-22)
P8 상관은 `GET /api/devices` 폴링으로 신규 미할당 노드를 감지한다. 그런데 `handleDevices` GET은 **`devicesCache`(60s TTL)** 로 서빙되고, 커미셔닝 결과 구독자(`main.go` 8.1 commissioning_result)는 **무효화하지 않았다** → 커미셔닝 후 최대 60s간 stale(신규 노드 미반영) 서빙 → P8 폴링이 타임아웃·오상관. **수정**: 8.1 구독자가 `evt.Success` 시 `devicesCache.invalidate()`(node_removed 8.2와 대칭). 이는 home-seed뿐 아니라 **웹/모바일 커미셔닝 UI의 즉시 반영**에도 옳은 수정. (home-seed는 Redis 미구독 — 게이트웨이가 무효화 책임.)

### 12-7. 구현 현황 (2026-06-22)
- **`tools/home-seed/main.go`**: P0~P8 오케스트레이터(순수 REST·멱등). `tools/home-seed/Dockerfile`(ext-seed 동형).
- **`deploy/seeds/home.json`**: fixture — 세대원 2(admin 대표거주자=아빠 + 엄마) **전원 = PIN·presence·canon 프로필 15키**(민감 레이어⑤·telegram 포함, `primary_space`·`account_discord` 제외) · 5 공간(sim 5종 매핑) · **평면도(5방 격자 geometry, 12×8m)**.
- **`docker-compose.yml`**: `home-seed`(`profiles:[seed]`·`networks:[auth-net,core-net]`) + `matter-sim` `MATTER_SIM_SPACES` 5종 정렬.
- **P5 멱등**: aib-auth 중복 username/email 응답이 **409면 skip**, 그 외 4xx는 warn-log(전체 시드는 비차단). 재실행 시 기존 거주자는 P6/P7 로그인으로 정상 진행.
- 검증: `go build`·`vet`·`gofmt`·전체 gateway 테스트 통과 · seed JSON 유효 · `docker compose config` 유효. **라이브 E2E(스택 가동)는 이연** — 첫 E2E가 §12-6 캐시-폴링 상호작용을 실증.

---

## 부록 — 참조

| 항목 | 위치 |
|---|---|
| **시드 테스트 매트릭스(이 시드로 테스트 가능한 항목 그룹화)** | `design/seed-test-matrix.md` |
| 선례(init seed 툴) | `tools/ext-seed/main.go` · `deploy/seeds/*.json` |
| 수동 단계(자동화 원본) | `design/test-prerequisites.md §6` |
| Tyk 토폴로지 정본 | `design/svc-gateway.md` "Tyk Ingress 라우팅 토폴로지" |
| Gateway 대상 라우트 | `services/gateway/main.go`(`/api/household`·`/api/spaces`·`/api/presence/device/register`·`/api/setup/status`) |
| aib-auth 라우트(Tyk `/idp/*`) | auth-server `/setup/bootstrap`·`/auth/login`·`/admin/users`·`/auth/me/pin`·`/setup/status` |
| 프로필 18필드 | `deploy/auth/config/profile-definitions.json` |
| presence 정본(갭C) | `services/gateway/{presence.go, db.go}` · `design/svc-gateway.md` §186-187 · `design/db-schema.md` §2.4 |
| 단위 테스트 인증(Tyk 헤더 주입) | `services/gateway/header_parse_test.go`(`tykScopes`) · `*_test.go`(`X-User-*` set) |
