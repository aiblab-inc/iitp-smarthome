# DB 스키마 설계

> 최종 업데이트: 2026-05-26  
> 관련 문서: [svc-gateway.md](svc-gateway.md), [svc-agent.md](svc-agent.md)

---

## 1. 데이터 소유권 및 저장 경로 원칙

모든 서비스의 영속 데이터베이스 및 파일 저장소는 기본적으로 **/var/lib/omnihub** 디렉토리에 통일하여 보관하며, 일반 사용자 권한의 로컬 개발 환경에서는 홈 디렉토리 하위인 **~/.omnihub**로 자가 치유 폴백하도록 규격화합니다. (시스템 재부팅 시 데이터 소실 방지용 FHS 영구 스토리지 표준 경로)

| 저장소 파일명 | 소유 서비스 | 역할 및 속성 |
|---|---|---|
| `/var/lib/omnihub/gateway.db` | Gateway | 공간, 기기 등록 정보 영속 DB (정본) |
| `/var/lib/omnihub/agent.db` | Agent | 자동화 규칙, 실행 이력, 대화 체크포인트, 자동화 제안 |
| `/var/lib/omnihub/agent.duckdb` | Agent | 시계열 상태 로그, 센서 뷰 (보존 정책 → [DESIGN.md D6](../DESIGN.md#d6--db-및-redis-스키마-설계-)) |
| `/var/lib/omnihub/messenger.db` | Messenger | 메신저 외부 ID 매핑, OTT 페어링 데이터 |
| `/var/lib/omnihub/matter.db` | Matter | matter.js 기기/페어링 정보 |
| Redis Shared Cache UDS | Agent/Gateway 공동 | 공간·기기·상태 실시간 캐시 (파생, 휘발성 UDS) |

**중복 소유 금지:** 같은 데이터를 두 곳에서 관리하지 않는다. Redis와 DuckDB `device_registrations_cache`는 Gateway SQLite 정본의 파생 캐시이며, Agent가 직접 쓰거나 수정하지 않는다.

> 🔴 **구현 현황 불일치(미시정)**: 현재 코드는 설계와 다른 경로 사용 — Agent: /tmp/omnihub (db.py:6-7, 재부팅 시 소실), Gateway: /var/run/omnihub→/tmp 폴백 (config.go:34-44). /var/lib/omnihub→~/.omnihub 영속 폴백으로 시정 필요. 또한 Gateway는 IPC 소켓(/var/run)과 영속 DB(/var/lib)를 분리해야 함.

---

## 2. Gateway SQLite (`gateway.db`)

> `users` 테이블은 존재하지 않는다. 사용자 관리는 `aib-auth` 플랫폼에 위임됨. [auth.md §2.4](auth.md) 참조.

### 2.1 `spaces` — 공간 목록

```sql
CREATE TABLE spaces (
  id   TEXT PRIMARY KEY,   -- "space-01"
  name TEXT NOT NULL       -- "거실", "안방" 등
);
```

### 2.2 `device_registrations` — 기기 등록 정보

```sql
CREATE TABLE device_registrations (
  node_id  TEXT    NOT NULL,
  ep       INTEGER NOT NULL,   -- endpoint id (Gateway 내부 컬럼명)
  label    TEXT    NOT NULL DEFAULT '',   -- 미할당 시 빈 문자열
  space_id TEXT    NOT NULL DEFAULT '',   -- 미할당 시 빈 문자열
  PRIMARY KEY (node_id, ep)
);
```

> **주의:** Gateway `ep` 컬럼은 Agent DuckDB 캐시에서 `endpoint_id`로 rename하여 적재한다 (`ep → endpoint_id`). [§4.3 참조](#43-device_registrations_cache--기기-등록-정보-미러-캐시).

### 2.3 `schema_migrations` — 마이그레이션 이력

```sql
CREATE TABLE schema_migrations (
  version    INTEGER PRIMARY KEY,
  applied_at TEXT    NOT NULL   -- ISO 8601
);
```

기동 시 `apply_migrations(conn)` 멱등성 스크립트로 관리한다 (R14).

---

## 3. Agent SQLite (`agent.db`)

### 3.1 `automation_rules` — 자동화 규칙

```sql
CREATE TABLE automation_rules (
  id             TEXT    PRIMARY KEY,
  name           TEXT    NOT NULL,
  trigger_events TEXT    NOT NULL,   -- JSON 배열 (cron/datetime/attribute_changed 등)
  action         TEXT    NOT NULL,   -- 자연어 서술 (automation_graph가 해석)
  enabled        INTEGER NOT NULL DEFAULT 1,
  source         TEXT    NOT NULL DEFAULT 'user',  -- 'user' | 'predicted'
  created_at     TEXT    NOT NULL,
  updated_at     TEXT    NOT NULL
);
```

`trigger_events` 예시:
```json
[
  { "type": "cron", "expression": "0 18 * * 1-5" },
  { "type": "datetime", "at": "2026-06-01T08:00:00", "grace_period_minutes": 15 },
  { "type": "attribute_changed", "node_id": "node-0001", "ep": 1, "cl": 6, "attribute": "onOff" }
]
```

### 3.2 `execution_history` — 자동화 실행 이력

```sql
CREATE TABLE execution_history (
  id          TEXT    PRIMARY KEY,
  rule_id     TEXT    NOT NULL REFERENCES automation_rules(id),
  triggered_by TEXT   NOT NULL,   -- "cron" | "attribute_changed" | "manual" 등
  executed_at TEXT    NOT NULL,
  result      TEXT    NOT NULL    -- "success" | "skipped_cooldown" | "error"
);
```

### 3.3 `thread_registry` — LangGraph 대화 스레드 활성 시각 추적

```sql
CREATE TABLE thread_registry (
  thread_id      TEXT PRIMARY KEY,  -- "{user_id}:{session_id}"
  last_active_at TEXT NOT NULL      -- Chat 요청마다 UPSERT
);
```

LangGraph `AsyncSqliteSaver` 체크포인트(`checkpoints`, `writes`)가 이 DB에 저장된다.  
`checkpoints` 테이블에 타임스탬프가 없으므로 기간 기준 cleanup 시 이 테이블을 기준으로 만료 thread_id를 판별한다. (보존 기간 → DESIGN.md D6 참조)

### 3.4 `pending_suggestions` — 자동화 제안 대기

```sql
CREATE TABLE pending_suggestions (
  id              TEXT PRIMARY KEY,
  created_at      TEXT NOT NULL,
  pattern_json    TEXT NOT NULL,   -- 패턴 쿼리 결과 JSON
  suggestion_text TEXT NOT NULL,
  status          TEXT NOT NULL DEFAULT 'pending',  -- 'pending' | 'approved' | 'dismissed'
  expires_at      TEXT NOT NULL   -- 보존 기간 → DESIGN.md D6 참조
);
```

### 3.5 `schema_migrations`

Gateway와 동일한 구조로 Agent 마이그레이션을 별도 관리한다.

---

## 4. Agent DuckDB (`agent.duckdb`)

### 4.1 `device_state_log` — 기기 상태 변화 로그

Matter Service로부터 수신한 속성 변경 이벤트를 저장한다.

```sql
CREATE TABLE device_state_log (
  ts          TIMESTAMPTZ NOT NULL,
  node_id     TEXT        NOT NULL,
  endpoint_id INTEGER     NOT NULL,
  cluster_id  INTEGER     NOT NULL,
  attribute   TEXT        NOT NULL,   -- "onOff", "measuredValue" 등
  value       TEXT        NOT NULL,   -- JSON 직렬화 (적재 전 float 형변환 검증 필수 — R19)
  source      TEXT        NOT NULL DEFAULT 'user'  -- 'user'(수동 조작) | 'rule'(자동화 실행)
);
-- 보존 기간 → DESIGN.md D6 참조
```

> **R19 적재 규칙:** raw numeric 수치는 Python 적재 모듈단에서 float 형변환 후 저장한다. 타입 충돌 시 뷰 전체가 실패하지 않도록 `sensor_view`에 오류 세이프 파싱 함수를 적용한다.

### 4.2 `extension_log` — 확장 서비스 통합 로그

```sql
CREATE TABLE extension_log (
  ts         TIMESTAMPTZ NOT NULL,
  service    TEXT        NOT NULL,   -- "kma", "security" 등 (확장 service name)
  event_type TEXT        NOT NULL,   -- "current", "forecast" 등
  data       TEXT        NOT NULL    -- JSON 스냅샷
);
-- 보존 기간 → DESIGN.md D6 참조
```

### 4.3 `device_registrations_cache` — 기기 등록 정보 미러 캐시

`sensor_view`의 크로스-DB JOIN 문제 해결용 DuckDB 내부 미러 테이블.

```sql
CREATE TABLE device_registrations_cache (
  node_id     TEXT    NOT NULL,
  endpoint_id INTEGER NOT NULL,   -- Gateway 원본 ep → endpoint_id로 rename하여 적재
  label       TEXT    NOT NULL DEFAULT '',
  space_id    TEXT    NOT NULL DEFAULT '',
  PRIMARY KEY (node_id, endpoint_id)
);
```

**데이터 소유권:** 정본은 Gateway SQLite `device_registrations`. 이 테이블은 Redis를 통해 동기화되는 **읽기 전용 파생 캐시**이며, Agent가 직접 쓰거나 수정하지 않는다.

**동기화 주체:** Agent 서비스가 전담한다.

| 시점 | 절차 |
|---|---|
| Agent 기동 시 | `HGETALL omnihub:state:device:reg` → 파싱 → `device_registrations_cache` 적재 (`ep → endpoint_id` rename) |
| 실시간 갱신 | Redis `SUBSCRIBE omnihub:event:home:profile_updated` 핸들러에서 upsert |

**컬럼 매핑:**

```python
# 적재 코드 예시
for key, json_str in redis_device_regs.items():
    node_id, ep = key.split(":")
    data = json.loads(json_str)
    duckdb.execute("""
        INSERT OR REPLACE INTO device_registrations_cache
        (node_id, endpoint_id, label, space_id)
        VALUES (?, ?, ?, ?)
    """, [node_id, int(ep), data["label"], data["space_id"]])
    #     ep(Gateway) → endpoint_id(캐시) rename 적용
```

### 4.4 `sensor_view` — 센서 조회용 뷰

`query_sensor_history` Tool이 공간별 센서값을 조회하는 가상 뷰.  
**JOIN 대상:** Gateway SQLite가 아닌 DuckDB 내부 `device_registrations_cache` — 단일 DuckDB 인스턴스 내부에서만 JOIN한다.

```sql
CREATE VIEW sensor_view AS
SELECT
  dl.ts,
  dr.space_id,
  CASE dl.cluster_id
    WHEN 1026 THEN 'temperature'
    WHEN 1029 THEN 'humidity'
    WHEN 1030 THEN 'occupancy'
  END                                     AS metric,
  TRY_CAST(dl.value AS DOUBLE)            AS value   -- 오류 세이프 파싱 (R19)
FROM device_state_log dl
JOIN device_registrations_cache dr
  ON dl.node_id = dr.node_id AND dl.endpoint_id = dr.endpoint_id  -- 동일 컬럼명으로 자연 정합
WHERE dl.cluster_id IN (1026, 1029, 1030);
```

---

## 5. Messenger SQLite (`messenger.db`)

Messenger 서비스(Telegram/Discord)가 관리하는 외부 ID 매핑 저장소.

### 5.1 `messenger_links` — 메신저 외부 ID 매핑

```sql
CREATE TABLE messenger_links (
  id          TEXT PRIMARY KEY,
  provider    TEXT NOT NULL,   -- 'telegram' | 'discord'
  external_id TEXT NOT NULL,   -- telegramId 또는 discordId (문자열)
  user_id     TEXT NOT NULL,   -- auth-core user UUID
  role        TEXT NOT NULL,   -- 'SYSTEM_ADMIN' | 'member' (페어링 시점 캐시)
  linked_at   TEXT NOT NULL,
  UNIQUE(provider, external_id),
  UNIQUE(provider, user_id)    -- 사용자당 provider별 1개 계정
);
```

- **페어링 시 INSERT**: OTT 검증(`verifyOneTimeToken`) 성공 후 즉시 INSERT.
- **재페어링**: 동일 `(provider, user_id)` 레코드가 있으면 REPLACE.
- **role 캐시**: 페어링 시점의 role을 저장한다. Gateway가 사용자 역할을 변경할 때 Redis Pub/Sub `omnihub:event:gateway:user_role_updated` 채널로 갱신 이벤트를 발행하며, Messenger 서비스가 이를 구독하여 `messenger_links` 테이블의 `role` 값을 즉시 실시간으로 업데이트한다.

---

## 6. Redis 공유 상태 스키마

Redis는 Gateway SQLite와 Matter 실시간 상태의 **공유 메모리 캐시**다.

### 5.1 공간 프로필 (`omnihub:state:home:spaces`)

- **구조:** Hash
- **필드:** `[space_id] → space_name`
- **예시:** `"space-01" → "거실"`

### 5.2 기기 등록 데이터 (`omnihub:state:device:reg`)

- **구조:** Hash
- **필드:** `[node_id:ep] → JSON string`
- **예시:** `"node-0001:1" → "{\"label\":\"거실등\",\"space_id\":\"space-01\"}"`

### 5.3 실시간 기기 클러스터 상태 (`omnihub:state:device:attr:(node_id):(ep)`)

- **구조:** Hash
- **필드:** `[cl:(attribute)] → raw_value`
- **예시:** `"6:onOff" → "true"`, `"1026:measuredValue" → "2250"`

### 5.4 서비스 Manifest (`omnihub:sys:services`)

- **구조:** Hash
- **필드:** `[service_name] → manifest_json`
- **예시:** `"scheduler" → "{\"name\":\"scheduler\",\"version\":\"1.0.0\",...}"`

---

## 7. DB 백업 전략 (R09)

매일 03:00에 `systemd.timer`를 통해 `/var/lib/omnihub` 하위의 모든 핵심 영속 DB 파일을 무중단 백업한다.

```bash
sqlite3 /var/lib/omnihub/gateway.db   ".backup /backup/gateway-YYYYMMDD.db"
sqlite3 /var/lib/omnihub/agent.db     ".backup /backup/agent-YYYYMMDD.db"
sqlite3 /var/lib/omnihub/matter.db    ".backup /backup/matter-YYYYMMDD.db"
sqlite3 /var/lib/omnihub/messenger.db ".backup /backup/messenger-YYYYMMDD.db"
# DuckDB 백업
duckdb /var/lib/omnihub/agent.duckdb  "VACUUM INTO '/backup/agent-YYYYMMDD.duckdb'"
```

7일치 이력을 보존한다.
