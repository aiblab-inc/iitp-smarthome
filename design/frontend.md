# Frontend 설계 (스켈레톤)

> 기술 스택: Vite + React + Vanilla CSS (SPA)  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [auth.md](auth.md), [svc-gateway.md](svc-gateway.md)

---

## 1. 역할

`aib-auth`의 browser sdk를 이용하여 사용자 관리 및 로그인 등의 작업을 처리하고,
Gateway FastAPI + WebSocket 엔드포인트를 소비하는 단일 페이지 애플리케이션(SPA).  
Tyk API Gateway 뒤에 위치하며 JWT 인증 후 REST/WebSocket으로 시스템과 통신한다.

```
사용자 브라우저
  └── Tyk API Gateway (Port 8080)
        ├── REST    /api/v1/*  → Gateway FastAPI
        └── WebSocket  /ws/chat → Gateway WebSocket → Agent gRPC Streaming
```

---

## 2. 주요 화면 및 레이아웃 구조 (싱글 캔버스 와이드 그리드)

세대에 거치된 대형 스마트 월패드(Wallpad) 및 스마트 패드(Tablet) 환경에서 사용자에게 스마트 컨트롤 룸 느낌의 웅장하고 프리미엄한 UX를 제공하기 위해, 모든 도메인을 단일 뷰로 통섭하는 **"싱글 캔버스 와이드 그리드"** 구조를 채택합니다.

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
    *   상단의 공간 탭(거실, 안방, 주방)을 선택하면, 해당 공간에 등록된 매터 기기 카드들이 **동적 메타데이터(cl:6, cl:8 등)**에 의해 동적으로 구성(Compose)되어 나열됩니다.
    *   토글, 밝기 슬라이더 등이 동작하며 조작 시 0.0초 만에 UI에 선반영(Optimistic UI)됩니다.
*   **우측 3열 (Family & System State)**:
    *   세대원 목록 및 각 세대원의 권한 상태(`omnihub:resident` / `omnihub:critical` 승격 여부)를 시각화합니다.
    *   신규 페어링되어 할당 대기 중인 **미할당 매터 기기 목록** 알림 배지와 함께, 개인 프로필 관리 창 내에서 본인의 Telegram 메신저 ID를 직접 등록(Self-assert)할 수 있는 계정 연동 폼을 제공합니다. (기존 OTP 발급 방식은 폐기됨)
    *   미할당 기기를 클릭하면 모바일 프로비저닝 창이 오버레이되도록 돕습니다.

### 2) 반응형 브레이크포인트 및 모바일 리플로우 (Mobile Reflow)
*   **데스크톱 / 태블릿 / 월패드 (가로 1024px 이상)**: 3열의 웅장한 그리드 캔버스를 전면 노출합니다.
*   **스마트폰 (가로 1024px 미만)**: 
    *   CSS Flexbox Wrap 및 `@media (max-width: 1024px)`를 사용하여 **1열 스택(Single-Column Stack)** 형태로 자동 리플로우됩니다.
    *   상단에 슬라이드 탭 내비게이션(채팅 / 제어패널 / 설정)을 띄우거나 아래로 스크롤하여 세 영역을 자연스럽게 넘나들도록 구현하여 모바일에서의 가독성과 사용성을 원천 보장합니다.

### 3) 거주자 전용 제어판 및 3중 보안 가드 (Resident Administration & Security)
세대 전체가 공용하는 거실 월패드나 개인 모바일 단말의 혼용으로 발생하기 쉬운 오동작 및 악의적 조작을 방어하기 위해 프론트엔드 단에서 강력한 **3중 보안 가드 구조**를 탑재합니다.

*   **1단계: 스코프 기반 동적 UI 렌더링 (Scope-based Conditional Rendering)**
    *   사용자 세션 시작 단계에서 활성화된 스코프(`userScopes`)를 식별하여 프론트엔드 상태로 관리합니다.
    *   `omnihub:resident`가 결여된 외부/미등록 세션은 시스템 진입 자체가 원천 차단(403)되며, 기기 추가/삭제 및 고위험 제어와 관련된 컴포넌트는 `omnihub:critical` 스코프 보유 또는 2차 승격 인증을 수행하기 전까지 비활성화되거나 마운트되지 않도록 처리합니다.
*   **2단계: 거주자 관리 오버레이 모달 (Resident Control Modal)**
    *   와이드 싱글 캔버스의 UX 일관성을 유지하기 위해 별도 분리된 어드민 페이지 라우팅을 배제하고, 설정 톱니바퀴 클릭 시 화면 정중앙에 웅장한 **"관리 대시보드 오버레이 모달"**을 슬라이딩 오픈합니다.
    *   이 모달 내부에서 **기기 배정(Space mapping) 및 한글 별칭 주입(label)**, **구성원 프로필 수정 및 메신저 계정(Telegram) ID 바인딩**, **job-proxy 기반 CCTV/백업 진행률 리포트 관찰** 등 모든 거주자 임무를 원스톱으로 안전히 처리합니다. (기존 단말 유실 시의 S2S 기반 세션 킬스위치는 백엔드 API 부재로 인해 전면 삭제되었습니다.)
*   **3단계: 로컬 2차 핀 코드(PIN) / 생체 Passkey 재인증 장벽 (Re-authentication Barrier)**
    *   이미 `omnihub:resident` 권한으로 구동 중인 월패드에 자녀나 손님이 우연히 물리적으로 조작하거나 고위험 명령을 날리는 것을 방지하기 위해, 관리 대시보드 진입 및 민감 제어 명령(공간 삭제, 기기 삭제, 게스트 PIN 발급 등) 실행 단계 직전에 **2차 보안 관문**을 강제 오버레이 팝업합니다.
    *   *월패드 브라우저 환경*: 로컬 **6자리 물리 PIN 번호(숫자 키패드 오버레이)** 검증을 거칩니다. PIN 검증이 통과되면 백엔드의 `/api/auth/token/elevate` API를 호출하여 5분간 유효한 `omnihub:critical` 임시 승격 토큰을 획득하고, 이를 통해 트랜잭션을 승인받습니다.
    *   *스마트폰 모바일(Capacitor) 환경*: 네이티브 생체 인식 시스템과 결합하여 **Passkey (FaceID / 지문인식)** 2차 검증 서명을 통과해야 백엔드 트랜잭션을 승인합니다.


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
```

---

## 4. 인증 & 인가 흐름

*   **일반 브라우저/모바일 환경**: `aib-auth` Browser SDK를 통해 대화형 OAuth 2.0 로그인(ID/PW)을 수행하여 사용자 JWT 토큰을 취득합니다.
*   **공용 월패드(Wallpad) 환경 (자동 로그인)**:
    *   Vite 환경변수 또는 디바이스 판정이 `WALLPAD`인 경우, 사용자 직접 로그인 과정을 우회하고 월패드 자체 자격증명(Client Credentials)을 사용해 백채널로 `POST /api/auth/token`을 호출하여 기기 전용 S2S JWT를 발급받습니다.
    *   획득한 S2S JWT를 Bearer 토큰으로 하여, 일회성 웹소켓 티켓 요청(`POST /api/auth/ott/issue`) 시 `{ "scope": "tmp:auth:ws:execute", "autoGrant": true }`를 주입하여 대표 거주자 권한(`omnihub:resident` scope)이 자동으로 위임 및 매핑된 OTT 티켓을 획득해 WebSocket 자동 연결을 이룹니다.
*   **공통 인가 게이팅**:
    *   API Gateway(Tyk) 및 Go Gateway는 `X-User-Scopes`에 들어있는 스코프 목록을 단일 인가 근거로 삼습니다.
    *   일반 제어 및 대시보드 조회 화면은 `omnihub:resident` 스코프(거주자 기본 권한)만으로 통과되나, 기기 삭제/추가/게스트 PIN 등의 고위험 행위는 2차 PIN 모달 또는 생체인식 검증을 통해 얻은 `omnihub:critical` 스코프를 추가로 획득하여 승인받는 일시적 승격(Elevation) 흐름을 따릅니다.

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

---

## 6. 의사결정 사항 및 미결 사항

* **대시보드 실시간 갱신 방식 (확정)**: **WebSocket 실시간 푸시(WebSocket Push)** 방식을 사용한다. Gateway가 Redis 기기 상태 변경을 감지하면 연결된 클라이언트 WebSocket 채널로 `device_state` 이벤트를 즉각 브로드캐스트하여 0.1초 만에 화면 UI를 동화한다.
* **기술 스택 확정 (확정)**: **Vite + React + Vanilla CSS**를 활용한 경량 SPA 구조로 개발한다. 
*   **Passkey 등록 UI 흐름 (미결)**: aib-auth WebAuthn 연동 규격 구체화 필요.
*   **모바일 반응형 / PWA 요구사항 (미결)**: 오프라인 웹앱 구동 범위 설계 필요.

---

## 7. MSW (Mock Service Worker) 격리 개발 및 E2E QA 사양 (D23-6)

백엔드 인프라가 미작동하는 상태에서도 프론트엔드 UI/UX, 글래스모피즘 CSS 스타일링, 실시간 차트/스트리밍 렌더링 성능을 독립적으로 QA 완료하기 위해 **MSW v2** 기반의 독립 모킹 환경을 적용합니다.

### 1) REST API Mocking 핸들러 사양 (`mocks/handlers.ts`)

*   **`GET /api/spaces` (공간 목록)**
    *   반환값: `[ { "id": "space-living", "name": "거실" }, { "id": "space-bedroom", "name": "안방" } ]`
*   **`GET /api/devices` (기기 목록)**
    *   반환값: 조명(cl:6, OnOff), 도어락(cl:101, Lock), 온습도센서, 블라인드(cl:8)를 가상으로 배치한 `assigned` 기기 리스트 반환.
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

배터리 구동형 매터 기기(ICD)의 지연 통신 상황에서 오동작을 예방하고 일관된 상태 변화 피드백을 제공하기 위해, 프론트엔드는 **Optimistic UI 갱신** 및 **비동기 롤백 상태 머신**을 탑재하여 제어합니다.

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

프론트엔드는 빌드타임 환경변수 및 런타임 클라이언트 환경을 감지하여 단말의 성격을 2가지로 구분 식별합니다.

1.  **공용 월패드 (Shared Wallpad)**
    *   *식별*: `import.meta.env.VITE_DEVICE_TYPE === 'WALLPAD'`로 고정 빌드되었거나, 브라우저가 특정 월패드 단일 기기 에이전트 환경에서 구동될 때로 판정합니다.
2.  **개인 모바일 단말 (Personal Mobile)**
    *   *식별*: 하이브리드 앱(Capacitor) 런타임에서 `@capacitor/device` API를 통해 기기 정보를 조회하거나, `import.meta.env.VITE_DEVICE_TYPE === 'MOBILE'` 빌드 프로필인 경우로 판정합니다.

### 2) 단말별 노출 통제 및 마스킹(Masking) 규격

#### A. 공용 월패드(Wallpad) 환경 렌더링 정책 (Default Masked)
*   **시각적 마스킹 처리**:
    *   세대원 카드 및 프로필 편집 팝업창에서 이름, 닉네임, 아바타 사진은 일반 노출하되, **복약 정보, 인지/장애 등급, 극비 메모** 영역은 텍스트를 `***`로 숨기고 CSS **블러(Blur) 필터 효과(backdrop-filter: blur(8px))**와 함께 자물쇠 잠금 배지를 오버레이 렌더링합니다.
*   **잠금 해제 절차 (MFA/PIN Elevation)**:
    *   사용자가 잠겨진 민감 정보 영역을 터치/클릭하는 즉시, 화면 전면에 **"6자리 가상 PIN 번호 입력 패널"** 오버레이 모달을 띄웁니다.
    *   PIN 입력이 성공하면 백엔드 `/api/auth/token/elevate` API를 찔러 **`omnihub:critical` 스코프**를 5분 기한으로 활성화 및 갱신합니다.
    *   검증이 완료된 시점부터 **딱 5분간만** 해당 월패드 화면의 블러 필터가 걷히고 평문 텍스트가 임시 노출되며 편집 권한이 승인됩니다.
    *   **자동 잠금 복원**: 5분 타이머 만료 즉시 또는 모달을 닫는 순간, `omnihub:critical` 토큰 세션을 자동으로 파기하고 UI를 즉시 `Masked` 상태로 롤백합니다.

#### B. 개인 모바일 기기(Mobile) 환경 렌더링 정책 (Auto Revealed)
*   **즉시 노출 허용**:
    *   이미 스마트폰 기기 자체 잠금(Passkey, FaceID, 지문 등) 통과 및 활성 모바일 세션 정보가 입증된 개인 기기 환경에서는, 별도의 오버레이 잠금 없이 **모든 민감 정보의 상시 노출 및 편집 입력을 즉시 허용**합니다.
    *   모바일 환경에서도 앱이 비활성화(Background)된 후 다시 포그라운드로 복귀할 시점에는 안전을 위해 1회성 네이티브 생체 인식 재검증 팝업을 거치도록 설계합니다.

---

## 10. 실시간 기기 발견 및 커미셔닝 결과 WebSocket 수신 사양 (D23-6)

[design/ipc-contracts.md](file:///Users/wempi/Documents/nextomnihome/design/ipc-contracts.md) 및 [design/svc-gateway.md](file:///Users/wempi/Documents/nextomnihome/design/svc-gateway.md)에 의거하여, 최초 발견된 미할당 매터 기기 정보 및 비동기 커미셔닝 완료 결과를 실시간으로 WebSocket을 통해 수신하여 프론트엔드 UI/UX와 리액티브하게 동기화합니다.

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
