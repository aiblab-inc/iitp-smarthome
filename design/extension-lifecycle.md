# 확장 서비스 생명주기 설계 (Extension Lifecycle)

> 최종 업데이트: 2026-06-11
> 관련 문서: [extension-contract.md](extension-contract.md), [svc-ext-tools.md](svc-ext-tools.md), [ipc-contracts.md](ipc-contracts.md), [DESIGN.md](../DESIGN.md) D9·D19
> 상태: 설계 확정(D1~D6), 일부 항목 후속(§9)

---

## 0. 확장 서비스 정의

**확장 서비스 = 외부 도메인을 LLM Agent에 연결하는 어댑터이자, 사용자가 생명주기를 관리하는 대상.**

- **코어 vs 확장 판별 기준** = **"교체 가능한 도메인 공급자(provider)냐 vs 고정 플랫폼/인프라냐"**. ("외부 도메인 접촉"도 "항상 기동"도 기준이 아니다.)
  - **코어** = 교체 대상이 아닌 고정 플랫폼/인프라: `gateway`(엣지)·`matter`(프로토콜)·`scheduler`(시간)·**`ext-tools`(외부 도구 호스트 — 여러 MCP·webhook을 품는 멀티플렉서, 공급자가 아니라 호스트)**.
  - **확장** = 교체 가능한 도메인 capability 어댑터: `kma`(기상, 교체 가능), 입차·엘리베이터·헬스케어.
- **두 기능(선택적)**:
  - **① 정보 제공** — `context_contributions[]` + `events[]` → 공유 상태(Redis) → LLM 프롬프트·자동화 엔진·대시보드가 소비
  - **② 명령 수행** — `tools[]` + gRPC `CallTool` → Agent가 호출
- **자율 동작**(폴링·스케줄)은 확장 내부 구현 이슈(정의 범위 외).

> 정합성: 기존 R16 화이트리스트(`gateway,matter,weather,scheduler,ext-tools`)는 등급을 혼재시킨다. **코어 정적 목록 = `gateway/matter/scheduler/ext-tools`**, **확장(kma 포함) = relay 동적 인가**로 분리 완료(`design/risks.md` R16 갱신).

---

## 1. 공급/신뢰 모델 (D1)

**통합사업자(설치사·단지 IoT 벤더)가 해당 세대/단지용으로 확장을 프로비저닝·검증하고, 사용자는 enable/disable만 한다.**

- 마켓플레이스/오픈 설치 아님 → 서명·오픈카탈로그·대규모 샌드박스 불요.
- 신뢰 = 통합사업자 책임(운영자급). 입차/엘리베이터가 "단지 지원 시에만 존재"하는 특성과 정합.
- 5동사 매핑: **select**(제공된 카탈로그에서) + **enable/disable**(=run/stop). `install`/`delete`(코드 배치)는 통합사업자 몫.

### 1.1 신뢰 티어 (Trust Tier)

확장은 신뢰 티어에 따라 생명주기 머신러리 무게가 다르다. **둘 다 확장(교체 가능 도메인 어댑터)이며 둘 다 relay로 Redis 격리**한다. 차이는 Supervisor 게이트·L3 consent 여부뿐.

| | **Tier 1 — 1st-party 기본 확장** (예: KMA) | **Tier 2 — 3rd-party 도메인 확장** (입차·엘리베이터·헬스케어) |
|---|---|---|
| 공급 | OmniHub 번들 | 통합사업자 프로비저닝 |
| 생명주기 | **베이스 배포**(기본 활성, Supervisor 비관리) | **Supervisor 동적 게이트 컨테이너**(§3) |
| 사용자 인가 | L3 consent 불요(번들 신뢰) | 최초 enable=L3 consent(§4) |
| 샌드박스 강제 | 베이스 배포 설정 | Supervisor 강제(§6) |
| relay(Redis 격리, §5) | **유지** | 유지 |
| 교체 가능 | YES(타 기상 소스) | YES(벤더 교체) |

> §3·§4·§6의 Supervisor 게이트·L3·강제는 **Tier 2** 기준이다. Tier 1은 코어와 유사하게 베이스 배포되되, **확장 범주(교체 가능)이고 relay를 경유**한다.

---

## 2. 패키징/격리 단위 (D2)

**각 확장 = 독립 OCI 컨테이너.** 벤더가 런타임·의존성을 이미지로 패키징.

- 런타임·의존성·파일시스템 격리(벤더 간 충돌 없음), 깔끔한 생명주기(start/stop/rm), 네트워크 네임스페이스·자원제한.
- 선례: Home Assistant Add-on(Supervisor 관리 Docker 컨테이너).

---

## 3. 제어 평면 — Supervisor (D3)

**신규 코어 서비스 `omnihub-supervisor`가 컨테이너 런타임을 독점**한다.

- **런타임 능력 우선 + 컨테이너 하드닝**: 네트워크 정책·inter-container DNS·cgroups 자원제한 능력을 제공하는 런타임을 사용하고, 컨테이너는 **userns-remap·cap-drop·seccomp·read-only·network policy**로 격리한다. **rootless는 능력 요건 충족 시의 선택지(강제 아님)** — rootless의 네트워크/cgroups 제약이 §6 샌드박스·§7.3 주소 모델을 깎을 수 있어 능력을 우선한다.
- 컨테이너 제어 특권(docker socket=root 인접)은 **감사 가능한 단일 컴포넌트(Supervisor)에 국한**. 잔여 위험(rootful 데몬=root 인접 → Supervisor 침해 시 host root)은 Supervisor가 작고·narrow API·1st-party·소켓 접근 엄격 제한으로 완화(D1=A 신뢰 티어 하 수용).
- **narrow API**(Redis/gRPC): `enable / disable / remove / status`. Gateway가 인증(§4) 후 호출.
- **desired↔actual reconcile**: DESIRED(Gateway 소유)와 ACTUAL(컨테이너 running)이 다르면 start/stop. health 감시.
- **샌드박스 강제점**(§6): 이미지 카탈로그 allowlist 검증 + 네트워크 egress allowlist + 자원한도 + 자격증명 env 주입 + gRPC 주소 할당(§7).

> 특권(콜드패스, 런타임 제어)은 Supervisor에, 데이터 중계(핫패스)는 relay(§5)에 분리 — 단일 책임.

---

## 4. 인가 (D4) — 'consent once'

| 행위 | 권한 | 근거 |
|---|---|---|
| **최초 enable** | **L3** (`omnihub:admin:critical`, PIN/MFA 승격) | 벤더 코드에 집 상태·LLM 접근을 처음 허락하는 consent 순간 |
| 이미 승인된 확장 on/off 토글 | L2 (`omnihub:owner`) | 새 권한 부여 아님(운영) |
| disable | L2 | 능력 축소(안전) |

- 킬스위치 제거(DESIGN.md D9)로 무소비자였던 **L3가 확장 생명주기의 소비자**가 된다.
- 최초 enable 시 **권한 매니페스트(§6) consent 화면** 표시("이 확장은 X 외부서버 접근·Y 데이터 사용 요청").
- 상태에 "최초 승인 여부" 1비트 보관(consent 추적).

---

## 5. 데이터 격리 — Relay 중계 (D5)

**확장 컨테이너는 Redis UDS를 받지 않는다.** 비특권 코어 서비스 **`relay`**의 좁은 API로만 비동기 쓰기를 수행한다.

```
확장 → relay.register(manifest)        → relay가 HSET omnihub:services + PUBLISH service:manifest
확장 → relay.publish_state(state)      → relay가 omnihub:{name}:state 기록 (키=신원 도출)
확장 → relay.emit_event(type, payload) → relay가 PUBLISH omnihub:event:{name}:{type}
```

- **키를 확장이 정하지 않고 relay가 인증된 신원에서 도출** → 범위 밖 키를 **이름조차 댈 수 없음**(구조적 격리, Redis ACL보다 강함, ACL 계정 운영 부담 없음).
- relay = 중앙 정책 지점: **레이트리밋·페이로드 검증·1000자 가드·발행 감사**.
- Redis 스키마 의존을 relay가 흡수(확장은 Redis 키 컨벤션에 비의존).
- **Agent 소비 측(SUBSCRIBE/HGETALL)은 무변경** — relay는 확장→Redis **쓰기 경로**만 중계.
- **명령 경로(gRPC CallTool)는 relay 미경유** — Agent→확장 직접(핫패스 지연 회피, §7).

> 비특권 relay와 특권 Supervisor는 별도 서비스(콜드/핫 패스·단일책임 분리).

---

## 6. 권한 매니페스트 & 샌드박스 (D5)

확장은 카탈로그 항목에 **권한 매니페스트**를 선언한다: 외부 호스트, Redis 키 범위, 노출 툴, 자원 한도.

Supervisor 강제 수준(**B안**):
- **강제**: 네트워크 egress allowlist(선언 호스트만), 자원한도(CPU/mem) — 컨테이너 레벨.
- **컨벤션**: Redis 접근은 relay가 신원 도출로 보장(§5)하므로 별도 ACL 불요.
- 매니페스트는 L3 consent 화면을 구동.

> 3rd-party 신뢰가 약해지면 Redis ACL 등 추가 강제로 승격 가능(§9). 단 relay(§5) 채택으로 ACL 필요성은 대폭 감소.

---

## 7. 자격증명·네트워크·gRPC 주소

### 7.1 자격증명 (D6)
- 확장의 외부 연결 키(입차 API키 등)는 **통합사업자가 컨테이너 env로 프로비저닝**(D19 운영비밀 패턴, 사용자 비노출).
- 사용자별 외부 인증(헬스케어 계정 등)이 필요하면 **확장 내부의 OAuth**로 처리 — OmniHub는 사용자 자격증명을 보유하지 않는다.

### 7.2 인바운드 이벤트 — 각자 처리 = 아웃바운드 주도
- OmniHub 코어는 확장용 **공유 인바운드 경로도, 인터넷 인바운드 포트 노출도 제공하지 않는다.**
- 확장은 **아웃바운드 주도**로 외부 상태를 얻어 내부 이벤트로 발행:
  - **폴링**(KMA 방식, 준실시간) / **아웃바운드 지속연결**(벤더 클라우드 WebSocket·SSE 구독, 실시간 — 인바운드 포트 불요)
  - 인터넷 인바운드 webhook(외부→컨테이너 포트)은 **금지**.
- 예외: 외부 시스템이 **건물 LAN 내부**에 있어 LAN push가 필요하면, 권한 매니페스트에 **LAN 인바운드를 명시 선언**한 경우에만 Supervisor가 허용(기본은 아웃바운드 주도).

### 7.3 gRPC CallTool 주소 (컨테이너 내부 TCP)
- inter-service gRPC는 **격리된 내부 네트워크 TCP**(DESIGN.md '트랜스포트' 행 — 컨테이너 운영 기준).
- 확장은 자기 주소를 self-claim하지 않는다. **Supervisor가 신원에서 service-name+포트를 할당**하고 relay가 manifest `sockets.grpc="{name}:{port}"`에 등록.
- Agent는 manifest를 읽어 컨테이너 DNS service-name으로 직접 dial(기존 `host:port`→TCP 로직 무변경).
- 도달성은 Supervisor 네트워크 정책으로 통제(Agent→확장:port만, 외부 미도달). 평문 내부 TCP는 D1=A·단일 가전에 수용. mTLS는 후속 하드닝(§9).

---

## 8. 컴포넌트·상태머신·enable 흐름

### 8.1 컴포넌트

```
[통합사업자] 이미지 + 카탈로그(권한매니페스트) + 서비스 자격증명 프로비저닝
     │
[Gateway]    카탈로그·DESIRED 소유(SQLite→Redis) · enable/disable API · L3 인증 · consent 화면
     │ (narrow 호출)
[Supervisor] 특권·콜드패스 — 런타임 독점(하드닝 컨테이너) · reconcile · 샌드박스(네트워크·자원·주소·자격증명) 강제
     │
[확장 컨테이너] Redis 접근 없음. ┌ 동기: gRPC CallTool 서버(Agent가 내부TCP dial) — 명령
     │                          └ 비동기: relay API(register/publish_state/emit_event) — 정보
     ▼
[Relay]      비특권·핫패스 — 확장→Redis 쓰기 중계(키=신원 도출) · 중앙정책(레이트·페이로드·감사)
     │ HSET/PUBLISH
[Redis] ──► [Agent] manifest·이벤트 소비(읽기, 무변경)
```

### 8.2 상태머신

```
provisioned ──enable(최초 L3 / 이후 L2)──► enabled ⇄ disabled(L2)
   ▲                                          │
(deprovision, 통합사업자)              failed(start실패/unhealthy) → 사용자 표시 → 재시도/disable
```
**소유**: Gateway=DESIRED(declarative) · Supervisor=ACTUAL+reconcile · Redis `omnihub:extensions`=카탈로그+desired+status(대시보드 1홉 직독).

### 8.3 enable 흐름(최초)

```
세대주: [엘리베이터 확장 켜기]
  → Gateway: 최초 enable → L3 승격(PIN/MFA) + consent 화면(권한 매니페스트 표시)
  → 승인 → DESIRED=enabled (Gateway SQLite→Redis)
  → Supervisor: reconcile → 이미지 카탈로그 검증 → 컨테이너 생성
       (네트워크 egress allowlist + 자원한도 + 자격증명 env + gRPC service-name·포트 할당)
  → 확장 기동 → relay.register(manifest) → Agent: 툴·컨텍스트 동적 등록
  → 활성: "엘리베이터 호출"(명령, gRPC) + "도착 알림"(정보, 아웃바운드 구독→relay.emit_event→자동화)
```

---

## 9. 후속 미결 (근거 있는 보류)

| 항목 | 내용 |
|---|---|
| 카탈로그 등록·서명 | 통합사업자가 카탈로그 항목을 등록/검증하는 상세 절차 |
| relay 프로토콜 API 스펙 | `register/publish_state/emit_event` 메시지·전송(gRPC over 내부TCP) 규격 |
| Supervisor 런타임 능력·하드닝 | 런타임 능력 요건(네트워크 정책·DNS·cgroups) 확정 + 타깃 가전 스파이크 검증(rootless 네트워크 가능 여부). 컨테이너 하드닝 셋(userns-remap·cap-drop·seccomp) 확정. 제품 선택(Podman/Docker)은 검증 후 |
| Redis 전송(컨테이너) | 전면 컨테이너화 시 제어망 Redis 전송(UDS 공유볼륨 vs 내부TCP) — D12 `port 0` 정책과 함께 별도 결정 |
| Redis ACL 승격 | relay 채택으로 필요성 대폭 감소. 3rd-party 신뢰 약화·민감 확장 시 재검토 |
| inter-service mTLS | 내부망 평문 TCP의 방어심도 강화 옵션 |
