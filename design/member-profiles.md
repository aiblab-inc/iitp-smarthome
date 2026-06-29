# 가족 구성원 프로필 설계 (Member Profiles)

> 관련 문서: [db-schema.md](db-schema.md), [svc-agent.md](svc-agent.md), [auth.md](auth.md), [automation-engine.md](automation-engine.md)

---

## 1. 개요

OmniHub 스마트홈 Agent가 맥락 있는 판단을 내리기 위해 집 안 구성원 각각의 신체 특성, 관계, 생활 패턴, 건강 상태, 선호도 정보가 필요하다.

이 문서는 어떤 정보가 필요한지, 어디에 저장해야 하는지, aib-auth 동적 프로필과 어떻게 연동할지를 확정한다.

---

## 2. 필요한 프로필 정보 계층

> **⚠️ 정본 = `starter-kit/config/profile-definitions.json`** (aib-auth `PROFILE_DEFINITIONS_PATH` 로 로드, enabled 정의의 regex 를 createUser/PUT 시 **검증**하고 Agent `core.py` 가 **바로 이 키를 읽는다**: `role_in_family`·`age_group`·`dependency_level`·`mobility`·`cognitive_level`·`chronic_conditions`·`medications`·`preferred_temp_min/max`·`preferred_lux`·`wake_time`·`sleep_time` 는 Agent `core.py` 직독, `quiet_start`·`quiet_end`·`account_telegram`·`account_discord` 는 Gateway→`messenger_routing` 투영(Gateway 가 account_* 평탄 키를 nested `accounts:{telegram,discord}` 로 조립), `primary_space` 는 세대원↔방 관계(현 미소비·유지)). 본 §2 표의 키·타입·enum 값은 그 파일과 1:1 이어야 한다 — aib-auth 는 미지 키를 거부하지 않으므로 키가 어긋나면 **에러 없이 조용히 잘못 저장→소비자 미독**(2026-06-29 정렬: 구 `age`·`preferred_temp{min,max}`·`preferred_illuminance`·`notification_quiet_hours`·`work_schedule`·`meal_times`·`commute_duration`·`noise_sensitivity` 제거/교체; **`notification_quiet_start/end`→`quiet_start/end` 개명** — 소비자(Gateway·messenger)가 읽던 키로 통일, seed 의 notification_quiet_* 는 아무도 안 읽던 dead 정의였음). 키 추가·삭제는 이 파일과 Agent 소비부를 **동시에** 갱신할 것.

Agent가 활용하는 방식에 따라 두 경로로 나뉜다:

- **규칙 기반**: 명시적 조건 (`age_group=senior → 실내 최저 22°C 유지`)
- **LLM 추론**: 맥락 조합 판단 (`할머니가 혼자 계시고 실내 기온이 낮으면 → 보일러 즉시 가동`)

### 레이어 1 — 신체 특성 (Biographic)

| 항목 | 타입 | Agent 활용 예 |
|---|---|---|
| `mobility` | STRING enum (normal / limited / wheelchair) | 이동 속도 기반 조명 전환 타이밍 조정 |

> ~~`birthdate`·`gender`~~ → **2026-06-29 제거**(어느 소비자도 미독 — 연령은 `age_group` enum 으로 충분). 필요 시 소비부 도입과 동시에 재추가.

### 레이어 2 — 가족 관계 (Relationship)

| 항목 | 타입 | Agent 활용 예 |
|---|---|---|
| `role_in_family` | STRING enum (parent / child / grandparent / other) | 아이 혼자 있을 때 특정 기기 제어 잠금 |
| `age_group` | STRING enum (infant / child / teen / adult / senior) | 영아 있을 때 소음 기기 운행 제한 |
| `dependency_level` | STRING enum (independent / assisted / dependent) | 고령 의존 구성원 혼자 있을 때 낙상 감지 연동 |
| `primary_space` | STRING (space_id) | 주 거주 공간 중심 자동화 기본값 |

### 레이어 3 — 생활 패턴 (Lifestyle)

| 항목 | 타입 | Agent 활용 예 |
|---|---|---|
| `wake_time` | STRING (HH:MM, regex) | 기상 15분 전 커튼·조명 서서히 활성화 |
| `sleep_time` | STRING (HH:MM, regex) | 취침 30분 전 조명 2700K, 온도 1°C 낮춤 |

> ~~`work_schedule`·`meal_times`·`commute_duration`~~ 은 aib-auth 스키마 미정의·Agent 미독 → **2026-06-29 제거**(필요 시 profile-definitions.json + core.py 동시 추가 후 부활).

### 레이어 4 — 개인 선호도 (Preference)

| 항목 | 타입 | Agent 활용 예 |
|---|---|---|
| `preferred_temp_min` | NUMBER (°C) | 개인 공간 냉난방 하한 (Agent `core.py` 직독) |
| `preferred_temp_max` | NUMBER (°C) | 개인 공간 냉난방 상한 (Agent `core.py` 직독) |
| `preferred_lux` | NUMBER (lux) | 작업/독서/수면별 조도 설정 (Agent `core.py` 직독) |
| `quiet_start` | STRING (HH:MM, regex) | 방해금지 시작 (알림 차단) — **Gateway `messenger_routing` 투영·messenger `in_quiet_hours` 직독 키** |
| `quiet_end` | STRING (HH:MM, regex) | 방해금지 종료 |

> 구 `preferred_temp`(range 객체)·`preferred_illuminance`·`notification_quiet_hours`(range)·`noise_sensitivity` → **2026-06-29 제거/교체**(flat 키로 분리, Agent 소비부와 정합). `noise_sensitivity` 는 스키마 미정의로 제거.

### 레이어 5 — 건강 및 안전 (Health & Safety)

| 항목 | 타입 | Agent 활용 예 |
|---|---|---|
| `chronic_conditions` | STRING | 천식 → CO₂ 임계치 강화, 환기 우선 (Agent `core.py` 직독) |
| `medications` | STRING | 복약 시간 → 조명 점멸 알림 (Agent `core.py` 직독) |
| `cognitive_level` | STRING enum (normal / mild / moderate) | 인지 저하 → 가스밸브 자동 잠금, 외출 감지 알림 (Agent `core.py` 직독) |

> ~~`emergency_contacts`~~ → **2026-06-29 제거**(어느 서비스도 미소비 — 낙상 자동연락 기능 미구현). 해당 기능 도입 시 재추가.

> aib-auth `fieldType=STRING` — 구 구조화 배열(`string[]`·`{time,alert}[]`·`contact[]`)은 자유 텍스트 STRING 으로(regex 없음). 구조화가 필요하면 JSON-string 인코딩 + Agent 파서 동시 도입(현재 미도입).

---

## 3. 데이터 소유권 및 저장 위치

**원칙**: 같은 데이터를 두 곳에서 관리하지 않는다.

```
aib-auth 동적 프로필 (profileData) [S2S 영속 저장소]
├── 신원 정보 (이름, 생년월일, 성별, 가족 역할, 연령대)
├── 민감 건강 정보 (만성 질환 목록, 복약 스케줄, 의존도 수준, 신체 이동성, 인지 수준)
├── 선호 온도/조도 및 취침/기상 시각
└── 비상 연락처, 주거 공간 ID

Agent SQLite
└── (세대원 프로필 스키마 없음 — 완전 제거)

DuckDB: behavioral_patterns (자동 학습)
├── 실제 기상/취침 패턴 (device_state_log 분석)
└── 공간 이용 빈도 및 시간대 분포

Redis: omnihub:state:home:presence (Hash {user_id → {present, last_seen}})
└── 추정 재실 — 앱 홈 지오펜스 자가판정 보고 + Gateway 단일 writer (D21-7·D23-2 G2.
    현재 위치 공간 추적은 후속 — 사람 식별 가능한 원천 확보 시)
```

### 민감도 등급별 처리 원칙

| 등급 | 정보 | 저장소 | 처리 및 보안 장치 |
|---|---|---|---|
| 🔴 매우 민감 | 건강 상태, 복약 정보, 인지 수준 | **aib-auth** | S2S Client Credentials 보안 호출, 외부 유출 전면 차단, 세션 킬스위치 즉각 대응 |
| 🟠 민감 | 생년월일, 비상 연락처 | **aib-auth** | S2S Client Credentials 보안 호출, LLM 익명 태그 적용 가능 |
| 🟡 보통 | 선호 온도·조명, 알림 시간대 | **aib-auth** | aib-auth 동적 프로필 (UI 폼 검증 지원) |
| 🟢 낮음 | 재실 여부, 현재 공간 | **Redis** | 실시간 인메모리 처리, 비영속 |

---

## 4. aib-auth 동적 프로필 연동 설계 (확정)

> ⚠️ **구현 현황**: 이 섹션에서 기술하는 aib-auth S2S 직접 연동(60s TTL 인메모리 캐시, ETag, `getUserProfile()` 호출)은 **Agent 서비스에 미구현** 상태다. 현재 Agent는 프로필을 Gateway가 Redis Shared Cache(`omnihub:state:home:profiles` Hash)에 기록한 데이터를 `self_heal()` 시점에 `HGETALL`로 읽어 `HomeContext.user_profiles`에 적재하는 방식으로 수신한다 (`core.py` `HomeContext.self_heal()` 참조). 아래 설계는 향후 구현 목표 사양으로 유지한다.

OmniHub는 `aib-auth` v0.5.0의 **동적 프로필 맞춤화(Dynamic Profile)** 기능을 전면 연동하여 세대원 프로필 데이터를 통합 관리한다. 
서버 기동 중에 소스 코드 수정 없이도 신규 데이터 수집 스키마 확장이 가능한 실시간 핫리로드 특징을 활용한다.

### 4.1 aib-auth 프로필 템플릿 스펙 (`config/profile-definitions.json`)

가입 및 신원 식별 프로세스 단계에서 사전 검증할 모든 스마트홈 프로필 템플릿을 다음과 같이 설계하여 반영한다.

```json
[
  {
    "key": "role_in_family",
    "label": "가족 역할",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(parent|child|grandparent|other)$"
  },
  {
    "key": "age_group",
    "label": "연령대",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(infant|child|teen|adult|senior)$"
  },
  {
    "key": "dependency_level",
    "label": "의존도 수준",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(independent|assisted|dependent)$"
  },
  {
    "key": "mobility",
    "label": "신체 이동성",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(normal|limited|wheelchair)$"
  },
  {
    "key": "cognitive_level",
    "label": "인지 수준",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(normal|mild|moderate)$"
  },
  {
    "key": "chronic_conditions",
    "label": "만성 질환 목록",
    "fieldType": "STRING",
    "isRequired": false,
    "isEnabled": true
  },
  {
    "key": "medications",
    "label": "복약 스케줄",
    "fieldType": "STRING",
    "isRequired": false,
    "isEnabled": true
  },
  {
    "key": "preferred_temp_min",
    "label": "최소 선호 온도",
    "fieldType": "NUMBER",
    "isRequired": true,
    "isEnabled": true
  },
  {
    "key": "preferred_temp_max",
    "label": "최대 선호 온도",
    "fieldType": "NUMBER",
    "isRequired": true,
    "isEnabled": true
  },
  {
    "key": "preferred_lux",
    "label": "선호 작업 조도",
    "fieldType": "NUMBER",
    "isRequired": true,
    "isEnabled": true
  },
  {
    "key": "wake_time",
    "label": "기상 시각",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(0[0-9]|1[0-9]|2[0-3]):[0-5][0-9]$"
  },
  {
    "key": "sleep_time",
    "label": "취침 시각",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(0[0-9]|1[0-9]|2[0-3]):[0-5][0-9]$"
  },
  {
    "key": "quiet_start",
    "label": "방해금지 시작 시각",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(0[0-9]|1[0-9]|2[0-3]):[0-5][0-9]$"
  },
  {
    "key": "quiet_end",
    "label": "방해금지 종료 시각",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(0[0-9]|1[0-9]|2[0-3]):[0-5][0-9]$"
  },
  {
    "key": "primary_space",
    "label": "주거 공간 ID",
    "fieldType": "STRING",
    "isRequired": false,
    "isEnabled": true
  },
  {
    "key": "account_telegram",
    "label": "텔레그램 계정 ID",
    "fieldType": "STRING",
    "isRequired": false,
    "isEnabled": true
  },
  {
    "key": "account_discord",
    "label": "디스코드 계정 ID",
    "fieldType": "STRING",
    "isRequired": false,
    "isEnabled": true
  }
]
```
> 메신저 계정은 **평탄 STRING 키**(`account_telegram`·`account_discord`)로 정의해 다른 필드와 동일하게 처리한다(OBJECT fieldType 부재·S2S search flat 매칭 제약 동시 해소). Gateway 가 `messenger_routing` 투영 시 nested `accounts:{telegram,discord}` 로 조립한다(auth.md §2.3).

### 4.2 S2S 캐시 및 연동 메커니즘
- **인메모리 캐시 및 ETag**: `GET /api/internal/users/{id}/profile` API는 DB 인덱스가 없는 JSON 컬럼 구조이므로, 60초 TTL 인메모리 스레드-세이프 캐싱을 구현한다. 아웃바운드 시 `If-None-Match: <ETag>` 헤더를 삽입하여 변경이 없을 경우 `304 Not Modified` 처리를 통해 네트워크 대역폭과 DB 트랜잭션 부담을 제로화한다.
- **핫 리로드 활용**: `profile-definitions.json` 파일의 수정 시각(mtime)을 5초 단위로 감시하는 aib-auth 핫리로드 기능을 이용해, 서비스 무중단으로 신규 프로필 필드를 수집/정비할 수 있는 확장성을 확보한다.

### 4.3 Agent 세션 시작 시 프로필 소비 (실제 구현 = `services/agent/core.py`)

Agent 코어는 `state:home:profiles` 미러(Gateway 가 aib-auth profileData 를 write-through)에서 세대원 프로필을 읽어, **LLM 프롬프트의 "가족 구성원 상세 프로필" 블록에 평문으로 투영**한다(별도 파생 연산 없음). 소비 키(존재 시에만 한 줄씩 추가):

```
role_in_family·age_group·dependency_level·mobility·cognitive_level·
chronic_conditions·medications·preferred_temp_min/max·preferred_lux·wake_time·sleep_time
```

- **나이**: `age_group` enum(infant/child/teen/adult/senior)을 그대로 사용한다. (구 `birthdate` 실시간 만-나이 역산 흐름은 **미구현·2026-06-29 제거** — 자동화는 enum 으로 충분.)
- **타입**: `chronic_conditions`·`medications` 는 aib-auth `fieldType=STRING` 자유 텍스트로, core.py 가 `f"만성질환: {p['chronic_conditions']}"` 처럼 **그대로 문자열 출력**(JSON 파싱 없음).
- **메신저·방해금지**: profileData 의 `account_telegram`·`account_discord`·`quiet_start`·`quiet_end` 는 Agent 가 아니라 **Gateway→`messenger_routing` 투영→messenger** 가 소비한다(Gateway 가 account_* 를 nested `accounts` 로 조립, §redis-keys N1).

### 4.4 역할 분리 확정

| 항목 | 저장소 | 이유 |
|---|---|---|
| 이름, 생년월일, 성별, 가족 역할, 연령대 | **aib-auth profileData** | 신원에 가까운 정보, 가입/수정 및 공통 인증 프로세스와 통합 관리 |
| 만성 질환, 복약, 인지 수준, 의존도 | **aib-auth profileData** | 100% 신뢰 가능한 aib-auth의 Zero-Trust 보호 아래 통합 보관 |
| 선호도 (온도, 조명, 시간대) | **aib-auth profileData** | 통합 관리를 통한 로컬 스토리지의 물리 복잡성 해소 |
| 생활 패턴 (학습) | **Agent DuckDB** | 공간 행동 시계열 로그 분석 학습 결과 |
| 재실/위치 | **Redis** | 실시간 변동이 심한 인메모리성 상태 값 |

---

## 5. Agent SQLite 스키마 (프로필 테이블 완전 배제)

OmniHub 스마트홈 로컬 DB에서 세대원 프로필 영속성 테이블은 **전면 삭제**한다. 
모든 영구 세대원 상태는 `aib-auth`의 `profileData`를 실질적 영속 저장소(Single Source of Truth)로 활용하며, 로컬에는 공간(`spaces`) 및 기기(`devices`)에 대한 관계 정보만 보관한다.

---

## 6. HomeContext 프롬프트 주입 구조

```python
# HomeContext.get_prompt_context() 에서 members 섹션 예시 (생년월일 기준 만 나이 실시간 역산)
{
  "members": [
    {
      "id": "user-001",
      "name": "아빠",
      "role": "SYSTEM_ADMIN",
      "age_group": "adult",
      "present": true,
      "location": "space-living",
      "health": ["고혈압"],
      "preferred_temp_min": 21.0,
      "preferred_temp_max": 24.0,
      "wake_time": "06:30",
      "sleep_time": "23:00"
    },
    {
      "id": "user-003",
      "name": "할머니",
      "role": "member",
      "age_group": "senior",
      "present": true,
      "location": "space-room-main",
      "health": ["관절염", "고혈압"],
      "mobility": "limited",
      "dependency_level": "assisted",
      "preferred_temp_min": 23.0,
      "preferred_temp_max": 26.0
    }
  ]
}
```

---

## 7. 구현 우선순위

| 단계 | 항목 | 전제 조건 |
|---|---|---|
| 1 | Redis `presence` 재실 구현 (앱 홈 BSSID 자가보고 + Gateway 단일 writer — D21-7·D23-2 G2 옵션 1, `svc-gateway.md` 라우트) | Capacitor 앱 골격 + BSSID 읽기·지오펜스 wake(region monitoring) |
| 2 | aib-auth `profile-definitions.json` 템플릿 적용 배포 | aib-auth 기동 환경 구성 |
| 3 | Agent `getUserProfile()` 단일 API 연동 및 JSON 역직렬화 구축 | 2 완료 |
| 4 | HomeContext `members` 섹션 구성 및 프롬프트 주입 | 3 완료 |
| 5 | DuckDB 행동 패턴 학습 파이프라인 | 4 완료 + 충분한 데이터 축적 |
