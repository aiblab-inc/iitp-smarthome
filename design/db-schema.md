# DB 스키마 설계

> 관련 문서: [svc-gateway.md](svc-gateway.md), [svc-agent.md](svc-agent.md)

---

## 1. 데이터 소유권 및 저장 경로 원칙

모든 서비스의 영속 데이터베이스 및 파일 저장소는 기본적으로 **/var/lib/omnihub** 디렉토리에 통일하여 보관하며, 일반 사용자 권한의 로컬 개발 환경에서는 홈 디렉토리 하위인 **~/.omnihub**로 자가 치유 폴백하도록 규격화합니다. (시스템 재부팅 시 데이터 소실 방지용 FHS 영구 스토리지 표준 경로)

| 저장소 파일명 | 소유 서비스 | 역할 및 속성 |
|---|---|---|
| `/var/lib/omnihub/gateway.db` | Gateway | 공간·기기 등록·세대 설정(household·setup_state)·presence 토큰 영속 DB (정본) |
| `/var/lib/omnihub/agent.db` | Agent | 자동화 규칙, 실행 이력, 대화 체크포인트, 자동화 제안 |
| `/var/lib/omnihub/agent.duckdb` | Agent | 시계열 상태 로그, 센서 뷰 (보존 정책 → [DESIGN.md D6](../DESIGN.md#d6--db-및-redis-스키마-설계-)) |
| `/var/lib/omnihub/messenger.db` | Messenger | 메신저 외부 ID 매핑, OTT 페어링 데이터 |
| `/var/lib/omnihub/matter.db` | Matter | matter.js 기기/페어링 정보 |
| `/var/lib/omnihub/supervisor.db` | Supervisor | 확장 카탈로그·사용자 config·**비밀**·라이프사이클 정본 + 신원토큰 **Ed25519 서명키**(개인키 단독 보관, §8) (D20·§7) |
| 제어망 Redis 공유 캐시(TCP) | Agent/Gateway 공동 | 공간·기기·상태 실시간 캐시 (파생, 휘발성) |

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

### 2.4 `presence_devices` — 기기 presence 토큰 (D23-2 G2)

모바일 앱의 백그라운드 재실 하트비트용 **장수명 기기 토큰** 매핑(HA webhook식, Path 2). 단기 사용자 JWT 의존을 끊는다. **토큰 평문은 저장하지 않는다**(해시만).

```sql
CREATE TABLE presence_devices (
  token_hash  TEXT PRIMARY KEY,  -- SHA-256(presence_token)
  user_id     TEXT NOT NULL,     -- 토큰 소유자 (presence 귀속 대상)
  device_id   TEXT NOT NULL,     -- 앱 인스턴스 식별
  home_bssids TEXT NOT NULL,     -- 등록 홈 BSSID 집합 (JSON 배열, G2 옵션 1) — 메시/다중 AP·2.4G/5G 대비
  created_at  TEXT NOT NULL      -- ISO 8601
);
```

> 위는 **최종형**이다. 코드(`db.go`)는 `token_hash`·`user_id`·`device_id`·`created_at`을 migration v4로 생성하고, `home_bssids`는 **migration v9 `ALTER TABLE ... ADD COLUMN home_bssids TEXT NOT NULL DEFAULT '[]'`**로 가산했다(BSSID 보정이 v4 구현 뒤 정본화돼 back-implement). 따라서 실제 컬럼 제약은 `home_bssids TEXT NOT NULL DEFAULT '[]'`다(가산 마이그레이션 — Version 7 `device_type` ADD COLUMN과 동형).

- `POST /api/presence/device/register`(인증·홈 WiFi) 시 현재 BSSID(들)와 함께 행 추가, 로그아웃·기기 해제 시 삭제(즉시 무효). 공유기 교체 → 재등록.
- **`home_bssids` upsert**: 기존 `X-Presence-Token` 동봉 재등록 시 해당 `token_hash` 행의 `home_bssids`만 in-place 갱신(토큰 재발급 없음 — 집합 조립 A·다중 AP 동기, svc-gateway 기기토큰 §).
- `POST /api/presence/heartbeat`(Tyk keyless)가 `X-Presence-Token` 해시로 조회 → `user_id` 결정 → `state:home:presence` 기록(svc-gateway.md 재실 §). 멤버십(BSSID ∈ `home_bssids`) 매칭은 앱이 로컬 수행(자가보고 신뢰 모델).
- **SSID 아닌 BSSID**: SSID는 고유하지 않아(흔한 이름 충돌·로그 AP) 판정 불가 — 접속 AP의 MAC(BSSID)으로 식별(presence.md §5).
- 범위는 presence 기록 전용(비보안·저위험). auth.md §2.4 "users 테이블 없음"의 좁은 예외.

### 2.5 (post-MVP forward-spec) 평면도 테이블 — v1 baseline 외

> **v1 baseline(R14·G7 동결) 미포함.** 평면도 공간배치(post-MVP)용 `floorplan`(**단일 원자 geometry JSON 문서** — canvas·points·walls·doors·rooms[space_id,corners], 좌표=**미터**)·`device_placement`(핀 x/y, 미터) 2종은 **gateway.db v2 마이그레이션** 설계로, 정본은 `frontend.md §13-6`. 백엔드 트랙이 구현 시 여기로 승격한다. (기존 `spaces`·`device_registrations`는 불변.) **2026-06-29 JSON 전용 개정**: 이미지 BLOB 모델 폐기(서버 SVG sanitize·래스터 처리 없음) · 구 `space_geometry` 테이블 폐기(방 폴리곤이 floorplan JSON에 흡수). 기기↔방 정본=`device_registrations.space_id`(placement는 시각 오버레이), 공간 삭제는 배정 기기 있으면 거부(G1 가드, agent 위치 불변식).

### 2.6 `household` · `setup_state` — 세대 설정·부트스트랩 (D19, MVP 코어)

세대 부트스트랩(D19)의 Gateway SQLite 소유 테이블. **정본 = `DESIGN.md` D19 §3·§5**(여기는 DDL 구체화). `household`는 `state:home:household` Redis로 미러(소비자: weather=주소, scheduler=타임존). 둘 다 단일 세대.

`household`는 **제네릭 k/v 테이블**로 구현된다(키별 행, 코드 정본 `db.go` migration v5·`household.go`). 타입드 단일행이 아니라 필드명을 `k`로, 값을 직렬화 문자열 `v`로 보관해 필드별 부분 UPSERT(`ON CONFLICT(k) DO UPDATE/DO NOTHING`)를 가능케 한다 — 외부 REST 계약·Redis 미러 형상은 동일(아래 불변식 참조).

```sql
CREATE TABLE household (         -- k/v 표현(코드 정본). 필드 = 키별 행.
  k TEXT PRIMARY KEY,           -- household_name | address | lat | lon | timezone | locale
  v TEXT NOT NULL               -- 값(문자열 직렬화 — lat/lon도 문자열로 보관)
);
CREATE TABLE setup_state (
  id              INTEGER PRIMARY KEY CHECK (id = 1),
  setup_completed INTEGER NOT NULL DEFAULT 0          -- 0/1 완료 latch
);
```

- **타입 제약은 앱 계층(`household.go`)에서 보존**: 단일 세대(논리적 단일 레코드)·`locale` 화이트리스트(`ko`/`en`)·`lat`/`lon` nullable(미설정 시 키 부재)은 DDL이 아니라 핸들러가 강제·보장한다. k/v 스키마 자체는 타입 제약을 갖지 않는다.
- `PUT /api/household`(거주자) 시 필드별 UPSERT(제공값=`ON CONFLICT(k) DO UPDATE`, tz·locale 기본값=`DO NOTHING` set-if-missing) → `state:home:household` HSET + `event:home:household_updated` 발행(svc-gateway.md "세대 정보 변경 시" §). **`lat`/`lon`은 클라 미수용 — `address` 변경 시 Kakao 지오코딩 서버 파생**(read-only).
- `setup_state.setup_completed` = 마법사 완료 **latch**. 단, `GET /api/setup/status`(keyless)의 **동적 readiness는 복합 집계로 계산**(aib-auth admin 존재 ∧ `household.address` ∧ `spaces>0` — D19 §4), latch는 재진입 단축용.
- **users 테이블 없음** 일관(auth.md §2.4) — 구성원은 aib-auth 소유(`state:home:profiles` 미러).

---

## 3. Agent SQLite (`agent.db`)

### 3.1 `automation_rules` — 자동화 규칙

```sql
CREATE TABLE automation_rules (
  id             TEXT    PRIMARY KEY,
  name           TEXT    NOT NULL,
  trigger_events TEXT    NOT NULL,   -- 트리거 DSL JSON 배열 (아래 정본 예시. 배열=OR)
  action_type    TEXT    NOT NULL DEFAULT 'control'
                 CHECK (action_type IN ('control','notify','direct_control')),
  action         TEXT,               -- control: 자연어 서술 (automation_graph가 해석)
                                     -- direct_control: 명령 시퀀스 JSON 배열 (아래 규약)
                                     -- notify: NULL
  -- notify 전용 컬럼 (direct_control은 결과 통지로 선택 재사용, control에서는 NULL) --
  severity       TEXT    CHECK (severity IN ('normal','critical')),
                                     -- normal=presence 라우팅·quiet hours 존중 / critical=전 채널 강제·보류 관통
  audience       TEXT,               -- 'household' | 'user:{user_id}' (폐쇄형 — 역할 타깃팅 보류)
  dedup_field    TEXT,               -- payload_schema 필드명 (예 'plate'). NULL=룰 단위 dedup
  dedup_window   INTEGER,            -- 초. NULL=기본 60
  template       TEXT,               -- SafeFormatter {field} 치환, 렌더 결과 1,000자 truncate
  seed_key       TEXT    UNIQUE,     -- 확장 시드 룰만 '{name}:{event_type}'. 그 외 NULL
  enabled        INTEGER NOT NULL DEFAULT 1,
  source         TEXT    NOT NULL DEFAULT 'user',  -- 'user' | 'predicted' | 'ext:{name}'(확장 시드)
  created_at     TEXT    NOT NULL,
  updated_at     TEXT    NOT NULL,
  created_by     TEXT,               -- 작성자 user_id (마이그 v2). 폼(웹) 경로만 기록 — chat·predicted·ext 시드 = NULL
  updated_by     TEXT                -- 마지막 변경자 user_id (편집·토글). 폼 경로만 — chat 변경은 기존 보존(미갱신)
);
```

> **마이그레이션 v2 (작성자 표시·감사)**: `created_by`·`updated_by`는 v1 baseline에 `ALTER TABLE ADD COLUMN`(nullable)으로 가산한다(기존 세대 데이터 보존 — R14). **권한 분리가 아니다**(단일세대 동등권 — 누구나 모든 룰 편집·토글·삭제). 표시·감사 전용. 폼(웹 `/automation`) 경로만 actor를 기록한다: Gateway가 인증 세션 `user_id`를 `created_by`(POST)·`updated_by`(PUT/PATCH)로 전파. chat `create_*_rule` 도구는 LangGraph state의 `current_user_id`가 module-level 도구까지 닿지 않아 NULL로 둔다(actor 미상 — 표시 fallback "—"). 생성 시 `updated_by`=`created_by`.

**notify 룰 규약** (결정 기록: DESIGN.md D21 §21.1-6):

- **시드 멱등**: 확장 enable 시 manifest `events[].notify.default=true` 항목을 `INSERT ... ON CONFLICT(seed_key) DO NOTHING`으로 시드 — 재enable 시 기존 룰(사용자 커스터마이즈 포함)을 덮어쓰지 않는다. disable 시 룰 변경 없음(이벤트 중단으로 자연 휴면), 완전 제거는 향후 uninstall에서 `DELETE WHERE source='ext:{name}'`.
- **확장별 색인**: `WHERE source='ext:{name}'` 단일 조건.

**direct_control 룰 규약** (결정 기록: DESIGN.md D21 §21.1-8):

- **action 형식**: 명령 시퀀스 JSON 배열 — `[{op:"invoke", node_id, ep, cl, command, params?} | {op:"write", node_id, ep, cl, attribute, value}]`. 무LLM 즉시 실행(의존성 = Redis 이벤트 + Matter gRPC).
- **검증**: 생성(INSERT)·수정(action 변경) 시점과 실행 시점 모두 D5 라우터 검증(HomeContext min/max/enum·오프라인 차단) — LLM만 생략.
- **실패 처리**: 전 항목 best-effort(항목 간 독립 명령). 재시도는 gRPC ServiceConfig(D8)만. 이력 result = `success`(전부) / `partial_failure`(일부) / `error`(전부 실패).
- **결과 통지(선택)**: `severity`·`audience`·`template` 설정 시 실행 직후 템플릿+항목별 결과로 무LLM `NotificationEvent` 발행(critical=전 채널 강제). 비워두면 통지 없음.

**`trigger_events` 정본 DSL** (결정 기록: DESIGN.md D21 §21.1-2):

```json
[
  { "type": "cron",     "expression": "0 18 * * 1-5" },
  { "type": "datetime", "at": "2026-06-01T08:00:00", "grace_period_minutes": 15 },
  { "type": "event",    "source": "device",      "entity_id": "node-0001:1",
    "attribute": "onOff", "comparison": "EQUAL", "value": true },
  { "type": "event",    "source": "ext:parking", "entity_id": "vehicle_entered",
    "attribute": "dir",   "comparison": "EQUAL", "value": "in" },
  { "type": "event",    "source": "ext:kma",     "entity_id": "current",
    "attribute": "temp",  "comparison": "GREATER_OR_EQUAL", "value": 30 },
  { "type": "event",    "source": "home",        "entity_id": "household",
    "attribute": "present", "comparison": "EQUAL", "value": false },
  { "type": "event",    "source": "device",      "entity_id": "node-0003:1",
    "attribute": "evt:operationCompletion" },
  { "type": "absence",  "source": "device",      "entity_id": "node-0009:1",
    "attribute": "occupancy", "window_minutes": 240, "active_window": "08:00-22:00" }
]
```

- **소관 분리**: `type ∈ {cron, datetime, rrule}` = Scheduler(svc-scheduler.md §4), `type ∈ {event, absence}` = Agent AutomationEngine. 서로의 항목은 무시.
- **entity_id 포맷**: `device` = `"{node_id}:{ep}"`(`state:device:reg` 필드 키와 동일 형식) · ext 이벤트 기반 = 이벤트 type · ext 상태 기반 = context 상태 슬롯명 · `home` = user_id 또는 `"household"`(전 구성원).
- **배열 = OR**(any-of 발화). AND 복합 조건은 현 엔진 미지원.
- **`evt:` 접두 규약 (D23-1 M2)**: `source:"device"`의 attribute가 `evt:{event_name}`이면 attribute report가 아닌 **Matter 프로토콜 Event**(`event:device:matter_event` 채널)에서 매칭한다. `comparison`/`value`는 생략 — **발생 자체가 참**(payload 필드 비교는 보류, 필요 시 후속 설계).
- **`absence` 평가 규약 (D21-7)**: Agent 내 5분 주기 스캔 루프(absence 룰 보유 시만 가동)가 DuckDB 마지막 이벤트 조회(lookback — 재시작 견고)로 판정. `경과 = now − max(마지막 이벤트 ts, 당일 active_window 시작)` ≥ `window_minutes`이면 발화. `entity_id` 생략 = source 전체, `active_window` 생략 = 상시. **에피소드 억제**: `(rule_id, 마지막 이벤트 ts)`당 1회만 발화, 새 이벤트 도착 시 리셋(cooldown·dedup과 별개).

### 3.2 `execution_history` — 자동화 실행 이력

```sql
CREATE TABLE execution_history (
  id          TEXT    PRIMARY KEY,
  rule_id     TEXT    NOT NULL,   -- 평범한 값 (FK 아님 — 감사 로그는 규칙보다 오래 산다, D23-3 S4)
  rule_name   TEXT    NOT NULL,   -- 실행 시점 규칙명 스냅샷 (소비·삭제된 1회성도 이력에서 가독)
  triggered_by TEXT   NOT NULL,   -- "cron" | "datetime" | "rrule" | "attribute_changed" | "manual" | "queued_result" 등
  executed_at TEXT    NOT NULL,
  result      TEXT    NOT NULL    -- "success" | "skipped_cooldown" | "error" | "notified" | "skipped_dedup" | "partial_failure"
);
```

- **감사 로그 = 불변·규칙보다 장수 (D23-3 S4)**: `rule_id`는 FK가 아니다. 1회성 datetime은 발화 후 `automation_rules` 행이 **소비(DELETE)** 되고, cron/rrule도 사용자가 삭제·수정할 수 있으므로, 이력이 규칙 생명주기에 종속되면 안 된다(FK는 DELETE 차단 또는 CASCADE로 이력 소실). `rule_name` 스냅샷으로 삭제된 규칙도 가독.
- **실행 결과 무관 기록 (D23-3 S4)**: 실제 실행이 일어난 모든 trigger_fired는 결과와 무관하게 1행 INSERT(`result ∈ success|partial_failure|error|...`). 단 **실행 자체가 없는 경우는 제외** — 중복(소비 게이트 0행)·Graceful Ignore(규칙 부재/disabled)·Cooldown 스킵은 경고 로그만(행위 없음). (Cooldown은 `skipped_cooldown`으로 기록하는 기존 규약 유지.)
- **ICD 큐잉 보정 (D23-1 M3)**: 실행 시점에 `queued: true` 항목은 접수=성공으로 기록한다. 이후 `event:device:queued_result`(실패만 발행) 수신 시 해당 rule_id로 **보정 행**을 추가한다 — `result='error'`, `triggered_by='queued_result'`.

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

### 3.5 `notification_dead_letter` — 전달불가 critical 알림 감사 sink (D23-6 X1·N5)

critical 알림 Stream(`stream:notify:dispatch`) 소비 중 **poison/delivery-count cap K 초과** 또는 영구 실패로 전달 불가 판정된 메시지를 `XACK` 후 여기에 durable 기록한다. **정본=Agent SQLite**(Redis "audit Stream" 비의존 — X1). 무한 `XAUTOCLAIM` 재청구 루프 차단의 종착점(N4가 N5로 이연한 "재시도 소진 후 종착").

```sql
CREATE TABLE notification_dead_letter (
  id             TEXT    PRIMARY KEY,                   -- uuid
  stream_id      TEXT,                                  -- Redis Stream(stream:notify:dispatch) 엔트리 ID
  target_user_id TEXT    NOT NULL,
  message        TEXT    NOT NULL,
  severity       TEXT    NOT NULL DEFAULT 'critical',   -- 사실상 critical 고정
  delivery_count INTEGER NOT NULL,                      -- poison cap K 초과 시점 누적 전달 시도
  reason         TEXT    NOT NULL,                      -- 'poison_cap' | 'permanent_error' | 'no_recipient' 등
  correlation_id TEXT,                                  -- trace 계승 (D23-6 X5)
  failed_at      TEXT    NOT NULL                       -- ISO 8601
);
```

- **쓰기 주체:** Messenger 서비스(무상태)가 dead-letter를 발생시키고, **정본 위치 = `agent.db`**(X1). **쓰기 경로 = Agent gRPC `RecordDeadLetter` RPC**(D22-8b 확정, 2026-06-16): Messenger가 RPC 호출 → **Agent가 자기 SQLite에 단일 writer로 INSERT**(MSA 단일-writer 소유 모델 보존, Messenger 무상태 유지). 메신저 직접 SQLite write(단일-writer 위반·무상태 위반)·Redis 이벤트 경유(pub/sub lossy — 이미 XACK한 뒤 유실 시 dead-letter 영구 손실; durable Redis stream은 X1 금지) 모두 기각. **핵심 ack 규율: Messenger는 `RecordDeadLetter` 성공 응답 후에만 `XACK`** → Agent 다운 시 미-ack로 엔트리가 PEL에 잔류해 `XAUTOCLAIM`이 재청구(durable-write-gated ack, 손실 0).
- **durable 베이스라인:** Agent durable 테이블이므로 마이그레이션 v1 baseline(§3.6)에 포함된다.

### 3.6 `schema_migrations`

Gateway와 동일한 구조로 Agent 마이그레이션을 별도 관리한다. **대상은 durable 테이블 — `automation_rules`**(사용자 생성 규칙 보존)·**`notification_dead_letter`**(감사 sink). `checkpoints`는 휘발(R22 Auto-Truncate), DuckDB(§4)는 재생성이라 마이그레이션 대상 아님. 경계·dev/prod 위상 정본 = **R14**. **v1 baseline (D22-2, Q8 — 전면 재작성)**: D22 재생성 스키마가 마이그레이션 v1으로 동결되며, 이후 durable 테이블 변경은 v2+ 순번 마이그레이션. **v2 (작성자 표시·감사)**: `automation_rules`에 `created_by`·`updated_by` nullable 컬럼을 `ALTER TABLE ADD COLUMN`으로 가산(기존 v1 DB 보존 — §3.1 참조).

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
  source      TEXT        NOT NULL DEFAULT 'user'  -- 'user'(수동 조작) | 'rule'(자동화 실행) | 'device'(기기 자체 발생 — Matter Event 등)
);
-- 보존 기간 → DESIGN.md D6 참조
```

> **R19 적재 규칙:** raw numeric 수치는 Python 적재 모듈단에서 float 형변환 후 저장한다. 타입 충돌 시 뷰 전체가 실패하지 않도록 `sensor_view`에 오류 세이프 파싱 함수를 적용한다.

> **Matter Event 적재 (D23-1 M2):** `event:device:matter_event` 수신 시 `attribute = "evt:{event_name}"`, `value` = payload JSON 직렬화, `source = 'device'`로 적재한다. absence lookback이 이벤트 이력에도 성립하며, `sensor_view`는 `(cluster_id, attribute)` 쌍 필터라 evt 행이 자동 제외된다(정규화 오염 없음).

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

### 4.4 `sensor_view` — 센서 조회·통계용 뷰 (D21-1)

`query_sensor_history` Tool이 조회하는 가상 뷰. 메트릭 11종(폐쇄형) + **뷰 단 정규화**(단위 변환·불리언/enum 0/1 — 원본 `device_state_log`는 무변경 보존, R19 TRY_CAST 오류-세이프 유지).  
**JOIN 대상:** Gateway SQLite가 아닌 DuckDB 내부 `device_registrations_cache` — 단일 DuckDB 인스턴스 내부에서만 JOIN한다.

```sql
CREATE VIEW sensor_view AS
SELECT
  dl.ts,
  dr.space_id,
  dl.node_id,
  dl.endpoint_id,
  CASE dl.cluster_id
    WHEN 1026 THEN 'temperature'   WHEN 1029 THEN 'humidity'
    WHEN 1030 THEN 'occupancy'     WHEN 144  THEN 'power_w'
    WHEN 1037 THEN 'co2'           WHEN 1066 THEN 'pm25'
    WHEN 1069 THEN 'pm10'          WHEN 1024 THEN 'illuminance'
    WHEN 6    THEN 'on_off'        WHEN 257  THEN 'lock'
    WHEN 69   THEN 'contact'
  END AS metric,
  -- 뷰 단 정규화: 실사용 단위 + 0/1 (LLM은 항상 실제 단위 값을 받음)
  CASE dl.cluster_id
    WHEN 1026 THEN TRY_CAST(dl.value AS DOUBLE) / 100.0   -- °C
    WHEN 1029 THEN TRY_CAST(dl.value AS DOUBLE) / 100.0   -- %RH
    WHEN 144  THEN TRY_CAST(dl.value AS DOUBLE) / 1000.0  -- ActivePower mW → W
    WHEN 6    THEN CASE dl.value WHEN 'true' THEN 1.0 WHEN 'false' THEN 0.0 END
    WHEN 69   THEN CASE dl.value WHEN 'true' THEN 1.0 WHEN 'false' THEN 0.0 END
    WHEN 1030 THEN CASE dl.value WHEN 'true' THEN 1.0 WHEN 'false' THEN 0.0
                   ELSE TRY_CAST(dl.value AS DOUBLE) END   -- occupancy bitmap → 0/1
    WHEN 257  THEN CASE TRY_CAST(dl.value AS INTEGER)
                   WHEN 1 THEN 1.0 WHEN 2 THEN 0.0 END     -- lockState: locked=1 / unlocked=0 / 기타 NULL
    ELSE TRY_CAST(dl.value AS DOUBLE)                      -- co2(ppm)·pm(µg/m³)·illuminance(원시값)
  END AS value
FROM device_state_log dl
JOIN device_registrations_cache dr
  ON dl.node_id = dr.node_id AND dl.endpoint_id = dr.endpoint_id  -- 동일 컬럼명으로 자연 정합
WHERE (dl.cluster_id, dl.attribute) IN (
  (6,'onOff'), (69,'stateValue'), (144,'activePower'), (257,'lockState'),
  (1024,'measuredValue'), (1026,'measuredValue'), (1029,'measuredValue'),
  (1030,'occupancy'), (1037,'measuredValue'), (1066,'measuredValue'), (1069,'measuredValue'));
```

- **illuminance는 Matter 로그스케일 원시값** 그대로 노출(lux 변환은 후속) — 도구 설명에 명시.
- **파생 통계(kWh 시간가중 적분·duration_on 상태 지속시간)는 뷰가 아닌 도구 레이어의 사전 정의 SQL 템플릿**(LAG 윈도우)이 이 뷰 위에서 계산한다 — `svc-agent.md` `query_sensor_history` 참조.

---

## 5. Messenger 서비스 — SQLite 없음 (무상태, D23-4 N1)

Messenger 서비스(Telegram/Discord)는 **자체 SQLite를 두지 않는다**. 구 `messenger_links` 테이블은 **폐기**되었다.

- **신원 바인딩 정본** = aib-auth `profileData.accounts`(provider 맵). Gateway가 민감정보 제외 투영 `omnihub:state:home:messenger_routing`으로 미러링하고, Messenger는 이 투영의 로컬 역색인으로 `(provider, external_id)↔user_id` 양방향을 해석한다(`integration-messengers.md §2`·`auth.md §2.3`).
- **유일성** `(provider, external_id)→user_id` 1:1은 프로필 self-assert 시 Gateway가 검사.
- **재페어링·해제·멤버 삭제 정리**는 프로필 편집/삭제로 처리(투영 자동 갱신, 별도 cleanup 불요).
- **역할 인가**: role 캐시 없음. 요청 시점 auth scope(`getUserScopes`)를 신뢰.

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

매일 03:00에 `/var/lib/omnihub` 하위의 모든 핵심 영속 DB 파일을 무중단 백업한다(스케줄=호스트 cron 또는 백업 사이드카 — 구 `systemd.timer`는 compose 모델로 전환, D12).

```bash
sqlite3 /var/lib/omnihub/gateway.db   ".backup /backup/gateway-YYYYMMDD.db"
sqlite3 /var/lib/omnihub/agent.db     ".backup /backup/agent-YYYYMMDD.db"
sqlite3 /var/lib/omnihub/matter.db    ".backup /backup/matter-YYYYMMDD.db"
sqlite3 /var/lib/omnihub/messenger.db ".backup /backup/messenger-YYYYMMDD.db"
sqlite3 /var/lib/omnihub/supervisor.db ".backup /backup/supervisor-YYYYMMDD.db"  # 확장 env(자격증명 포함 가능) — 백업 암호화 권장
# DuckDB 백업
duckdb /var/lib/omnihub/agent.duckdb  "VACUUM INTO '/backup/agent-YYYYMMDD.duckdb'"
```

7일치 이력을 보존한다.

---

## 8. Supervisor SQLite (`supervisor.db`) — 확장 정본 (D20·`extension-lifecycle.md §8.4`)

확장의 **단일 정본 소유자**는 Supervisor다. 카탈로그(run-spec+manifest, volume_spec 포함)·사용자 입력 **env**·라이프사이클을 모두 여기에 durable 저장한다. **env는 Redis 미경유**(제어망 공유·비영속 X1, 컨테이너 주입 전용) — Gateway가 `Provision` gRPC in-band로 전달하면 Supervisor가 여기 저장하고 컨테이너 env 주입에만 사용한다. env 값은 **비밀/일반 구분 불가 → 일반으로 가정**(GetConfig로 재조회·편집, write-only 아님 — `extension-lifecycle.md §7.1`); 자격증명이 섞일 수 있어 파일권한·백업 암호화 권장. `sys:extensions`(Redis)는 이 표의 **라이프사이클 상태를 Supervisor가 발행**한 파생(env 값 제외, Gateway 1-hop 표시).

```sql
CREATE TABLE extensions (
  name            TEXT PRIMARY KEY,    -- canonical name (= sys:services/sys:extensions {ext} 키)
  -- 카탈로그(통합사업자 검증·제공 — 세대주가 외부 카탈로그 서비스 목록에서 선택 시 적재, §8.5. env_schema가 입력 화면 구동)
  version         TEXT NOT NULL,
  image_url       TEXT NOT NULL,       -- 벤더 검증 레지스트리 이미지 ref(인덱스 digest 권장·태그 허용 — §8.5)
  description     TEXT,                -- 서비스 설명(카탈로그, 사용자 표시)
  env_schema      TEXT NOT NULL,       -- JSON: 입력 env 정의(키·필수/선택·표시명·설명) — secret 플래그 없음(일반 취급)
  volume_spec     TEXT,                -- JSON: 필요 볼륨 선언(Supervisor 관리 named volume — 사용자 입력 없음, §8.5)
  resource_limits TEXT,                -- JSON: CPU/mem 한도
  manifest        TEXT NOT NULL,       -- JSON: tools/context/events 정적 manifest
  -- 사용자 프로비저닝(env 입력값만 — 일반 가정: GetConfig로 값 그대로 반환. volume은 카탈로그 volume_spec, 사용자 입력 없음)
  env_json        TEXT,                -- 사용자 입력 env 값(JSON). 카탈로그 env_schema 선언 키로 제한(자유 키 주입·예약 env 덮어쓰기 불가, §6). 전체 셋 제출·빈값=미적용, clear 없음
  config_version  INTEGER NOT NULL DEFAULT 0,  -- 변경 시 ++ → 실행 컨테이너 라벨과 비교(reconcile 무결성 백스톱)
  -- 라이프사이클(Supervisor 소유)
  desired         TEXT NOT NULL DEFAULT 'disabled',   -- 'enabled' | 'disabled'
  state           TEXT NOT NULL DEFAULT 'cataloged',  -- cataloged|provisioned|validated|validation_failed|enabled|running|failed
  validation_msg  TEXT,                -- validation_failed 사유(사용자 표시)
  updated_at      TEXT NOT NULL        -- ISO 8601
);
```

**확장 신원토큰 서명키 (Supervisor 전역 — `extension-lifecycle.md §5`)**: Supervisor가 **최초 기동 시 Ed25519 키쌍을 자가생성**해 저장한다. **개인키는 여기(`supervisor.db`)에만 존재**하고 밖으로 나가지 않으며(발급 능력=특권 Supervisor 격리), **공개키만** `sys:supervisor:signing_key`(Redis)로 발행해 relay가 검증에 쓴다(`redis-keys.md §8`). `kid`별 다중 행(현행+직전)을 보관하나, **현재 발행은 현행 1개뿐**이라 relay는 현행 키만 검증한다 — 회전 무중단(직전 키 동시 검증)은 키셋 발행 확장 시(현재 회전 미구현, `extension-lifecycle.md §5`).

```sql
CREATE TABLE signing_keys (
  kid          TEXT PRIMARY KEY,        -- 키 식별자(토큰 헤더/클레임 kid와 매칭)
  private_key  BLOB NOT NULL,           -- Ed25519 개인키(Supervisor 단독 — 밖으로 안 나감, 파일권한·백업 암호화 권장)
  public_key   BLOB NOT NULL,           -- Ed25519 공개키(sys:supervisor:signing_key로 발행)
  is_current   INTEGER NOT NULL DEFAULT 0,  -- 현행 발급키(1=현행). 회전 시 신규=1·직전=0(이력 보관 — 단일 발행이라 직전은 relay 미검증)
  created_at   TEXT NOT NULL            -- ISO 8601
);
```

- **행 생성 = 사용자 선택 시**: 세대주가 외부 확장 카탈로그 서비스(`extension-lifecycle.md §8.5`) 목록에서 설치할 확장을 선택하면 그 엔트리(카탈로그 컬럼)를 적재(`state='cataloged'`·`desired='disabled'`). **설치 가능 목록은 외부 서비스 권위**, supervisor.db 행 = **선택·관리 중인 확장만**. provision 전에도 `GET /api/extensions`(sys:extensions 미러)에 cataloged로 노출.
- `Provision(name,env)`: **env 전체 셋** 제출 → 정적 검증 → `env_json` 저장 + `config_version`++ → `state=validated|validation_failed`. **재-Provision은 컨테이너 중지 상태에서만**(실행 중이면 `FAILED_PRECONDITION` — `extension-lifecycle.md §8.4`). **항목 빈값=미적용(기존 유지)**, **clear 없음**(키 집합 카탈로그 고정, 값은 회전만). **env는 카탈로그 `env_schema` 선언 키로 제한**(자유 키 입력·Supervisor 예약 env 덮어쓰기 불가 — 샌드박스 `extension-lifecycle.md §6`). volume은 사용자 입력 아님(카탈로그 `volume_spec` — Supervisor 관리). `GetConfig`는 저장된 env 값을 **그대로 반환**(일반 가정 — write-only 아님). ⚠️ **`env_json` 평문 at-rest**(자격증명 포함 가능, 이번 버전 암호화 미강제) — 파일 권한 + 백업 암호화 권장(구현 시).
- `Enable(name)`(resident): `desired='enabled'` → 컨테이너 생성(저장된 env 주입 + `volume_spec` 관리볼륨 마운트, 최신 `config_version` 라벨) → `state` enabled→running. 별도 critical 승격·consent 없음(§4).
- `Remove(name)`(critical): 행 삭제(deprovision — env·관리볼륨 영구 제거) → `state=cataloged` 복귀(카탈로그 재seed 시).
- **Redis `sys:extensions` 미러**: Supervisor가 `state` 전이마다 env 값 제외 스냅샷을 발행 + `event:sys:extensions_changed`(Gateway 대시보드 표시/WS).
