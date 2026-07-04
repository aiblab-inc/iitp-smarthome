# 시드 테스트 매트릭스 — `home-seed`가 풀어주는 테스트 항목 (2026-06-23)

`tools/home-seed`(정본 `test-bootstrap-tool.md §12`)가 깔아둔 픽스처로 **무엇을 테스트할 수 있는가**를 도메인별로 그룹화한 테스트 계획 정본. 라이브 E2E(aib-auth v0.15.0 풀스택, 커밋 `f831adf`)에서 픽스처 생성이 실증됨. (2026-07-04: aib-auth v0.17.0 정합으로 시드 계정에 `username` 추가(admin·mom)·login/bootstrap/createUser 바디 username 전환 — 라이브 재실증은 스택 기동 시.)

## 시드 픽스처 요약 (`deploy/seeds/home.json`)

| 픽스처 | 내용 |
|---|---|
| 신원 | username `dad`(아빠·홈오너 = `admin:*`+`omnihub:resident`, PIN 5678, email dad@omnihub.test) · `mom`(거주자, PIN 1234, email mom@omnihub.test) — 전원 pw `Passw0rd!`, 로그인=username(v0.17.0; `admin` 등은 aib-auth 예약어 차단) |
| 공간 5 | 거실·안방·주방·현관·욕실 (sim_space `living`/`bedroom`/`kitchen`/`entrance`/`bathroom`) |
| 매터 기기 15 | 커미셔닝 + 공간 할당 완료 (거실4·안방4·주방2·현관3·욕실2) |
| 재실 기기 2 | mom-phone(BSSID 2) · dad-phone(BSSID 1) |
| 프로필 | 생년·성별·`role_in_family`·선호온도(mom 21~24 / dad 20~23)·기상/취침·telegram 계정 |

---

## A. 인증 · 신원 · 인가 (scope 게이팅)

시드가 3계층 신원 + 2-tier scope를 모두 깔아둠 → 인가 경계 테스트의 핵심.

- **로그인/세션:** admin·mom·dad `POST /idp/auth/login` → JWT 발급. `scope` 클레임 = 공백 구분 문자열 실측(`admin:* omnihub:resident`) — 회귀 가드 `f831adf`.
- **scope 계층 경계:**
  - `omnihub:resident` (전원) — 읽기 · 기기 제어 · 공간 변경
  - `omnihub:critical` (elevate 후) — 파괴적 작업: 기기/공간 DELETE · 게스트 PIN · 확장 deprovision
  - `admin:*` (홈오너만) — member-profiles 목록 · 타 세대원 편집 → **mom/dad는 여기서 403**(caregiver 경계)
- **PIN 위임:** mom(1234)·dad(5678) → `POST /api/wallpad/chat-auth`(Gateway 중개) → 실사용자 바인딩
- **승급(elevation):** resident → critical PIN/MFA 단기토큰 → DELETE 경로 통과
- **부트스트랩 멱등:** status → bootstrap(skip) → 재로그인(무토큰 부트스트랩)

## B. 세대 · 설정 (setup / household / spaces)

- `GET /api/setup/status` (keyless, coarse `core.overall`) · 재방문 시 `configured:true`
- `GET·PUT /api/household` — 주소·timezone·locale prefill (Kakao lat/lon 서버 파생)
- `GET /api/spaces` 5건 · `POST /api/spaces`(append, server-id) · `PUT/DELETE`(critical)

## C. 기기 — 능력별 그룹 (15대, device_type 실측)

**제어 가능 (control, `omnihub:resident`):**

| 능력 | 기기 (device_type) | 테스트 동작 |
|---|---|---|
| On/Off | 주방등·현관등 (256) | 켜기/끄기 |
| On/Off + 밝기 | 안방등 (257) | + 디밍(LevelControl) |
| On/Off + 밝기 + 색온도 | 거실등 (268) | + ColorTemp |
| On/Off + 전력측정 | TV콘센트 (266) | 켜기/끄기 + 에너지 읽기 |
| 온도조절 | 에어컨 (769) | 목표온도 설정(난방/냉방) · 현재온도 |
| 블라인드 | 전동블라인드 (514) | 열기/닫기/위치(Lift) |
| 도어락 | 도어락 (10) | 잠금/해제 |
| 밸브 | 급수밸브 (66) | 개방/차단 |
| 세탁기 | 세탁기 (115) | **운전상태 읽기**(OperationalState cl 96) — ⚠️ LaundryWasher 는 **OnOff 클러스터 없음**(라이브 E2E 2026-06-23 적발: cl 6 제어 거부). 운전상태(idle/run)만 조회 |

> **⚠️ 디밍·색온도 invoke 인자(라이브 E2E 2026-06-23):** 안방등(257) 디밍·거실등(268) 색온도는 matter.js `moveToLevel`/`moveToColorTemperature` 가 `transitionTime`·`optionsMask`·`optionsOverride` 를 **필수**로 요구한다. agent 가 이를 누락해 `ValidationMandatoryFieldMissing` 으로 실패하던 버그를 수정(커밋 `96901c8` — `_build_invoke_params` 기본값 보강). 검증 시 REST `/control` 로 직접 invoke 하려면 4개 필드를 모두 보내야 한다(`{level, transitionTime:0, optionsMask:0, optionsOverride:0}`).

**읽기 전용 센서 (read):** 재실센서(263, occupancy) · 온습도센서(770, 온도+습도) · 모션센서(21, BooleanState stateValue) · 누수센서(21, BooleanState stateValue) · 공기청정기(44, airQuality + PM2.5/PM10/CO2)

**기기 관리:** `GET /api/devices`(assigned 15 / unassigned 0) · 공간 할당(sim_space→space_id) · `DELETE /api/devices/{node_id}`(critical)

## D. 재실 (presence)

- mom-phone(BSSID `aa:bb:cc:dd:ee:ff`,`11:22:33:44:55:66`) · dad-phone(BSSID `aa:bb:cc:dd:ee:ff`) 등록됨
- `POST /api/presence/register`(`device_id`+`home_bssids[]`) · `X-Presence-Token` 동봉 시 home_bssids in-place 갱신 / 미동봉·타인 시 신규 행(gap C) · heartbeat TTL · `state:home:presence` 단일 writer
- ⚠️ 시드 cross-run 시 presence 행 누적(gap C 옵션A 수용) — 클린 멱등은 `down -v`

## E. chat / Agent (LLM)

- PIN 위임 후 자연어 제어 — "거실등 켜줘" → Agent가 control 도구 호출(실 매터, mock 아님)
- **프로필 prefetch:** mom 선호온도 21~24°C · 기상 06:30 → Agent 컨텍스트 반영
- chat 게이트 불변식: 월패드 baseline 기기 신원은 chat 거부(`pin_required`)

## F. member-profiles (D26 #6)

- 홈오너 `GET /api/member-profiles` 전원 목록(admin:*) · 본인 편집(self) · 타 세대원 편집(admin:*) · mom/dad는 타인 편집 403

## G. 월패드 (wallpad) 경로

- 기기 client 토큰 → `omnihub:resident` 세션 매핑(REST = Tyk `X-User-Role=SERVICE`+client_id 식별 / WS = in-band client 토큰 Gateway 로컬 검증)
- baseline 보기·제어 허용 / chat은 PIN 위임 후

## H. 헬스 · 관측

- `GET /api/setup/status` core.overall(keyless coarse) · `GET /api/health/services` per-service(resident-gated) · trace 헤더(`x-request-id`) 전파

---

## 시드 범위 밖 (별도 픽스처 필요)

| 항목 | 사유 / 대체 픽스처 |
|---|---|
| automation 규칙/제안 | 엔드포인트 존재하나 home.json은 룰 미시드 — 생성부터 테스트 |
| 확장(extensions) | `tools/ext-seed`(별도 `--profile seed run ext-seed`), home-seed 범위 아님 |
| messenger(telegram/discord) | `profiles:[messenger]` 기본 제외 — 프로필엔 telegram 계정만 존재 |
| 평면도(floorplan) | post-MVP, gateway.db v2 스키마 미구현 |

## 참조

- 시드 툴 정본: `design/test-bootstrap-tool.md §12`
- scope 인가 매트릭스: `design/auth.md §2.5`
- 기기 카탈로그(타입/클러스터): `tools/matter-sim/index.js`
- 재실 정본(갭C): `design/svc-gateway.md §186-187` · `design/db-schema.md §2.4`
