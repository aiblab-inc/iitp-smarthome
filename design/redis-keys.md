# Redis 키 계약 (단일 출처)

OmniHub의 모든 Redis 키/채널의 **단일 출처(single source of truth)**. 키 명명·구조·소비 규약을 여기서 정의한다. 코드/문서 간 키 불일치는 본 문서를 기준으로 정정한다.

> 상태: **계약 확정(문서)**. 실제 코드 키 마이그레이션은 별도 구현 단계(§14 E). 본 문서는 목표 상태를 정의한다.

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

- **TTL 의무 ⇔ eviction 후보**: `maxmemory-policy=volatile-lru`에서 TTL 있는 키만 축출 대상. state/audit/sys엔 TTL 금지(축출 불가 보장), cache/lock엔 TTL 필수. 수명·정리 메커니즘 전체는 **§12** 참조.

### 1.3 의미 도메인 어휘
```
코어:  home · device · automation · notify · request · tools
확장:  ext:{name}     (kma, indoor_air, parking, …)
인프라: sys            (registry/health/config/extensions)
```
- `context` 도메인은 **폐기**(§6). LLM 추론 의미값을 결정적 트리거로 정규화하는 경로는 채택하지 않는다.

### 1.4 SCAN 회피 — 두 가지 패턴
- **단일 Hash {id→blob}** — 엔티티 값이 단일 스칼라/JSON blob일 때. 열거는 `HKEYS`(SCAN 아님). 예: `sys:services`, `state:home:spaces`, `state:home:profiles`, `state:device:reg`, `state:device:cluster_meta`.
- **개별 키 + index Set** — 엔티티가 자체 다필드 Hash가 필요할 때. 열거는 `SMEMBERS index` → 파이프라인 `HGETALL`(SCAN 아님). 예: `state:device:attr:{node}:{ep}` + `state:device:attr:index`.
- **`SCAN MATCH` 금지.** writer(owner)가 index Set을 `SADD`/`SREM`으로 유지(원자적 MULTI/EXEC).

### 1.5 디스크립터 — 단일 로더 + 이중 출처
- **코어** 키 디스크립터(datatype/codec/target/merge) = **Agent 코드 계약**(`keys.py`, A).
- **확장** 키 디스크립터 = **manifest 발견**(B, `sys:services`의 `context_contributions`).
- 둘 다 동일 `load_descriptor`를 통과해 HomeContext에 적재. 처리는 통일, 출처만 다름. (§8)

### 1.6 키가 아닌 것 (제외)
- `omnihub:owner`, `omnihub:admin:critical` → **auth scope**(`X-User-Scopes`), aib-auth 도메인. `omnihub:` 문자열을 공유하나 Redis 키 아님.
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
| `state:home:household` | Hash {field→값} | RAW | `household`(dict) | REPLACE | Gateway | address/timezone (dot→Hash 필드, D19) |
| `event:home:profile_updated` | event | — | — | — | Gateway | → Agent self-heal |

- **삭제**: `omnihub:profiles`의 옛 개념어 `member_profiles`는 용어 정리(실 키 아님).
- **연기**: `presence` — A2 참조(§13).
- **폐기**: `user_role_updated` — §14.

---

## 3. 도메인 `device`

물리 기기. `reg`(배정, Gateway)와 `attr`(런타임, Matter)가 `HomeContext.devices[(node,ep)]`로 조인된다.

| 키 | kind/타입 | codec | HomeContext | merge | owner | index |
|---|---|---|---|---|---|---|
| `state:device:reg` | Hash {node:ep→{label,space_id}} | JSON_PER_FIELD | `devices` | UPSERT(필드별) | Gateway | — |
| `state:device:attr:{node}:{ep}` | Hash {`cl:{cl}:{attr}`·online·sleeping→val} | FIELD_HASH | `devices` | UPSERT(멤버별) | Matter | `state:device:attr:index` |
| `state:device:unassigned` | Hash {node→catalog} | JSON_PER_FIELD | `unassigned_devices`(dict {node→catalog}) | REPLACE | Matter | — |
| `state:device:cluster_meta` | Hash {cl→meta_json} | JSON_PER_FIELD | `cluster_meta` | REPLACE | Matter | — (HGET by cl) |
| `event:device:attribute_changed` | event | — | — | — | Matter | — |
| `event:device:catalog` | event | — | — | — | Matter | — |
| `event:device:node_removed` | event | — | — | — | Matter | — |
| `event:device:commissioning_result` | event | — | — | — | Matter | — |
| `event:device:unassigned_new` | event | — | — | — | Gateway* | *발행자 재확인 플래그 |

- **FIELD_HASH codec**: `cl:{cl}:{attr}` → `clusters[cl][attr]` 중첩, `online`/`sleeping` → flat 필드 분리.
- **cluster_meta**: cluster 타입별 공통 능력(cl_name·commands·writable의 type/min/max/enum). Matter가 matter.js 스키마에서 추출, 커미셔닝 시 lazy + 재시작 재발행, idempotent. 렌더·명령검증 양방향 공용. (A4)
- **attr index**: Matter가 커미셔닝 시 `SADD`, node_removed 시 `SREM`(원자적).
- **연기**: `state:device:struct:{node}:{ep}`(device_type/vendor) — 소비자 부재, A5(§13). cluster 목록은 attr의 `cl:` prefix로 암시됨.

---

## 4. 도메인 `automation`

결정적(LLM 없는) 액션 계층. rules·suggestions는 **SQLite**(`automation_rules`/`pending_suggestions`), Redis 아님.

| 키 | kind | 생산자 | 소비자 | 비고 |
|---|---|---|---|---|
| `event:automation:trigger_fired` | event | Scheduler | Agent | → SQLite rule 조회 |
| `event:automation:rules_updated` | event | Agent | Scheduler | 스케줄 리로드 |

- **state 없음.**
- **트리거 source enum**: `trigger_events.source`를 의미 도메인으로 정렬 — `matter`→`device`, `system`→`automation`(스케줄/타이머), `ext:{name}` 유지. **`agent`(LLM 의미 트리거)는 폐기**(context 도메인 포기, §6 — 생산자 없었음). 닫힌 값 공간 = `device | automation | ext:{name}`. SQLite `automation_rules.trigger_events` 데이터 마이그레이션 필요(§14).
- **폐기**: `suggestion_updated`(UI는 `GetPendingSuggestions` RPC 폴링) — §14.
- **이관**: fast_path → `request` 도메인(§5).
- **후속**: 3-클래스 액션 라우팅(`control`/`notify`/`reflect`) — SQLite `action_type` enum(§14).

---

## 5. 도메인 `request` (owner: Gateway)

Agent 요청(대화) 경로 설정. fast_path는 HomeContext 로더가 아니라 **FastPathParser**가 소비.

| 키 | kind/타입 | codec | 소비자 | owner | 비고 |
|---|---|---|---|---|---|
| `state:request:fast_path` | Hash {word→action} | RAW | FastPathParser | Gateway | 사용자 NL 오버라이드 (UI 저우선) |
| `event:request:fast_path_updated` | event | — | Agent(리로드) | Gateway | — |

- fast_path 기능은 정적 `fast_path_config.json` + HomeContext 라벨로 동작; Redis 키는 사용자 커스터마이즈 전용(휴면 가능).

---

## 6. 도메인 `context` — 폐기

LLM 추론 의미값(user_mood 등)을 **결정적 룰의 트리거로 정규화**하는 "가상 의미 센서" 개념. **채택하지 않음.**

- **포기 사유**: ① 생산자·소비자 0(코드 미존재), enum 속성 0 — 종이 설계였다. ② `event:context:context_changed`는 **state 백킹 없는 event 전용**이라, 안전 관련 액션을 구동하는 순간 §12 "유실 불가 신호 pub/sub 금지" 규칙과 **자기모순**. ③ 의미값을 채우는 지능은 LLM(능동 scan)에, 소비는 결정적 룰(①)에 있어 본 도메인은 둘을 잇는 **edge**일 뿐 독립 컴포넌트가 아니었다.
- **대체**: 의미 맥락 기반 행동은 LLM이 결정 시점에 직접 처리(대화 경로, 또는 후속 proactive scan은 `notify`로 직접 발행 — §14 defer).
- **수요 재발생 시**: 결정적 엔진이 의미 트리거를 *값싸게* 평가해야 하는 환원 불가 시나리오가 charter로 제출되면 그때 재도입(수요 기반).

---

## 7. 도메인 `notify` (owner: Agent → Messenger)

거주자 알림 전달(cross-service hand-off).

| 키 | kind | 생산자 | 소비자 | 페이로드 |
|---|---|---|---|---|
| `event:notify:dispatch` | event | Agent(notify 액션; 후속 proactive scan ③는 §14 defer) | Messenger | {target_user_id, message} |

- **state 없음**: dedup은 **인메모리**(`notify_dedup_cache`), `messenger_links`는 Messenger **자체 SQLite**.
- **2단 경계**: Agent가 audience→user_id(`state:home:profiles`), Messenger가 user_id→transport(자체 SQLite). 상호 비복제.

---

## 8. 도메인 `tools` (owner: external-tools)

D13 롱러닝 job 격리. 동기 프록시 경로는 Redis 발자국 0(순수 gRPC). 아래는 **D13 예약**.

| 키 | kind | 생산자 | 소비자 | 상태 |
|---|---|---|---|---|
| `event:tools:progress` | event | external-tools | Gateway→SPA | **예약(D13)** |
| `event:tools:job_completed` | event | external-tools | Agent + Gateway→SPA | **예약(D13)** — 파일 아티팩트 S2S 첨부 |
| `cache:tools:geocode` | cache | external-tools | external-tools | **조건부** — Redis인지 인프로세스인지 확인 |

- **state 없음**(job 미영속, late-join 한계 수용).
- 필요성 근거 = **D13 컴퓨트 격리**(동기-프록시 "이벤트 루프 격리" 주장은 코드상 무효). `job_completed`가 파일 첨부라 notify로 흡수 불가 → 독립 도메인 정합.

---

## 9. kind = `sys` (인프라)

`sys`는 kind이며 내부에 registry/health/config/extensions 하위 구조를 가진다. 코어·확장 **공용**.

| 키 | 타입 | 인덱스 | owner | 비고 |
|---|---|---|---|---|
| `sys:services` | Hash {name→manifest} | **HKEYS** | 각 서비스(코어=직접 / 확장=relay) | 자가등록, 동급, SCAN-free |
| `sys:health:{name}` | per-service liveness | = `sys:services` HKEYS 재사용 | 각 서비스(코어=직접 / 확장=relay) | self-heartbeat, 종료 시 DEL |
| `sys:extensions` | Hash {ext→{desired,actual,status}} | — | Gateway(DESIRED)/Supervisor(ACTUAL) | 배포 카탈로그, **확장 전용** |
| `sys:config:*` | — | — | — | **현재 비어 있음(예약)** (fast_path는 request로 이관) |
| `event:sys:service_manifest` | event | — | 각 서비스 | 등록 알림 |
| `event:sys:service_down` | event | — | 서비스/Supervisor | teardown |

- **`sys:services`(런타임 등록) vs `sys:extensions`(배포 desired/actual)**: 전자는 self-registration(실행 중에만, 동급), 후자는 운영자 의도+상태(정지·크래시 중에도 유지, 확장 전용). reconcile 루프의 desired↔actual 양면. 합칠 수 없음.

---

## 10. 도메인 `ext:{name}` (확장 격리)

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

## 11. 디스크립터 / 로더 (Agent `keys.py`)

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

## 12. 데이터 수명 / 정리 정책

`event`(pub/sub)는 발행 즉시 휘발(구독자 0명이면 소실, 재생 없음). 그 외 5 kind는 아래 3축으로 명시적 수명을 갖는다. **유실 불가 신호(사용자 알림·제어 명령)는 pub/sub 금지** — Streams 또는 state+재조회로 보장(§7, §14).

### 12.1 버림 3축
1. **TTL 자동 만료** (`SET … EX` / `EXPIRE`) — 시간 기반. cache·lock·sys:health.
2. **이벤트 기반 명시 삭제** (`DEL`/`SREM`, 원자 MULTI/EXEC) — 엔티티 소멸 트리거. state 전용.
3. **메모리 압박 LRU 축출** — 전역 `maxmemory-policy`. cache만 대상.

### 12.2 전역 설정 (확정)
- **`maxmemory-policy = volatile-lru`** — TTL 설정된 키만 축출 후보 → 권위 `state`·`audit`·`sys`는 절대 비축출 보장.
- 규약: `state`/`audit`/`sys` 키엔 **TTL 금지**, `cache`/`lock` 키엔 **TTL 필수**. (`sys:health`만 예외 — liveness 목적 TTL.)
- `maxmemory` 값은 운영 튜닝. 단일 세대 데이터량이 작아 압박은 드묾(state가 대부분이고 비축출이라 실효는 `noeviction`에 근접).
- **lock 주의**: lock의 TTL은 **lease**(작업 시간 상한)이지 축출 힌트가 아니다. volatile-lru가 *보유 중인* lock을 조기 축출하면 상호배제가 깨질 수 있으나, 압박이 드물고 lock kind 미사용이라 **저확률 위험으로 수용**.

### 12.3 kind별 정리 메커니즘
| kind | 정리 방법 | 트리거/값 | owner | 현재 코드 |
|---|---|---|---|---|
| `state`(엔티티 소멸) | DEL + SREM(원자) | node_removed→`attr:{node}:{ep}`+index SREM, unassign→`reg`/`unassigned` 필드 HDEL | Matter/Gateway | **미구현(E)** — node_removed는 event 발행만 |
| `cache` | TTL + LRU | 도메인별 TTL(예: kma raw 짧게) | 생산자 | 활성 키 0 |
| `lock` | TTL lease | 작업 시간 상한(짧게) | 획득자 | kind 미사용 |
| `audit` | 상한(Stream MAXLEN/trim) | append 시 cap | 시스템 | kind 미사용 |
| `sys:health:{name}` | TTL 15s + 종료 DEL | heartbeat 5s×3 | 각 서비스 | **구현됨** (`HEALTH_TTL=15`, matter `SET … EX 15`) |
| `sys:services` | 종료 HDEL + 크래시 reconcile | health 만료→Supervisor HDEL | 서비스/Supervisor | graceful HDEL만; 크래시 GC **미구현(E)** |

### 12.4 크래시 시 정리(GC)
- **정상 종료**: `event:sys:service_down` 발행 + `sys:services` HDEL + `sys:health` DEL (matter `index.js:618-621`).
- **크래시**: `sys:health:{name}`는 TTL 15s로 자동 만료(liveness 정확). 단 `sys:services` manifest는 잔존 → **Supervisor reconcile**가 `sys:health` 부재 감지 시 해당 `sys:services` 엔트리 HDEL. §9의 desired↔actual 루프에 통합. (E)
- 멤버 단위 `state`(attr 등)는 크래시로 정리하지 않음 — last-known-value 의미(`online` 플래그·health가 신선도 신호). 복구 시 생산자가 덮어씀.

### 12.5 health TTL 규약 (확정·구현됨)
- `HEALTH_TTL = 15s`, `HEALTH_INTERVAL = 5s` (3회 누락=사망). 상수 Python `core.py:79-80`/Node `index.js:134-135`; 실제 쓰기 Python `main.py:1150`(`set(…, ex=HEALTH_TTL)`)/Node `index.js:139`(`SET … EX 15`).
- 멀티 리더 liveness: 소비자는 키 존재=생존으로 판정(별도 조율 불요).

---

## 13. 예약/연기 (consumer 등장 시 활성화)

| 항목 | 키(예정) | 대기 조건 |
|---|---|---|
| presence(사용자별) | `state:home:presence:{user_id}`(+index) | 신원 신호원(지오펜스/BLE/출입) (A2) |
| device struct | `state:device:struct:{node}:{ep}` | 진단/device_type 소비자 (A5) |
| tools D13 이벤트 | `event:tools:progress`·`job_completed` | D13 구현 |
| tools geocode | `cache:tools:geocode` | Redis 저장 확인 |
| `lock` kind | `lock:*` | reconcile/스케줄/커미셔닝 동시성 필요 시 |
| `audit` kind | `audit:*` | 확장 코드·LLM 제어 감사(시스템 소유) |

- 공간 점유 = device occupancy 센서 파생(키 없음). 세대 점유는 수요 발생 시 재검토. → presence 전용 키 현재 0개.

---

## 14. 후속 작업 (본 계약 밖)

**능동성 — 결정 요약 (architect 적대적 검토 결과, 별도 설계 문서 신설 안 함)**
- "reflection 4-구성"은 과잉통합으로 **해체**. 구성별 처리:
  - **① 결정적 핫루프** = 기존 `AutomationEngine`(구현됨). 신규 아님.
  - **② context 지각(가상 의미 센서)** = **완전 포기**(§6). 자기모순·edge·종이설계.
  - **③ proactive scan** = **defer(charter 게이트)**. 환원 불가 시나리오가 charter로 제출되기 전까지 구현 안 함. 살릴 경우 "control 금지·`notify` 1건만·payload dedup"의 **최소 안전 모드**로 **`svc-agent.md` 확장**(별도 문서 아님). ③의 가치 영역(실시간·의미적 신규)이 gemma4 불신뢰 영역과 겹침이 핵심 리스크.
  - **④ suggestion** = 기존 예측자동화(`automation-predictive.md`, `AnalysisGraph`+`_detect_device_patterns`, 매일 03:30). 신규 아님.
- 공유 액션 실행기(토큰→control_device): fast_path/automation/llm 공용 코드.
- device 렌더러 레지스트리(코드, cluster 단위): cluster_meta 표시 오버레이는 미채택.

**정리/정합 픽스**
- `user_role_updated` 폐기(채널 + `messenger_links.role`, Messenger scope 게이팅).
- `suggestion_updated` 폐기.
- `member_profiles` → `profiles` 용어 통일.
- HomeContext list→dict 정규화(spaces/unassigned).
- tool-call 상한 불일치(`svc-agent.md:198`=5 vs `DESIGN.md:859`=2).
- `svc-ext-tools.md §1` 근거 재정렬(D13) + 과설계 트리밍(call_webhook/SSRF/driver추상화/per-adapter ratelimit).
- **`automation-predictive.md` stale 정정**: 채널(`agent:notification`→`event:notify:dispatch`), push(§5(A) WebSocket→RPC 폴링) — 반영 완료. `rules_updated`는 **폐기 아님(유효)** — 도메인명만 `event:automation:rules_updated`로 정렬(반영 완료). cadence·트리거 소유자는 **문서 정본 확정**(주간 일요일 23:00/Scheduler cron) — 코드가 이탈하여 E로 정렬.
- **`automation-engine.md` 정정**: 구 채널(`:201`), `member_profiles`→`profiles`, 미구현 ② 의사코드(`handle_agent_semantic_event`/`last_semantic_states` `:134,147-154`) **삭제**(context 포기).
- "능동형"·"가상 센서" 용어 정리(`features.md:10,39` 등).

**코드 스트래글러 (구현 단계 E)**
- **node_removed 시 state 정리** — Matter `RemoveNode`가 event 발행만 함(`index.js:509-528`). `attr:{node}:{ep}` DEL + `attr:index` SREM(원자) 추가 필요(§12.3).
- **크래시 GC** — Supervisor reconcile이 `sys:health:{name}` 만료 감지 시 `sys:services` 잔존 엔트리 HDEL(§12.4).
- **`maxmemory-policy=volatile-lru`** — Redis 배포 설정(compose/conf)에 반영(§12.2).
- **`HomeContext.snapshot()` race** — `automation_graph`가 라이브 변경 중인 `self.home.devices` dict를 직접 읽어 프롬프트 생성(`core.py:856`). 설계상 "읽기 전용 격리 스냅샷"(`automation-engine.md:215`)은 실제 코드에 부재(`core.py:434`엔 `get_prompt_context()`만). 단일 LLM 패스 도중 상태 변경 가능 → `get_prompt_context()` 전 deepcopy 또는 `snapshot()` 도입. reflection과 무관한 현존 결함.
- `extensions/kma/main.py` — D20 relay + 키 rename(`omnihub:kma:current` → `state:ext:kma:current`).
- `services/agent/main.py` — manifest `events[]` string→object.
- **예측분석 주기/소유자 정렬** — 코드(`main.py:983` 매일 03:30 Agent asyncio)를 설계 정본(주간 일요일 23:00 Scheduler cron, `automation-predictive.md §7`)으로 변경.
- **트리거 source enum 마이그레이션** — SQLite `automation_rules.trigger_events`의 `source` 값 `matter`→`device`, `system`→`automation` (`ext:{name}` 유지). **`agent`는 폐기**(context 포기 — 생산자 없었으니 데이터도 사실상 없음, 존재 시 해당 룰 검토). 기존 룰 데이터 변환.
- 전체 키 마이그레이션 — 신 계약으로 전 서비스 rename.
