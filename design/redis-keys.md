# Redis 키 계약 (단일 출처)

OmniHub의 모든 Redis 키/채널의 **단일 출처(single source of truth)**. 키 명명·구조·소비 규약을 여기서 정의한다. 코드/문서 간 키 불일치는 본 문서를 기준으로 정정한다.

> 본 문서는 목표 상태(계약)를 정의한다.

---

## 1. 문법과 원칙

### 1.1 키 문법
```
omnihub:{kind}:{domain}:{detail}
```
- **kind** — 운영 정책(영속·eviction·접근)으로 가르는 최상위 7종.
- **domain** — **의미 도메인**(무엇에 관한 것). 생산자 서비스명이 아니다.
- **owner** — 누가 쓰는지는 **키에 넣지 않고 계약 표의 열**로 관리.

### 1.2 7-kind (운영 정책 기준)
| kind | 잃으면 | TTL | eviction | 영속 | 용도 |
|---|---|---|---|---|---|
| `state` | 데이터 손실 | **금지** | 금지 | 필요 | 권위 있는 현재값 |
| `event` | 그 순간만 | 해당없음 | 해당없음(pub/sub) | 불필요 | 신호 전파 |
| `stream` | 그 순간만은 아님 | 금지(상한 trim만) | 금지 | 일부(생존 전제) | at-least-once durable hand-off (consumer group) |
| `cache` | 재생성 가능 | **필수** | 허용(LRU) | 불필요 | 재계산 가능 파생 |
| `lock` | 일시 정지 | **필수(lease)** | 단기 TTL | 불필요 | 조정/리스 |
| `audit` | 추적 불가 | 금지(상한만) | 금지 | 강하게 필요 | append-only 감사 |
| `sys` | 운영 불능 | health만 | 금지 | 일부 | 인프라(registry/health/config) |

- **`stream`(실사용 중)**: 유일 구체 사용처는 `stream:notify:dispatch`(critical 알림, §6) — Agent `core.py:1056` `XADD`(`maxlen=1000`, approximate) / Messenger·Gateway가 provider별 consumer group으로 소비. 본문 §6·§11.3에 상세. **TTL 금지**(축출 불가) + `MAXLEN ~` trim 상한으로 수명 관리, 내구성 경계는 "Redis 생존 전제"(§6 N5·X1).

- **TTL 의무 ⇔ eviction 후보**: `maxmemory-policy=volatile-lru`에서 TTL 있는 키만 축출 대상. state/audit/sys엔 TTL 금지(축출 불가 보장), cache/lock엔 TTL 필수. 수명·정리 메커니즘 전체는 **§11** 참조.
- **"영속" 열의 의미 = 정본 위치, Redis durability 아님 (D23-6 X1)**: 제어망 Redis는 **의도적으로 비영속**(AOF/RDB 미설정 — `DESIGN.md` X1). 따라서 "영속" 열은 *축출 금지(LRU 비대상) + **정본(authoritative copy)이 어딘가에 존재**함*을 뜻하지, *Redis가 재시작을 넘겨 보존함*을 뜻하지 않는다. 세 개념을 분리:
  - **eviction**: `volatile-lru` — TTL 키만 축출(state/audit/sys 비대상).
  - **정본 위치**: `state`=SQLite/DuckDB(소유 서비스), `audit`=**DB sink**(아래), `cache`=재계산 가능, `event`=정본 없음(그 순간만), `sys:health`=heartbeat 재생.
  - **Redis 재시작 durability**: **없음**(전 키). Redis 유실 시 `state`·`cache`는 정본서 재구축(`§11`·X2), 정본 없는 것(critical 알림 Stream)은 N5의 한정된 범위로만 보장.
- **`audit` 정본 = DB sink (X1)**: `audit` kind는 "강하게 필요 영속"이지만 그 영속은 **Redis가 아니라 DB가 보유**한다. 현재 유일 구체 사용처는 N5 dead-letter(전달 불가 critical 기록) → **Agent SQLite에 durable 기록**(Redis "audit Stream" 의존 아님). Redis는 기껏해야 일시 버퍼.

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
| `state:home:messenger_routing` | Hash {user_id→JSON} | JSON_PER_FIELD | — | REPLACE | Gateway | **메신저 라우팅 투영**(D23-4 N1) — `profileData`에서 **민감정보 제외** 투영: `{accounts:{telegram,discord}, quiet_start, quiet_end}`. ⚠️ 소스 profileData 는 **평탄 키** `account_telegram`·`account_discord`(2026-06-29 평탄화)이고 Gateway 가 투영 시 nested `accounts` 로 **조립**(투영 형태 불변, auth.md §2.3). Messenger가 역색인(provider,external_id→user_id)·아웃바운드·quiet 집행에 소비. `profile_updated` 시 갱신 |
| `state:home:messenger_active` | Hash {user_id→JSON} | JSON_PER_FIELD | — | REPLACE | Messenger | **last-active 채널**(D23-4 N1·N3) — `{channel, ts}`. Messenger가 인바운드 수신 시 갱신. normal 알림을 최근 대화 채널로 라우팅(critical=전 채널) |
| `state:home:household` | Hash {field→값} | RAW | `household`(dict) | REPLACE | Gateway | address/timezone (dot→Hash 필드, D19) |
| `state:home:presence` | Hash {user_id→JSON} | JSON_PER_FIELD | `presence`(dict) | REPLACE | Gateway | **추정 재실(지오펜스 물리)** `{present, last_seen}` — 모바일 앱이 홈 지오펜스(home zone) enter/exit로 판정해 보고(`present`, 기기 presence 토큰), Gateway 단일 writer(D21-7·D23-2 G2). last-known-value(**TTL 없음** — §11.2 준수, Gateway 자체 만료 backstop 기본 30분). 보안성 판단(빈집 전제 개방 등) 사용 금지. **WS-active(아래 `ws_active`)와 별개 개념** |
| `state:home:ws_active:{user_id}` | 개별 키(String JSON) | RAW | — | REPLACE | Gateway | **WS-active(대시보드 응시, D23-4 N6)** `{since}` — 사용자가 ≥1개 인증 WS 연결을 보유 중이면 존재(키 존재⟺active). **짧은 TTL ~30s**, Gateway가 연결 유지 중 갱신(refcount: 첫 연결 SET·마지막 종료 DEL). **liveness-tied라 TTL이 정합**(presence와 다름 — 크래시 시 TTL 만료로 자동 inactive). Messenger가 normal 보류 판정에 `EXISTS` 읽기(§6.2). 지오펜스 `presence`와 무관 |
| `event:home:profile_updated` | event | — | — | — | Gateway | → Agent self-heal |
| `event:home:presence_updated` | event | — | — | — | Gateway | (지오펜스) 재실/외출 **전환 시에만** 발행 → Agent `presence` 캐시 갱신 + 트리거(`source:"home"`) 평가 |
| `event:home:ws_active_changed` | event | — | — | — | Gateway | WS-active **전환 시에만** 발행 `{user_id, active}`(D23-4 N6) → **Messenger**가 active→inactive 수신 시 보류 normal flush(§6.2). 트리거 source 아님(알림 라우팅 전용) |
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
| `state:device:commission:{commission_id}` | String(JSON) `{status,node_id?,reason?}` | JSON | — | REPLACE | Matter | 커미셔닝 진행 상태(2026-07-28, svc-matter DM2 §1-1). `status ∈ {pending, ready, failed}` · **TTL 10분** · pending 기록은 gRPC ACK **이전**(폴링 404 레이스 차단) · Gateway 는 `GET /api/devices/commission/{id}` 로 **읽기만** · 단일 in-flight(409) 판정 근거 |
| `event:device:attribute_changed` | event | — | — | — | Matter | — |
| `event:device:availability` | event | — | — | — | Matter | 가용상태 정규화 3-상태(D23-1 M4: `online`/`offline`/`sleeping`) → Agent(HomeContext 격리·offline 차단/sleeping 큐 허용). `state:device:attr`의 `availability` 필드와 동시 갱신 |
| `event:device:matter_event` | event | — | — | — | Matter | Matter 프로토콜 Event 전량 패스스루(D23-1 M2) → Agent(`evt:` 트리거·DuckDB 적재). 상태 키 갱신 없음(PUBLISH only) |
| `event:device:queued_result` | event | — | — | — | Matter | ICD 큐잉 **실패만** 발행(D23-1 M3: EXPIRED·DELIVERY_FAILED) → Agent(rule=이력 보정+결과 통지 / user=notify household) |
| `event:device:catalog` | event | — | — | — | Matter | — |
| `event:device:node_removed` | event | — | — | — | Matter | — |
| `event:device:commissioning_result` | event | — | — | — | Matter | — |

- **FIELD_HASH codec**: `cl:{cl}:{attr}` → `clusters[cl][attr]` 중첩, `availability`(3-상태 `online`/`offline`/`sleeping`) → flat 필드 분리(D23-1 M4 — 기존 online·sleeping 2-불리언 통합).
- **cluster_meta**: cluster 타입별 공통 능력(cl_name·commands·writable의 type/min/max/enum). Matter가 matter.js 스키마에서 추출, 커미셔닝 시 lazy + 재시작 재발행, idempotent. 렌더·명령검증 양방향 공용. **⚠️ 소비 측 미배선(forward-spec)**: 생산은 Matter가 실제 수행하나(`services/matter/index.js:348` `HSET`), **현재 Agent는 `state:device:cluster_meta`를 읽지 않는다**(소비 코드 0건 — `HomeContext.cluster_meta` 바인딩·렌더·명령검증 활용은 미구현). 위 표의 `cluster_meta` HomeContext 매핑은 목표 상태(계약)이며, 소비 배선은 향후 작업이다.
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
| `stream:notify:dispatch` | STREAM | Agent(**critical** notify) | Messenger(provider별 consumer group) | {target_user_id, message, severity, request_id, correlation_id} |
| `event:notify:dispatch` | event | Agent(**normal** notify) | Messenger | {target_user_id, message, severity, request_id, correlation_id} |

- **trace 필드(X5, D23-6 §8.5)**: 두 채널은 trace-bearing(`ipc-contracts §8.5` — `notify:dispatch`·`trigger_fired` 2개에만 부착). **flat 필드 `request_id`·`correlation_id`로 운반**(Stream 필드맵은 중첩 불가 → 양 transport 통일). 소비자(Messenger)는 `correlation_id` 계승. (NotificationEvent proto의 `TraceContext trace` 중첩 필드는 명목 — 와이어는 JSON/Stream 필드맵이 정본.)
- **severity가 transport를 라우팅(D23-4 N5)**: severity는 Messenger 채널 선택 등급일 뿐 아니라 **전송 substrate를 가른다** — **critical → Stream**(durable, 아래), **normal → pub/sub event**(ephemeral, best-effort, N4 손실 수용·§6.2 now-or-never). 폐쇄형 `normal | critical`. (채널 선택 등급 의미는 `integration-messengers.md §6.2` 유지.)
- **critical 전달 내구성(N5)** — `stream:notify:dispatch`:
  - **at-least-once + consumer group fan-out**: Agent가 단일 Stream에 `XADD` 1회(provider를 모름 — 2단 경계 보존). 각 provider 서비스가 **자기 consumer group**(`telegram`·`discord`·향후 `web`)을 자가 등록 → 모든 group이 모든 엔트리 수신(pub/sub fan-out 대체). list-per-provider는 Agent가 transport를 알아야 해 2단 경계 위반이라 불가 → Stream이 유일 정합.
  - **ack 정책**: provider가 ① 발송 성공 ② N4 permanent 실패(봇 차단·삭제 → ack + stale-binding 로그) ③ poison-cap 도달 시 `XACK`. (critical은 quiet/last-active 우회라 "의도적 드롭" ack 경로 없음.)
  - **재전달 타이머 = XAUTOCLAIM sweep**: 각 provider consumer가 재시작 시 자기 PEL 재청구(`XREADGROUP` id `0`→`>`), 가동 중엔 주기적 `XAUTOCLAIM`(min-idle)로 미-ack 엔트리 재시도. 메신저 다운 중 발화한 critical은 Stream에 적재 → 복귀 시 무손실 전달.
  - **poison/delivery-count cap K**: 재청구마다 전달 횟수 카운트, **K회 초과 시 dead-letter**(`XACK` + **Agent SQLite에 durable 기록**, 중단) — 비전달성 critical(poison·stuck recipient·버그)의 무한 XAUTOCLAIM 루프 차단. **N4가 이연한 "재시도 소진 후" 종착이 이것.** (dead-letter 정본=DB sink, Redis 비의존 — X1.)
  - **내구성 경계 = retention + Redis 생존 전제 (X1)**: `XACK`은 그 group의 PEL만 비움, 엔트리는 `MAXLEN`(`~` 근사) trim까지 잔존. Agent가 `XADD` 시 인라인 trim 소유. 단일 세대 critical 볼륨 미미 → 사실상 수개월. **단, Redis 자체는 비영속(AOF 없음, X1)** — 무손실 보장은 **"Redis 생존 + 소비자/메신저 재시작"** 범위까지다. **Redis 유실은 카타스트로피 등급**(이벤트 파이프라인 전면 다운 → 다운 중 신규 critical 미생성; 복구 시 matter Active Scan 재독으로 진행 중 비상 재발화 → 창 내 일시 critical만 손실 수용). §11.3 trim과 동일.
  - **bootstrap**: `XGROUP CREATE ... $ MKSTREAM` 멱등(BUSYGROUP 무시). 첫 critical이 어떤 group보다 먼저면 수신자 부재 = 어차피 도달 대상 없음.
- **dedup·무상태 불변**: dedup은 **인메모리**(`notify_dedup_cache`, Agent 생산측 — XADD/PUBLISH 분기 전). Messenger는 무상태 — 신원 바인딩은 `state:home:messenger_routing` 투영(Gateway 미러, D23-4 N1), 자체 SQLite 없음.
- **2단 경계**: Agent가 audience→user_id(`state:home:profiles`), Messenger가 user_id→transport(`state:home:messenger_routing` 투영 — D23-4 N1, 자체 SQLite `messenger_links` 폐기). 채널 선택은 `state:home:messenger_active` last-active 기반(normal=최근채널/critical=전채널, N3).
- **N6 전방 정합**: 웹은 향후 같은 Stream의 또 다른 consumer group(N6에서 신설). normal은 pub/sub 유지라 §6.2 "normal 5분 보류→릴레이"는 보류자 인메모리 best-effort(보류자 크래시 시 드롭) — normal 손실허용과 일치하나 durable-hold는 불가(N6 결정 시 인지).

---

## 7. 도메인 `tools` (owner: external-tools)

현재 Redis 키 없음 — 도구 호출은 동기 gRPC 프록시(Redis 발자국 0).

---

## 8. kind = `sys` (인프라)

`sys`는 kind이며 내부에 registry/health/config/extensions 하위 구조를 가진다. 코어·확장 **공용**.

| 키 | 타입 | 인덱스 | owner | 비고 |
|---|---|---|---|---|
| `sys:services` | Hash {name→manifest} | **HKEYS** | 각 서비스 단일 writer(코어=직접 / 확장=Supervisor) | 자가등록, 동급, SCAN-free |
| `sys:health:{name}` | per-service liveness | = `sys:services` HKEYS 재사용 | 각 서비스(코어=직접 / 확장=relay) | self-heartbeat, 종료 시 DEL |
| `sys:extensions` | Hash {ext→JSON `{catalog,desired,actual,status,config_version}`} | — | **Supervisor 단독 writer** (Gateway 1-hop 리더) | 확장 라이프사이클 상태(cataloged→…→running), **확장 전용**. **비밀 필드 없음**(비밀=Supervisor 자체 저장소, gRPC in-band — extension-lifecycle §8.4) |
| `sys:supervisor:signing_key` | JSON `{kid, pubkey}` | — | **Supervisor 단독 writer** (relay 리더) | 확장 신원토큰(`OMNIHUB_EXT_TOKEN`) 검증용 **Ed25519 공개키**. relay가 부트스트랩 직독·검증, 키 부재 시 fail-closed. **공개키만**(개인키=`supervisor.db`, 밖으로 안 나감). 회전 시 `{kid}` 갱신 발행 — extension-lifecycle §5 |
| `event:sys:service_manifest` | event | — | 각 서비스 | 등록 알림 |
| `event:sys:service_down` | event | — | 서비스/Supervisor | teardown |
| `event:sys:extensions_changed` | event | — | Supervisor | 확장 라이프사이클 상태 변경 발행 → Gateway 대시보드 표시/WS 푸시(extension-lifecycle §8.4) |

- **`sys:services`(런타임 등록) vs `sys:extensions`(배포 desired/actual)**: 전자는 self-registration(실행 중에만, 동급), 후자는 운영자 의도+상태(정지·크래시 중에도 유지, 확장 전용). reconcile 루프의 desired↔actual 양면. 합칠 수 없음.

---

## 9. 도메인 `ext:{name}` (확장 격리)

고정 키 목록이 아니라 **패턴**. 각 확장이 manifest로 자기 키를 선언, relay가 격리.

```
omnihub:{kind}:ext:{name}:{detail}     kind ∈ {state, event}
```

| 항목 | 규약 |
|---|---|
| 키 정의 | manifest `context_contributions`가 `slot`만 선언(B). 키·자료형은 relay 고정 규약 — `state:ext:{name}:{slot}` **Hash(JSON_PER_FIELD)**, whole-snapshot REPLACE=`MULTI{DEL; HSET}`(`extension-contract.md §3.1`). 확장은 dtype/codec/index를 선언하지 않는다 |
| 쓰기 | **relay 강제**, prefix = 인증 `service_name` 도출 |
| 발견 | Agent가 manifest `slot`으로 `KeyDesc(dtype=Hash, codec=JSON_PER_FIELD)` 파생 → `HomeContext.extensions.{name}` |
| 제외 kind | `lock`(relay 직렬화), `audit`(시스템 소유 — 비신뢰 확장이 자기 감사 못 씀), `cache`(relay에 cache 쓰기 RPC 없음 — 재생성 가능 파생은 확장 인프로세스 캐시로 보유·다음 폴링 재도출) |
| fan-out | 단일 슬롯=단일 Hash(열거 불요). 패밀리 슬롯이 생기면 별도 설계로 index Set 도입 — 현재 확장(kma)은 비해당 |

**예시 (kma)**:
```
state:ext:kma:current        Hash    (slot=current)
state:ext:kma:forecast       Hash    (slot=forecast)
event:ext:kma:current_updated
event:ext:kma:forecast_updated
```

---

## 10. 디스크립터 / 로더 (Agent `keys.py`) — 미구현 / forward-spec

> **상태: 미구현(forward-spec).** 아래 단일 로더 디스크립터(`KeyDesc` dataclass·`CORE_KEYS` 순회·통합 `load_descriptor`)는 **현재 코드에 존재하지 않는다**(`keys.py` 파일 부재, `KeyDesc`/`CORE_KEYS`/`load_descriptor` 심볼 0건). 실제 `self_heal`은 키별 인라인 `hgetall` 하드코딩이다(`services/agent/core.py:336-521`). 본 절은 목표 상태(계약)로서의 설계 의도이며, §1.5의 "단일 로더 + 이중 출처" 서술도 같은 forward-spec을 가리킨다. 삭제하지 말 것 — 향후 통합 로더 도입 시의 정본 사양.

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
| `stream:notify:dispatch` | 상한(Stream MAXLEN/trim) | append(`XADD`) 시 cap | notify=Agent |
| `audit` | **DB sink 정본**(Redis 비의존, X1) — dead-letter는 Agent SQLite durable 기록 | 기록 시 | Agent |
| `ws_active:{user_id}` | TTL ~30s + 마지막 연결 종료 DEL | 연결 유지 중 갱신 | Gateway |
| `sys:health:{name}` | TTL 15s + 종료 DEL | heartbeat 5s×3 | 각 서비스 |
| `sys:services` | 종료 HDEL + 크래시 reconcile | health 만료→Supervisor HDEL | 서비스/Supervisor |

### 11.4 크래시 시 정리(GC)
- **정상 종료**: `event:sys:service_down` 발행 + `sys:services` HDEL + `sys:health` DEL (matter `index.js:618-621`).
- **크래시**: `sys:health:{name}`는 TTL 15s로 자동 만료(liveness 정확). 단 `sys:services` manifest는 잔존 → **Supervisor reconcile**가 `sys:health` 부재 감지 시 해당 `sys:services` 엔트리 HDEL. §8의 desired↔actual 루프에 통합.
- 멤버 단위 `state`(attr 등)는 크래시로 정리하지 않음 — last-known-value 의미(`availability` 필드·health가 신선도 신호). 복구 시 생산자가 덮어씀.

### 11.5 health TTL 규약 (확정·구현됨)
- `HEALTH_TTL = 15s`, `HEALTH_INTERVAL = 5s` (3회 누락=사망). 상수 Python `core.py:79-80`/Node `index.js:134-135`; 실제 쓰기 Python `main.py:1150`(`set(…, ex=HEALTH_TTL)`)/Node `index.js:139`(`SET … EX 15`).
- 멀티 리더 liveness: 소비자는 키 존재=생존으로 판정(별도 조율 불요).

### 11.6 Redis 전체 유실 복구 — reconnect 구동 재미러 (D23-6 X2)

제어망 Redis는 비영속(X1)이므로 **재시작 시 전 키 유실**이다. 기존 self-heal(Matter Active Scan `flow-device-event §4.1`·Gateway 미러·Agent `self_heal`)은 모두 **서비스 생명주기**(자기 기동/크래시)에 묶여 있어, **Redis만 재시작하고 서비스는 살아있는** 경우 아무도 재미러하지 않는 갭이 있었다. X2가 **Redis 생명주기에 묶인 트리거**를 도입한다.

- **트리거 = Redis client reconnect 핸들러 (전 서비스)**: 각 서비스의 Redis 클라이언트가 reconnect 콜백을 등록한다. Redis 재시작 → 연결 끊김+재연결 → 콜백 발화 → 그 서비스가 자기 sync 역할 재실행(프로세스 재시작과 독립). 폴링 sentinel 불요(비-TTL `state`는 LRU 축출 불가 → 유일한 전체 유실=재시작=항상 disconnect). **경계**: FLUSHALL-while-connected(disconnect 없는 admin 조작)는 reconnect 미발화 → **수동 서비스 재시작 필요**(admin-op 경계, 비지원).
- **순서 규칙 (race-closing, 필수 — pub/sub는 replay 없음)**:
  - **소유자**: `HSET(재미러)` → **그 다음 `PUBLISH`(변경 이벤트, 필수)**.
  - **소비자**: `SUBSCRIBE` → **그 다음 `HGETALL`(self-heal 읽기)**.
  - 닫힘 증명: 소비자 HGETALL이 소유자 HSET 뒤면 정상 데이터; 앞이면 소비자는 이미 SUBSCRIBE 상태 → 소유자 PUBLISH 수신 → 재독. **post-mirror PUBLISH는 선택 아닌 필수**(없으면 빈 상태 고착).
- **소유자 재미러 — 비용 분리(Redis 유실·소유자 생존 vs 소유자 재시작)**:
  - **Matter**: Redis-reconnect(Matter 생존) → **인메모리 구독 attribute 상태에서 재HSET**(matter.js 구독이 값 보유 → 기기 I/O 없음, 저비용). 물리 **Active Scan은 Matter 자기 재시작에만**(인메모리도 소실 시). 둘 다 끝에 `catalog` PUBLISH.
  - **Gateway**: `state:home:spaces/household`·`state:device:reg`는 **gateway.db(로컬·확실) → 무조건 재미러**. **aib-auth 미러(`profiles`·`messenger_routing`)는 외부 의존**(복구 중 aib-auth도 down 가능) → **best-effort + aib-auth 복구 시 재시도**, 전체 재미러를 여기에 블로킹하지 않음(빈 profiles는 이미 graceful — `DESIGN §975`). 끝에 `profile_updated` PUBLISH.
  - 각 서비스 `sys:services` 재등록 + `sys:health` 재SET(§11.4·§5 확장=Supervisor 재기록, 코어=자기 HSET 동형). **Supervisor**는 추가로 `sys:extensions`(확장 라이프사이클 상태)를 `supervisor.db`에서 재미러(owner, `extension-lifecycle.md §8.4`)하고, **`sys:supervisor:signing_key`(Ed25519 공개키)도 재발행**(relay 토큰 검증 복구 — `extension-lifecycle.md §5`).
- **소비자(Agent) self-heal**: reconnect → `SUBSCRIBE` → `HGETALL`(spaces·reg·profiles·attr → HomeContext 재구축), 위 순서 규칙 준수.
- **언어별 reconnect 트리거 구현 (D22-10 — 코드 실측 반영)**: "reconnect 핸들러" 추상은 런타임 클라이언트마다 실현 방식이 다르나, **전 언어가 reconnect 훅을 쓰며 폴링 sentinel 은 쓰지 않는다**(canon 일치).
  - **Go (gateway·scheduler, go-redis v9)**: `OnConnect` 훅(풀 연결마다 발화) + 센티넬 멱등 재미러.
  - **Node (matter, ioredis)**: `'ready'` 이벤트(매 재연결 발화) — **첫 ready(초기 연결) skip** 후 재연결에만 재미러.
  - **Python (agent·ext-tools, redis-py asyncio)**: pubsub 전용 연결에 `register_connect_callback`(bound method) 등록 → (재)연결마다 발화 → 소비자 self_heal / 소유자 manifest 재미러(부재 센티넬 멱등). ⚠️ **필수 설정: pubsub 클라이언트는 `socket_timeout=None`** — redis-py **8.0 기본 `socket_timeout=5`** 가 idle pubsub blocking read 를 5s 마다 타임아웃→내부 재연결 폭주(콜백 5s 루프)시킨다(D22-10 실측: timeout=5→idle 13s 콜백 2회 / None→0회). pubsub 은 메시지를 무기한 대기하므로 read 타임아웃을 비활성해야 정상. 명령용 클라이언트는 기본값 유지(분리).
- **정본 없는 휘발 상태 정책 (재구축 안 함, 손실 수용)**: `presence`·`messenger_active`·`ws_active`·`fast_path`는 정본이 없어 재미러 대상이 아니다 — **각자 라이브 소스에서 자가 재유입**:
  - `presence`(지오펜스): 다음 enter/exit 보고까지 빈 상태. ⚠️ **presence-조건 자동화(`source:"home"`)가 그 사이 일시 오작동**(미발화 또는 "빈집" 오판) — `추정 재실·저위험, 보안 판단 금지` 규약상 수용(behavior 명시).
  - `messenger_active`: 다음 인바운드까지 빈 → normal은 N3 fallback(연동 중 1개)으로 발송.
  - `ws_active`: Gateway refresh(≤30s)로 자가 복구(그 사이 normal이 보류 대신 즉시 메신저 발송 — 무해).
  - `fast_path`: 사용자 재설정까지 기본값.
