# Frontend 설계 (스켈레톤)

> 기술 스택: Vite + React + Vanilla CSS · **3종 독립 코드베이스 + 공유 컴포넌트 패키지 `@omnihub/ui`**(§1). 모바일 앱은 Capacitor 래핑.  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [auth.md](auth.md), [svc-gateway.md](svc-gateway.md)

---

## 1. 역할 — 3종 독립 클라이언트 (2026-06-18 확정)

OmniHub 프런트엔드는 신뢰 수준·인증 경로·역할이 다른 **3종의 독립 클라이언트**로 구성한다 — **각각 완전 별도 코드베이스 + 공유 컴포넌트 패키지**(기기 카드·제어 위젯·WS 클라이언트·디자인 토큰 등). 모두 Tyk API Gateway 뒤에서 JWT 인증 후 REST/WebSocket으로 통신한다.

| 클라이언트 | 단말 | 인증 | 역할 |
|---|---|---|---|
| **월패드 앱** | 세대 거치 공용 월패드/패드 | 기기 Client Credentials 자동로그인(대표거주자 autoGrant) + **chat 시 사용자 PIN 위임**(`auth.md §2.9`) | 기기 상태 보기 · 명령 제어 · 발화자 식별 chat |
| **관리자/사용자 웹** | 데스크톱/브라우저 | aib-auth Browser SDK OAuth(ID/PW) | 일반 사용자 대시보드 + Agent Chat(개인 세션 신원, PIN 위임 불요 §11-6) + 관리(`admin:*` scope) |
| **모바일 앱** | 개인 스마트폰(Capacitor) | Browser SDK OAuth + Passkey/생체 + presence(⬜ G2 미결 — incumbent: 홈 WiFi SSID+TTL, 지오펜스 iOS wake 보조) | 개인 제어 · 재실 presence · Matter 커미셔닝 네트워크 설정 · 민감정보 열람 |

```
각 클라이언트 → Tyk API Gateway (Port 8080)
                  ├── REST       /api/*    → Go Gateway
                  └── WebSocket  /ws       → Go Gateway → Agent gRPC Streaming (chat)
공유: @omnihub/ui (컴포넌트·WS 클라이언트·디자인 토큰)
```

> **재구성 완료(2026-06-18):** §2~§10의 단일 SPA 시절 서술을 3종 클라이언트로 재귀속 완료했다 — §2 와이드 그리드=**월패드 앱**, §3 chat WS·§5 데이터 소스·§7 MSW·§8 ICD 롤백 위젯=**공유**(`@omnihub/ui`/공통 계약), §9 마스킹=**단말별**(A 월패드 Masked / B 모바일·웹 Revealed), §10 커미셔닝 수신=**대시보드(월패드·웹)** + 설정은 모바일(§12). 클라이언트 전용 상세: 월패드=§2·§4·§9-A, 관리자/사용자 웹=§11, 모바일 앱=§12.

---

## 2. 월패드 앱 — 싱글 캔버스 와이드 그리드 레이아웃 (3종 #1)

> **귀속(2026-06-18):** 본 §2 와이드 그리드는 **월패드 앱**(3종 #1, §1)의 전용 레이아웃이다. 세대 거치 공용 단말로 화면 크기가 고정되어 있어 모바일 리플로우는 적용하지 않는다(개인 모바일 앱은 별도 코드베이스·자체 레이아웃 — §12). 관리자/사용자 웹은 전용 라우팅을 쓴다(§11).

세대에 거치된 대형 스마트 월패드(Wallpad) 환경에서 사용자에게 스마트 컨트롤 룸 느낌의 웅장하고 프리미엄한 UX를 제공하기 위해, 모든 도메인을 단일 뷰로 통섭하는 **"싱글 캔버스 와이드 그리드"** 구조를 채택합니다.

```
+-----------------------------------------------------------------------------------+
|  [OmniHub Logo]                     [Current Location Time]       [Weather Temp]  |
+-----------------------------------------------------------------------------------+
|  [좌측 열: Agent Chat Console]  | [중앙 열: Home Control Panel] | [우측 열: Family State]  |
|                                |                              |                          |
|  * LLM 에이전트 실시간 채팅     |  * 공간 탭 선택 (거실/안방)    |  * 가족 목록 & 권한 상태   |
|  * 스트리밍 토큰 대화창          |  * 매터 기기 카드 리스트       |  * OTP Telegram 페어링    |
|  * 에이전트 자동화 제안 팝업    |  * 기기 On/Off & 수치 동적조작 |  * 미할당 기기 알림       |
|                                |                              |                          |
+-----------------------------------------------------------------------------------+
```

### 1) 3대 기능 열(Column) 구성
*   **좌측 1열 (Agent Chat Console)**:
    *   WebSocket 기반의 실시간 LLM 에이전트와 대화하는 콘솔입니다.
    *   텍스트 스트리밍 토큰이 실시간으로 흐르며, 에이전트가 자동화 제안을 생성 시 대화 영역 바로 하단에 **[수락/거절] 인터랙티브 피드백 카드**가 토스트 팝업으로 밀려옵니다.
*   **중앙 2열 (Home Control Panel)**:
    *   가장 넓은 면적을 차지하는 실시간 기기 조작 패널입니다.
    *   상단의 공간 탭(거실, 안방, 주방)을 선택하면, 해당 공간에 등록된 매터 기기 카드들이 나열됩니다. 카드의 **타입 표시명은 `device_type`(Matter Device Type ID) → canon ko**(§5 명명·역할 모델, D25)로 정하고, **어떤 제어 위젯을 그릴지는 그 기기의 실제 cluster set**(능력의 진실)으로 구성(Compose)한다 — 타입(분류)과 능력(cluster)을 분리한다(`DESIGN.md` D25 §25.1, cluster-set으로 타입을 추측하지 않음).
    *   **역할(role)별 렌더링**(§5): `infra`(RootNode·Aggregator)는 **카드 미표시**, `controller`(무선버튼·디머스위치)는 제어 토글 대신 **자동화 트리거 소스**로, `sensor`는 상태 표시(+트리거), `target`(조명·블라인드·도어락 등)만 제어 위젯을 노출한다.
    *   토글, 밝기 슬라이더 등이 동작하며 조작 시 0.0초 만에 UI에 선반영(Optimistic UI)됩니다.
*   **우측 3열 (Family & System State)**:
    *   세대원 목록 및 각 세대원의 권한 상태(`omnihub:resident` / `omnihub:critical` 승격 여부)를 시각화합니다.
    *   신규 페어링되어 할당 대기 중인 **미할당 매터 기기 목록** 알림 배지와 함께, 개인 프로필 관리 창 내에서 본인의 Telegram 메신저 ID를 직접 등록(Self-assert)할 수 있는 계정 연동 폼을 제공합니다. (기존 OTP 발급 방식은 폐기됨)
    *   미할당 기기를 클릭하면 모바일 프로비저닝 창이 오버레이되도록 돕습니다.

### 2) 고정 와이드 캔버스 (월패드/태블릿 거치 전제)
*   월패드 앱은 **가로 1024px 이상 고정 거치 단말** 전제이므로 3열 와이드 그리드를 상시 노출하며, **스마트폰 리플로우(1열 스택)는 적용하지 않는다** — 개인 스마트폰은 별도 모바일 앱(§12)이 담당하기 때문이다(단일 SPA 시절의 `@media` 리플로우 폐기).
*   태블릿 거치(세대 보조 패드)는 월패드 앱과 동일 코드베이스로 와이드 그리드를 공유한다.

### 3) 거주자 전용 제어판 및 3중 보안 가드 (Resident Administration & Security)
공용 월패드에서의 오동작 및 악의적 조작을 방어하기 위해 **3중 보안 가드 구조**를 탑재합니다. (1단계 scope 렌더링은 3종 공통 원칙이고, 2단계 오버레이 모달은 월패드 전용 UX이며, 3단계 critical은 단말별로 분기한다 — 아래.)

*   **1단계: 스코프 기반 동적 UI 렌더링 (Scope-based Conditional Rendering) — 3종 공통**
    *   사용자 세션 시작 단계에서 활성화된 스코프(`user_scopes`)를 식별하여 프론트엔드 상태로 관리합니다.
    *   `omnihub:resident`가 결여된 외부/미등록 세션은 시스템 진입 자체가 원천 차단(403)되며, 기기 추가/삭제 및 고위험 제어와 관련된 컴포넌트는 `omnihub:critical` 스코프 보유 또는 2차 승격 인증을 수행하기 전까지 비활성화되거나 마운트되지 않도록 처리합니다.
*   **2단계: 거주자 관리 오버레이 모달 (Resident Control Modal) — 월패드 전용**
    *   와이드 싱글 캔버스의 UX 일관성을 유지하기 위해 (월패드에서는) 별도 분리된 어드민 페이지 라우팅을 배제하고, 설정 톱니바퀴 클릭 시 화면 정중앙에 웅장한 **"관리 대시보드 오버레이 모달"**을 슬라이딩 오픈합니다. (관리자/사용자 웹은 전용 라우팅을 쓴다 — §11.)
    *   이 모달 내부에서 **기기 배정(Space mapping) 및 한글 별칭 주입(label)**, **구성원 프로필 수정 및 메신저 계정(Telegram) ID 바인딩**, **job-proxy 기반 CCTV/백업 진행률 리포트 관찰** 등 모든 거주자 임무를 원스톱으로 안전히 처리합니다. (기존 단말 유실 시의 S2S 기반 세션 킬스위치는 백엔드 API 부재로 인해 전면 삭제되었습니다.)
*   **3단계: 고위험(critical) 재인증 장벽 — 단말별 분리 (2026-06-18 개정)**
    *   고위험 critical 작업(공간/기기 삭제, 게스트 도어 PIN 발급, 커미셔닝, **확장 삭제(remove/deprovision)**)은 `/auth/token/elevate`(**PASSWORD / MFA / PASSKEY**)로 얻는 5분 `omnihub:critical` 임시 승격을 요구합니다.
    *   ⚠️ **PIN은 승격에 쓸 수 없습니다**(v0.11.0 — PIN=위임/신원 전용). 따라서 **공용 월패드는 critical을 지원하지 않습니다** — 월패드는 baseline 보기/제어 · 본인 민감정보 열람(§9, PIN 신원) · 발화자 식별 chat(§2.9) 전용입니다. 자녀·손님이 공용 월패드에서 파괴적/물리 명령을 내릴 경로 자체가 없습니다.
    *   *개인 모바일 앱(Capacitor)*: 네이티브 생체(**Passkey** FaceID/지문) elevate 서명으로 critical 승격을 수행합니다.
    *   *관리자/사용자 웹*: **PASSWORD** 또는 **MFA(TOTP)** elevate로 critical 승격을 수행합니다.


---

## 3. 채팅 & 실시간 WebSocket 프로토콜

```
연결: wss://gateway/ws                          ← Keyless 연결 (URL에 보안 정보 없음)

[핸드셰이크: 연결 오픈 직후 5초 이내 송신 필수]
송신 (인증):
  { "type": "auth", "token": "<auth-server로부터 발급받은 일회용 OTT>" }
  ※ 인증되지 않은 연결은 5초 후 서버에 의해 강제 종료됩니다.

[주기 재인증: 매 ~15분마다 조용히 실행]
송신 (재인증):
  { "type": "auth", "token": "<새롭게 발급받은 일회용 OTT>" }
  ※ 재인증 누락 시 세션 창 만료로 연결이 종료됩니다.

송신 (채팅):
  { "type": "chat", "message": "거실 불 꺼줘", "session_id": "debug-sess" }

수신 (채팅 스트리밍 토큰):
  { "type": "chat", "token": "거실" }
  { "type": "chat", "token": " 조명을" }
  { "type": "chat", "done": true }

수신 (에러 발생 시):
  { "type": "chat", "error": "에러 내용" }

수신 (자동화 제안 푸시):
  { "type": "automation_suggestion", "id": "sug-001", "text": "매일 밤 11시 거실 소등 규칙을 추가할까요?" }

수신 (기기 상태 실시간 변경 푸시):
  { "type": "device_state", "node_id": "node-0001", "ep": 1, "attribute": "onOff", "value": 0 }

수신 (확장 라이프사이클 상태 변경 푸시 — 대시보드, §11-5):
  { "type": "extensions_changed", "name": "kma", "extension": { /* sys:extensions[name] 스냅샷: catalog/desired/actual/status/config_version */ } }
  { "type": "extensions_changed", "name": "kma", "removed": true }   // Remove(deprovision) 시
```

> Gateway→대시보드 WS 푸시 전체: `chat`·`automation_suggestion`·`device_state`·`unassigned_changed`(§10-A)·`commissioning_result`(§10-B)·`extensions_changed`(§11-5).

---

## 4. 인증 & 인가 흐름

*   **일반 브라우저/모바일 환경**: `aib-auth` Browser SDK를 통해 대화형 OAuth 2.0 로그인(ID/PW)을 수행하여 사용자 JWT 토큰을 취득합니다.
*   **공용 월패드(Wallpad) 환경 (자동 로그인)**:
    *   Vite 환경변수 또는 디바이스 판정이 `WALLPAD`인 경우, 사용자 직접 로그인 과정을 우회하고 월패드 자체 자격증명(Client Credentials)을 사용해 백채널로 `POST /api/auth/token`을 호출하여 기기 전용 S2S JWT를 발급받습니다.
    *   획득한 S2S JWT를 Bearer 토큰으로 하여, 일회성 웹소켓 티켓 요청(`POST /api/auth/ott/issue`) 시 `{ "scope": "tmp:auth:ws:execute", "auto_grant": true }`를 주입하여 대표 거주자 권한(`omnihub:resident` scope)이 자동으로 위임 및 매핑된 OTT 티켓을 획득해 WebSocket 자동 연결을 이룹니다.
    *   **단 이 autoGrant·대표거주자 경로는 기기 기본 보기/제어(및 `device_state` 실시간 푸시)용**이다. **chat은 발화자 식별을 위해 사용자 PIN 위임 경로**(가족 선택 + PIN → Gateway `POST /api/wallpad/chat-auth` → PIN 위임 토큰 → OTT)를 거쳐 **실제 사용자 신원**으로 연결한다(정본 `auth.md §2.9` PIN 위임 흐름).
*   **공통 인가 게이팅**:
    *   API Gateway(Tyk) 및 Go Gateway는 `X-User-Scopes`에 들어있는 스코프 목록을 단일 인가 근거로 삼습니다.
    *   일반 제어 및 대시보드 조회 화면은 `omnihub:resident` 스코프(거주자 기본 권한)만으로 통과되나, 기기 삭제/추가/게스트 PIN 등의 고위험 행위는 `/auth/token/elevate`(**PASSWORD/MFA/PASSKEY** — PIN 불가, v0.11.0)로 얻은 `omnihub:critical` 스코프를 추가로 획득하는 일시적 승격(Elevation) 흐름을 따릅니다. **단 이 critical 승격은 개인 모바일 앱·관리자 웹에 한정**되며, **공용 월패드는 critical 미지원**입니다(§2 3)-3단계).

---

## 5. 대시보드 데이터 소스

| 항목 | API 엔드포인트 | 요구 스코프 |
|---|---|---|
| 공간 목록 | `GET /api/spaces` | `omnihub:resident` |
| 기기 상태 | `GET /api/devices` | `omnihub:resident` |
| 날씨 | `GET /api/weather` | `omnihub:resident` |
| 기기 수동 제어 | `POST /api/devices/control` | `omnihub:resident` |
| 자동화 규칙 목록 | `GET /api/automation/rules` | `omnihub:resident` |
| 자동화 제안 목록 | `GET /api/automation/suggestions` | `omnihub:resident` |
| 기기 타입 canon | `packages/device-canon/device-types.json`(정적 공유 파일, 빌드 번들/공개 에셋) | — |

### 기기 명명·역할 모델 (D25, 2026-06-20 반영)

`DESIGN.md` D25 §25.1~25.4 정합. 프론트는 기기를 **식별자(고정)·표현(지역화)·역할(파생)** 3축으로 다룬다.

*   **타입 표현 = canon 친화명.** `GET /api/devices`의 각 기기(assigned reg·unassigned 카탈로그 모두)는 **`device_type`(숫자, Matter Device Type ID)**를 담는다. 프론트는 정적 canon `device-types.json`(`device_type_id → {en, ko}`)을 로드해 **ko를 사용자 표시명**으로 쓴다(`257→밝기조절 조명`, `514→블라인드`). 키는 **device_type_id 공간**이며 **cluster_id가 아니다**(예: 514=블라인드 device_type ≠ cluster 258). canon-miss/미번역은 en 폴백 → 일반 라벨로 graceful degrade. 인스턴스 사용자 라벨(`label`)이 있으면 그것이 우선, 없을 때 canon ko 폴백.
*   **표시 우선순위**: ① 사용자 `label`(있으면) → ② canon ko(`device_type`) → ③ en → ④ 일반 라벨. **cluster-set으로 타입명을 추측하지 않는다**(§25.1 — 구 추론 폐기).
*   **역할(role) = cluster set 파생**(표시 힌트는 device_type, 능력 진실은 cluster). 카드 렌더링·필터 정책:
    | 역할 | 판별 | 프론트 처리 |
    |---|---|---|
    | `target`(제어 대상) | OnOff·LevelControl·WindowCovering(258)·DoorLock(257)·Valve·Thermostat 등 제어 server cluster | 제어 위젯 노출 + chat 제어 |
    | `controller`(입력) | Switch(59)/이벤트 방출 | **제어 토글 없음** — 자동화 트리거 소스로 표시(아래) |
    | `sensor`(관측) | 측정 cluster만 | 상태 표시(+트리거 소스) |
    | `infra`(은닉) | 제어/측정 cluster 없음(RootNode·Aggregator) | **카드 미표시** |
*   **controller = 자동화 트리거(Matter 바인딩 미채택, §25.2).** "이 버튼으로 저 기기 켜기"는 **기기 직결 바인딩이 아니라 자동화 룰**(트리거=버튼 Switch 이벤트, 액션=대상)로 만든다. 자동화 규칙 편집 UI(§11-2)는 controller 기기를 **트리거 소스 후보**로 노출하며, 액션 대상 범위는 Matter 기기에 국한되지 않는다(자동화 액션 공간 = `control`·`direct_control`·`notify` 등). 별도 바인딩 UI는 두지 않는다.

---

## 6. 의사결정 사항 및 미결 사항

* **대시보드 실시간 갱신 방식 (확정)**: **WebSocket 실시간 푸시(WebSocket Push)** 방식을 사용한다. Gateway가 Redis 기기 상태 변경을 감지하면 연결된 클라이언트 WebSocket 채널로 `device_state` 이벤트를 즉각 브로드캐스트하여 0.1초 만에 화면 UI를 동화한다.
* **기술 스택 확정 (확정)**: **Vite + React + Vanilla CSS** · 3종 독립 코드베이스 + 공유 `@omnihub/ui`(§1). 모바일은 Capacitor 네이티브 래핑.
*   **Passkey 등록 UI 흐름 (미결)**: aib-auth WebAuthn 연동 규격 구체화 필요.
*   **모바일 앱 = Capacitor 네이티브 (확정)**: 단일 SPA의 반응형 리플로우/PWA 오프라인 방식은 폐기하고, 개인 모바일은 별도 Capacitor 앱(§12)으로 구현한다(네이티브 생체·Matter SDK·presence 백그라운드 wake 의존).

---

## 7. MSW (Mock Service Worker) 격리 개발 및 E2E QA 사양 (D23-6)

백엔드 인프라가 미작동하는 상태에서도 프론트엔드 UI/UX, 글래스모피즘 CSS 스타일링, 실시간 차트/스트리밍 렌더링 성능을 독립적으로 QA 완료하기 위해 **MSW v2** 기반의 독립 모킹 환경을 적용합니다.

### 1) REST API Mocking 핸들러 사양 (`mocks/handlers.ts`)

*   **`GET /api/spaces` (공간 목록)**
    *   반환값: `[ { "id": "space-living", "name": "거실" }, { "id": "space-bedroom", "name": "안방" } ]`
*   **`GET /api/devices` (기기 목록)**
    *   반환값: `assigned` 기기 리스트. 각 기기는 **`device_type`(canon 키, §5 명명·역할 모델) + `clusters`(능력)**를 함께 담아 canon ko 해소·역할 분기·제어 위젯 구성을 모두 테스트 가능케 한다. cluster ID는 Matter 표준을 정확히 사용한다(혼동 주의: device_type ≠ cluster_id):
        *   조명 — `device_type: 256`(OnOffLight→"조명"), clusters `{6: OnOff}` (디밍형이면 `device_type: 257`·clusters `{6, 8(LevelControl)}`)
        *   도어락 — `device_type: 10`(DoorLock→"도어락"), clusters `{257: DoorLock}` *(구 mock `cl:101` 은 오류 — DoorLock cluster = **257**)*
        *   온습도센서 — `device_type: 770`(TemperatureSensor→"온도 센서"), clusters `{1026: TemperatureMeasurement, 1029: RelativeHumidityMeasurement}`
        *   블라인드 — `device_type: 514`(WindowCovering→"블라인드"), clusters `{258: WindowCovering}` *(구 mock `cl:8` 은 오류 — cl:8=LevelControl/밝기, WindowCovering cluster = **258**)*
*   **`GET /api/automation/rules` (자동화 규칙 목록)**
    *   반환값: 가상의 자동화 규칙 객체 배열.
*   **`POST /api/automation/rules` / `PATCH /api/automation/rules/:id`**
    *   반환값: 인메모리 배열 상태를 변환하고 변경된 규칙 객체 반환.

### 2) WebSocket Mocking 및 스트리밍 시뮬레이션 사양

MSW의 `ws` 모듈을 이용하여 게이트웨이 웹소켓 엔드포인트(`ws://localhost:8080/ws`)를 가로채고(Intercept) 실시간 이벤트를 시뮬레이션합니다.

*   **인증 및 타임아웃 모사 (D23-2 G4)**
    *   웹소켓 연결 오픈 후 **5초 이내**에 클라이언트로부터 `{ "type": "auth", "token": "..." }` 메시지가 전송되는지 감시합니다.
    *   5초가 경과해도 인증 메시지가 없으면 워커가 강제로 연결을 종료(`close(4003)`)하여 실제 게이트웨이의 보안 동작을 검증합니다.
*   **실시간 채팅 스트리밍 모사**
    *   클라이언트가 `{ "type": "chat", "message": "..." }` 메시지를 전송하면, 워커는 150ms 간격으로 스트리밍 토큰 조각을 응답 송신합니다.
    *   패킷 순서:
        1. `{ "type": "chat", "token": "에이전트가" }`
        2. `{ "type": "chat", "token": " 요청하신" }`
        3. `{ "type": "chat", "token": " 제어를 실행했습니다." }`
        4. `{ "type": "chat", "done": true }`
*   **자동화 제안 팝업 테스트**
    *   사용자가 채팅창에 **"제안"** 또는 **"추가"**라는 단어를 포함해 전송할 경우, 스트리밍 토큰 송신 직후 가상의 자동화 제안 카드 패킷을 전송해 UI 팝업을 연동 테스트합니다.
        *   `{ "type": "automation_suggestion", "id": "sug-mock-001", "text": "매일 저녁 11시 거실 소등 규칙을 자동 생성할까요?" }`
*   **무작위 상태 변경(Telemetry) 시뮬레이션**
    *   인증 완료 상태가 유지되는 동안, 워커는 매 10초마다 무작위 타이머를 구동하여 가상 기기의 온/오프 상태나 센서 수치(예: 거실 온도 $24.5^\circ\text{C} \rightarrow 25.1^\circ\text{C}$)를 브로드캐스트합니다.
        *   `{ "type": "device_state", "node_id": "node-0001", "ep": 1, "attribute": "onOff", "value": 1 }`
        *   이를 통해 프론트엔드가 실시간 푸시 패킷을 정상 수신해 화면의 컴포넌트 상태를 리액티브하게 변경(0.1초 선반영)하는지 검증합니다.

---

## 8. ICD (Intermittently Connected Device) 지연 제어 및 Optimistic 롤백 UI 설계 (D23-6)

> **귀속(2026-06-18):** 본 상태 머신·롤백 엔진은 **공유 컴포넌트 패키지 `@omnihub/ui`의 기기 제어 위젯**에 구현하여 3종 클라이언트(월패드·웹·모바일)가 동일하게 재사용한다(§1). 클라이언트별 중복 구현 금지.

배터리 구동형 매터 기기(ICD)의 지연 통신 상황에서 오동작을 예방하고 일관된 상태 변화 피드백을 제공하기 위해, 기기 제어 위젯은 **Optimistic UI 갱신** 및 **비동기 롤백 상태 머신**을 탑재하여 제어합니다.

### 1) 기기 카드 컴포넌트 상태 머신 (Component State Machine)

각 기기 제어 노드(`node_id:endpoint_id:attribute` 복합 키)는 다음과 같은 UI 렌더링 상태를 전이합니다.

```mermaid
stateDiagram-v2
    [*] --> IDLE : 초기 렌더링 (캐시 상태 반영)
    IDLE --> PENDING : 사용자 조작 발생 (Optimistic 즉시 갱신 + 소켓 송신)
    PENDING --> IDLE : 타임아웃 전 WS device_state 수신 성공 (타이머 폐기)
    PENDING --> ROLLBACK : 타임아웃 만료 또는 제어 실패 패킷 수신
    ROLLBACK --> IDLE : 이전 상태 복구 완료 및 에러 토스트 노출 (3.5s 후 자동 복구)
```

1.  **`IDLE` (대기 상태)**
    *   현재 백엔드(Redis 캐시 및 DB)의 동기화 상태와 일치하며 추가 애니메이션이 없는 표준 렌더링 상태.
2.  **`PENDING` (지연 대기 상태)**
    *   사용자가 토글을 클릭하거나 슬라이더를 옮기면, 상태를 화면에 즉각(0.0초 선반영) 반영하되, 최종 상태 보고(`device_state`)가 도달하기 전까지 기기 카드를 지연 대기 상태로 유지합니다.
3.  **`ROLLBACK` (상태 복구 상태)**
    *   제어 실패 또는 타임아웃 만료 시, UI 상태를 조작 이전의 값(`prevValue`)으로 강제 롤백하고 상태를 정리하는 과도기 상태.

### 2) UI/UX 시각적 피드백 규격

*   **컴포넌트 비활성화 (Control Locking)**
    *   `PENDING` 상태가 유지되는 동안, 해당 기기 카드의 스위치, 슬라이더, 제어 버튼 영역은 **조작 불가(disabled/pointer-events-none)** 상태로 잠금 처리되어 사용자의 불필요한 연속 중복 클릭을 방지합니다.
*   **대기 오버레이 애니메이션 (Visual Overlay)**
    *   `PENDING` 상태 동안 해당 카드 내부 또는 제어 토글 상단에 **부드럽게 회전하는 반투명 CSS 로딩 스피너(Spinner)** 또는 **오버레이 펄스(Pulse) 애니메이션 효과**를 겹쳐 그려, 시스템이 통신 지연 상태에 있음을 인지시킵니다.
    *   Vanilla CSS 트랜지션을 주어 스피너 노출 및 흐림(Blur) 처리가 이음새 없이 페이드인/아웃되도록 마감합니다.

### 3) 타임아웃 예외 처리 및 롤백 엔진 동작 사양

*   **타임아웃 감지 타이머 작동**
    *   기기 제어 패킷(`type: "control"`) 송신 즉시, 브라우저 런타임 메모리의 `pendingRef` 맵에 `setTimeout` 타이머와 이전 상태 값(`prev`)을 등록합니다.
    *   **임계 시간(Timeout Deadline)**: 기본 **2.0초**를 기준선으로 하되, 기기 유형이 수면 주기(Sleep Cycle)가 긴 ICD인 경우 최대 **5.0초**까지 유동적으로 타이머 시간을 조절 적용합니다.
*   **성공 케이스 (WS Telemetry 선도착)**
    *   제한 시간 내에 WebSocket을 통해 해당하는 `node_id`, `ep`, `attribute`가 매칭되는 `{ type: "device_state", value: ... }` 패킷이 수신되는 경우:
        *   등록된 `setTimeout`을 클리어하고 `pendingRef`에서 제거합니다.
        *   스피너를 걷어내고 기기 카드를 정상 `IDLE` 상태로 복귀시킵니다.
*   **실패 케이스 (타임아웃 만료 또는 에러 수신)**
    *   제한 시간이 경과하도록 매칭되는 패킷이 도착하지 않거나, 소켓으로 `{ type: "chat", error: "..." }` 등의 직접적인 에러 패킷이 반환될 경우 타이머 핸들러가 가동됩니다.
        1.  `setStates`를 호출하여 UI 컴포넌트의 수치/상태값을 조작 이전의 캐싱 데이터(`prev`)로 즉시 되돌립니다 (Optimistic 롤백).
        2.  에러 토스트 알림창(`showToast`)을 띄워 사용자에게 실패 원인을 통보합니다 (예: `"[안방 조명] 응답 없음 - 이전 상태로 복구"`).
        3.  `pendingRef` 맵에서 해당 기기 트랜잭션 키를 제거하고 잠금을 해제합니다.

---

## 9. 세대원 프로필 민감정보 가림막(마스킹) 및 단말 환경별 보안 노출 정책 (D23-6)

[design/member-profiles.md](file:///Users/wempi/Documents/nextomnihome/design/member-profiles.md) 및 [design/auth.md §2.8](file:///Users/wempi/Documents/nextomnihome/design/auth.md)에 통합 관리되는 세대원의 극비 민감 정보(건강 상태, 복약 정보, 의존 수준 등)가 공용 거실 월패드 단말에 무방비 노출되는 사생활 침해 사고를 방어하기 위해 단말 환경 기반의 **민감정보 노출 통제 가드**를 적용합니다.

### 1) 단말 환경 식별 (Device Context Detection)

단말 성격은 **3종 코드베이스 자체로 구분**된다(별도 빌드, §1) — 단일 SPA 시절의 런타임 분기가 아니라 빌드 단위 분리다.

1.  **공용 월패드 (Shared Wallpad — 3종 #1)**
    *   *식별*: 월패드 앱 빌드(`VITE_DEVICE_TYPE === 'WALLPAD'`). 공용 단말이므로 **Default Masked**(아래 A).
2.  **개인 모바일 앱 (Personal Mobile — 3종 #3)**
    *   *식별*: Capacitor 런타임(`@capacitor/device`) 또는 모바일 빌드. 기기 잠금(Passkey/생체) 통과 개인 단말이므로 **Auto Revealed**(아래 B).
3.  **관리자/사용자 웹 (3종 #2)**
    *   *식별*: 웹 빌드. 강인증(OAuth+MFA/패스키) **개인 로그인 세션**이므로 모바일과 동급으로 본인 데이터 **Auto Revealed**(B 정책 준용). 단, 공용 PC 우려가 있는 환경은 운영 정책으로 무활동 타임아웃 재마스킹을 적용할 수 있다.

### 2) 단말별 노출 통제 및 마스킹(Masking) 규격

#### A. 공용 월패드(Wallpad) 환경 렌더링 정책 (Default Masked, 신원 기반 해제 — 2026-06-18 개정)
*   **시각적 마스킹 처리**:
    *   세대원 카드 및 프로필 편집 팝업창에서 이름, 닉네임, 아바타 사진은 일반 노출하되, **복약 정보, 인지/장애 등급, 극비 메모** 영역은 텍스트를 `***`로 숨기고 CSS **블러(Blur) 필터 효과(backdrop-filter: blur(8px))**와 함께 자물쇠 잠금 배지를 오버레이 렌더링합니다.
*   **잠금 해제 = 본인 PIN 신원 확립 (identity-first)**:
    *   ⚠️ **v0.11.0 정합**: aib-auth PIN은 위임(`/internal/token/pin`)·신원 전용이며 **승격(elevate)에 쓸 수 없다**. 구 "PIN→`/auth/token/elevate`→`omnihub:critical`" 방식은 폐기한다. 더불어 critical은 household 전체 게이트라, 구 방식은 **공용 단말에서 전 세대원 민감정보가 일괄 노출되던 프라이버시 구멍**이 있었다.
    *   사용자가 잠긴 민감 영역을 터치하면 **"본인 선택 + 6자리 PIN"** 패널을 띄운다 → Gateway PIN 위임(chat과 동일 메커니즘, `auth.md §2.9`)으로 **사용자 신원을 확립**한다.
    *   확립된 사용자 **본인의 민감정보만** 평문 노출/편집을 허용한다. **타 세대원 민감정보는 계속 마스킹**(공용 단말 프라이버시 보존). 타 세대원 열람(보호자/돌봄)은 `auth.md §2.6` groups 확장으로 이연(현재 미구현).
    *   **자동 재마스킹**: 무활동 타임아웃 또는 세션 종료 시 즉시 `Masked` 상태로 복원한다. (critical 토큰 미사용 — 본인 데이터 열람은 baseline 신원 기반이며, 월패드는 critical 자체를 지원하지 않는다 — §2 3)-3단계.)

#### B. 개인 모바일 기기(Mobile) 환경 렌더링 정책 (Auto Revealed)
*   **즉시 노출 허용**:
    *   이미 스마트폰 기기 자체 잠금(Passkey, FaceID, 지문 등) 통과 및 활성 모바일 세션 정보가 입증된 개인 기기 환경에서는, 별도의 오버레이 잠금 없이 **모든 민감 정보의 상시 노출 및 편집 입력을 즉시 허용**합니다.
    *   모바일 환경에서도 앱이 비활성화(Background)된 후 다시 포그라운드로 복귀할 시점에는 안전을 위해 1회성 네이티브 생체 인식 재검증 팝업을 거치도록 설계합니다.

---

## 10. 실시간 기기 발견 및 커미셔닝 결과 WebSocket 수신 사양 (D23-6)

[design/ipc-contracts.md](file:///Users/wempi/Documents/nextomnihome/design/ipc-contracts.md) 및 [design/svc-gateway.md](file:///Users/wempi/Documents/nextomnihome/design/svc-gateway.md)에 의거하여, 최초 발견된 미할당 매터 기기 정보 및 비동기 커미셔닝 완료 결과를 실시간으로 WebSocket을 통해 수신하여 프론트엔드 UI/UX와 리액티브하게 동기화합니다.

> **귀속(2026-06-18):** 본 WS 수신(미할당 배지·커미셔닝 결과 토스트)은 **대시보드 클라이언트(월패드·관리자/사용자 웹)**가 소비한다. 신규 기기의 **네트워크 설정·커미셔닝 개시는 모바일 앱**이 단말에서 수행하며(§12-3), 그 결과가 본 `commissioning_result`로 전 대시보드에 브로드캐스트된다. ("우측 3열 `FamilyState.tsx`"는 월패드 레이아웃 기준 — 웹은 동등 컴포넌트를 전용 라우팅에 배치.)

### 1) WebSocket 메시지 스키마 및 프론트엔드 처리 규격

#### A. 미할당 기기 감지 이벤트 (`unassigned_changed`)
*   **패킷 구조**:
    ```json
    {
      "type": "unassigned_changed",
      "unassigned_count": 3
    }
    ```
*   **프론트엔드 동작 및 UI 갱신**:
    1.  수신 즉시 우측 3열의 `FamilyState.tsx` 컴포넌트에 탑재된 **"미할당 기기 알림 배지"**의 표시 숫자를 `unassigned_count`로 갱신합니다.
    2.  `unassigned_count > 0`인 경우, 배지 테두리에 **부드러운 주황색 펄스 애니메이션(CSS keyframe animation - Ping/Pulse)**을 트리거하여 사용자의 주의를 환기하고 즉시 기기 배정(Space mapping)을 수행하도록 시각적 힌트를 줍니다.

#### B. 비동기 커미셔닝 결과 수신 이벤트 (`commissioning_result`)
*   **패킷 구조**:
    ```json
    {
      "type": "commissioning_result",
      "ok": true,
      "node_id": "node-0003",
      "error": ""
    }
    ```
*   **프론트엔드 동작 및 UI 갱신**:
    1.  **성공 시 (`ok === true`)**:
        *   현재 활성화되어 있던 "기기 추가 진행중" 오버레이 모달을 자동으로 닫습니다.
        *   우측 상단에 3.5초간 노출되는 성공 토스트 메시지를 출력합니다 (예: `"새로운 기기(Node ID: node-0003)가 성공적으로 추가되었습니다."`).
        *   백그라운드에서 기기 목록 조회 API(`GET /api/devices`)를 즉시 다시 호출(Fetch)하여 중앙 2열의 기기 카드 목록과 미할당 알림 배지를 자동으로 갱신(Auto-refresh)합니다.
    2.  **실패 시 (`ok === false`)**:
        *   진행 모달의 로딩 스피너 애니메이션을 멈추고 붉은색 경고 디자인으로 스위칭합니다.
        *   모달 본문에 에러 메시지(`error`)를 표시하고, 하단에 [모달 닫기] 및 [재시도] 버튼을 활성화하여 사용자의 조치를 돕습니다.
        *   `"기기 추가 실패: [error]"` 문구로 실패 토스트 알림을 방출합니다.

---

## 11. 관리자/사용자 일반 웹 클라이언트 (3종 #2 — 2026-06-18 확정)

데스크톱/브라우저용 **role/scope-gated 단일 웹**. 일반 거주자와 관리자를 한 코드베이스에서 권한별로 렌더링한다(별도 코드베이스, §1).

### 1) 인증·승격
*   aib-auth Browser SDK OAuth(ID/PW) 로그인 + MFA/패스키. **강인증 개인 단말이므로 critical 승격 가능** — `/auth/token/elevate`(PASSWORD/MFA/PASSKEY) → 5분 `omnihub:critical`(토픽 4). 공용 월패드와 달리 **전용 라우팅/페이지** 사용(싱글 캔버스 제약 없음).
*   scope 기반 조건부 렌더: `omnihub:resident`=사용자 대시보드 · `admin:*`=관리 패널 추가 노출 · critical 컴포넌트는 승격 전 비활성.
*   **전역 critical 승격 인터셉터 (2026-06-20 확정)**: critical 작업(공간/기기 삭제 M3·M4, 확장 remove M9, 게스트 PIN M11)이 여러 라우트에 흩어져 있으므로, 승격 플로우를 **API 클라이언트 계층 단일 인터셉터로 중앙화**한다. 어떤 액션이든 백엔드가 `403 critical-required`(또는 승격 토큰 만료)를 반환하면 → 인터셉터가 **승격 모달**(PASSWORD/MFA/PASSKEY)을 자동으로 띄우고, 성공 시 **원래 요청을 자동 재개**한다. 각 페이지는 승격을 따로 구현하지 않고 호출만 한다. 셸 헤더에 승격 활성 시 **5분 카운트다운 배지**(잔여 시간 가시화·만료 임박 경고)를 표시한다. (PIN 승격 불가 — v0.11.0.)

### 2) 기능 범위
*   **사용자(거주자)**: 기기 보기/제어 · **Agent Chat 콘솔**(아래 6)) · 자동화 조회/편집 · 본인 프로필(profileData) · 메신저 ID self-assert · 날씨 등 대시보드.
*   **관리자(OmniHub 도메인)**: household 설정(주소/타임존) · 공간 CRUD · 기기 할당(label+space) · 자동화 규칙 관리 · 구성원 프로필 관리 · job-proxy 리포트 · **확장 서비스 설정**(아래 5)).
*   **first-run setup 마법사**(D5/D19): `AuthSetupClient`로 최초 관리자 생성 + household/공간 초기 구성. first-run 감지는 Gateway `GET /api/setup/status`.

### 3) 세대원 온보딩 — OmniHub 웹 담당 (2026-06-18 확정)
신규 가족의 **가입(계정 생성·비밀번호·MFA)은 aib-auth 파이프라인에 의존**하나, **"이 세대의 거주자로 만들기"는 OmniHub 관리자 웹이 담당**한다. 거주자 권한 primitive(scope·role·group)는 **`SEED_FILE`로 사전 정의**(D19)되어 있으므로, 온보딩은 **신규 멤버를 그 seed 정의 거주자 role/group에 추가하는 런타임 멤버십 할당**이다(primitive 생성 아님):
*   거주자 role/group 멤버 추가 → `omnihub:resident`가 autoGrant로 전파(seed가 role/group에 해당 scope를 autoGrant로 연결). 그룹 멤버십은 Gateway S2S(`POST /internal/groups/:id/members` — DESIGN aib-auth RP 전제 2), role 멤버십은 aib-auth admin API(단일 세대 = 홈 오너가 곧 aib-auth admin).
*   enterprise 에디션이면 `PENDING_ADMIN` 승인 처리.
*   **계정 라이프사이클(signup·비밀번호·MFA·이메일 템플릿·감사 로그)은 aib-auth 도메인** — 웹은 담당하지 않는다(`DESIGN.md` aib-auth 사용자/가족 관리 §1).

### 4) S2S 클라이언트 자격 관리 (2026-06-18 확정)
S2S client **등록은 `SEED_FILE` 전담**이며 UI로 등록하지 않는다. admin 웹은 운영 단계에서:
*   aib-auth에 등록된 **client 목록 조회·확인**(read).
*   **웰패드용 client는 secret 회전(수정)** 가능 — 웰패드 기기에 배포할 자격이므로 admin이 갱신·반출.
*   **나머지 내부 백엔드 S2S(Gateway 등)는 UI 비관리** — server-side 전용, 자격은 seed/env. 목록 표시는 하되 secret 편집 대상 아님.
> **자격증명 격리 제한 우선 완화(2026-06-18):** "자격증명을 UI로 관리/노출하지 않는다"는 D9/D19 §1 보안 제한을 **우선 폐기(완화)**한다 — admin 웹(운영자 강인증)에서 위 클라이언트 자격 관리를 허용한다. 공용 월패드 비노출은 별개. KMA 등 **확장 서비스 API 키**는 bootstrap이 아니라 **확장 서비스 설정(§11-5)에서 처리**한다(2026-06-18 확정).

### 5) 확장 서비스 설정 (2026-06-18 확정)
확장 서비스(KMA 날씨·입차·헬스케어 등 — 통합사업자 검증·사용자 프로비저닝, D20)의 select·enable/disable과 **확장별 설정(API 키 포함) 입력**을 admin 웹에서 처리한다 — **bootstrap 대상 아님**(bootstrap=코어 구동 필수+가족 등록 한정).
*   **enable/disable/provision/config**: 거주자(resident) 권한. **remove만 critical**(deprovision, D20 — `extension-lifecycle.md §4`). enable 화면은 권한 매니페스트 비-게이팅 표시(critical 승격·consent 없음). 확장=OCI 컨테이너, Supervisor가 런타임 제어.
*   **확장 env 입력**(KMA_API_KEY 등 포함; volume은 카탈로그 관리·사용자 입력 없음): admin이 입력 → `Supervisor`가 **env 값으로 저장**(비밀/일반 구분 불가 → **일반으로 가정**: 재조회·편집 가능, write-only·마스킹 없음 — `extension-lifecycle.md §7.1`·`DESIGN §960`) → 확장 컨테이너 기동 시 **env로 주입**. 전체 셋 제출·**빈값=미적용**(clear 없음). 확장은 Redis·자격저장소 직접 접근 없음. ⚠️ env에 자격증명이 섞일 수 있어 `supervisor.db` 백업 암호화 권장(확장 config.yaml 평문 저장은 여전히 금지 — 자격은 Supervisor env 주입 경로만).
*   **공용 월패드 비노출**은 유지 — 확장 키 입력은 강인증 admin 웹 전용.
*   **실시간 상태 갱신 = WS `extensions_changed`**(§3). enable/disable/provision/remove 등 라이프사이클 변경 시 Supervisor 발행 → Gateway가 `sys:extensions[name]` 1-hop 스냅샷을 동봉해 전 대시보드로 푸시(`extension-lifecycle.md §8.4`, `services/gateway/extensions.go`). 확장 설정 화면은 이 이벤트를 구독해 목록·상태(actual running/stopped·`config_version`)를 라운드트립 없이 동기화한다(`removed:true` → 항목 제거).

### 6) Agent Chat 콘솔 — 웹의 중심 IA (chat-centric, 2026-06-20 확정)
데스크톱 사용자의 **자연어 제어 = 에이전트 시스템 핵심 가치**이므로, 웹은 chat을 곁다리 패널이 아니라 **정보구조의 중심 스파인**으로 둔다(GitHub Copilot Chat·Linear 어시스턴트 계열). 월패드의 "대시보드 우선 + 좌측 chat 열"(§2)과 달리, 웹 홈은 **대화 흐름 자체가 제어판**이다 — 답이 텍스트로만 오지 않고, 기기 카드·자동화 제안이 **대화에 인라인 액션 카드**로 박혀 즉시 재조작된다(공유 chat WS 프로토콜 §3 재사용).
*   **인증 = 개인 OAuth 세션 신원 그대로**(월패드와의 결정적 차이). 월패드 chat은 공용 단말이라 **발화자 식별용 PIN 위임**(`auth.md §2.9`, §4)을 거치지만, **웹은 이미 aib-auth Browser SDK 개인 로그인 세션**이므로 PIN 위임이 불요하다 — 로그인 사용자 신원이 곧 발화자다. OTT 발급(`POST /api/auth/ott/issue`)도 autoGrant·PIN 경유 없이 **본인 세션 JWT**로 직접 수행한다.
*   **인라인 액션 카드 = 기존 설계 조각 재사용**. 대화 흐름 안에 들어가는 카드는 신규 컴포넌트가 아니라 `@omnihub/ui` 공유분이다: 기기 제어 위젯(§8 ICD 롤백 상태머신)·자동화 제안 수락/거절 카드(§2-1). chat 발 제어도 `device_state` 실시간 푸시(§3)로 동일 카드·관련 뷰와 양방향 동기화된다.
*   **관리(M*)·표 중심 작업은 chat 스파인 밖**. 대량/설정성 작업(공간·기기 할당·확장·세대·리포트)은 대화로 풀기 부적합하므로 **별도 `/admin/*` 전용 라우팅**(§11-1)에 둔다 — 웹 IA = "chat 홈 + 관리 라우팅" 하이브리드.
*   **홈 = 2-pane (chat 스파인 + 상시 기기 패널), 2026-06-20 확정**. 순수 대화형은 "조명 목록 좀 훑자" 같은 일상 동작에 발화를 강요해 피로하므로, 홈을 둘로 나눈다 — **한쪽 chat 스파인**(자연어 제어·인라인 액션 카드), **반대쪽 상시 기기/공간 패널**(공간 탭 + 기기 카드, 클릭으로 직접 제어). 두 pane은 **양방향 동기**: chat 발 제어가 패널 카드를 갱신하고(`device_state` §3), 패널 클릭 제어도 동일 §8 ICD 롤백 위젯을 거친다. "보고 클릭"과 "말하기"를 모두 1급으로 둔다. (월패드 §2 3열 와이드 그리드와 달리 2-pane이며, 가족/시스템 상태 열은 웹에선 셸 전역 요소·`/admin`으로 분산.)

### 7) 라우팅·셸 골격 (2026-06-20 확정)
chat 중심 + 2-pane 홈이 확정되면서 셸은 **얇은 상단 내비**로 정한다 — 홈이 이미 좌우 2-pane이라 좌측 사이드바를 더하면 3열이 되어 chat·패널이 모두 비좁아지기 때문이다.

**반응형 범위 = 데스크톱 고정(≥1024px), 2026-06-20 확정**. 개인 모바일은 별도 Capacitor 앱(§12)이 전담하고 프론트는 최하위 우선순위(CLAUDE.md)이므로, 웹은 **가로 1024px 이상 데스크톱 전용**으로 둔다(2-pane 홈·상단 내비가 가로 폭 전제). 그 미만 해상도는 레이아웃 비보장 — 폰 사용자는 모바일 앱으로 유도한다(폰 리플로우는 §12 모바일 앱과 중복 투자라 배제). 단일 SPA 시절의 `@media` 리플로우 미적용은 월패드(§2-2)와 동일.

**라우트 트리** (전용 라우팅, scope 게이팅):
```
/login                     비인증 — aib-auth Browser SDK OAuth 로그인/리다이렉트
/setup                     first-run 전용 — GET /api/setup/status 미구성 시만(M1)

(인증 셸 — omnihub:resident 필수, 결여 세션은 진입 자체 403 §2-1단계)
  /                        ★ chat 홈 = 2-pane (chat 스파인 + 상시 기기 패널)  [U1~U3·U11]
  /automation              자동화 규칙 전체 보기·편집 (단건은 chat, 전체 관리는 라우트)  [U4·U5]
  /profile                 본인 프로필·민감정보(§9-B Revealed)·메신저 ID self-assert  [U6·U7]

  (관리 — admin:* 게이트, 표/폼 중심)
  /admin/household         주소·타임존  [M2]
  /admin/spaces            공간 CRUD (삭제=critical)  [M3]
  /admin/devices           기기 할당·삭제  [M4]
  /admin/members           구성원 프로필·온보딩  [M6·M7]
  /admin/extensions        확장 서비스 설정 (§11-5)  [M9]
  /admin/clients           S2S client 자격  [M8]
  /admin/reports           job-proxy 리포트  [M10]
```

**상단 내비**: `홈 | 자동화 | 프로필` + `관리▾`(admin:* 보유 시만 노출, 하위 7개 라우트 드롭다운) + 우측에 **WS 연결상태 인디케이터·계정 메뉴**. U8 날씨=홈 헤더, U9 미할당 배지·U10 커미셔닝 토스트=셸 전역 WS 소비.

**⌘K 커맨드 팔레트 (2026-06-20 확정)**: 셸 전역 단축키. **chat과 역할 분담** — 팔레트=*정밀·결정적(deterministic)* 명령(라우트 점프·특정 기기 즉시 토글·설정 점프, LLM 미경유 즉시 실행), chat=*자연어·모호/복합 의도*(LLM 경유 대화). 명령 레지스트리 + 퍼지 검색은 `@omnihub/ui` 공유 컴포넌트로 두어 월패드/모바일이 선택적 재사용한다. (scope 게이팅 동일 — 팔레트가 노출하는 명령도 보유 scope로 필터.)

**전역 WS 이벤트 레인 (2026-06-20 확정)**: native push 미도입(§12-4)이라 웹 in-app 알림이 유일한 실시간 창구이므로, **셸이 단일 `/ws` 연결을 소유·관리**하고(라우트별 재연결·재핸드셰이크 낭비 방지) 수신 이벤트를 라우트/컴포넌트로 분배한다. 알림성 이벤트는 **셸 전역 토스트 레인**(우상단 토스트 + 종 아이콘에 누적 이력)으로 통합 표출한다 — 라우트를 떠나도 알림이 보존된다. 이벤트별 처리: `automation_suggestion`→수락/거절 카드, `commissioning_result`→성공/실패 토스트, `unassigned_changed`→미할당 배지(U9), `device_state`→홈 2-pane 양방향 동기(§11-6), `extensions_changed`→확장 설정 화면 동기(§11-5). 주기 재인증(§3, ~15분 OTT)도 셸이 단일 관리한다.

**게이팅 원칙**: ① resident 결여=셸 진입 403, ② admin:* 결여=`관리▾`·`/admin/*` 미마운트, ③ critical은 라우트 진입이 아니라 **액션 시점 5분 승격**(공간/기기 삭제·확장 remove·게스트 PIN — `/auth/token/elevate` PASSWORD/MFA/PASSKEY, PIN 불가).

### 8) 디자인 언어 — 하이브리드 (단일 토큰 + 표면 분기, 2026-06-20 확정)
디자인 **토큰(색·타이포·간격·모션)은 `@omnihub/ui` 한 벌로 공유**해 3종 브랜드 일관성을 지키되, **표면(surface) 처리만 맥락별로 분기**한다:
*   **chat 홈(2-pane)** = 월패드(§7)와 동형의 **글래스모피즘 표면**(반투명·블러) — 프리미엄 스마트 컨트롤룸 정서.
*   **`/admin/*` 관리 화면** = **솔리드 고대비·고밀도 표면** — 공간 CRUD·기기 할당·확장 설정·리포트 등 표/폼이 조밀해, 글래스의 반투명·블러가 데이터 가독성과 충돌하므로 불투명 표면으로 처리한다.
*   토큰을 둘로 가르지 않으므로(순수 웹 전용 톤 배제) 유지비를 낮추고, 글래스 일괄 적용(순수 공유) 대비 관리 표 가독성을 확보하는 절충이다.

### 9) 후속 설계 항목 (⬜ 미결 — 2026-06-20 시점)
웹(3종 #2)의 **기능 범위·라우팅·셸 골격·부가결정·범위/디자인**은 §11-1~8로 확정(✅). 코드 착수 전 남은 설계:
*   ⬜ **홈 2-pane 컴포넌트 분해** — chat 스파인(대화 스트림·입력·인라인 액션 카드 슬롯)·기기 패널(공간 탭·기기 카드 그리드)·양방향 동기 상태 모델.
*   ⬜ **`/admin/*` 개별 화면 사양** — 7개 라우트별 폼·표·검증·critical 액션 지점(M2~M10).
*   ⬜ **`@omnihub/ui` 공유 패키지 경계** — 3종이 공유할 컴포넌트/토큰/WS 클라이언트의 정확한 export 표면(기기 카드·ICD 롤백 위젯 §8·제안 카드 §2-1·디자인 토큰·⌘K 팔레트·WS 레인 중 무엇을 공유로 승격할지).
*   ⬜ **`/setup` first-run 마법사 화면 흐름**(M1) · **Passkey 등록 UI 흐름**(§6 미결 재참조).
> 재개 지점: 위 ⬜ 중 하나를 지정("홈 컴포넌트 분해부터" 등)하면 해당 항목부터 설계 재개. 정본=본 §11.

## 12. 개인 모바일 앱 클라이언트 (3종 #3 — Capacitor, 2026-06-18 확정)

개인 스마트폰용 **Capacitor 래핑 앱**. 강인증 개인 단말이므로 critical 승격이 가능하고, 재실 presence·Matter 커미셔닝 네트워크 설정 등 단말 하드웨어에 의존하는 임무를 전담한다(별도 코드베이스, §1).

### 1) 인증·승격
*   aib-auth Browser SDK OAuth 로그인 + **네이티브 생체(Passkey FaceID/지문)**. **critical 승격 가능** — `/auth/token/elevate`(PASSKEY 서명) → 5분 `omnihub:critical`(§2 3)-3단계). PIN 승격 불가(v0.11.0).
*   민감정보는 **개인 단말이므로 Auto Revealed**(§9-B) — 마스킹 없음.

### 2) 재실 presence (D23-2 G2)
*   ⬜ **재실 판정 메커니즘은 미결**(G2 2026-06-18 재개, `design/presence.md` 옵션 1/2/3). **incumbent(잠정)** = **홈 WiFi SSID 접속 중 주기 하트비트**(`/api/presence/heartbeat`, `X-Presence-Token`) + 외출=하트비트 침묵 TTL(기본 30분) 추론, 지오펜스는 iOS wake 보조(~100m). 옵션 2(서버 스캐너) 채택 시 앱 역할이 IP-브릿지 바인딩 중심으로 바뀜(presence.md §7.3). (incumbent 스펙: `svc-gateway.md` 재실 §.)
*   등록 시 Gateway 발급 **장수명 기기 presence 토큰**으로 백그라운드 무재로그인 보고.

### 3) Matter 커미셔닝 네트워크 설정
*   앱이 **신규 Matter 기기의 네트워크 설정(WiFi 자격 전달 등)을 단말에서 수행**한 뒤, Gateway를 통해 Matter 커미셔닝을 요청한다(2026-06-18 확정). 커미셔닝 결과는 WebSocket `commissioning_result`로 수신(§10-B).
*   네이티브 Matter SDK 연동은 Capacitor 플러그인 경로(`DESIGN.md` 프론트엔드 스택).

### 4) 알림 전달 — 네이티브 푸시 미도입 (2026-06-18 확정)
*   **FCM/APNs 네이티브 푸시는 도입하지 않는다.** 근거:
    *   **메신저(Telegram/Discord)가 무료·무운영·NAT-무관 릴레이**다(N6 fabric). 외출 중 critical/normal 알림은 메신저 봇으로 직접 전달되므로 별도 푸시 인프라가 불요하다.
    *   **원격 접근(remote control)을 거주자가 집안에서 열어두지 않으면 푸시를 받아도 조치할 수단이 없다** — 푸시 단독 가치가 낮다. 원격 터널링은 별도 운영 서버를 요구하므로 greenfield 단순성에 반한다.
    *   네이티브 푸시는 푸시 토큰 등록·갱신·만료 관리와 플랫폼별 페이로드 분기 등 **상시 운영 부담**을 추가하나, 메신저 릴레이로 동일 도달성을 무비용·무운영으로 확보한다.
*   **앱 내(in-app) 알림**은 WebSocket 토스트(N6 웹 소비자와 동형)로 처리한다 — 앱이 포그라운드/연결 상태일 때 한정. off-network·백그라운드 도달은 메신저가 정본 채널이다.
*   **재논의 트리거**: 메신저 미사용 사용자 비중이 높아지거나 원격 접근을 정식 도입하면 그때 푸시를 재검토한다(현재는 미도입으로 동결).
