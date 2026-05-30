# 가족 구성원 프로필 설계 (Member Profiles)

> 최종 업데이트: 2026-05-31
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
aib-auth 동적 프로필 (profileData)
├── 이름, 나이, 성별
├── 가족 역할 (role_in_family, age_group)
└── 언어 설정

Agent SQLite: member_profiles 테이블
├── 건강 상태 (chronic_conditions, medications)
├── 개인 선호도 (temp, illuminance, noise)
├── 긴급 연락처
└── 의존도 수준 (dependency_level, mobility)

DuckDB: behavioral_patterns (자동 학습)
├── 실제 기상/취침 패턴 (device_state_log 분석)
└── 공간 이용 빈도 및 시간대 분포

Redis: omnihub:presence:{user_id}
└── 재실 여부 및 현재 위치 공간 (실시간)
```

### 민감도 등급별 처리 원칙

| 등급 | 정보 | 처리 |
|---|---|---|
| 🔴 매우 민감 | 건강 상태, 복약 정보, 인지 수준 | Agent SQLite 로컬 암호화, LLM 추론에만 활용, 외부 API 전송 금지 |
| 🟠 민감 | 나이, 생활 패턴, 비상 연락처 | Agent SQLite 일반 저장, LLM 프롬프트 주입 시 익명 태그 처리 가능 |
| 🟡 보통 | 선호 온도·조명, 알림 시간대 | aib-auth 또는 Agent SQLite |
| 🟢 낮음 | 재실 여부, 현재 공간 | Redis 일반 저장 |

---

## 4. aib-auth 동적 프로필 연동 설계

### 연동 가능성

`verifyUser({ id })` → `UserProfile.profileData` 반환 확인.
aib-auth가 임의 키-값 동적 프로필 저장을 지원할 경우 기본 프로필 항목을 저장하고 Agent가 S2S로 조회한다.

**전제 조건** (P3-D 연동 시 실검증 필요):
- `profileData` 필드에 커스텀 키-값 저장 지원 여부
- 동적 프로필 UPDATE S2S API 존재 여부

### Agent 세션 시작 시 프로필 조합 흐름

```python
async def build_member_profile(self, user_id: str) -> dict:
    # 1. aib-auth 기본 프로필 (60s 인메모리 캐시)
    auth_profile = await s2s_client.verifyUser(id=user_id)
    base = auth_profile.profileData  # name, age, gender, role_in_family 등

    # 2. Agent SQLite 스마트홈 고유 프로필
    local = self.db.get_member_profile(user_id)  # health, preferences 등

    # 3. 조합 후 HomeContext.members 갱신
    return {**base, **local}
```

### 역할 분리 확정

| 항목 | 저장소 | 이유 |
|---|---|---|
| 이름, 나이, 성별, 가족 역할 | **aib-auth profileData** | 신원에 가까운 정보, 인증 흐름과 동일 관리 |
| 건강 상태, 복약, 인지 수준 | **Agent SQLite** | 의료 수준 민감 데이터 → auth 시스템 침해 시 노출 방지 |
| 선호도 (온도, 조명) | **Agent SQLite** | 스마트홈 고유 데이터, aib-auth와 무관 |
| 생활 패턴 (학습) | **Agent DuckDB** | 행동 로그 시계열 분석 결과 |
| 재실/위치 | **Redis** | 실시간 상태, 영속 불필요 |

---

## 5. Agent SQLite 스키마 (확정 예정)

```sql
CREATE TABLE IF NOT EXISTS member_profiles (
    user_id          TEXT    PRIMARY KEY,
    dependency_level TEXT    NOT NULL DEFAULT 'independent', -- independent/assisted/dependent
    mobility         TEXT    NOT NULL DEFAULT 'normal',      -- normal/limited/wheelchair
    health_conditions TEXT   NOT NULL DEFAULT '[]',          -- JSON 배열
    medications      TEXT    NOT NULL DEFAULT '[]',          -- JSON [{time, alert}]
    preferred_temp_min REAL  DEFAULT 20.0,
    preferred_temp_max REAL  DEFAULT 26.0,
    preferred_lux    INTEGER DEFAULT 300,
    wake_time        TEXT    DEFAULT '07:00',
    sleep_time       TEXT    DEFAULT '23:00',
    notification_quiet_start TEXT DEFAULT '22:00',
    notification_quiet_end   TEXT DEFAULT '08:00',
    emergency_contacts TEXT  NOT NULL DEFAULT '[]',          -- JSON 배열
    primary_space    TEXT    DEFAULT NULL REFERENCES spaces(id),
    updated_at       TEXT    NOT NULL
);
```

---

## 6. HomeContext 프롬프트 주입 구조

```python
# HomeContext.get_prompt_context() 에서 members 섹션 예시
{
  "members": [
    {
      "id": "user-001",
      "name": "아빠",
      "role": "owner",
      "age": 45,
      "present": true,
      "location": "space-living",
      "health": ["고혈압"],
      "preferred_temp": {"min": 21.0, "max": 24.0},
      "wake_time": "06:30",
      "sleep_time": "23:00"
    },
    {
      "id": "user-003",
      "name": "할머니",
      "role": "member",
      "age": 72,
      "present": true,
      "location": "space-room-main",
      "health": ["관절염", "고혈압"],
      "mobility": "limited",
      "dependency_level": "assisted",
      "preferred_temp": {"min": 23.0, "max": 26.0}
    }
  ]
}
```

---

## 7. 구현 우선순위

| 단계 | 항목 | 전제 조건 |
|---|---|---|
| 1 | Redis `presence` 재실/위치 구현 | 없음 — 즉시 가능 |
| 2 | Agent SQLite `member_profiles` 테이블 + CRUD API | 없음 |
| 3 | HomeContext `members` 섹션 구성 및 프롬프트 주입 | 2 완료 |
| 4 | aib-auth `profileData` 조합 레이어 | P3-D (aib-auth 실연동) |
| 5 | DuckDB 행동 패턴 학습 파이프라인 | 3 완료 + 충분한 데이터 축적 |
