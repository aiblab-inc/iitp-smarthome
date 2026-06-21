# 가족 구성원 프로필 설계 (Member Profiles)

> 관련 문서: [db-schema.md](db-schema.md), [svc-agent.md](svc-agent.md), [auth.md](auth.md), [automation-engine.md](automation-engine.md)

---

## 1. 개요

OmniHub 스마트홈 Agent가 맥락 있는 판단을 내리기 위해 집 안 구성원 각각의 신체 특성, 관계, 생활 패턴, 건강 상태, 선호도 정보가 필요하다.

이 문서는 어떤 정보가 필요한지, 어디에 저장해야 하는지, aib-auth 동적 프로필과 어떻게 연동할지를 확정한다.

---

## 2. 필요한 프로필 정보 계층

Agent가 활용하는 방식에 따라 두 경로로 나뉜다:

- **규칙 기반**: 명시적 조건 (`age >= 65 → 실내 최저 22°C 유지`)
- **LLM 추론**: 맥락 조합 판단 (`할머니가 혼자 계시고 실내 기온이 낮으면 → 보일러 즉시 가동`)

### 레이어 1 — 신체 특성 (Biographic)

| 항목 | 타입 | Agent 활용 예 |
|---|---|---|
| `age` | int | 65세 이상 → 실내 저온 경보, 야간 조명 유지 |
| `gender` | enum | 여성 야간 귀가 → 현관 조명 자동 켜기 |
| `mobility` | enum (normal / limited / wheelchair) | 이동 속도 기반 조명 전환 타이밍 조정 |

### 레이어 2 — 가족 관계 (Relationship)

| 항목 | 타입 | Agent 활용 예 |
|---|---|---|
| `role_in_family` | enum (parent / child / grandparent / other) | 아이 혼자 있을 때 특정 기기 제어 잠금 |
| `age_group` | enum (infant / child / teen / adult / senior) | 영아 있을 때 소음 기기 운행 제한 |
| `dependency_level` | enum (independent / assisted / dependent) | 고령 의존 구성원 혼자 있을 때 낙상 감지 연동 |
| `primary_space` | space_id | 주 거주 공간 중심 자동화 기본값 |

### 레이어 3 — 생활 패턴 (Lifestyle)

| 항목 | 타입 | Agent 활용 예 |
|---|---|---|
| `wake_time` | time (HH:MM) | 기상 15분 전 커튼·조명 서서히 활성화 |
| `sleep_time` | time (HH:MM) | 취침 30분 전 조명 2700K, 온도 1°C 낮춤 |
| `work_schedule` | enum (office / remote / irregular) | 재택일 낮 에너지 최적화 모드 |
| `meal_times` | time[] | 식사 전 주방 환기 자동 시작 |
| `commute_duration` | int (분) | 귀가 예상 시각 역산 → 선제 냉난방 |

### 레이어 4 — 개인 선호도 (Preference)

| 항목 | 타입 | Agent 활용 예 |
|---|---|---|
| `preferred_temp` | float range (min, max) | 개인 공간 냉난방 목표값 |
| `preferred_illuminance` | int (lux) | 작업/독서/수면별 조도 설정 |
| `noise_sensitivity` | enum (low / medium / high) | 청소기·세탁기 허용 시간대 제한 |
| `notification_quiet_hours` | time range | 방해금지 시간대 (알림 차단) |

### 레이어 5 — 건강 및 안전 (Health & Safety)

| 항목 | 타입 | Agent 활용 예 |
|---|---|---|
| `chronic_conditions` | string[] | 천식 → CO₂ 임계치 강화, 환기 우선 |
| `medications` | `{time, alert: bool}[]` | 복약 시간 → 조명 점멸 알림 |
| `emergency_contacts` | contact[] | 낙상·이상 감지 시 자동 연락 |
| `cognitive_level` | enum (normal / mild / moderate) | 인지 저하 → 가스밸브 자동 잠금, 외출 감지 알림 |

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
    "key": "birthdate",
    "label": "생년월일",
    "fieldType": "DATE",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^\\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\\d|3[01])$"
  },
  {
    "key": "gender",
    "label": "성별",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(male|female|other)$"
  },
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
    "key": "notification_quiet_start",
    "label": "방해금지 시작 시각",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(0[0-9]|1[0-9]|2[0-3]):[0-5][0-9]$"
  },
  {
    "key": "notification_quiet_end",
    "label": "방해금지 종료 시각",
    "fieldType": "STRING",
    "isRequired": true,
    "isEnabled": true,
    "validationRegex": "^(0[0-9]|1[0-9]|2[0-3]):[0-5][0-9]$"
  },
  {
    "key": "emergency_contacts",
    "label": "비상 연락처 목록",
    "fieldType": "STRING",
    "isRequired": false,
    "isEnabled": true
  },
  {
    "key": "primary_space",
    "label": "주거 공간 ID",
    "fieldType": "STRING",
    "isRequired": false,
    "isEnabled": true
  }
]
```

### 4.2 S2S 캐시 및 연동 메커니즘
- **인메모리 캐시 및 ETag**: `GET /api/internal/users/{id}/profile` API는 DB 인덱스가 없는 JSON 컬럼 구조이므로, 60초 TTL 인메모리 스레드-세이프 캐싱을 구현한다. 아웃바운드 시 `If-None-Match: <ETag>` 헤더를 삽입하여 변경이 없을 경우 `304 Not Modified` 처리를 통해 네트워크 대역폭과 DB 트랜잭션 부담을 제로화한다.
- **핫 리로드 활용**: `profile-definitions.json` 파일의 수정 시각(mtime)을 5초 단위로 감시하는 aib-auth 핫리로드 기능을 이용해, 서비스 무중단으로 신규 프로필 필드를 수집/정비할 수 있는 확장성을 확보한다.

### 4.3 Agent 세션 시작 시 프로필 단일 조회 및 동적 나이 연산 흐름

Agent 코어는 생년월일(`birthdate`)로부터 실시간 만 나이를 자동 계산하여 HomeContext 메모리에 주입한다.

```python
from datetime import datetime
import json

def calculate_age(birthdate_str: str) -> int:
    try:
        birthdate = datetime.strptime(birthdate_str, "%Y-%m-%d")
        today = datetime.today()
        return today.year - birthdate.year - ((today.month, today.day) < (birthdate.month, birthdate.day))
    except Exception:
        return 0

async def build_member_profile(self, user_id: str) -> dict:
    # 1. aib-auth 단일 S2S 쿼리 (60s 인메모리 캐시 및 ETag 루프 적용)
    auth_profile = await s2s_client.getUserProfile(id=user_id)
    profile_data = auth_profile.profileData  # 민감 건강 및 선호 조도/온도 포함

    # 2. 생년월일 기반 실시간 만 나이 동적 도출
    birthdate_str = profile_data.get("birthdate", "2000-01-01")
    dynamic_age = calculate_age(birthdate_str)

    # 3. 직렬화된 JSON 문자열 안전 파싱
    chronic_conditions = json.loads(profile_data.get("chronic_conditions", "[]"))
    medications = json.loads(profile_data.get("medications", "[]"))
    emergency_contacts = json.loads(profile_data.get("emergency_contacts", "[]"))

    # 4. 조합 후 HomeContext.members 즉각 갱신
    return {
        "id": user_id,
        "name": auth_profile.name,
        "role": auth_profile.role,
        **profile_data,
        "age": dynamic_age,  # 실시간 역산된 만 나이 주입
        "chronic_conditions": chronic_conditions,
        "medications": medications,
        "emergency_contacts": emergency_contacts
    }
```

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
      "birthdate": "1981-06-01",
      "age": 45,  # 1981-06-01 기준 실시간 연산됨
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
      "birthdate": "1954-06-01",
      "age": 72,  # 1954-06-01 기준 실시간 연산됨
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
