# 확장 서비스 생명주기 설계 (Extension Lifecycle)

> 관련 문서: [extension-contract.md](extension-contract.md), [svc-ext-tools.md](svc-ext-tools.md), [ipc-contracts.md](ipc-contracts.md), [DESIGN.md](../DESIGN.md) D9·D19
> 상태: 설계 확정(D1~D6), 일부 항목 후속(§9)

---

## 0. 확장 서비스 정의

**확장 서비스 = 외부 도메인을 LLM Agent에 연결하는 어댑터이자, 사용자가 생명주기를 관리하는 대상.**

- **코어 vs 확장 판별 기준** = **"교체 가능한 도메인 공급자(provider)냐 vs 고정 플랫폼/인프라냐"**. ("외부 도메인 접촉"도 "항상 기동"도 기준이 아니다.)
  - **코어** = 교체 대상이 아닌 고정 플랫폼/인프라: `gateway`(엣지)·`matter`(프로토콜)·`scheduler`(시간)·**`ext-tools`(외부 도구 호스트 — 여러 MCP·webhook을 품는 멀티플렉서, 공급자가 아니라 호스트)**.
  - **확장** = 교체 가능한 도메인 capability 어댑터: `kma`(기상, 교체 가능), 입차·엘리베이터·헬스케어.
- **두 기능(선택적)**:
  - **① 정보 제공** — 두 갈래:
    - **상태(context)** — `context_contributions[]` → `relay.publish_state` → 영속 캐시(`state:ext:{name}:{slot}` Hash) → LLM 프롬프트·대시보드(Agent 무파싱, `redis_cache_key` HGETALL)
    - **이벤트(event)** — `events[]` → `relay.emit_event` → `omnihub:event:ext:{name}:{type}` PUBLISH(휘발). 입/출차처럼 LLM이 기억할 필요 없는 discrete 사건. manifest `events[].payload_schema`로 **자동화 트리거 소스(`ext:{name}`)** 가 되거나 **`notify`로 거주자 알림**을 낸다(파싱 경로, `extension-contract.md §3`·`automation-engine.md §4`)
  - **② 명령 수행** — `tools[]` + gRPC `CallTool` → Agent가 호출
- **자율 동작**(폴링·스케줄)은 확장 내부 구현 이슈(정의 범위 외).

> 정합성: 기존 R16 화이트리스트(`gateway,matter,weather,scheduler,ext-tools`)는 등급을 혼재시킨다. **코어 정적 목록 = `gateway/matter/scheduler/ext-tools`**, **확장(kma 포함) = relay 동적 인가**로 분리 완료(`design/risks.md` R16 갱신).

---

## 1. 공급/신뢰 모델 (D1)

**통합사업자(설치사·단지 IoT 벤더)는 확장을 검증해 검증된 카탈로그를 제공하고, 사용자(세대주)가 그 카탈로그에서 선택·프로비저닝(설정·자격증명 입력)해 Supervisor를 통해 설치·이용한다.**

- 마켓플레이스/오픈 설치 아님(**검증된 카탈로그 한정** — 사용자가 임의 이미지·레지스트리를 넣지 못함) → 대규모 샌드박스 불요. **카탈로그는 외부 카탈로그 서비스에서 fetch**(§8.5)되므로 "마켓플레이스 아님"은 *사전배치라서*가 아니라 **검증된 엔트리만 제공 + 인증된 fetch(Gateway→검증 서비스, TLS/S2S)**로 성립한다. 따라서 **서명 불요는 "인증된 fetch" 전제 하** 유효(출처 인증이 엔트리 서명을 대체 — 인증·검증 출처는 §9 TBD). ⚠️ **수동 entry JSON 입력 경로(MVP, 2026-06-29 — `frontend.md §11-5`·`svc-gateway.md POST /api/extensions`)는 이 "인증된 fetch" 전제를 우회**한다: resident=홈오너가 `image_url`을 직접 적재하므로 **image allowlist가 강제되지 않는다**(supervisor `catalogFromStruct` 는 이름·버전·manifest·필수env 만 검증, 레지스트리/이미지 출처 미검증). 단일세대 신뢰모델(D1 — 설치권한=사용자, §31)상 홈오너 자기 결정으로 **수용**(사용자 확정 2026-06-29)하되, **2중 방어**: (a) **critical 게이트**(allowlist 부재의 잔여 방어 — 임의 image_url 도입을 홈오너 elevate 로 제한, 자녀·공용 월패드 차단; remove 와 대칭) + (b) 추가 UI 의 "검증되지 않은 이미지 실행 가능" 경고. 외부 카탈로그 URL fetch(②, forward-spec) 도입 시 allowlist 강제가 복원되고 resident 로 환원 가능.
- **신뢰 2축 분리**: **코드 신뢰**(누가 코드를 작성·검증하나) = **통합사업자**(검증된 카탈로그, 불변) / **설치·프로비저닝 권한**(누가 선택·설정·설치·삭제하나) = **사용자**. 모든 보안 결정(§6 egress 비통제·§7.3 피어 도달 수용·§9 ACL/mTLS 이연)은 **코드 신뢰(벤더 검증)에 근거하므로 권한 이동에도 그대로 유효**하다. 권한이 사용자로 이동했으므로 provision·enable은 거주자(resident) 권한으로 충분하고(별도 critical 승격 게이트 없음 — §4), 파괴적 deprovision(remove)만 critical이다. **예외: 수동 entry 입력(AddCatalogEntry, 2026-06-29)은 critical** — 검증된 카탈로그 출처 인증을 우회해 임의 image_url(=임의 코드)을 도입하므로, allowlist 부재의 잔여 방어로 홈오너 elevate 로 제한한다(자녀·공용 월패드 차단; remove 와 대칭, 보안 리뷰 수용). 외부 카탈로그 fetch(②, 검증된 출처) 도입 시 resident 로 환원 가능. 입차/엘리베이터가 "단지 지원 시에만 존재"하는 특성과 정합.
- 5동사 매핑: **select**(검증된 카탈로그에서) + **provision**(설정·자격증명 입력, §7.1) + **install/remove**(Supervisor 경유, 사용자 결정) + **enable/disable**(=run/stop). 통합사업자는 **카탈로그 검증·등록**(§9)만 담당하고 코드 배치(install)는 더 이상 벤더 몫이 아니다.

### 1.1 확장 모델(단일)

**모든 확장은 단일 모델을 공유한다**: Supervisor 관리 OCI 컨테이너 + relay 데이터 평면(publish_state·emit_event·heartbeat)으로 Redis 격리. 등급 구분 없음.

- 일부 확장(예: KMA)은 OmniHub 설치/부트스트랩 시점에 프로비저닝·enable된다. 나머지는 운영 중 추가된다 — **설치 시점의 차이일 뿐, 타입·등급 차이가 아니다.**
- 부트스트랩 설치 확장(예: KMA)은 설치/셋업 흐름에서 enable되고, 운영 중 추가분과 인가·격리는 동일하다(§4).
- 샌드박스(§6)·relay 격리(§5)·Supervisor 제어는 **모든 확장에 동일하게 강제**된다.

---

## 2. 패키징/격리 단위 (D2)

**각 확장 = 독립 OCI 컨테이너.** 벤더가 런타임·의존성을 이미지로 패키징.

- 런타임·의존성·파일시스템 격리(벤더 간 충돌 없음), 깔끔한 생명주기(start/stop/rm), 네트워크 네임스페이스·자원제한.
- 선례: Home Assistant Add-on(Supervisor 관리 Docker 컨테이너).

---

## 3. 제어 평면 — Supervisor (D3)

**신규 코어 서비스 `omnihub-supervisor`가 컨테이너 런타임을 독점**한다.

- **런타임 능력 우선 + 컨테이너 하드닝**: 네트워크 정책·inter-container DNS·cgroups 자원제한 능력을 제공하는 런타임을 사용하고, 컨테이너는 **userns-remap·cap-drop·read-only·network policy·자원한도(NanoCPUs·Memory·PidsLimit)**로 격리한다. **현재 코드 적용 하드닝**(`services/supervisor/runtime_docker.go`) = cap-drop ALL · no-new-privileges · read-only rootfs · tmpfs(`/tmp`·`/run`, nosuid·nodev) · userns(데몬 remap 상속, UsernsMode 미설정) · 리소스 한도 · **restart policy `unless-stopped`**(`RestartPolicyUnlessStopped` — 프로세스 크래시 시 Docker가 자동 재시작, **명시 stop까지**; Docker 자체 backoff 100ms→배가→~1분 캡, **give-up/cap 없음**. 단일 컨테이너 자가복구 1선 — 시스템 종료 정책은 §8.4 "종료 정책"). **`seccomp` 프로파일은 미적용 — 의도적 미적용 결정(2026-06-23)**: 명시적 seccomp 미설정 시 Docker 기본 프로파일(~44개 위험 syscall 차단)이 이미 적용되며, 단일 세대 규모에서 확장별 syscall 검증 부담을 지는 커스텀 프로파일은 과도하다고 판단(실익 낮음). 향후 위협이 커지면 재검토. **rootless는 능력 요건 충족 시의 선택지(강제 아님)** — rootless의 네트워크/cgroups 제약이 §7.3 내부 네트워크 정책·주소 모델·자원제한을 깎을 수 있어 능력을 우선한다.
- **제어 API 표면 = Docker-compat Engine API 확정** (제품은 미결): Supervisor는 런타임을 **Docker Engine REST API**(Go `docker/docker/client`)로 제어한다. Docker는 네이티브, **Podman은 docker-compat 소켓으로 동일 API를 노출**하므로 이 표면 하나로 Docker·Podman을 둘 다 열어둔다(§340 "제품 선택 검증 후" 이연과 정합 — 배제되는 건 containerd 네이티브 저수준 gRPC뿐, 단일 세대엔 과함). 코드는 얇은 내부 **`Runtime` 인터페이스**(Create/Start/Stop/Remove/List/Inspect)로 추상화하고 첫 구현이 Docker-compat → 스파이크 후 제품 교체 시 **소켓 경로만** 변경.
- 컨테이너 제어 특권(docker socket=root 인접)은 **감사 가능한 단일 컴포넌트(Supervisor)에 국한**. 잔여 위험(rootful 데몬=root 인접 → Supervisor 침해 시 host root)은 Supervisor가 작고·narrow API·1st-party·소켓 접근 엄격 제한으로 완화(D1=A 신뢰 모델 하 수용).
- **narrow API(gRPC — §8.4)**: `Provision/Enable/Disable/Remove/GetConfig`. **Gateway가 인증(§4) 후 호출**(엣지→relay), env는 이 gRPC in-band(버스 밖·Redis 미경유). Supervisor가 입력값을 자체 저장하고 라이프사이클 상태를 `sys:extensions`에 발행.
- **desired↔actual reconcile (Supervisor 내부)**: desired·actual 모두 Supervisor 소유 → reconcile이 내부 완결(자족, Gateway 무관). ACTUAL 진실=컨테이너 런타임(running/stopped·`config_version` 라벨). 다르면 start/stop/recreate, health 감시. 상세 §8.4.
- **샌드박스 강제점**(§6): 이미지 카탈로그 allowlist 검증 + 자원한도 + 자격증명 env 주입 + gRPC 주소 할당·네트워크 토폴로지(§7.3, 코어 서비스 격리). (인터넷 egress는 통제하지 않음 — §6)

> 특권(콜드패스, 런타임 제어)은 Supervisor에, 데이터 중계(핫패스)는 relay(§5)에 분리 — 단일 책임.

---

## 4. 인가 (D4)

| 행위 | 권한 | 근거 |
|---|---|---|
| provision(설정·비밀 입력) · enable · disable · config 수정 | `omnihub:resident` (거주자) | 코드 신뢰는 카탈로그 단계(통합사업자 벤더 검증)에서 이미 확보 + 사용자가 직접 선택·provision한 것을 운영 — 새 권한 부여 아님. 확장은 집 상태·LLM에 직접 접근하지 않음(§1·§5·§7) |
| **remove (deprovision)** | **`omnihub:critical`** (PIN/MFA 승격) | 비밀 영구 삭제·파괴적·되돌릴 수 없음 — DELETE 기기/공간과 동급(`auth.md §2.5`) |

- **critical 게이트는 enable이 아니라 `remove`(파괴적 deprovision)에만** 둔다. 단일 거주자 계층(DESIGN.md G1)에서 enable은 step-up이 보호할 하위 권한 사용자가 없고, 벤더 검증+샌드박스 위의 운영 행위라 critical 승격이 불요하다. 최초 enable consent-once 1비트 추적 없음.
- enable 화면은 **권한 매니페스트(§6)를 비-게이팅 정보로 표시**("이 확장은 Y 툴을 제공/실행하고 인터넷에 연결")해 사용자가 무엇을 켜는지 알게 한다 — 표시일 뿐 critical 승격이 아니다. **표시 데이터 출처(B1, 2026-06-29)**: manifest 는 `sys:extensions`·WS 스냅샷(`catalogMap`)에서 의도적 제외되므로, admin 웹은 **`GetConfig` 응답의 `manifest_json`**(store 영속분 passthrough)으로 읽는다(`supervisor.proto`·`frontend.md §11-5`). 확장은 집 데이터·LLM을 받지 않으며, 데이터는 **확장→공유상태(① 정보 제공)** 또는 **Agent→확장(② 명령 수행)** 방향으로만 흐른다(§1). 인터넷 egress를 통제하지 않으므로 접속 호스트를 열거하지 않는다(§6).
- **불변(이 결정의 전제)**: enable=무승격은 **확장이 자기 툴로 결과적(consequential) 행위를 직접 일으키지 못함**에 의존한다 — 기기 제어는 기기 인가 계층이, 자동화는 웹 승인(`integration-messengers.md §6.1`)이 각각 자체 게이팅한다. 확장 경로가 이 게이트들을 우회해 직접 행위할 수 있게 되면 enable 인가를 재검토해야 한다.

---

## 5. 데이터 격리 — Relay 중계 (D5)

**확장 컨테이너는 제어망 Redis에 접근하지 않는다**(`ext-net`이라 `core-net`의 `omnihub-redis`에 라우트 없음 — §7.3). 비특권 코어 서비스 **`relay`**의 좁은 API로만 비동기 쓰기를 수행한다. **`sys:services` 레코드는 Supervisor가 통째(manifest+주소) 기록하는 단일 writer** — 확장 공통(§7.3). relay는 데이터 평면(publish_state·emit_event·heartbeat)만 담당하며 `sys:services`에 쓰지 않는다.

```
확장 → relay.publish_state(slot, state)   → relay가 omnihub:state:ext:{name}:{slot} 기록 (다중 슬롯 지원; {name}=토큰 권위, {slot}=확장 지정·charset 검증)
확장 → relay.emit_event(type, payload)    → relay가 PUBLISH omnihub:event:ext:{name}:{type}
확장 → relay.heartbeat()                  → relay가 omnihub:sys:health:{name} SET(EX 15s) 갱신 — 확장 liveness 대행(ipc-contracts §8.3)
```

**신원·키 도출 (토큰 기반)**:
- 확장은 **모든 relay 쓰기 호출에 Supervisor 발급 신원 토큰을 첨부**(gRPC metadata). relay가 토큰 서명을 검증하고 **claim의 canonical `service_name`으로 키를 도출**한다(`sys:services`의 `{name}` 필드 등).
- **키를 확장이 정하지 않고 relay가 인증된 신원에서 도출** → 범위 밖 키를 **이름조차 댈 수 없음**(구조적 격리, Redis ACL보다 강함, ACL 계정 운영 부담 없음). 확장이 페이로드에 이름을 적어도 무시된다 — 이름의 권위는 Supervisor(§7.3).
- **신원 토큰 = 비대칭 서명(Ed25519)**: Supervisor가 개인키로 서명·발급(`OMNIHUB_EXT_TOKEN`, §7.3), relay는 **공개키로 검증만**. 발급자(특권 Supervisor)≠검증자(비특권 relay)라 비대칭으로 **위조 능력을 Supervisor에 격리**(relay 침해 시에도 토큰 위조 불가). 클레임 최소 = `iss=supervisor`·`sub={canonical service_name}`(키 도출 권위)·`aud=relay`·`iat`·`kid`. 포맷 = **PASETO v4.public 확정**(Ed25519 전용 설계로 alg-confusion 구조적 차단, kid=footer; Go `aidanwoods.dev/go-paseto`). 양 끝 1st-party라 JWT 생태계 이점 불필요 → 안전성 우선.
- **공개키 분배(B) = Supervisor 자가생성 + Redis 발행**: Supervisor가 **최초 기동 시 키쌍 자체 생성**, 개인키는 `supervisor.db`에 보관(밖으로 안 나감 — `db-schema.md §8`). 공개키는 Supervisor가 **`omnihub:sys:supervisor:signing_key`에 발행**(`{kid, pubkey}`, Supervisor 단일 writer — `sys:services`와 대칭). relay는 부트스트랩 때 이를 직독해 검증에 사용 → **per-확장 핸드셰이크 없음**. 키 부재 시 **fail-closed**(검증 거부). **회전**: 새 `{kid,pubkey}` 발행→relay 재독(kid-miss lazy 재읽기로 신규 키 자동 픽업). **단 무중단 아님** — `signing_key`는 단일 `{kid,pubkey}`라 직전 키가 즉시 사라져, 회전 시점에 **아직 재생성되지 않은 옛-토큰 컨테이너는 검증 실패(짧은 게이팅)** 후 재생성으로 복구된다. 무중단(현행+직전 동시 검증)을 원하면 `signing_key`를 키셋(`{keys:[…]}`)으로 확장해야 함(회전 기능 구현 시 — 현재 Supervisor는 부팅 1회 생성, 회전 미구현이라 잠복). **폐기 = 서명키 회전 + 컨테이너 재생성**(런타임 토큰 refresh 채널 없음 — env 1회 주입). Redis 유실(X2) 시 Supervisor가 owner로 재미러(`sys:extensions`와 동일 경로, `redis-keys.md §11.6`).

**중앙 정책·소비 측**:
- relay = 중앙 정책 지점: **레이트리밋·페이로드 크기 가드(64 KiB, `services/relay/config.go` `defaultPayloadMaxBytes`·설정 노브, 초과 시 `INVALID_ARGUMENT`)·발행 감사**. (notify 발신 폭주는 이 레이트리밋이 1차 흡수 — `automation-engine.md §3.2`) ※ **컨텍스트 프롬프트 1,000자 가드**(`build_dynamic_extension_context`, Agent 측 prompt overflow 방어)는 relay 페이로드 한도와 **별개** — 혼동 금지(`extension-contract.md §5.2`).
- Redis 스키마 의존을 relay가 흡수(확장은 Redis 키 컨벤션에 비의존).
- **Agent 소비 측(SUBSCRIBE/HGETALL)은 무변경** — relay는 확장→Redis **쓰기 경로**만 중계.
- **명령 경로(gRPC CallTool)는 relay 미경유** — Agent→확장 직접(핫패스 지연 회피, §7).

**이벤트 → 자동화/알림 (D15 연동)**:
- `emit_event`가 발행한 `omnihub:event:ext:{name}:{type}`는 Agent AutomationEngine에 **`ext:{name}` 트리거 소스**로 들어간다. 매칭 권위는 manifest `events[].payload_schema.fields[]`(룰의 `attribute`가 여기서 옴) — 엔진은 확장을 코드로 알지 못하고 선언으로 일반화한다.
- 입/출차 같은 휘발성 사건은 **상태(context)가 아니라 이벤트**다 → `publish_state` 아님, HomeContext 미오염.
- **거주자 알림(2단 경계)**: manifest `events[].notify`로 선언. **확장은 도메인 필드(plate/dir)만** 싣고 사람을 모른다 → **Agent notify 액션이 audience(`household | user:{user_id}`)를 `profiles`로 user_id 집합으로 전개**해 정본 `NotificationEvent{target_user_id, message, severity}`를 발행(다중 구성원=N건) → **Messenger가 `messenger_routing` 투영으로 user_id→전송수단을 해석**(D23-4 N1, `integration-messengers.md §2.2`). 확장은 사람을, Agent는 전송수단을 모른다(상호 비복제, §1 경계 유지). `notify.default=true`는 enable 시 기본 notify 룰로 시드(거주자 커스터마이즈 가능 — `seed_key` 멱등 보존, `db-schema.md §3.1`).

> 비특권 relay와 특권 Supervisor는 별도 서비스(콜드/핫 패스·단일책임 분리). **`sys:services` 레코드는 Supervisor가 단일 writer로 통째(manifest+주소) 기록·삭제**한다 — 확장 공통(§7.3).

---

## 6. 권한 매니페스트 & 샌드박스 (D5)

확장은 카탈로그 항목에 **권한 매니페스트**를 선언한다: Redis 키 범위, 노출 툴, 자원 한도.

Supervisor 강제 수준:
- **강제**: 자원한도(CPU/mem) — 컨테이너 레벨. **네트워크 멤버십 격리**(§7.3 — 확장은 ext-net 전용, **코어 서비스(특히 Redis) 도달 불가**).
- **볼륨 격리(강제)**: 마운트는 **카탈로그 `volume_spec` 선언분만** — **Supervisor 관리 named volume**, host bind·사용자 입력 없음(코어 데이터 `/var/lib/omnihub` 등 격리). (사용자/벤더 host 경로 마운트를 열면 resident 권한으로 코어 DB 노출 = 권한 상승 → 차단. §8.5.)
- **env 격리(강제)**: env 입력은 **카탈로그 `env_schema` 선언 키만** — 자유 키 주입 불가. **Supervisor 예약 env**(신원토큰·relay 엔드포인트·listen 포트, §7.3)는 `env_schema` 밖이라 사용자가 설정·덮어쓸 수 없다(신원 위조·중계 우회 차단). §8.4 `env_json`.
- **인터넷 egress 비통제**: 확장의 외부 연결(폴링·구독·외부 API)은 제한하지 않는다.
- **컨벤션**: Redis 접근은 relay가 신원 도출로 보장(§5)하므로 별도 ACL 불요.
- 매니페스트는 enable 화면의 비-게이팅 정보 표시를 구동(§4).

> **egress allowlist를 두지 않는 이유**: 집 상태는 relay(§5)로, **코어 서비스(특히 Redis) 도달**은 §7.3 네트워크 토폴로지로 이미 격리된다. 인터넷 egress 통제(FQDN allowlist)가 *추가로* 막는 건 "침해된 의존성의 순진한 C2 비콘"이라는 좁은 위협뿐이고, 허용 도메인 터널링으로 우회 가능하다. 신뢰 모델 D1(통합사업자 신뢰)·Greenfield 단순성 원칙상 FQDN 강제 머신러리(포워드 프록시/Cilium)의 비용이 그 modest 이득을 정당화하지 못한다 → **완전 제거**.
> 잔여 위험: ② 명령 인자 측면 채널(도메인 한정 집 행동 데이터)은 egress 계층에서 통제되지 않는다 — 통합사업자 신뢰 하 수용.
> 신뢰 모델이 약해지면(예: 마켓플레이스 전환) Redis ACL·egress 통제를 추가 강제로 재도입 가능(§9).

---

## 7. 자격증명·네트워크·gRPC 주소

### 7.1 자격증명 (D6)
- 확장의 외부 연결 키(입차 API키 등)는 **사용자가 admin 웹의 확장 설정에서 입력**한다(`DESIGN.md §960`·`frontend.md` "확장 서비스 설정") → Supervisor가 **env 값으로 저장**(비밀/일반 구분 불가 → **일반으로 가정**: 재조회·편집 가능, write-only 아님 — `§8.4`) → **컨테이너 기동 시 env로 주입**(확장은 Redis·자격저장소 미접근). 벤더는 코드/이미지 검증만 하고 운영 비밀을 보유하지 않는다(D1). 자격증명이 env에 섞일 수 있으므로 `supervisor.db` 파일권한·백업 암호화 권장(`db-schema.md §8`).
- 사용자별 외부 인증(헬스케어 계정 등)이 필요하면 **확장 내부의 OAuth**로 처리 — OmniHub는 사용자 자격증명을 보유하지 않는다(위 설정 입력과 별개 경로).

### 7.2 인바운드 이벤트 — 각자 처리 = 아웃바운드 주도
- OmniHub 코어는 확장용 **공유 인바운드 경로도, (인터넷이든 LAN이든) 외부 인바운드 포트 노출도 제공하지 않는다.**
- 확장은 **아웃바운드 주도**로 외부 상태를 얻어 내부 이벤트로 발행:
  - **폴링**(KMA 방식, 준실시간) / **아웃바운드 지속연결**(벤더 클라우드 WebSocket·SSE 구독, 실시간 — 인바운드 포트 불요)
  - 인터넷 인바운드 webhook(외부→컨테이너 포트)은 **금지**.
- **예외 없음**: 건물 LAN 내부 기기도 **아웃바운드 주도**로 다룬다(확장이 폴링/구독으로 끌어옴). LAN 인바운드 push 예외는 두지 않는다 → 확장 컨테이너로의 **외부(인터넷·LAN) 인바운드는 0**. 인바운드는 ext-net 내부(Agent CallTool · 피어 확장)로 한정된다(§7.3).

### 7.3 네트워크 토폴로지 & gRPC CallTool 주소 (컨테이너 내부 TCP)

**토폴로지** (격리는 **네트워크 멤버십**으로 — 방화벽/프록시 불요. 다른 네트워크 컨테이너끼리는 기본적으로 라우트 없음):
- `core-net`(플랫폼 데이터 평면): `gateway`·`agent`·`matter`·`scheduler`·**`redis`**.
- `ext-net`(**공유 확장 네트워크, B안**): 모든 확장 + **`relay`·`agent`(듀얼홈)** + 인터넷 NAT.
- 확장은 `ext-net`에만 합류 → **코어 서비스(특히 Redis)는 `core-net` 전용이라 확장에서 라우트 자체가 없음.** relay가 유일한 확장↔Redis 중계(§5) — "relay만 Redis에 쓴다"가 토폴로지로 강제된다.

**도달성** (확장 기준 — "내부/외부"가 아니라 *합류 네트워크*로 결정):
- 아웃바운드: `relay` · **피어 확장**(B안: 공유 ext-net이라 상호 도달 — 확장은 relay/공유상태로 조율하므로 직접 통신 이유는 없으나, 격리보다 단순성을 택해 통합사업자 신뢰 하 수용) · 인터넷(무통제, §6). **코어 서비스는 불가.**
- 인바운드: **외부(인터넷·LAN) 0.** ext-net 내부에서 Agent(CallTool) 및 피어 확장이 도달 가능.

**gRPC 주소 & 부트스트랩 (주소 소유권 = Supervisor)**:
- 확장은 자기 주소를 self-claim하지 않는다. **`service-name`은 카탈로그 `name`(PK·고정 — §8.5)**이고 **Supervisor가 포트를 할당**(포트 충돌 시 disambiguate; **name 충돌(엔트리 간·예약 코어명)은 seed 거부** — disambiguate 아님)하며, 배포 시 정적 manifest(tools·context·events)에 **`sockets.grpc="{name}:{port}"`를 더해 `sys:services`의 `{name}` 필드에 통째로 HSET**한다(Supervisor 단독 writer — §5). 동시에 **각 `context_contributions[].slot`에서 `redis_cache_key="omnihub:state:ext:{name}:{slot}"`를 도출해 기입**한다(코어 서비스가 자기 키를 직접 명명하는 것과 동형으로 채워, Agent가 `redis_cache_key`를 자료형 무관하게 직독). 상태 Hash 자체의 쓰기는 relay(`publish_state`)가 담당하며, prefix `{name}`는 relay가 토큰 신원에서 강제(Supervisor가 같은 `{name}`을 할당·토큰 발급하므로 양측 키가 일치). → 확장 레코드가 코어 레코드와 동일 형태라 **Agent dial·소비 로직 무변경**(D7).
- **부트스트랩(컨테이너 생성 시 env 주입)** — **Supervisor 예약 env(고정 변수명, `env_schema` 충돌 금지 §6)**: ① **`OMNIHUB_EXT_TOKEN`** = 신원 토큰(claim=canonical `service_name`, relay 인증용 — relay 호출 시 gRPC metadata `x-ext-token`으로 첨부) ② **`OMNIHUB_RELAY_GRPC`** = relay gRPC 엔드포인트 ③ **`OMNIHUB_LISTEN_PORT`** = 자기 listen 포트(소켓 바인딩용) + ④ 사용자 입력 env(§7.1, `env_schema` 선언 키).
- **relay 엔드포인트 취득 = 정적 구성(확정)**: Supervisor가 보유한 상수 **`relay:50055`(ext-net service-name:port — IP 아님)**를 `OMNIHUB_RELAY_GRPC`로 그대로 주입한다. Supervisor 자신은 relay를 dial하지 않고(문자열 전달만) 값은 **확장 컨테이너의 netns(ext-net)에서 해석**되므로, 네트워크별 DNS가 `relay`를 **ext-net 인터페이스로 자동 해석**한다(relay 듀얼홈 §145 — `0.0.0.0:50055` 바인딩이라 양 네트워크 동일 포트). 확장은 core-net 라우트가 없어(§146) 잘못된 주소라도 **코어망 누설 없이 fail-closed**. discovery(`sys:services` 조회) 불요 — relay는 위치 불변 1st-party 코어라 정적 상수가 가장 단순(코어 토폴로지 고정 전제).
- **순서(안전)**: Supervisor가 컨테이너 생성 시 레코드(manifest+주소)를 기록한 뒤 확장을 기동한다. Agent는 `service:manifest` PUBLISH에 트리거 → 그때 레코드 완비. 확장 readiness는 health(heartbeat)로 표시(미생존이면 dial 안 함).
- **teardown 소유권**: stop/remove(및 reconcile 크래시 감지) 시 **Supervisor가 `sys:services`의 `{name}` 필드를 HDEL + `sys:health:{name}` DEL + `service:down` 발행** — 모든 확장 공통(Supervisor 단독 소유). 크래시(graceful 불발) 시 **health TTL이 backstop**. 상세 `extension-contract.md §5.2`.
- Agent는 컨테이너 DNS service-name으로 직접 dial(기존 `host:port`→TCP 로직 무변경).

**CallTool 경로 인증 (현재 무인증)**:
- Agent↔확장 gRPC는 **평문 내부 TCP·인증 없음** — D1=A·단일 가전 수용. mTLS는 후속 하드닝(§9). 확장의 relay-토큰은 *확장→relay 전용*이라 이 경로에 쓰이지 않는다.
- ⚠️ **B안 잔여 위험**: 공유 ext-net이라 피어 확장도 CallTool 포트에 도달 가능 + 무인증 → **확장이 진짜 Agent 호출과 침해된 피어 확장 호출을 구분 못 함**(침해된 확장이 옆 확장 툴 실행 가능). B안 "피어 상호 도달 수용"과 같은 위험 봉투. **mTLS 도입 시** Agent만 유효 호출자로 인증되어 폐색 — 그때는 *Agent가* 코어 서비스 신원을 CallTool에 제시(확장 토큰 아님).

---

## 8. 컴포넌트·상태머신·enable 흐름

### 8.1 컴포넌트

```
[통합사업자] 검증된 이미지 + 카탈로그(권한매니페스트) 제공·등록 (코드 검증만, 운영비밀 미보유)
     │
[Gateway]    웹 엣지 — 외부 카탈로그 서비스 browse·엔트리 fetch · select/provision/enable/disable/config API · 인증(거주자; remove=critical) · sys:extensions 1-hop 표시 (확장 config 미소유)
     │ (narrow gRPC relay: AddCatalogEntry/Provision/Enable/Disable/Remove/GetConfig — env in-band)
[Supervisor] 특권·콜드패스 — **확장 정본 소유**(카탈로그·사용자 env·desired·actual·라이프사이클, 자체 durable 저장소). **카탈로그 서비스 비접촉**(엔트리는 Gateway가 fetch해 전달; 이미지 registry pull만 런타임 경로)
     │           · 정적 검증 · 런타임 독점(하드닝 컨테이너) · 내부 reconcile · 샌드박스 강제
     │           · 신원 토큰 발급 · 레코드(manifest+주소) HSET → sys:services {name} · 상태 발행 → sys:extensions
     │
[확장 컨테이너] Redis 접근 없음. ┌ 동기: gRPC CallTool 서버(Agent가 내부TCP dial) — 명령
     │                          └ 비동기: relay API(publish_state/emit_event/heartbeat, +토큰) — 정보
     ▼
[Relay]      비특권·핫패스 — 확장→Redis 능력/상태/이벤트 중계(토큰 신원→키 도출) · 중앙정책(레이트·페이로드·감사)
     │ HSET/PUBLISH
[Redis] ──► [Agent] manifest·이벤트 소비(읽기, 무변경)
```

### 8.2 상태머신

```
cataloged ─provision→ provisioned ─validate→ validated | validation_failed
                                                  │
                                          enable (resident)
                                                  ▼
                                     enabled → running ⇄ disabled (resident)
                                                  │           └─provision(재설정·중지 상태에서만)→ validated
                                     failed(실행 실패/unhealthy) → 사용자 표시 → 재시도/disable
   ▲ remove (critical)
```
**소유**: **Supervisor=정본 단일 소유자**(카탈로그·사용자 env·desired·actual·라이프사이클, 자체 durable 저장소 `db-schema.md §8`) · desired↔actual reconcile은 Supervisor 내부(자족). Gateway=엣지+relay+리더. Redis `omnihub:sys:extensions`=**Supervisor 발행 상태**(대시보드 1홉 직독, env 값 없음). 상세 §8.4.

### 8.3 enable 흐름 (2단계 — provision→검증→enable, 상세 §8.4)

```
세대주: [외부 카탈로그 서비스 목록에서 선택 → env_schema 기반 입력 → env 값 입력(provision)]
  → Gateway(인증 resident, relay): Supervisor.Provision(name, env)  (in-band gRPC, Redis 미경유)
  → Supervisor: 정적 검증 → 저장(자체 저장소) → sys:extensions 발행 validated|validation_failed
  → 세대주: 대시보드(Gateway 1-hop)에서 validated 확인 → [enable]
  → Gateway(인증 resident, relay): Supervisor.Enable(name)
  → Supervisor: 컨테이너 생성 (이미지 pull + env[저장된 env + 신원토큰·relay엔드포인트·listen포트] 주입 + volume_spec 관리볼륨 마운트
       + config_version 라벨 + service-name·포트 할당 + sys:services HSET + service:manifest PUBLISH + ext-net — 코어 격리)
  → 확장 기동 → relay.heartbeat(+토큰) → relay가 sys:health SET(liveness)
  → Agent: service:manifest 수신 → 단일 레코드로 dial·툴 등록
  → 활성: "엘리베이터 호출"(명령, gRPC) + "도착 알림"(정보, 아웃바운드 구독→relay.emit_event→자동화)
```

### 8.4 프로비저닝 인터페이스 (Gateway↔Supervisor)

확장은 컨테이너 기반이므로 **Supervisor가 확장의 정본 소유자**다 — 카탈로그(run-spec+manifest)·사용자 입력 env·desired·actual·라이프사이클을 모두 **Supervisor가 durable 저장·관리**한다(`db-schema.md §8`). (volume은 카탈로그 `volume_spec`가 선언하고 Supervisor가 관리 — 사용자 입력 없음, §8.5.) Gateway는 **유일 웹 엣지**(인증 — 거주자; remove만 critical)로 입력을 받아 **Supervisor narrow gRPC API로 relay**할 뿐 확장 입력을 소유하지 않으며, Supervisor는 **브라우저 비노출**(root-인접 특권 격리, §3). 이는 §3·§59의 "narrow API: Gateway가 인증 후 호출" 의도와 정합한다.

**카탈로그 = run-spec + manifest**: 통합사업자가 검증·제공한 카탈로그 항목은 컨테이너 실행 정보(`image_url`·서비스 `description`·`env_schema`(키·필수/선택·표시명·설명)·`volume_spec`(필요 볼륨)·자원한도)와 확장 정적 manifest(tools·context·events)를 담는다. 세대주가 외부 카탈로그 서비스 목록에서 선택 시 Supervisor 저장소에 적재(§8.5, 논리 단위 검증 전제 — §9). `env_schema`가 **사용자 입력 화면을 구동**(어떤 env를 입력받을지·표시명·설명). `volume_spec`은 Supervisor 관리 볼륨 선언(사용자 입력 없음). **env는 `env_schema` 선언 키만** 채움(자유 키 입력 불가 — 샌드박스 §6·§7.3). **secret 플래그 없음** — Supervisor가 값 의미(비밀/일반)를 구분하지 않고 전부 일반 env로 취급(§7.1). 엔트리 전체 규격은 §8.5.

**흐름 (2단계 — provision→검증→enable)**:
```
세대주: [외부 카탈로그 서비스 목록에서 선택 → env_schema 기반 입력 화면 → env 값 입력(전체 셋)]
  → Gateway(인증 resident): Supervisor.Provision(name, env) gRPC relay (in-band, Redis 미경유)
  → Supervisor: 정적 검증(image pull 가능·필수 env 충족·manifest 파싱·자원 적합)
       → 저장(Supervisor 저장소: catalog+env+volume, config_version++)
       → sys:extensions 상태 발행: validated | validation_failed(+사유)
  → 세대주: 대시보드(Gateway 1-hop GET)에서 validated 확인 → [enable]
  → Gateway(인증 resident): Supervisor.Enable(name) gRPC relay
  → Supervisor: 컨테이너 생성(image pull + env[저장된 env + 신원토큰·relay엔드포인트·listen포트] 주입 + volume_spec 관리볼륨 마운트
       + config_version 라벨 + service-name·포트 할당 + ext-net + sys:services HSET + manifest PUBLISH)
       → 상태 발행: enabled→running
  → 확장 기동 → relay.heartbeat → sys:health SET
```

**소유·전송 (개정 — Supervisor 소유)**:
- **Supervisor = 정본 소유자·단일 writer**: 카탈로그(volume_spec 포함)·사용자 입력 env(자체 durable 저장소)·desired·actual·라이프사이클. `sys:services`(§5)에 더해 **`sys:extensions`도 Supervisor 단독 writer**. desired↔actual reconcile이 Supervisor **내부**라 Gateway 무관·자족(재시작·재부팅 후에도).
- **Gateway = 엣지+relay+리더**: 웹 인증(거주자; remove=critical) 후 Supervisor narrow gRPC 호출. 확장 상태 표시는 **Redis `sys:extensions` 1-hop 직독**(Gateway가 소유 안 하는 actual을 미러하던 어색함 제거).
- **env/volume off-Redis·push 불변**: Gateway→Supervisor 입력값은 **gRPC point-to-point in-band**(Redis 미경유 — env는 컨테이너 주입 전용이라 버스에 둘 이유 없음), Supervisor가 durable 저장·env 주입에만 사용. (pull 불요 — Supervisor가 이미 소유. 이전 pull>push 결론은 "Gateway가 입력 소유" 전제에 묶였던 것으로, Supervisor-소유로 전제가 바뀌어 **push가 정합**.)

**Supervisor narrow gRPC (Gateway → Supervisor)** — **와이어 확정·proto 초안 완료** → `packages/proto/supervisor.proto`(`SupervisorService` 6 RPC). 결정 반영: 엔트리=`Struct`(Gateway pass-through·카탈로그 스키마 비결합·§9 진화 수용), env=`map<string,string>`(non-empty=설정/회전·empty/부재=유지·clear 없음), 에러=하이브리드(**gRPC status=거부**: NOT_FOUND·ALREADY_EXISTS·FAILED_PRECONDITION(불가 전이)·INVALID_ARGUMENT(구조 위반=env_schema 밖 키·예약 env 덮어쓰기) / **응답 바디=검증 결과**: 내용 위반은 거부 아니라 `config_version`++ 저장 후 `state=VALIDATION_FAILED`+msg), `ExtensionState` enum(§8.2), Provision·GetConfig만 바디·나머지 `Empty`, Enable 성공≠running(비동기 관찰)·desired 멱등:

| RPC | 동작 |
|---|---|
| `AddCatalogEntry(entry)` | Gateway가 외부 카탈로그 서비스에서 fetch한 **엔트리(run-spec+manifest)**를 등록 → 엔트리 검증(name 유일·예약 코어명 충돌·image·schema) → `state='cataloged'` 행 생성. **Supervisor는 카탈로그 서비스 비접촉**(Gateway가 유일 fetch 주체) |
| `Provision(name, env)` | **env 전체 셋** 제출 → 정적 검증 → 저장 + `config_version`++ → `validated`/`validation_failed` 발행. **컨테이너 미기동**. 항목 **빈값 = 미적용(기존 유지)**, **clear 연산 없음**(키 집합은 카탈로그 고정, 회전만). **env는 카탈로그 `env_schema` 선언 키로 제한**(자유 키 입력·Supervisor 예약 env 덮어쓰기 불가 — §6·§7.3). volume은 사용자 입력 아님(카탈로그 `volume_spec`) |
| `Enable(name)` | desired=enabled → 컨테이너 생성·기동(저장된 env 주입 + `volume_spec` 관리볼륨 마운트) |
| `Disable(name)` | desired=disabled → 컨테이너 stop |
| `Remove(name)` | teardown + Supervisor 저장소 env·관리볼륨 **영구 삭제(deprovision)** |
| `GetConfig(name)` | **저장된 env 값 + 카탈로그(설명·스키마·`volume_spec`)** 반환(재조회·수정 화면 prefill). env 값을 **그대로 반환**(일반 가정 — write-only 아님) |

**인증 = 네트워크 세그멘테이션 격리(토큰 없음)**: Gateway→Supervisor gRPC는 **별도 S2S 토큰 인증을 두지 않고** 코어-코어 gRPC 균일 모델을 따른다(gateway→agent·matter 와 동일 — insecure dial, 신뢰경계=내부망 격리). Supervisor는 **core-net 한정·웹 미노출**이라 외부·확장(ext-net)에서 **이름조차 못 댄다**(auth.md §4 멤버십 격리).
- **인가 위치**: Remove=critical 등 인가는 **Gateway가 웹 인증·elevate로 집행**하고 Supervisor는 Gateway의 인가 결정을 신뢰한다(Supervisor 자체는 사용자 인가를 하지 않음 — §4). 토큰 검증을 빼도 이 경계는 불변(Supervisor는 원래 인가 주체가 아님).
- **caller 한정의 성격**: "Gateway만 호출"은 **네트워크 도달성·관례**이며 암호적 강제가 아니다(option 2 — 침해된 타 코어 서비스가 core-net에서 도달 가능하다는 잔여 위험을 단일 세대 단순성과 맞바꿈). 향후 강제가 필요하면 **Gateway↔Supervisor 전용 네트워크 세그먼트**로 격리(토큰 불요).

**재조회·수정 (사용자 입력 변경 — 중지 상태에서만)**: 운영 중 확장의 카탈로그 정보·자기 입력 env를 다시 확인·수정할 수 있다(volume은 사용자 입력 아님). 단 **수정(재-Provision)은 컨테이너 중지 상태에서만 허용**된다 — 흐름 = `Disable(stop) → GetConfig prefill(현재 값 표시) → 수정 → Provision(전체 셋 재검증·config_version++) → Enable(start)`. **`Provision`은 컨테이너 실행 중이면 `FAILED_PRECONDITION`으로 거부**(running 핫 재생성 경로 없음 — 상태머신에 running→provision 엣지 없음). **항목 빈값 = 미적용(기존 유지)**(clear 없음 — 키 집합은 카탈로그 고정; prefill로 현재값이 표시되므로 **값 제거·빈값화 불가, 회전(덮어쓰기)만**). env는 **일반으로 가정**해 현재값을 표시·편집한다(비밀/일반 미구분 — write-only·마스킹 없음, §7.1·`DESIGN §960`).

**반영·회전 = `config_version` (생성 시 1회 주입)**: env는 컨테이너 생성 시 1회 주입되므로 변경은 **재생성으로만** 반영된다. 수정이 중지 상태에서만 일어나므로(위), `Enable(start)`이 항상 최신 `config_version`로 새 컨테이너를 만들어 실행 중 컨테이너는 언제나 저장된 env와 일치한다. `config_version` 컨테이너 라벨은 **reconcile 무결성 백스톱** — Supervisor 재기동 시 실행 컨테이너 라벨 ≠ `supervisor.db`면 stale로 감지·재생성(핫 재생성 트리거가 아님).

**상태머신 (분리)**:
```
cataloged ─provision→ provisioned ─validate→ validated | validation_failed
                                                  │
                                          enable (resident)
                                                  ▼
                                     enabled → running ⇄ disabled (resident)
                                                  │           └─provision(재설정·중지 상태에서만)→ validated
                                     failed(실행 실패/unhealthy) → 표시 → 재시도/disable
   ▲ remove (critical)
```
- **검증 ≠ 실행 보장**: 정적 `validated`는 입력 완전성·이미지·자원 사전 점검일 뿐, 실제 실행 실패는 `failed`로 별도. 전 상태 Supervisor 소유, Redis `sys:extensions`=Supervisor 발행(Gateway 1-hop 표시).

**reconcile·복구**: reconcile은 gRPC 명령(동기) 외에 **Supervisor 기동 시 `supervisor.db`의 desired ↔ 컨테이너 런타임 actual(`config_version` 라벨 포함)을 대조**해 start/stop/recreate한다(자족 — Gateway·Redis 불요, `supervisor.db`가 durable 정본이라 Redis 비영속 X1과 무관). Redis 전체 유실(X2, `redis-keys.md §11.6`) 시 Supervisor가 owner로서 `sys:extensions`를 `supervisor.db`에서 재미러(+`sys:services`(ext) 재등록).

**종료 정책 — 부분 장애 vs 전체 종료(확정 2026-06-24)**: 확장 컨테이너 라이프사이클은 두 시나리오를 **명시 구분**한다. **(a) 부분 장애·Supervisor 단독 재시작/재배포 → 확장 유지**: `unless-stopped`(§57)+reconcile-on-boot의 존재 이유다. Supervisor만 바운스해도 확장은 무중단(HA Add-on 모델 §49). **가드레일: Supervisor 종료 경로(SIGTERM)에서 확장을 stop하지 않는다** — 그러면 매 재시작·재배포마다 확장이 끊겨 `unless-stopped`가 보장하는 무중단 속성이 파괴된다(정리 책임은 종료 경로가 아니라 래퍼에 둔다). **(b) 전체 의도적 종료(`docker compose down`·박스 정지) → 확장도 함께 정리**: 확장은 Supervisor가 docker.sock으로 만든 **sibling 컨테이너**(compose 비관리 — §8.5·§344)라 `docker compose down`이 **구조적으로 건드리지 못해 orphan으로 잔존**한다. 코어망·relay가 사라진 뒤에도 잔존 확장은 **놀지 않고 active spin** — heartbeat(5s 간격) 실패 경고 로그·gRPC 재연결 churn·예보 폴링이 **소비자 없이 외부 API를 계속 호출**(예: KMA→기상청)하며, ext-net도 in-use라 compose가 네트워크조차 못 지워 반쯤 찢긴 상태로 남는다. → **teardown 래퍼가 정리 주체**: 전체 종료는 **`Supervisor.Disable(enabled 전체)`(확장 stop) 후 `compose down`** 순서로 수행한다(Makefile 타깃/전용 CLI — 형태는 구현 시 확정). Docker도 Supervisor도 "Supervisor 재시작 중"과 "박스 전체 종료"를 **구분할 수 없으므로**(그 신호는 오케스트레이션 레이어에만 존재) orphan은 sibling 모델의 귀결이지 버그가 아니며, 정리를 종료 경로가 아닌 래퍼에 둔다. **개별 확장 1개의 teardown**(`Disable`/`Remove` 시 Supervisor의 `sys:services` HDEL·`sys:health` DEL·`service:down` 발행)은 §7.3 teardown 소유권 별도 — 본 항은 **시스템 전체 종료 시 확장 집단 처리**를 다룬다.

**인가 (§4 정합)**: provision·enable·disable·config 수정 = `omnihub:resident`. **remove만 `omnihub:critical`**(비밀 영구 삭제·파괴적, `/auth/token/elevate` PIN/MFA — `auth.md §2.5`, DELETE 기기/공간과 동급). 최초 enable에 별도 critical 승격·consent-once 비트 없음(코드 신뢰=카탈로그 단계 벤더 검증, enable=운영). 권한 매니페스트는 enable 화면 비-게이팅 표시(§4·§6).

**거부**: env in Redis(off-Redis 불변 — env는 컨테이너 주입 전용·Supervisor 소유, Redis에 둘 이유 없음). 비밀/일반 분류·write-only 마스킹(구분 불가 → 일반 가정, §7.1).

**구현 시 확정 가정**: ① Supervisor가 narrow gRPC 서버 노출 + 자체 durable 저장소(SQLite — `db-schema.md §8`) ② Gateway→Supervisor gRPC는 **네트워크 격리 단독**(토큰 없음 — option 2, gateway→agent/matter 동일 insecure dial). ③ `config_version` 컨테이너 라벨은 런타임(Podman/Docker) 라벨 기능. ④ 런타임 제어 = **Docker-compat Engine API**(Go `docker/docker/client`, 얇은 `Runtime` 인터페이스; 제품 Docker/Podman 미결이나 표면은 공통 — §57·§340).

### 8.5 카탈로그 엔트리 규격 (Supervisor 적재 — run-spec + manifest)

통합사업자가 제공·검증한 카탈로그는 **엔트리 배열**이고, 각 엔트리는 확장 1개의 **run-spec + 임베드 manifest**(자기완결 JSON)다. **전달 = 외부 확장 카탈로그 서비스(웹서비스, 향후 규격 확정 — §9)**: 세대주가 **관리 웹**에서 이 서비스가 제공하는 **설치 가능 목록**을 조회하고 설치할 확장을 **선택**하면, **Gateway가 그 엔트리(run-spec+manifest)를 외부 서비스에서 fetch해 narrow gRPC(`AddCatalogEntry`)로 Supervisor에 전달**하고, Supervisor가 검증·적재한다(`supervisor.db` `extensions` 행, `state='cataloged'` → 이후 provision). **Supervisor는 카탈로그 서비스에 직접 접속하지 않는다**(특권 컴포넌트 인터넷 격리 — Gateway가 유일 외부 fetch 주체; 이미지 registry pull은 컨테이너 런타임 경로로 별개, §9). **배포 시점 seed 파일이 아니다**(주문형 설치 — '벤더 사전 배치' 전제 폐기, §9). 따라서 supervisor.db 행은 **세대주가 선택·관리 중인 확장만**이고, **설치 가능 목록의 권위는 외부 카탈로그 서비스**다. 서명·레지스트리 검증은 §9 "논리 단위 검증 전제"(이번 버전 미구현). **카탈로그 서비스 자체의 규격(목록 API·조회·인증·엔트리 취득 경로)은 후속**(§9).

```jsonc
{
  "name": "kma",                       // canonical name = PK = sys:services {name}. [a-z0-9_]
  "version": "1.2.0",                  // 카탈로그 엔트리 버전(semver)
  "description": "기상청 날씨·공기질 확장",  // 사용자 표시
  "image": "registry.io/omnihub/kma@sha256:abc…",  // 인덱스 digest(불변·권장) 또는 태그(:1.2.3, 가변) — §8.5
  "resource_limits": {                 // 생략 가능 → Supervisor 기본값 강제(항상 bounded, §6)
    "cpus":   0.5,                     // CPU 코어 수(소수 — 런타임 --cpus)
    "mem_mb": 256,                     // 메모리 상한 MB(--memory)
    "pids":   128                      // 선택: PID 상한(fork-bomb 방지 --pids-limit)
  },
  "env_schema": [                      // 사용자 입력 env 키 선언(자유 키 불가·secret 플래그 없음·전부 일반)
    {
      "key": "KMA_API_KEY",            // ✅ env 변수명 [A-Z0-9_], Supervisor 예약 키 충돌 금지
      "label": "기상청 API 키",          // ✅ 입력 화면 표시명
      "required": true,                // ✅ 검증 통과 필수
      "type": "string",               // 선택(기본 string): string|number|bool|enum — UI·검증
      "values": ["hourly","daily"],   // enum일 때만(허용값)
      "default": "",                  // 선택: 선택 키 기본값(미입력 시)
      "description": "공공데이터포털 발급 키"  // 선택: 도움말
    }
  ],
  "volume_spec": [                     // 필요 볼륨 선언(Supervisor 관리 named volume — 사용자 입력 없음)
    {
      "name": "data",                  // ✅ 논리명(엔트리 내 유일)
      "container_path": "/data",       // ✅ 컨테이너 마운트 경로
      "read_only": false,              // 선택(기본 false)
      "size_mb": 512                   // 선택: 관리 볼륨 상한
    }
  ],
  "manifest": { /* … */ }              // extension-contract.md §3 capability manifest 그대로 임베드
}
```

**필드 규칙 (Supervisor 정적 검증 — `validated`/`validation_failed`)**:
- **`name`**: `[a-z0-9_]`, **PK·고정**(사용자·Supervisor 변경 불가 — §7.3 service-name 권위). 엔트리 간 유일 + **예약 코어 서비스명(`agent`·`matter`·`scheduler`·`gateway`·`ext-tools`)과 충돌 금지**(공유 `sys:services` HSET 충돌 방지). 충돌 시 **seed/검증 거부**(disambiguate 아님 — 포트만 Supervisor 할당, §7.3).
- **`image`**: **digest** 또는 **태그** 둘 다 허용.
  - **digest**(`@sha256:…`, 권장): **멀티아치 이미지 인덱스(manifest list) digest**를 가리킨다 — 런타임이 host 아키텍처(amd64/arm64)에 맞는 per-arch manifest를 인덱스 아래에서 선택(단일 digest가 아키텍처 무관). content-addressed라 **불변·재현**(검증 시점=실행 시점 동일성, D1 "불변 카탈로그"). per-arch manifest digest 직접 핀은 타 아키텍처에서 pull 실패 → image-pull 정적 검증에서 `validation_failed`.
  - **태그**(`:1.2.3`): **가변** — 벤더가 같은 태그를 재push하면 내용이 바뀔 수 있어 **동일성 미보장**(D1 벤더 신뢰 하 수용). 편의·롤링 업데이트용. (재현·불변이 필요하면 digest 사용.)
- **`resource_limits`**: 생략 시 Supervisor 기본값(`cpus=0.5`·`mem_mb=256`·`pids=128`) 강제 → **무제한 컨테이너 불가**(§6 자원한도 강제). 카탈로그는 예외만 선언.
- **`env_schema[]`**: `key`는 `[A-Z0-9_]`·**Supervisor 예약 env(신원토큰·relay 엔드포인트·listen 포트, §7.3) 충돌 금지**. `required` 미충족·`type`/`values` 위반 시 `validation_failed`. `type`은 UI·검증용(env는 컨테이너에 문자열로 주입). 사용자 입력은 **선언 키만**(자유 키 거부 — §6 env 격리). `default`는 **저장값이 없을 때(최초 provision)만 시드** — 이후 빈값=기존 유지(default 재적용 안 함).
- **`volume_spec[]`**: Supervisor가 enable 시 **관리 named volume**(`omnihub-ext-{name}-{vol.name}`)을 `container_path`에 마운트. **host bind·사용자 입력 없음**(§6 볼륨 격리). 데이터는 재시작·재생성에 유지, `Remove` 시 삭제.
- **`manifest`**: `extension-contract.md §3` 스키마(tools·context_contributions·events) 그대로. 확장은 `slot`만 선언하면 Supervisor가 `redis_cache_key`를 도출(§7.3·`extension-contract.md §3.1`).

**사용자 입력 vs 카탈로그 고정**: 사용자는 **`env_schema` 선언 키의 값만** 입력한다(`Provision(name, env)`). `image`·`resource_limits`·`volume_spec`·`manifest`는 **카탈로그 고정**(사용자 변경 불가). volume은 Supervisor 관리라 사용자 입력이 없다.

---

## 9. 후속 미결 (근거 있는 보류)

| 항목 | 내용 |
|---|---|
| 확장 카탈로그 서비스·레지스트리·서명 | **이번 버전 전제(미결 아님)**: 카탈로그 엔트리·이미지는 **논리 단위로 검증되었다고 가정**. **두 외부 엔드포인트**의 규격·인증·검증 출처는 **향후 확정** — ① **카탈로그 서비스**(설치 가능 목록·엔트리 제공 웹서비스): **Gateway가 browse·fetch**(인증 fetch가 엔트리 서명 대체 — §1), 선택 시 `AddCatalogEntry`로 Supervisor에 전달→`cataloged` 적재. ② **이미지 레지스트리**(OCI pull): 컨테이너 **런타임 경로**(Supervisor 제어). 검증된 엔트리만+인증 fetch 전제 하 D1 "마켓플레이스 아님" 성립(사전배치 아님). `§3/§6 allowlist`=런타임 강제점. 주문형 설치라 '벤더 사전배치'·배포 seed 폐기. 엔트리 포맷=§8.5. 상세는 신뢰모델 강화 시 구체화 |
| 카탈로그 재seed·버전 업그레이드 | 이미 provision된 확장을 새 `version`(env_schema 키 추가/삭제)으로 재seed 시 **기존 `env_json` ↔ 새 schema 마이그레이션 미정의**(이번 버전 이연 — 카탈로그 서명·레지스트리와 동급 전제). 현 안전 규약: `Remove`(deprovision) 후 재seed(사용자 env 재입력)만 보장. 자동 마이그레이션은 신뢰모델/버전정책 구체화 시 |
| relay 프로토콜 API 스펙 | **구현 완료** → `services/relay/`(Go) + `packages/proto/relay.proto`(`RelayService`: `PublishState/EmitEvent/Heartbeat`, gRPC 표준 status code, `Struct` 페이로드, 신원=gRPC metadata `x-ext-token`). PASETO v4.public 검증(공개키 `sys:supervisor:signing_key` 직독·kid-miss lazy 재읽기 디바운스·fail-closed)·확장별 토큰버킷 레이트리밋·payload 가드·slot/type charset 경계·state Hash(JSON_PER_FIELD `MULTI{DEL;HSET}`)·health 대행. 듀얼홈 compose(core-net+ext-net). 결정 반영: state 슬롯=**Hash**(JSON_PER_FIELD, `MULTI{DEL;HSET}` 전체교체), payload 가드=relay 설정 노브, ext 이벤트 trace 미부착(X5 — trace 부착=trigger_fired·notify:dispatch 2개 한정). **env 부트스트랩 변수·relay 포트 확정(§7.3)**: 예약 env 3종 고정 변수명 = `OMNIHUB_EXT_TOKEN`·`OMNIHUB_RELAY_GRPC`(=`relay:50055`, 정적 구성·ext-net service-name:port)·`OMNIHUB_LISTEN_PORT`; relay listen 포트=**50055**(`0.0.0.0` 바인딩, 듀얼홈 §145). **신원 토큰 확정(§5)**: **비대칭 Ed25519**(발급=Supervisor 개인키, 검증=relay 공개키 — issuer≠verifier 권한격리, relay 위조 불가). 클레임 최소(`iss·sub=service_name·aud·iat·kid`). 공개키 분배(B)=Supervisor 자가생성·`sys:supervisor:signing_key` 발행·relay 직독·fail-closed·kid 회전. 폐기=서명키 회전+재생성. 포맷 = **PASETO v4.public 확정**(alg-confusion 구조적 차단, Go `aidanwoods.dev/go-paseto`; JWT-EdDSA 기각 — 양 끝 1st-party라 생태계 이점 없음·alg 핀 부담만) |
| Supervisor 런타임 능력·하드닝 | 런타임 능력 요건(**core-net/ext-net 세그멘테이션**·service-name DNS·cgroups) 확정 + 타깃 가전 스파이크 검증(rootless 네트워크 가능 여부, **core-net이 host-gateway 우회로 확장에 노출되지 않는지 포함**). 컨테이너 하드닝 셋(userns-remap·cap-drop·seccomp) 확정 — **단 `seccomp` 는 의도적 미적용 결정(2026-06-23, §57 — 단일 세대엔 과도, Docker 기본 프로파일로 충분); 현 적용분 = cap-drop ALL·no-new-privileges·readonly-rootfs·tmpfs·userns 상속·리소스 한도**(`services/supervisor/runtime_docker.go`). **제어 API 표면 = Docker-compat Engine API 확정**(Docker·Podman 공통 표면, §57) — **제품 선택(Podman/Docker)만 검증 후 잔류**. (인터넷 egress FQDN 강제는 제거 — §6, 스파이크 범위 축소) |
| compose 네트워크 정합(2026-06-20) | **`control-net`→`core-net` 정정 완료**(compose=설계 정본 정합) + **`ext-net` 정의**(`name: ext-net` 고정 — Supervisor 가 docker.sock 으로 만드는 sibling 확장 컨테이너의 literal 부착명과 일치). Supervisor 가 **부팅·reconcile 시 ext-net 존재 보장**(`EnsureNetwork` — compose 미참조 네트워크 미생성 대비). **relay 듀얼홈**(core-net+ext-net) compose 편입 완료. **kma 의 ext-net 이주·relay 전환 완료(2026-06-20 E2E 실증)** — kma 는 Supervisor 가 카탈로그(`deploy/seeds/kma.json`)로 ext-net 에 실행, env(KMA_API_KEY·OMNIHUB_EXT_TOKEN·OMNIHUB_RELAY_GRPC) 주입, relay 경유로 `state:ext:kma:{slot}` Hash·`sys:health:kma` 발행. **kma→omnihub-redis NO ROUTE 실측**(D20 격리 완결). compose kma=build-only(`profiles:[extbuild]`, 기본 up 제외 — 이중 writer 방지). dev 카탈로그 seed=`tools/ext-seed`(§9 외부 카탈로그 서비스 대역) |
| Redis 전송(컨테이너) | **확정**: 제어망 Redis = 내부 TCP `omnihub-redis:6379`(`core-net` 전용, UDS 폐기 — `ipc-contracts.md §9`·`auth.md §4`). 격리=네트워크 세그멘테이션 |
| Redis ACL 승격 | relay 채택으로 필요성 대폭 감소. 3rd-party 신뢰 약화·민감 확장 시 재검토 |
| inter-service mTLS | 내부망 평문 TCP 방어심도 강화. **B안 CallTool 무인증 잔여 위험(피어 확장→확장 호출)을 폐색**(Agent를 유일 인증 호출자로) — §7.3 |
| ~~코드 후속: Agent 확장 health-gating~~ → **설계 확정(D23-6 X4)·코드 D22** | **설계 확정**: Agent가 확장을 코어와 동형으로 `sys:health:{name}` 게이팅한다 — **health-alive JOIN**(`sys:services` manifest ⋈ `sys:health:{name}`, health 키 존재 엔트리만 도구 노출+`context_contributions` 주입 활성화). 하드 크래시(`service:down` 불발)는 health TTL 만료가 신호 → 도구 unregister + context 드롭(stale-as-live 금지). 게이팅이 health 기준이라 **manifest reap과 디커플**(stale manifest 무해). 정본 `ipc-contracts.md §8.3·§8.4` · `svc-agent.md §1·§3`. **코드는 D22**(`services/agent/main.py` health 폴링 맵에 확장 추가). 영구 제거된 확장 manifest 능동 reap(relay 위생)은 여전히 별도 후속 |
| ~~코드 후속: events[] string→object~~ → **구현 완료(2026-06-23, 0cc13ab)** | 확장 manifest `events[]` = 객체 배열(`{type,…}`)·`context_contributions[].events` = 타입 참조(`extension-contract.md §3`·§8.5 게이트). Agent 소비자 `derive_manifest_event_channels`(`services/agent/main.py`)가 **두 형식 분기** — 확장 `{type}`→`omnihub:event:ext:{name}:{type}` 도출 / **코어(matter·scheduler)는 완성형 전체 채널 verbatim**. (9803abf 가 `{type}` 도출 전용으로 좁혀 코어 `trigger_fired`·`device:*` 구독이 누락된 회귀를 라이브 E2E 로 적발·정정 — `svc-agent.md §3`.) `payload_schema` 있는 항목은 파싱 핸들러(자동화 Matcher), 없는 항목은 무파싱 캐시 갱신 |
| notify audience 역할 타깃팅 | audience 지원값은 **`household \| user:{user_id}`** 로 확정(둘 다 `profiles` 캐시만으로 해석 — DESIGN.md D21 §21.1-6). **역할 타깃팅(예: owner만)** 은 role이 `profiles`에 없고 auth scope에 있어 보류 — Agent가 role을 알 경로(HomeContext에 role 적재 vs scope 조회) 확정 후 `role:{x}` 값 추가 — `automation-engine.md §1.5`·`DESIGN.md` line 402·565 |
| crash-loop 가시성 — **정본=`DESIGN.md D12`** (코어+확장 통합, 2026-06-24 · read-only pull 구현 완료 2026-06-25) | **확장 고유 각도(여기서 다루는 부분)**: 확장은 Docker `unless-stopped`(§57)와 Supervisor 10s reconcile(`Start`/recreate)의 **2중 재시작 경로**라 코어(compose 단일 경로)보다 재시작 churn 여지가 크다. 하드 크래시(`service:down` 불발)는 health TTL 만료가 liveness 신호(§8.3·X4). **통합 가시성 설계의 정본은 `DESIGN.md D12`(배포·프로세스 관리)** — 생산자=Supervisor read-only inspect(docker.sock, 코어+확장 통합 관찰)·신호=Docker `RestartCount`(heartbeat-flap 기각)·전달=on-demand `Supervisor.GetContainerStatus` RPC(`ipc-contracts.md §8.3`)·표면=`/admin/system`(`frontend.md §11-8`)·회로차단기 보류·Supervisor 역할 "확장 제어 + 전 스택 read-only 관찰자". **백엔드 구현 완료(2026-06-25)**: `GetContainerStatus` RPC + `GET /api/admin/system/containers`(admin:*). 잔여=프론트 표현·`container.crash_loop` 로그 event(이연, `logging.md §6-6`). |

## 10. Supervisor 로그 레벨·이벤트 태그 정책 (2026-06-25 — ✅ 구현 완료, event 태그 13·debug 강등 0)

> 전역 규약 = `CLAUDE.md` 로깅 규격 · 교차 서비스 비교 = `design/logging.md`. 레벨 floor = `LOG_LEVEL` env(기본 info, `shared-go` 구현 완료). 레벨 분포: info 14·warn 13·error 5·**debug 0**. **firehose 없음 — reconcile 루프(10s)가 이미 무로그**: `reconcileOne`은 전이(stale recreate·container start)·에러 시에만 로그, `syncRedis`/`PublishExtension`/`RegisterService`는 `lastSnap`/`lastReg` **변화 게이트**(평시 발행·로그 0). matter와 달리 주기 루프 내부 happy-path 로그가 설계상 부재.

**(1) debug 강등**: **없음**(강등할 firehose info 0개 — 이미 조용).

**(2) info 유지** (lifecycle 1회): `Starting OmniHub Supervisor` · `config loaded` · `supervisor.db opened (WAL)` · `container runtime initialized` · `SupervisorService gRPC listening` · `supervisor bootstrap complete` · `shutdown signal received, stopping` · `loaded existing Ed25519 signing key`.

**(3) 레벨 불변 + `event` 태그** (마일스톤):

| 메시지 | 레벨 | `event` |
|---|---|---|
| `catalog entry added` | info | `extension.cataloged` |
| `provisioned` | info | `extension.provisioned` |
| `extension container started` | info | `container.started` |
| `removed (deprovisioned)` | info | `extension.removed` |
| `config_version stale, recreating` | info | `container.recreating` |
| `generated new Ed25519 signing key` | info | `signer.key_generated` |
| `published Ed25519 public key` | info | `signer.key_published` |
| `reconcile failed` | **error** | `container.reconcile_failed` |
| `gRPC serve stopped` | **error** | `service.grpc_stopped` |
| 부팅 fatal(open-db/bootstrap-signer/runtime-init/listen) | **error**→exit | `service.startup_failed` |

**(4) 일반 warn/error** 재분류 없음 — ⚠️ 단 redispub best-effort warn 10종(`sys:extensions HSET/HDEL failed`·`extensions_changed publish failed` 등)은 `syncRedis`를 통해 **사이클·확장당** 경로에 있어, **Redis 지속 장애 시 warn 증폭**(평시 0) → rate-limit/dedup 여지(운영 판단).

**미구현·누락 주의**:
- **crash-loop 텔레메트리 read-only pull 구현 완료(2026-06-25)**: `ContainerInfo`에 `RestartCount`/`LastExitCode`/`LastFailedAt` 가산 + runtime `ListAll`(코어 compose 프로젝트 ∪ 관리 확장 열거, 자기 포함) + `Supervisor.GetContainerStatus` RPC + Gateway `GET /api/admin/system/containers`(admin:*). **`error`+`event:"container.crash_loop"` 로그 event 구현 완료(2026-06-25)** — reconcile tick(10s) 주기 관찰자(`crashLoopDetector`)가 전 스택 RestartCount 델타를 추적, 연속 K틱(env `SUPERVISOR_CRASHLOOP_TICKS` 기본 3) 증가 시 edge-trigger 1회 발화(`logging.md §6-6`).
- **Enable/Disable·Disable→stop 전이 무로그**(`SetDesired`+`kickReconcile`만) → `container.stopped` event 신설 고려(현재 누락).

---

## 11. 관리형 1st-party 서비스 클래스 — `managed` (D31, 설계 확정 2026-07-14 · 구현 ⬜)

> 최초 적용 대상 = **messenger 2종**(`messenger-telegram`·`messenger-discord`). 동기·messenger 측 규격 = `integration-messengers.md §7`, 추적 ledger = `DESIGN.md D31`.

**정의**: 확장(extension)과 **동일한 라이프사이클 기계**(Provision/Enable/Disable/Remove gRPC·상태머신 §8.2·`supervisor.db` durable 저장·desired↔actual reconcile·`sys:extensions` 발행·admin UI 표면)를 쓰되, **격리 프로파일이 다른** Supervisor 관리 컨테이너 클래스. "자격증명이 있을 때만 실행되는 1st-party 코어 인접 서비스"를 위한 것으로, provision-게이트 기동(토큰 미입력 = 영구 미기동)이 확장 모델과 정확히 일치하기 때문에 별도 메커니즘을 만들지 않고 클래스로 수용한다.

**코어/확장 판별 기준(§0)과의 관계**: messenger 는 "교체 가능한 도메인 공급자"(채널 어댑터)라는 점에서 확장의 성격을 갖지만, **relay 데이터 평면으로는 성립 불가**다 — relay 는 쓰기 전용(publish_state·emit_event·heartbeat)인데 messenger 는 Redis SUBSCRIBE/XREADGROUP/HGETALL(notify 소비·`messenger_routing` 투영·`messenger_active` 갱신)과 **`AgentService.Chat` gRPC 직접 호출**이 필요하고, 후자는 D4 불변식("확장은 집 상태·LLM에 직접 접근하지 않음")과 정면 충돌한다. → 확장 강등도, relay 구독/chat 프록시 신설(신뢰 모델 재설계)도 기각하고 **제3 클래스**로 분리한다.

**확장 대비 델타 (이 5개로 닫힘 — 나머지는 §8 전부 상속)**:

| 항목 | extension | managed |
|---|---|---|
| 엔트리 출처 | 외부 카탈로그 fetch / 수동 `AddCatalogEntry`(critical) | **Supervisor 코드 내장 상수(빌트인)** — `AddCatalogEntry`·외부 카탈로그 경로와 **절대 불결합**(임의 이미지가 core-net 에 오르는 경로 원천 차단, 아래 불변식) |
| 네트워크 | ext-net | **core-net** (Redis·agent gRPC 직접 도달 — 코어 서비스와 동급 신뢰) |
| 예약 env | `OMNIHUB_EXT_TOKEN`·`OMNIHUB_RELAY_GRPC`·`OMNIHUB_LISTEN_PORT` | **미주입** — 대신 run-spec 고정 env(`REDIS_ADDR=omnihub-redis:6379`·`OMNIHUB_AGENT_GRPC=agent:50052`) + 사용자 입력 env(`env_schema`) |
| `sys:services` 등록 | Supervisor HSET(manifest+주소) | **불요** — messenger 는 gRPC 서버가 없는 순수 클라이언트/컨슈머(Agent 가 dial 하지 않음). 포트 할당·manifest PUBLISH 도 불요 |
| health | relay `heartbeat` 대행 | **자가 SET** — 코어 서비스와 동형으로 `sys:health:{name}` 직접 갱신(현행 messenger 구현 유지) |

**불변식 (보안 경계)**: `managed` 엔트리는 **Supervisor 바이너리에 컴파일된 빌트인만** 존재한다. 어떤 gRPC 표면(`AddCatalogEntry` 포함)으로도 managed 클래스 엔트리를 추가·수정할 수 없다 — core-net 합류가 곧 Redis·Agent 직접 접근이므로, 이 클래스에 임의 image_url 이 들어오는 순간 §5~§7 격리 전체가 무의미해진다. 검증(§1 수동 entry 2중 방어)과 별개의 **하드 차단**이다.

**빌트인 엔트리 2종**:

```jsonc
// Supervisor 코드 상수 (개념 표기 — run-spec + env_schema, manifest 없음)
{ "name": "messenger-telegram", "class": "managed",
  "image_url": "omnihub/messenger:dev",              // 로컬 빌드 태그 (아래 이미지 공급)
  "command": ["python", "telegram_bot/main.py"],
  "env_fixed": { "REDIS_ADDR": "omnihub-redis:6379", "OMNIHUB_AGENT_GRPC": "agent:50052" },
  "env_schema": [ { "key": "TELEGRAM_BOT_TOKEN", "required": true,
                    "display": "Telegram 봇 토큰", "desc": "@BotFather /newbot 발급 토큰" } ] }
{ "name": "messenger-discord", "class": "managed",
  "image_url": "omnihub/messenger:dev",
  "command": ["python", "discord_bot/main.py"],
  "env_fixed": { "REDIS_ADDR": "omnihub-redis:6379", "OMNIHUB_AGENT_GRPC": "agent:50052" },
  "env_schema": [ { "key": "DISCORD_BOT_TOKEN", "required": true,
                    "display": "Discord 봇 토큰", "desc": "Developer Portal Bot 토큰 + Message Content Intent 활성화(N7)" } ] }
```

**흐름 (확장 §8.3 동형)**:
```
운영자: admin 웹 "메신저 연동" → 토큰 입력
  → Gateway(인증 resident): Supervisor.Provision("messenger-telegram", env)  (in-band gRPC, Redis 미경유)
  → Supervisor: 검증 → supervisor.db 저장(config_version++) → sys:extensions 발행 validated
  → [enable] → Supervisor: core-net 에 컨테이너 생성(env_fixed + 토큰 주입, 하드닝 §57 동일)
  → messenger 기동 → routing HGETALL 역색인 + consumer group 등록 + sys:health 자가 SET → 라이브
토큰 회전 = Disable → Provision(새 토큰, 중지 상태 재-Provision 규약 §8.4 그대로) → Enable
```

- **인가 (§4 그대로)**: provision·enable·disable = `omnihub:resident` / **Remove = `omnihub:critical`**(토큰 영구 삭제). 단 **Remove 는 deprovision(env 삭제)+teardown 만** 하고 **빌트인 엔트리 자체는 `cataloged` 로 회귀**(코드 상수라 삭제 불가 — 재-provision 으로 언제든 부활).
- **비밀 취급 (§7.1 그대로)**: 봇 토큰도 일반 env 가정(GetConfig 재조회·마스킹 없음). 유출 시 BotFather `/revoke`·Discord regenerate 로 외부 회전 후 재-Provision. `supervisor.db` 백업 암호화 권장 불변.
- **하드닝 (§57 동일)**: cap-drop ALL·no-new-privileges·read-only rootfs·tmpfs·자원한도·`unless-stopped`. 델타는 **네트워크 멤버십뿐**.
- **이미지 공급**: managed 이미지는 **로컬 빌드 태그**(`omnihub/messenger:dev`)를 참조한다 — compose 의 `messenger` 서비스 build 를 **빌드 스텝**(Makefile 타깃/`docker compose build` — 이미지 태그만 산출, up 대상 아님, kma `profiles:[extbuild]` 동형)으로 옮기고, Supervisor 는 managed 에 한해 **로컬 이미지 존재를 pull 대체 검증**으로 인정한다(단일 세대에 레지스트리 불요).
- **compose 이관**: `messenger-telegram/discord` compose 서비스·profiles 는 **제거**(소유권 Supervisor 이관 — 이중 writer 방지, kma 와 동일 결정). **전체 종료 teardown 래퍼(§8.4 종료 정책 (b))의 Disable 집단 처리에 managed 포함**(sibling 컨테이너 orphan 방지 — 확장과 같은 귀결).
- **토큰 부재 구조 부팅(현행 messenger) 유지**: 컨테이너가 provision-게이트라 평시엔 죽은 경로지만, env 주입 사고 시 fail-safe(경고 로그 + 구조 부팅)로 방어 계속.
