# 서비스별 독립 병렬 개발 및 단품 검증 전략 (Decoupled Development Strategy)

> 관련 문서: [DESIGN.md](../DESIGN.md), [implementation-plan.md](archive/implementation-plan.md) (아카이브)

---

## 1. 개요 및 목적

스마트홈 프로젝트 특성상 실제 물리 Matter 하드웨어 스택 및 타 플랫폼(Apple/Google) 연동 개발의 변동성이 높고, 무거운 LLM 에이전트 추론망의 알고리즘 정합성 검증 주기가 길어 서로의 완성도와 개발 속도를 간섭하기 쉽습니다.

이를 예방하기 위해, **통신 및 프로토콜 규격만 정합된 상태에서 각 마이크로서비스(Node.js Matter, Python Agent, Go Gateway, Frontend Web)의 상호 의존성을 완전히 차단하고 독자적으로 단품 개발 및 개별 E2E QA를 완수할 수 있는 4대 격리 전략**을 수립합니다.

---

## 2. 레이어별 격리 및 독립 개발 전략

```mermaid
graph TD
    subgraph Decoupled Development Mode
        FW[Frontend Web] -->|MSW/Bypass| MockGW[Mock Gateway]
        AG[Agent Service] -->|matter-sim gRPC| SimMAT[matter + matter-sim 경량 스택]
        MAT[Matter Service] -->|Evans gRPC CLI| Evans[gRPC Developer Client]
    end
```

### 2.1 Matter 서비스의 독립 개발 및 단품 검증 (Agent 배제)
Node.js `matter.js` 물리 드라이버 결합, 21개 클러스터 속성 구독, 커미셔닝 60초 타임아웃, SQLite 영속 스토리지(`matter.db`) 입출력에만 100% 집중하여 단독 개발하고 검증하는 방안입니다.

*   **gRPC 단독 검증 (Evans / grpcurl 활용)**:
    - Agent를 가동시키지 않고, gRPC CLI 도구인 **Evans**를 활용해 Matter gRPC 주소 `matter:50053`(TCP, 컨테이너 네트워크)에 직접 연결하여 메서드를 테스트합니다.
    - CLI 상에서 `call InvokeCommand` 또는 `call Commission`을 호출하여 가상/물리 기기 조작 및 `matter.db` 기록을 확인합니다.
*   **Redis Pub/Sub 실시간 텔레메트리 모니터링**:
    - 물리 기기 센서 값 변경 시, `redis-cli`의 `SUBSCRIBE omnihub:event:device:attribute_changed` 명령을 띄워놓고 바이너리 패킷 이벤트가 실시간으로 안전하게 PUBLISH되는지 단독 검증합니다.

### 2.2 Agent 서비스의 독립 개발 및 단품 검증 (Matter 배제)
LangGraph 추론 워크플로우 분기, 3대 가드레일, HomeContext 인메모리 파싱 및 LLM Gemma4의 도구(Tool Call) 판정 신뢰도에만 집중 개발하는 방안입니다.

*   **Matter 제어 단품 검증 = `matter-sim` 경유 (2026-06-22 — `MOCK_MATTER` 제거):**
    - 구 `MOCK_MATTER=true` 인메모리 우회(`control_device`가 gRPC 미호출·낙관 ACK 자가 반환)는 **제거**했다 — E2E를 full-real matter로 통일(기기 주입은 어차피 matter 소유라 mock이 커미셔닝을 대체 못 함).
    - Agent의 **자연어 이해·LangGraph 상태 전이·툴 판정**은 control 실행 없이 단독 검증 가능하다. **control 실행 경로(`control_device`·fast-path)는 `matter-sim`+`matter` 경량 컨테이너로 실 gRPC 검증**한다(sim이 가상 기기·고정 페어링 제공, Redis만 추가).

### 2.3 Frontend Web UI의 독립 개발 및 단품 검증 (백엔드 배제)
월패드 와이드 그리드 화면 조립, 다크모드/글래스모피즘, 실시간 날씨/공기질 경고 다이나믹 무드 오버레이 애니메이션, 그리고 에이전트 대화 창 UI 렌더링에만 집중 개발하는 방안입니다.

*   **MSW (Mock Service Worker) 기법 적용 (Frontend 단독)**:
    - 프론트엔드 코드에 MSW를 탑재하여, 로컬 브라우저 런타임에서 백엔드 REST API(`GET /api/devices` 등)와 WebSocket 연결 및 상태 변경 이벤트를 **가상의 JSON 정적 파일 스크립트로 모사(Mocking)**합니다.
    - 백엔드 서버가 아예 켜져 있지 않아도 웹 브라우저 단독으로 화면을 그리며 UI 인터랙션 검증을 무한히 완수할 수 있습니다.
*   **Gateway의 UI 시뮬레이션 모드 (`WEB_UI_DEV=true`)**:
    - Gateway에 `WEB_UI_DEV=true` 모드를 두어, SQLite DB나 실제 Redis 캐시가 부재한 상황에서도 고정된 10대 가상 기기 명세서를 REST로 쏘아주고 WebSocket으로 무작위 상태 변경을 밀리초 단위로 뿜어내게 설정하여 UI의 대량 패킷 렌더링 병목 현상을 검증합니다.

---

## 3. 격리 모드 스위치 및 환경변수 요약

| 마이크로서비스 | 격리 스위치 | 격리 시 동작 방식 | 검증 대상 |
| :--- | :--- | :--- | :--- |
| **Matter Service** | *독립 기동* | Agent 없이 Evans gRPC 클라이언트를 TCP 주소(`matter:50053`)에 다이렉트 연결하여 쿼리 날림 | 물리 Matter.js 제어 및 `matter.db` 영속성 |
| **Agent Service** | `matter-sim` 경유(2026-06-22 `MOCK_MATTER` 제거) | control 실행은 `matter`+`matter-sim` 실 gRPC로 검증(인메모리 우회 폐기); 추론·툴 판정은 control 미실행 시 단독 | LangGraph 분기 신뢰도, 3대 가드레일, LLM 툴 판정 |
| **Gateway Service** | *격리 스위치 없음* | 인증은 항상 실 aib-auth+Tyk 경유(2026-06-24 `MOCK_AUTH` bypass 폐지). Gateway 검증은 풀스택(`docker-compose.yml`) 구동 필요 | 내부 뼈대 gRPC 파이프라인 및 웹소켓 릴레이 |
| **Frontend Web** | *MSW 활성화* | 백엔드 포트를 호출하지 않고 브라우저 서비스 워커단에서 가상 REST/WS JSON 패킷 모사 | CSS Aesthetics, 와이드 그리드 렌더링 성능 |

### 3.1 dev/test 레이턴시 분석 (임시 도구 — 상주 미포함)

서비스 간 레이턴시·인과 추적은 **dev/test 때만 임시로** 분석한다(운영 어플라이언스에 관측 스택 미상주). 공유 logger가 상시 방출하는 `trace.{request_id, correlation_id}` + `duration_ms`/`hop` 필드(`ipc-contracts §8.5·§8.6`)를 원료로:
- **(권장·경량)** `docker compose logs > run.jsonl` 캡처 후 **DuckDB `read_json_auto`** 로 SQL 질의(서비스/홉별 p95·`correlation_id` 단일 흐름). 띄울 인프라 0.
- **(시각 탐색)** 운영 compose와 분리된 **debug profile**로 ephemeral Loki+Grafana를 띄웠다 내림.

상시 코드/운영 compose에는 포함하지 않는다. 정본 = `ipc-contracts.md §8.6`.

---

## 4. 기대 효과
1.  **의존성 병목(Bottleneck) 해소**: 어느 한 쪽 레이어의 크래시나 기능 미완성 상태가 타 파트의 개발 진행을 전혀 방해하지 않습니다.
2.  **QA 신뢰도 향상**: 단품 테스트의 통제 범위가 명확해져 오류의 발생 근원(Origin of Error)을 신속하게 좁혀낼 수 있습니다.
3.  **병렬 가속화**: 프론트엔드, AI 추론, 물리 프로토콜 엔지니어가 평행 세계에서 동시에 최고 속도로 개발을 전개할 수 있습니다.
