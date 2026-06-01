# Frontend 설계 (스켈레톤)

> 최종 업데이트: 2026-05-26  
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
    *   세대원 목록, 각 세대원의 역할(SYSTEM_ADMIN/member), Telegram 메신저 연동 OTP 발급 버튼 등을 제공합니다.
    *   새로 페어링되어 할당 대기 중인 **미할당 매터 기기 목록**이 알림 배지로 떠서, 클릭 시 바로 모바일 프로비저닝 창이 오버레이되도록 돕습니다.

### 2) 반응형 브레이크포인트 및 모바일 리플로우 (Mobile Reflow)
*   **데스크톱 / 태블릿 / 월패드 (가로 1024px 이상)**: 3열의 웅장한 그리드 캔버스를 전면 노출합니다.
*   **스마트폰 (가로 1024px 미만)**: 
    *   CSS Flexbox Wrap 및 `@media (max-width: 1024px)`를 사용하여 **1열 스택(Single-Column Stack)** 형태로 자동 리플로우됩니다.
    *   상단에 슬라이드 탭 내비게이션(채팅 / 제어패널 / 설정)을 띄우거나 아래로 스크롤하여 세 영역을 자연스럽게 넘나들도록 구현하여 모바일에서의 가독성과 사용성을 원천 보장합니다.

### 3) 관리자 전용 제어판 및 3중 보안 가드 (Owner Administration & Security)
세대 전체가 공용하는 거실 월패드나 개인 모바일 단말의 혼용으로 발생하기 쉬운 오동작 및 악의적 조작을 방어하기 위해 프론트엔드 단에서 강력한 **3중 보안 가드 구조**를 탑재합니다.

*   **1단계: 역할 기반 동적 UI 렌더링 (Role-based Conditional Rendering)**
    *   Tyk가 주입한 `X-User-Role: "SYSTEM_ADMIN"` 헤더 데이터를 세션 시작 단계에서 식별하여 프론트엔드 상태(`userRole`)로 락(Lock)합니다.
    *   `member` 역할의 세션인 경우 방 추가, 기기 할당, 자동화 규칙 추가/삭제, 가족 권한 강제 조작 등의 **쓰기(Write) 및 파괴적(Destructive) 성격의 컴포넌트는 React 트리 상에서 아예 마운트조차 되지 않도록 차단**하여 시각적인 기회를 원천 소멸시킵니다.
*   **2단계: 관리자 전용 제어 오버레이 모달 (Admin Control Modal)**
    *   와이드 싱글 캔버스의 UX 일관성을 유지하기 위해 별도 분리된 어드민 페이지 라우팅을 배제하고, 우측 3열의 설정 톱니바퀴 클릭 시 화면 정중앙에 웅장한 **"관리 대시보드 오버레이 모달"**을 슬라이딩 오픈합니다.
    *   이 모달 내부에서 **기기 배정(Space mapping) 및 한글 별칭 주입(label)**, **세대 구성원 단말 유실 시 S2S API(`revokeToken`) 기반 즉시 세션 킬스위치 구동**, **job-proxy 기반 CCTV/백업 진행률 리포트 관찰** 등 모든 관리자 임무를 원스톱으로 안전히 처리합니다.
*   **3단계: 로컬 2차 핀 코드(PIN) / 생체 Passkey 재인증 장벽 (Re-authentication Barrier)**
    *   이미 SYSTEM_ADMIN 권한으로 구동 중인 월패드에 자녀나 손님이 우연히 물리적으로 조작하는 것을 방지하기 위해, 관리자 오버레이 진입 및 민감 제어 명령(가족 차단, 기기 삭제 등) 실행 단계 직전에 **2차 보안 관문**을 강제 오버레이 팝업합니다.
    *   *월패드 브라우저 환경*: 안전하고 신속한 로컬 **6자리 물리 PIN 번호(숫자 키패드 오버레이)** 검증을 거칩니다.
    *   *스마트폰 모바일(Capacitor) 환경*: 네이티브 생체 인식 시스템과 결합하여 **Passkey (FaceID / 지문인식)** 2차 검증 서명을 통과해야 백엔드 트랜잭션을 승인합니다.


---

## 3. 채팅 WebSocket

```
연결: wss://gateway/ws/chat?token={jwt}

송신: { "message": "거실 불 꺼줘" }

수신 (스트리밍):
  { "type": "token", "content": "거실" }
  { "type": "token", "content": " 조명을" }
  { "type": "done" }

수신 (자동화 제안):
  { "type": "automation_suggestion", "id": "sug-001", "text": "매일 밤 11시 거실 소등 규칙을 추가할까요?" }

수신 (기기 상태 실시간 변경 푸시):
  { "type": "device_state_changed", "node_id": "node-0001", "ep": 1, "cl": 6, "attribute": "onOff", "value": "false" }
```

---

## 4. 인증 흐름

`aib-auth`를 통해 인증을 거친다.
Tyk가 RS256 서명 검증 후 `X-User-Id`, `X-User-Role` 헤더 주입. 프론트엔드는 해당 헤더를 직접 다루지 않는다.

---

## 5. 대시보드 데이터 소스

| 항목 | API |
|---|---|
| 공간 목록 | `GET /api/v1/spaces` |
| 기기 상태 | `GET /api/v1/devices` (Gateway → Redis HGETALL) |
| 날씨 | `GET /api/v1/weather` (Gateway → Redis 캐시) |
| 빠른 제어 | `POST /api/v1/devices/{node_id}/control` |

---

## 6. 의사결정 사항 및 미결 사항

* **대시보드 실시간 갱신 방식 (확정)**: **WebSocket 실시간 푸시(WebSocket Push)** 방식을 사용한다. Gateway가 Redis `omnihub:event:matter:attribute_changed` 채널을 구독하고, 변경 감지 시 WebSocket 연결을 통해 브라우저로 변경 이벤트를 실시간 브로드캐스트하여 0.1초 만에 화면 UI를 동기화한다.
* **기술 스택 확정 (확정)**: **Vite + React + Vanilla CSS**를 활용한 경량 SPA 구조로 개발한다. 스마트홈 미니 PC 배포 환경의 이점을 위해 SSR을 배제하고 정적 서빙 최적화를 이루며, 프리미엄 UI 스타일링은 Vanilla CSS로 집중 개발한다.
* **기기 Commissioning 및 모바일 래핑 (확정)**: 
  * 미니 PC Matter의 BLE 물리적 범위 극복과 모바일 OS 표준 혜택 극대화를 위해 **Vite React SPA에 Capacitor 하이브리드 래퍼**를 씌워 모바일 앱으로 빌드/패키징한다.
  * 기기 추가 시 iOS의 `HomeKit/Matter` 프레임워크 및 Android의 `Google Play Services Matter API` 네이티브 공식 라이브러리를 직접 호출하여 OS 표준 Commissioning UI 오버레이를 구동한다.
  * 스마트폰의 BLE/카메라를 이용해 기기에 집 안의 **Wi-Fi 크레덴셜(SSID/비밀번호)을 안전하고 원스톱으로 무선 주입(프로비저닝)**한다.
  * 기기가 공유기에 접속되면, 동일 LAN 내의 미니 PC Matter Service가 `mDNS`로 IP 기기 발견 후 온네트워크 커미셔닝(`On-network Commissioning`)을 완수한다.
  * 데스크톱 및 비앱(Non-app) 환경에서는 11자리 페어링 코드 수동 입력창으로 자연스럽게 폴백(Fallback)한다.
* **Passkey 등록 UI 흐름 (미결)**: aib-auth WebAuthn 연동 규격 구체화 필요.
* **모바일 반응형 / PWA 요구사항 (미결)**: 오프라인 웹앱 구동 범위 설계 필요.
