# Redis 키 계약 (단일 출처)

OmniHub의 모든 Redis 키/채널의 **단일 출처(single source of truth)**. 키 명명·구조·소비 규약을 여기서 정의한다. 코드/문서 간 키 불일치는 본 문서를 기준으로 정정한다.

> 본 문서는 목표 상태(계약)를 정의한다.

---

## 1. 문법과 원칙

### 1.1 키 문법
```
omnihub:{kind}:{domain}:{detail}
```
- **kind** — 운영 정책(영속·eviction·접근)으로 가르는 최상위 6종.
- **domain** — **의미 도메인**(무엇에 관한 것). 생산자 서비스명이 아니다.
- **owner** — 누가 쓰는지는 **키에 넣지 않고 계약 표의 열**로 관리.

### 1.2 6-kind (운영 정책 기준)
| kind | 잃으면 | TTL | eviction | 영속 | 용도 |
|---|---|---|---|---|---|
| `state` | 데이터 손실 | **금지** | 금지 | 필요 | 권위 있는 현재값 |
| `event` | 그 순간만 | 해당없음 | 해당없음(pub/sub) | 불필요 | 신호 전파 |
| `cache` | 재생성 가능 | **필수** | 허용(LRU) | 불필요 | 재계산 가능 파생 |
| `lock` | 일시 정지 | **필수(lease)** | 단기 TTL | 불필요 | 조정/리스 |
| `audit` | 추적 불가 | 금지(상한만) | 금지 | 강하게 필요 | append-only 감사 |
| `sys` | 운영 불능 | health만 | 금지 | 일부 | 인프라(registry/health/config) |

- **TTL 의무 ⇔ eviction 후보**: `maxmemory-policy=volatile-lru`에서 TTL 있는 키만 축출 대상. state/audit/sys엔 TTL 금지(축출 불가 보장), cache/lock엔 TTL 필수. 수명·정리 메커니즘 전체는 **§11** 참조.

### 1.3 의미 도메인 어휘
```
코어:  home · device · automation · notify · request · tools
확장:  ext:{name}     (kma, indoor_air, parking, …)
인프라: sys            (registry/health/config/extensions)
```

### 1.4 SCAN 회피 — 두 가지 패턴
- **단일 Hash {id→blob}** — 엔티티 값이 단일 스칼라/JSON blob일 때. 열거는 `HKEYS`(SCAN 아님). 예: `sys:services`, `state:home:spaces`, `state:home:profiles`, `state:device:reg`, `state:device:cluster_meta`.
- **개별 키 + index Set** — 엔티티가 자체 다필드 Hash가 필요할 때. 열거는 `SMEMBERS index` → 파이프라인 `HGETALL`(SCAN 아님). 예: `state:device:attr:{node}:{ep}` + `state:device:attr:index`.
- **`SCAN MATCH` 금지.** writer(owner)가 index Set을 `SADD`/`SREM`으로 유지(원자적 MULTI/EXEC).

### 1.5 디스크립터 — 단일 로더 + 이중 출처
- **코어** 키 디스크립터(datatype/codec/target/merge) = **Agent 코드 계약**(`keys.py`, A).
- **확장** 키 디스크립터 = **manifest 발견**(B, `sys:services`의 `context_contributions`).
- 둘 다 동일 `load_descriptor`를 통과해 HomeContext에 적재. 처리는 통일, 출처만 다름. (§10)

### 1.6 키가 아닌 것 (제외)
- `omnihub:resident`, `omnihub:critical` → **auth scope**(`X-User-Scopes`), aib-auth 도메인. `omnihub:` 문자열을 공유하나 Redis 키 아님.
- `omnihub:omnihub` → Unix user:group(소켓 권한). 키 아님.

### 1.7 확장 격리
- 확장은 **`ext:{자기이름}:*`만** 쓰기 가능. **relay가 인증 토큰의 `service_name` 클레임에서 prefix를 도출**(확장이 이름 위조 불가). 코어 도메인·타 확장 네임스페이스 쓰기 차단.

---

## 2. 도메인 `home` (owner: Gateway)

거주자/홈 모델. Gateway가 user-config로 쓴다.

| 키 | kind/타입 | codec | HomeContext | merge | owner | 비고 |
|---|---|---|---|---|---|---|
| `state:home:spaces` | Hash {space_id→name} | RAW | `spaces`(dict) | REPLACE | Gateway | — |
| `state:home:profiles` | Hash {user_id→JSON} | JSON_PER_FIELD | `user_profiles`(dict) | REPLACE | Gateway | **aib-auth 미러** |
| `state:home:messenger_routing` | Hash {user_id→JSON} | JSON_PER_FIELD | — | REPLACE | Gateway | **메신저 라우팅 투영**(D23-4 N1) — `profileData`에서 **민감정보 제외** 투영: `{accounts:{telegram,discord,...}, quiet_start, quiet_end}`. Messenger가 역색인(provider,external_id→user_id)·아웃바운드·quiet 집행에 소비. `profile_updated` 시 갱신 |
| `state:home:messenger_active` | Hash {user_id→JSON} | JSON_PER_FIELD | — | REPLACE | Messenger | **last-active 채널**(D23-4 N1·N3) — `{channel, ts}`. Messenger가 인바운드 수신 시 갱신. normal 알림을 최근 대화 채널로 라우팅(critical=전 채널) |
| `state:home:household` | Hash {field→값} | RAW | `household`(dict) | REPLACE | Gateway | address/timezone (dot→Hash 필드, D19) |
| `state:home:presence` | Hash {user_id→JSON} | JSON_PER_FIELD | `presence`(dict) | REPLACE | Gateway | **추정 재실** `{present, last_seen}` — 모바일 앱이 홈 지오펜스(home zone) enter/exit로 판정해 보고(`present`, 기기 presence 토큰), Gateway 단일 writer(D21-7·D23-2 G2). last-known-value(**TTL 없음** — §11.2 준수, Gateway 자체 만료 backstop 기본 30분). 보안성 판단(빈집 전제 개방 등) 사용 금지 |
| `event:home:profile_updated` | event | — | — | — | Gateway | → Agent self-heal |
| `event:home:presence_updated` | event | — | — | — | Gateway | 재실/외출 **전환 시에만** 발행 → Agent `presence` 캐시 갱신 + 트리거(`source:"home"`) 평가 |
| `event:home:household_updated` | event | — | — | — | Gateway | `PUT /api/household`(주소·타임존 변경) 시 발행(D23-3 S2) → **scheduler**가 타임존 재로드·타이머 Location 재초기화, **weather**가 주소 재도출(§952). 변경 시에만 |

---

## 3. 도메인 `device`

물리 기기. `reg`(배정, Gateway)와 `attr`(런타임, Matter)가 `HomeContext.devices[(node,ep)]`로 조인된다.

| 키 | kind/타입 | codec | HomeContext | merge | owner | index |
|---|---|---|---|---|---|---|
| `state:device:reg` | Hash {node:ep→{label,space_id}} | JSON_PER_FIELD | `devices` | UPSERT(필드별) | Gateway | — |
| `state:device:attr:{node}:{ep}` | Hash {`cl:{cl}:{attr}`·availability→val} | FIELD_HASH | `devices` | UPSERT(멤버별) | Matter | `state:device:attr:index` |
| `state:device:unassigned` | Hash {node→catalog} | JSON_PER_FIELD | `unassigned_devices`(dict {node→catalog}) | REPLACE | Matter | — |
| `state:device:cluster_meta` | Hash {cl→meta_json} | JSON_PER_FIELD | `cluster_meta` | REPLACE | Matter | — (HGET by cl) |
| `state:device:guest_credential` | Hash {key→{node,ep,user_index,guest_name,end_ts}} | JSON_PER_FIELD | — | UPSERT/HDEL | Matter | 게스트 시간한정 출입(D23-1 M7). **PIN 평문 제외**. 회수·UI·만료 sweep 출처(svc-matter DM5.3) |
| `event:device:attribute_changed` | event | — | — | — | Matter | — |
| `event:device:availability` | event | — | — | — | Matter | 가용상태 정규화 3-상태(D23-1 M4: `online`/`offline`/`sleeping`) → Agent(HomeContext 격리·offline 차단/sleeping 큐 허용). `state:device:attr`의 `availability` 필드와 동시 갱신 |
| `event:device:matter_event` | event | — | — | — | Matter | Matter 프로토콜 Event 전량 패스스루(D23-1 M2) → Agent(`evt:` 트리거·DuckDB 적재). 상태 키 갱신 없음(PUBLISH only) |
| `event:device:queued_result` | event | — | — | — | Matter | ICD 큐잉 **실패만** 발행(D23-1 M3: EXPIRED·DELIVERY_FAILED) → Agent(rule=이력 보정+결과 통지 / user=notify household) |
| `event:device:catalog` | event | — | — | — | Matter | — |
| `event:device:node_removed` | event | — | — | — | Matter | — |
| `event:device:commissioning_result` | event | — | — | — | Matter | — |

- **FIELD_HASH codec**: `cl:{cl}:{attr}` → `clusters[cl][attr]` 중첩, `availability`(3-상태 `online`/`offline`/`sleeping`) → flat 필드 분리(D23-1 M4 — 기존 online·sleeping 2-불리언 통합).
- **cluster_meta**: cluster 타입별 공통 능력(cl_name·commands·writable의 type/min/max/enum). Matter가 matter.js 스키마에서 추출, 커미셔닝 시 lazy + 재시작 재발행, idempotent. 렌더·명령검증 양방향 공용.
- **attr index**: Matter가 커미셔닝 시 `SADD`, node_removed 시 `SREM`(원자적).

---

## 4. 도메인 `automation`

결정적(LLM 없는) 액션 계층. rules·suggestions는 **SQLite**(`automation_rules`/`pending_suggestions`), Redis 아님.

| 키 | kind | 생산자 | 소비자 | 비고 |
|---|---|---|---|---|
| `event:automation:trigger_fired` | event | Scheduler | Agent | → SQLite rule 조회 |
| `event:automation:rules_updated` | event | Agent | Scheduler | 스케줄 리로드 |

- **state 없음.**
- **트리거 source enum**: `trigger_events.source`는 폐쇄형(`comparison EQUAL` 매칭) — `device | automation | home | ext:{name}`. (`automation`=스케줄/타이머, `home`=presence 등 Gateway 발행 홈 상태 — D21-7)
- rules·suggestions의 사용자 노출은 `GetPendingSuggestions` RPC 폴링(실시간 push 없음).

---

## 5. 도메인 `request` (owner: Gateway)

Agent 요청(대화) 경로 설정. fast_path는 HomeContext 로더가 아니라 **FastPathParser**가 소비.

| 키 | kind/타입 | codec | 소비자 | owner | 비고 |
|---|---|---|---|---|---|
| `state:request:fast_path` | Hash {word→action} | RAW | FastPathParser | Gateway | 사용자 NL 오버라이드 (UI 저우선) |
| `event:request:fast_path_updated` | event | — | Agent(리로드) | Gateway | — |

- fast_path 기능은 정적 `fast_path_config.json` + HomeContext 라벨로 동작; Redis 키는 사용자 커스터마이즈 전용(휴면 가능).

---

## 6. 도메인 `notify` (owner: Agent → Messenger)

거주자 알림 전달(cross-service hand-off).

| 키 | kind | 생산자 | 소비자 | 페이로드 |
|---|---|---|---|---|
| `event:notify:dispatch` | event | Agent(notify 액션·direct_control 결과 통지·`send_notification` 도구) | Messenger | {target_user_id, message, severity} |

- **severity**: `normal | critical` 폐쇄형 — Messenger 라우팅 등급(normal=재실 보류·quiet hours 존중 / critical=전 채널 강제, `integration-messengers.md §6.2`).
- **state 없음**: dedup은 **인메모리**(`notify_dedup_cache`). Messenger는 무상태 — 신원 바인딩은 `state:home:messenger_routing` 투영(Gateway 미러, D23-4 N1), 자체 SQLite 없음.
- **2단 경계**: Agent가 audience→user_id(`state:home:profiles`), Messenger가 user_id→transport(`state:home:messenger_routing` 투영 — D23-4 N1, 자체 SQLite `messenger_links` 폐기). 채널 선택은 `state:home:messenger_active` last-active 기반(normal=최근채널/critical=전채널, N3).

---

## 7. 도메인 `tools` (owner: external-tools)

현재 Redis 키 없음 — 도구 호출은 동기 gRPC 프록시(Redis 발자국 0).

---

## 8. kind = `sys` (인프라)

`sys`는 kind이며 내부에 registry/health/config/extensions 하위 구조를 가진다. 코어·확장 **공용**.

| 키 | 타입 | 인덱스 | owner | 비고 |
|---|---|---|---|---|
| `sys:services` | Hash {name→manifest} | **HKEYS** | 각 서비스 단일 writer(코어=직접 / 확장 Tier-1=relay / Tier-2=Supervisor) | 자가등록, 동급, SCAN-free |
| `sys:health:{name}` | per-service liveness | = `sys:services` HKEYS 재사용 | 각 서비스(코어=직접 / 확장=relay) | self-heartbeat, 종료 시 DEL |
| `sys:extensions` | Hash {ext→{desired,actual,status}} | — | Gateway(DESIRED)/Supervisor(ACTUAL) | 배포 카탈로그, **확장 전용** |
| `event:sys:service_manifest` | event | — | 각 서비스 | 등록 알림 |
| `event:sys:service_down` | event | — | 서비스/Supervisor | teardown |

- **`sys:services`(런타임 등록) vs `sys:extensions`(배포 desired/actual)**: 전자는 self-registration(실행 중에만, 동급), 후자는 운영자 의도+상태(정지·크래시 중에도 유지, 확장 전용). reconcile 루프의 desired↔actual 양면. 합칠 수 없음.

---

## 9. 도메인 `ext:{name}` (확장 격리)

고정 키 목록이 아니라 **패턴**. 각 확장이 manifest로 자기 키를 선언, relay가 격리.

```
omnihub:{kind}:ext:{name}:{detail}     kind ∈ {state, event, cache}
```

| 항목 | 규약 |
|---|---|
| 키 정의 | manifest `context_contributions`(redis_cache_key/slot/dtype/codec/index) 자가선언(B) |
| 쓰기 | **relay 강제**, prefix = 인증 `service_name` 도출 |
| 발견 | Agent가 manifest로 `KeyDesc` 파생 → `HomeContext.extensions.{name}` |
| 제외 kind | `lock`(relay 직렬화), `audit`(시스템 소유 — 비신뢰 확장이 자기 감사 못 씀) |
| fan-out | 패밀리면 index Set 동반(manifest 선언), 코어 device:attr와 동일 패턴 |

**예시 (kma)**:
```
state:ext:kma:current        Hash    (slot=current)
state:ext:kma:forecast       Hash    (slot=forecast)
event:ext:kma:current_updated
event:ext:kma:forecast_updated
cache:ext:kma:raw            (조건부)
```

---

## 10. 디스크립터 / 로더 (Agent `keys.py`)

```python
@dataclass(frozen=True)
class KeyDesc:
    key: str; dtype: DType; codec: Codec; target: str; merge: Merge; owner: str
    family: bool = False; index: str | None = None; required: bool = True

# codec: RAW | JSON_PER_FIELD | FIELD_HASH
# merge: REPLACE | UPSERT | APPEND   (UPSERT = 엔티티별 병합: hash 필드별 or index 멤버별)
```

- `load_descriptor`: family면 `SMEMBERS index`+파이프라인 `MGET`(SCAN 없음, nil이면 lazy SREM), 단건이면 datatype별 읽기 → codec → `_apply` 병합.
- `self_heal`: 코어 `CORE_KEYS`(A) 순회 + 확장 `HKEYS sys:services → HGET {ext} → manifest.context_contributions`(B) → 동일 `load_descriptor`.
- HomeContext 섹션은 **전부 dict 정규화**(list는 프롬프트 직렬화 시점에만).

---

## 11. 데이터 수명 / 정리 정책

`event`(pub/sub)는 발행 즉시 휘발(구독자 0명이면 소실, 재생 없음). 그 외 5 kind는 아래 3축으로 명시적 수명을 갖는다. **유실 불가 신호(사용자 알림·제어 명령)는 pub/sub 금지** — Streams 또는 state+재조회로 보장(§6).

### 11.1 버림 3축
1. **TTL 자동 만료** (`SET … EX` / `EXPIRE`) — 시간 기반. cache·lock·sys:health.
2. **이벤트 기반 명시 삭제** (`DEL`/`SREM`, 원자 MULTI/EXEC) — 엔티티 소멸 트리거. state 전용.
3. **메모리 압박 LRU 축출** — 전역 `maxmemory-policy`. cache만 대상.

### 11.2 전역 설정 (확정)
- **`maxmemory-policy = volatile-lru`** — TTL 설정된 키만 축출 후보 → 권위 `state`·`audit`·`sys`는 절대 비축출 보장.
- 규약: `state`/`audit`/`sys` 키엔 **TTL 금지**, `cache`/`lock` 키엔 **TTL 필수**. (`sys:health`만 예외 — liveness 목적 TTL.)
- `maxmemory` 값은 운영 튜닝. 단일 세대 데이터량이 작아 압박은 드묾(state가 대부분이고 비축출이라 실효는 `noeviction`에 근접).
- **lock 주의**: lock의 TTL은 **lease**(작업 시간 상한)이지 축출 힌트가 아니다. volatile-lru가 *보유 중인* lock을 조기 축출하면 상호배제가 깨질 수 있으나, 압박이 드물고 lock kind 미사용이라 **저확률 위험으로 수용**.

### 11.3 kind별 정리 메커니즘
| kind | 정리 방법 | 트리거/값 | owner |
|---|---|---|---|
| `state`(엔티티 소멸) | DEL + SREM(원자) | node_removed→ Matter:`attr:{node}:{ep}`+index SREM·`unassigned[node]` HDEL / Gateway:`reg` `node:*` HDEL(node_removed 구독) / Agent:HomeContext(DuckDB 이력은 **보존**). unassign→`reg` 필드 HDEL | 각 소유자 |
| `cache` | TTL + LRU | 도메인별 TTL(예: kma raw 짧게) | 생산자 |
| `lock` | TTL lease | 작업 시간 상한(짧게) | 획득자 |
| `audit` | 상한(Stream MAXLEN/trim) | append 시 cap | 시스템 |
| `sys:health:{name}` | TTL 15s + 종료 DEL | heartbeat 5s×3 | 각 서비스 |
| `sys:services` | 종료 HDEL + 크래시 reconcile | health 만료→Supervisor HDEL | 서비스/Supervisor |

### 11.4 크래시 시 정리(GC)
- **정상 종료**: `event:sys:service_down` 발행 + `sys:services` HDEL + `sys:health` DEL (matter `index.js:618-621`).
- **크래시**: `sys:health:{name}`는 TTL 15s로 자동 만료(liveness 정확). 단 `sys:services` manifest는 잔존 → **Supervisor reconcile**가 `sys:health` 부재 감지 시 해당 `sys:services` 엔트리 HDEL. §8의 desired↔actual 루프에 통합.
- 멤버 단위 `state`(attr 등)는 크래시로 정리하지 않음 — last-known-value 의미(`availability` 필드·health가 신선도 신호). 복구 시 생산자가 덮어씀.

### 11.5 health TTL 규약 (확정·구현됨)
- `HEALTH_TTL = 15s`, `HEALTH_INTERVAL = 5s` (3회 누락=사망). 상수 Python `core.py:79-80`/Node `index.js:134-135`; 실제 쓰기 Python `main.py:1150`(`set(…, ex=HEALTH_TTL)`)/Node `index.js:139`(`SET … EX 15`).
- 멀티 리더 liveness: 소비자는 키 존재=생존으로 판정(별도 조율 불요).
