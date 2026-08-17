# 테스트 선행 준비 (Test Prerequisites)

> **목적**: 설계 기준으로, 테스트·검증을 시작하기 전에 **선행 준비해야 할 데이터·설정**을 한곳에 정리한다.
> **짝 문서**: `decoupled-development-strategy.md`(격리·단품 검증 전략 — *어떻게* 격리하나) ↔ 본 문서(*무엇을* 준비하나).
> **전제**: 단일 세대 규모. 작성 2026-06-21.

---

## 0. 핵심 — 테스트 티어 2종 (준비량이 극단적으로 다르다)

| 티어 | 구동 | 인증·Matter | 준비 부담 |
|---|---|---|---|
| **A. 단품 dev (서비스 격리)** | 서비스별 격리 스위치 | Matter/Agent/Frontend는 단독 검증(인증 불요) · `matter-sim`+`matter`(2026-06-22 `MOCK_MATTER` 제거 — 실 sim gRPC). **Gateway는 격리 스위치 없음 — 실 aib-auth+Tyk 필수**(2026-06-24 `MOCK_AUTH` 폐지) | 격리 서비스는 **거의 0**; Gateway/인증 경로는 §2 전체 |
| **B. 풀 통합** | `docker-compose.yml` | 실제 aib-auth+Tyk · 실 matter-sim 커미셔닝 | **§2 전체** 필요 |

> 출처: `decoupled-development-strategy.md §2`(표: 서비스별 격리 스위치 · `matter-sim`/MSW), `docker-compose.yml`(풀스택 — 실 aib-auth+Tyk·`SEED_FILE`·`ext-seed`). `MOCK_AUTH`는 2026-06-24 제거(Gateway는 항상 실 인증), `MOCK_MATTER`는 2026-06-22 제거(agent control=full-real, matter-sim 경유).

**기기 제어·Agent·자동화·UI 로직은 단독 격리(티어 A)로 데이터 준비 없이 검증**한다. **Gateway 인증을 포함한 멤버/월패드/프로필/메신저 플로우는 실 aib-auth+Tyk 스택(티어 B)이 필요**하다(mock 신원 우회 폐지).

---

## 1. 티어 A (서비스 격리 dev) — 준비물

| 항목 | 준비 | 비고 |
|---|---|---|
| LLM 엔드포인트 | 호스트 **LM Studio** + `qwen/qwen3.5-9b` 로드(서버 on) | `LLM_BASE_URL=http://host.docker.internal:1234/v1` · `LLM_REASONING_EFFORT=none` (CLAUDE.md 기본 LLM — 2026-07-17 Ollama→LM Studio, §P14). 타 OpenAI 호환 백엔드면 URL·모델명만 교체 |
| Matter 기기 | **`matter-sim`** (`MATTER_SIM_SPACES=living`) | 페어링 코드 HTTP `:5600` 조회. 데이터 준비 불요(sim 자가 제공) |
| 신원 | **Gateway 검증엔 실 aib-auth+Tyk 필수**(mock 신원 우회 폐지, 2026-06-24) | Matter/Agent/Frontend 단독 검증은 인증 불요 |

→ Matter/Agent/Frontend는 Redis(또는 단독)만으로 끝. **기기 제어·Agent·자동화·UI 로직은 여기서 데이터 준비 없이 검증.** Gateway 인증 경로는 티어 B.

격리 스위치(단일 서비스 검증):

| 서비스 | 스위치 | 효과 |
|---|---|---|
| Matter | 독립 기동 | Evans gRPC CLI 직접(`matter:50053`) |
| Agent | `matter-sim` 경유(2026-06-22 `MOCK_MATTER` 제거) | control 실행=`matter`+`matter-sim` 실 gRPC; 추론·툴 판정은 control 미실행 시 단독 |
| Gateway | **격리 스위치 없음** | 실 aib-auth+Tyk 필수(`MOCK_AUTH` 폐지, 2026-06-24) — 풀스택 구동 |
| Frontend | MSW | 백엔드 호출 차단, 가상 JSON 모사 |

---

## 2. 티어 B (풀 통합) — 준비물 체크리스트

### 2.1 🔴 Tier 1 — 코어 구동 필수

| # | 무엇을 | 어디에 | 생성 방법 | 상태 |
|---|---|---|---|---|
| 1 | **S2S 시크릿** `GATEWAY_S2S_CLIENT_SECRET`·`WALLPAD_S2S_CLIENT_SECRET`(+id) | env(compose `auth-server`) | 배포 env(`${ENV_VAR}`), dev 기본값 존재 | dev 기본값 OK |
| 2 | **auth 도메인 seed** (scope·role `resident`·group·`gateway-s2s`[`impersonation_ceiling`]·`wallpad-s2s`) | `SEED_FILE=omnihub-seed.json` | aib-auth 기동 시 자동 | **정합 완료** |
| 3 | **profile-definitions** 18필드 | `PROFILE_DEFINITIONS_PATH` | `deploy/auth/config/profile-definitions.json` | **존재** |
| 4 | **bootstrap admin 1명**(대표거주자) | aib-auth(런타임) | `POST /setup/bootstrap` — **seed로 불가**, 수동 1회 | 수동 |
| 5 | **household 행**(주소·타임존·locale) | gateway.db + Redis 미러 | `PUT /api/household` (또는 setup 마법사) | 수동 |
| 6 | **공간 N개**(거실·안방…) | gateway.db `spaces` | `POST /api/spaces` | 수동 |

> ⚠️ seed는 **사용자(admin·거주자)를 만들지 못한다** — 전부 런타임 API. §6 부트스트랩 순서 참조.

### 2.2 🟠 Tier 2 — 플로우별

| 플로우 | 준비물 | 비고 |
|---|---|---|
| **세대원·프로필(B3)** | 거주자 2명+ (`admin.createUser`) · 프로필 18필드(아래 §4) | 검증 정규식 준수(예 `mobility∈{normal,limited,wheelchair}`) |
| **월패드 PIN chat** | 각 거주자 **PIN 설정**(`setPin`, 4~6자리) | PIN 없으면 `IssuePinToken` 401 `pin_not_set` |
| **재실(presence)** | presence 기기 토큰(`POST /api/presence/device/register`) + **홈 BSSID 집합**(메시 AP 2개+) | heartbeat = keyless + `X-Presence-Token` |
| **Matter 기기** | matter-sim 기기 + **페어링 코드**(`:5600`) → 커미셔닝 → `/api/devices` 할당 | 23 클러스터 중 필요분(조명·온습도·도어락·블라인드·무선버튼) |
| **확장(KMA·입차)** | `ext-seed`(`SEED_NAME=smoke`, `deploy/seeds/`) + **`KMA_API_KEY`** · ext-tools **`KAKAO_REST_API_KEY`**(.env·미커밋) | CLAUDE.md: Kakao=라이브 운영 전제(운영자 제공) |
| **메신저** | **`TELEGRAM_BOT_TOKEN`**·**`DISCORD_BOT_TOKEN`** + 세대원 `profile_data.account_telegram`·`account_discord` | 봇 발급 필요 |

---

## 3. 인증 플로우 선행 (이번 세션 설계분 — Gateway-중심 월패드)

| 플로우 | 데이터/설정 선행 | 코드 선행(미구현) |
|---|---|---|
| **월패드 baseline**(신원-매핑) | `wallpad-s2s` client(맨 SERVICE, seed에 존재) → client_credentials 토큰 | Gateway: 월패드 신원(`X-User-Role=SERVICE`+wallpad client_id)→`omnihub:resident` 세션 매핑(1개소) |
| **월패드 PIN chat**((B) Gateway 중개) | 거주자 PIN(`setPin`) · `gateway-s2s` `impersonation_ceiling`(seed에 존재) | Gateway: `POST /api/wallpad/chat-auth` 라우트 |
| **baseline 실시간**(W1) | — | Gateway: WS in-band **client 토큰 로컬 verify**(OTT 외) |
| **B3 프로필 write** | 대상 거주자 + profile-definitions | **aib-auth: `PUT /internal/users/{id}/profile`**(핸드오프 `handoff-aib-auth-B3-profile-write.md`) |

> 정본 인증 흐름 = `auth.md §2.1`(신원-매핑·W1)·`§2.9 (B)`(PIN 중개).

---

## 4. 프로필 테스트 데이터 (18필드 — **flat**)

`profile-definitions.json` 18필드 = 정본 5레이어(`member-profiles.md §2`)와 1:1. 소비처(`auth.md §2.6`·`svc-agent.md` HomeContext)와 일치.

| 레이어 | 키 |
|---|---|
| L1 신체 | `mobility`(normal/limited/wheelchair) ※ `birthdate`·`gender` 는 미소비 dead 필드로 2026-06-29 제거 |
| L2 관계 | `role_in_family`(parent/child/grandparent/other) · `age_group`(infant/child/teen/adult/senior) · `dependency_level`(independent/assisted/dependent) · `primary_space`(space_id) |
| L3 생활 | `wake_time`·`sleep_time`(`HH:MM`) |
| L4 선호 | **`preferred_temp_min`·`preferred_temp_max`(NUMBER, flat)** · `preferred_lux`(NUMBER) · `quiet_start`·`quiet_end`(`HH:MM`, 소비자 직독 키 — 구 `notification_quiet_*` 개명) |
| L5 건강안전 | `chronic_conditions`·`medications`(STRING 자유텍스트) · `cognitive_level`(normal/mild/moderate) ※ `emergency_contacts` 는 미소비 dead 필드로 2026-06-29 제거 |

주의:
- **`preferred_temp`는 flat 2필드**(`_min`/`_max`)다. 중첩 `{min,max}`는 구형(폐기). 테스트 데이터는 flat으로.
- **메신저 ID = 평탄 정의 필드** `account_telegram`·`account_discord`(2026-06-29 평탄화, profile-definitions.json 정의됨 — 다른 필드와 동일). 구 중첩 `accounts.{telegram,discord}` 자유저장은 폐기(OBJECT fieldType 부재·S2S search flat 매칭 제약 해소). 테스트 데이터는 평탄 키로 저장하고, Gateway 가 `messenger_routing` 투영 시 nested `accounts:{telegram,discord}` 로 조립한다(소비 형태).
- 검증 = `validateProfileData(profileData, false)`(부분 업데이트, 정규식만) — required 미강제.

---

## 5. ⚠️ 설계-구현 격차 (테스트 전 반드시 확인)

1. **B3 프로필 write는 아직 어떤 aib-auth 이미지에도 없음** — 신규 엔드포인트(핸드오프 전달분). 풀 통합에서 B3 경로 테스트는 **아이브랩 구현 선행** 필요.
2. **월패드 신원-매핑·`/api/wallpad/chat-auth`·WS client-토큰 verify는 Gateway 코드 미구현**(이번 세션 설계분). 데이터는 준비해두되 플로우 테스트는 구현 후.
3. **aib-auth 이미지 버전 ≠ 능력**: `docker-compose.yml`은 `auth-server:v0.10.0`, PIN 위임은 v0.11.0 능력. CLAUDE.md "버전 핀 없음 — **능력 기준 의존**" → 사용 이미지가 필요 능력(v0.11.0 wire·`IssuePinToken`·B3)을 충족하는지 확인.
4. **시크릿류 미커밋**: `KAKAO_REST_API_KEY`·`KMA_API_KEY`·봇 토큰·S2S secret은 env/.env로 별도 공급.
5. **Redis 휘발성**: 테스트 후 재시작 시 미러 소실 → `self_heal()` 재호출(Agent 자동) 또는 재시드.

---

## 6. 풀 통합 부트스트랩 순서 (수동 첫 단계 — 스크립트화 가능)

```
① aib-auth 스택 기동 (`docker-compose.yml` auth-server+tyk+redis+mailpit)
   → SEED_FILE(omnihub-seed.json) 자동 적용: scope·role·group·S2S client
② POST /setup/bootstrap {admin:{email,password,name}}   → 첫 admin(__admin__=admin:*)
   ※ 이 admin이 대표거주자: omnihub:resident(resident role assign_on_activation)도 부여되는지 확인
③ (admin 세션) admin.createUser ×N                       → 거주자 계정 + resident role/group
④ 각 거주자 setPin(4~6자리)                               → 월패드 PIN chat 전제
⑤ PUT /api/household {address,timezone,locale}            → household 행 + Redis 미러
⑥ POST /api/spaces ×N                                     → 공간(거실·안방…)
⑦ (모바일) POST /api/presence/device/register {home_bssids[]} → presence 토큰 + BSSID 집합
⑧ matter-sim 페어링 코드(:5600) → 기기 커미셔닝 → /api/devices 할당
⑨ (선택) 거주자 profile_data.account_telegram·account_discord self-assert → 메신저 라우팅
⑩ (선택) ext-seed(SEED_NAME) + 확장 env(KMA_API_KEY 등) 입력 → 확장 enable
```

> 핵심: ②~④(admin·거주자·PIN)는 **seed로 못 만든다** → 런타임 API가 풀 통합 테스트의 첫 수동 단계.

---

## 부록 — 참조 소스

| 항목 | 위치 |
|---|---|
| 격리·mock 스위치 | `design/decoupled-development-strategy.md §2` |
| dev 스택(모킹) | `docker-compose.yml` |
| 풀 통합 스택 | `docker-compose.yml` |
| auth seed | `deploy/auth/config/omnihub-seed.json` |
| 프로필 정의(18필드) | `deploy/auth/config/profile-definitions.json` · `design/member-profiles.md §2` |
| 인증 흐름 | `design/auth.md §2.1·§2.9` |
| 재실 | `design/presence.md` · `design/db-schema.md §2.4` |
| B3 핸드오프 | `design/archive/handoff-aib-auth-B3-profile-write.md` (아카이브) |
| setup 마법사 | `DESIGN.md D19` · `design/frontend.md §11-12` |
