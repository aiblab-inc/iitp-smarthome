# 단계별 구현 로드맵 및 변동성 유연화 전략 (Implementation Plan)

> 최종 업데이트: 2026-05-29  
> 기술 스택: Go · Python · Node.js · gRPC UDS · Redis UDS  
> 관련 문서: [DESIGN.md](../DESIGN.md), [flow-scheduling.md](flow-scheduling.md), [flow-device-event.md](flow-device-event.md), [automation-engine.md](automation-engine.md)

---

## 1. 개요

OmniHub 스마트홈 시스템은 다국어 마이크로서비스 격리 아키텍처를 채택하고 있어, 외부 플랫폼(인증 플랫폼 `aib-auth`, 물리 Matter 기기 프로토콜 스택)의 개발 중 변경 가능성 및 일시적 연결 장애가 전체 개발 지연을 초래하기 쉽습니다.

이를 예방하고, 재작업(Rework)을 최소화하기 위해 변하지 않는 **"통신 및 판단 척추망"**을 최우선으로 수립하고 점진적으로 결합하는 **3단계 애자일 구현 로드맵**을 수립합니다.

---

## 2. 3단계 구현 로드맵 (Phased Roadmap)

> [!NOTE]
> 상세 개발 일정(Schedule)은 현재 **미정** 상태이며, 외부 플랫폼(인증, 하드웨어) 준비 시점 및 요구사항 확정에 따라 유연하게 개시됩니다.  
> 본 로드맵은 단계별 **태스크 간의 기술적 선행 의존 관계**만을 명시합니다.

```mermaid
graph TD
    subgraph Phase 1: Core Spine (통신 뼈대 구축)
        p1_1["① UDS gRPC Proto 인터페이스 정의"] --> p1_2["② Mock-Device Matter 서비스 & Redis 구성"]
        p1_2 --> p1_3["③ Gateway & Agent gRPC UDS 파이프라인"]
    end

    subgraph Phase 2: Scheduling & Sync (자동화 및 동기화)
        p1_3 --> p2_1["④ Go Agnostic Timer Heap 구현"]
        p2_1 --> p2_2["⑤ 비상주 Python CLI 헬퍼 브리지 구축"]
        p2_2 --> p2_3["⑥ DB Data Sync (SQLite WAL) 적용"]
    end

    subgraph Phase 3: Integration & Auth (보안 실연동 및 통합)
        p2_3 --> p3_1["⑦ aib-auth S2S 수동 연동 (ETag 304 캐시)"]
        p3_1 --> p3_2["⑧ Tyk Gateway & WebAuthn/MFA 실체화"]
        p3_2 --> p3_3["⑨ WebSocket 브로드캐스트 최종 QA 완료"]
    end
```

---

## 3. 세부 페이즈별 요건 및 마일스톤

### Phase 1: 통신 뼈대 및 Mock 제어망 구성 (최우선 순위)
*   **목적**: 외부망 변동에 차단된 독자적인 내부 UDS gRPC 및 Redis 통신 척추를 세웁니다.
*   **주요 마일스톤**:
    1.  `packages/proto/`를 기반으로 `Gateway(Go) ↔ Agent(Python) ↔ Matter(Node.js)` 간의 UDS 소켓 바인딩 및 gRPC API 뼈대 컴파일 완료.
    2.  Matter Service에 실제 기기가 아닌 **Mock 가상 기기**를 얹어, 기기 제어 요청 수신 시 ACK 성공 응답을 주며 Redis UDS에 `attribute_changed` 이벤트를 퍼블리시하는 시뮬레이터 구축.
    3.  **개발용 우회 모드 (`MOCK_AUTH=true`) 탑재**:
        *   Gateway(Go) 기동 시 환경변수 `MOCK_AUTH=true`를 읽으면, 외부 `auth-server` 백채널 검증을 스킵하고 고정된 `X-User-Id`, `X-User-Role: "SYSTEM_ADMIN"` 헤더를 강제 주입하여 내부 Agent로 흘려보냅니다.
        *   이를 통해 외부 인증 서버가 꺼져 있거나 개발 중인 상황에서도 독자적으로 내부 제어 동작을 완전히 테스트할 수 있습니다.

---

### Phase 2: 초정밀 하이브리드 스케줄러 & 데이터 동기화 (2순위)
*   **목적**: 스케줄러를 가볍고 정밀하게 돌리면서도, 스케줄 규칙 변경 시 Go 바이너리 재빌드가 전혀 없도록 설계합니다.
*   **주요 마일스톤**:
    1.  **시간 무관여 힙 (Time-only Agnostic Heap) 구현**:
        *   Go 스케줄러 데몬은 cron의 복잡성이나 datetime 스펙을 완전히 무시한 채, 오직 `rule_id`와 `next_fire_at` (시간 데이터)만 힙에 얹어 시간 감시(`time.Timer`)를 구동하도록 설계합니다.
    2.  **비상주 Python 헬퍼 브리지 구축**:
        *   Go 데몬은 규칙 변경 시 CLI 파이프로 Python 헬퍼(`cron_helper.py`)를 실행해 STDIN으로 raw JSON을 주입하고, 타임존 보정이 완비된 규격화 플랫 JSON만 돌려받습니다.
        *   이로써, 향후 스케줄 규칙 타입이 복잡하게 확장되어도 Go 바이너리는 재컴파일/재배포 없이 **Python 헬퍼 한 장만 교체하여 런타임 대처**가 가능해집니다.
    3.  **SQLite WAL 모드 동기화**: Gateway SQLite와 Agent SQLite 간의 상태 정합성을 위해 WAL 모드 데이터베이스 트랜잭션을 수립합니다.

---

### Phase 3: 최종 통합 및 `aib-auth` S2S 수동 이식 (최종 단계)
*   **목적**: Mock 바이패스를 제거하고 실 하드웨어 및 실 운영망 보안 경계를 완전히 구축합니다.
*   **주요 마일스톤**:
    1.  `MOCK_AUTH=false` 전환 및 외부 Tyk API Gateway와 실시간 `auth-server` 통합 연동.
    2.  수동 S2S 명세에 맞추어 Gateway(Go)와 Agent(Python)에 **인메모리 ETag 60초 캐싱(304 Not Modified 분기)** 및 **이중 트레이스 ID 전파** 인터셉터를 완전히 수동 이식 완료.
    3.  Vite 웹 UI 대시보드와 WebSocket 브로드캐스트 연결 및 실시간 낙관적 UI 업데이트(2초 이내 이벤트 미수신 시 롤백 및 에러 피드백) 최종 튜닝 및 QA 완료.

---

## 4. 아키텍처 변경 회복 탄력성 가이드 (Recovery Guide)

| 변경 시나리오 | 설계상의 유연한 대처 방안 |
|---|---|
| **물리 기기(Matter) 프로토콜 스택 변경** | **Phase 1에서 구축한 Mock 텔레메트리**로 Agent와 Gateway의 영향도를 완전히 격리하고 있으므로, Matter Service 내부에서 물리 드라이버 결합부만 리팩토링하고 gRPC 프로토콜 및 Redis Pub/Sub 형식은 유지합니다. |
| **`aib-auth` 연동 명세의 2차 변경** | 개발 초기에는 `MOCK_AUTH=true`로 차단하여 개발 흐름을 유지하며, 최종 통합 단계인 **Phase 3**에서 수동 S2S HTTP 인터셉터의 요청/응답 파서 부분만 한정 갱신합니다. |
| **시간 자동화 규칙(cron/datetime) 포맷 확장** | **시간 무관여 힙 설계** 덕분에 Go 스케줄러 데몬을 전혀 고치지 않고, 오직 **`cron_helper.py`** 헬퍼의 파싱/연산 모듈만 수정하여 런타임에 즉시 추가 기능을 활성화합니다. |
