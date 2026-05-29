# Frontend 설계 (스켈레톤)

> 최종 업데이트: 2026-05-26  
> 기술 스택: Vite + React + Vanilla CSS (SPA)  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [auth.md](auth.md), [svc-gateway.md](svc-gateway.md)

---

## 1. 역할

Gateway FastAPI + WebSocket 엔드포인트를 소비하는 단일 페이지 애플리케이션(SPA).  
Tyk API Gateway 뒤에 위치하며 JWT 인증 후 REST/WebSocket으로 시스템과 통신한다.

```
사용자 브라우저
  └── Tyk API Gateway (Port 8080)
        ├── REST    /api/v1/*  → Gateway FastAPI
        └── WebSocket  /ws/chat → Gateway WebSocket → Agent gRPC Streaming
```

---

## 2. 주요 화면

| 화면 | 경로 | 핵심 기능 |
|---|---|---|
| 채팅 | `/chat` | WebSocket 스트리밍 대화, 자동화 제안 팝업 수신 |
| 대시보드 | `/dashboard` | 공간별 기기 상태 카드, 실시간 날씨, 빠른 제어 |
| 자동화 | `/automation` | 규칙 목록/생성/삭제, 예측 제안 승인 |
| 설정 | `/settings` | 공간 관리, 기기 할당 (`assign_device`), 기기 등록 (commissioning) |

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

`aib-auth` 로그인 페이지로 리다이렉트 → Passkey 또는 패스워드 인증 → JWT 발급 → 브라우저 저장 (httpOnly 쿠키 권장).  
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
* **Passkey 등록 UI 흐름 (미결)**: aib-auth WebAuthn 연동 규격 구체화 필요.
* **모바일 반응형 / PWA 요구사항 (미결)**: 오프라인 웹앱 구동 범위 설계 필요.
* **기기 commissioning UI 흐름 (미결)**: QR 코드 스캔 및 모바일 카메라 연동 설계 필요.
