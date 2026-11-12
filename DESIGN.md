# OmniHub 스마트홈 LLM Agent 설계 문서 (v3.0)

> 상태: Redis(TCP) + gRPC(TCP `service-name:port`) 하이브리드 아키텍처 개편 완료 (D1–D12, DM1–DM6 ✅)  
> **Redis 키 계약(단일 출처)**: [`design/redis-keys.md`](design/redis-keys.md) — 모든 키/채널의 명명·구조·소비 규약. 키 불일치는 이 문서 기준.

---

## 목차

- [프로젝트 개요](#프로젝트-개요)
- [모노레포 구조](#모노레포-구조)
- [확정된 설계 결정 사항](#확정된-설계-결정-사항)
- [D1 — Redis & gRPC IPC 하이브리드 네트워크 설계](#d1--redis--grpc-ipc-하이브리드-네트워크-설계) ✅
- [D2 — 메시지 플로우 설계](#d2--메시지-플로우-설계) ✅
- [공간 / 사용자 / 기기 데이터 및 공유 캐시 설계](#공간--사용자--기기-데이터-및-공유-캐시-설계) ✅
- [D3 — HomeContext 및 공유 캐시 연동 설계](#d3--homecontext-및-공유-캐시-연동-설계) ✅
- [D4 — LangGraph 그래프 설계](#d4--langgraph-그래프-설계) ✅
- [D5 — Tool 설계](#d5--tool-설계) ✅
- [D6 — DB 및 Redis 스키마 설계](#d6--db-및-redis-스키마-설계) ✅
- [D7 — Service Manifest 디스커버리 설계](#d7--service-manifest-디스커버리-설계) ✅
- [D8 — 에러 처리 & 타임아웃 전략](#d8--에러-처리--타임아웃-전략) ✅
- [D9 — 인증 & 보안](#d9--인증--보안) ✅
- [D10 — LLM 인프라 및 다중 백엔드 설계](#d10--llm-인프라-및-다중-백엔드-설계) ✅
- [D11 — 아키텍처 제약 조건 및 장기적 개선 방향](#d11--아키텍처-제약-조건-및-장기적-개선-방향) ✅
- [D12 — 배포 및 프로세스 관리](#d12--배포-및-프로세스-관리) ✅
- [D13 — External Tools 롱러닝 태스크 격리 및 job-proxy 연동 설계](#d13--external-tools-롱러닝-태스크-격리-및-job-proxy-연동-설계) ✅
- [D14 — 예약 및 자동화 데이터 흐름 설계 (Flow & Scheduling)](#d14--예약-및-자동화-데이터-흐름-설계-flow--scheduling) ✅
- [D15 — 자동화 판단 엔진 및 타이밍 필터 설계 (Automation Engine)](#d15--자동화-판단-엔진-및-타이밍-필터-설계-automation-engine) ✅
- [D16 — 기기 제어 및 실시간 상태 동기화 피드백 루프 (Device Control & Event Loop)](#d16--기기-제어-및-실시간-상태-동기화-피드백-루프-device-control--event-loop) ✅
- [D17 — 단계별 구현 로드맵 및 변동성 유연화 전략 (Implementation Plan)](#d17--단계별-구현-로드맵-및-변동성-유연화-전략-implementation-plan) ✅
- **Matter Hub 설계 (gRPC & Redis 이벤트 연동)**
  - [DM1 — Controller 초기화 & Storage](#dm1--controller-초기화--storage) ✅
  - [DM2 — Commissioning 흐름](#dm2--commissioning-흐름) ✅
  - [DM3 — 지원 클러스터 범위](#dm3--지원-클러스터-범위) ✅
  - [DM4 — 속성 구독 & 이벤트 발행](#dm4--속성-구독--이벤트-발행) ✅
  - [DM5 — gRPC 서비스 메서드 정의](#dm5--grpc-서비스-메서드-정의) ✅
  - [DM6 — 기기 카탈로그 구조](#dm6--기기-카탈로그-구조) ✅
  - [DM7 — 향후 기기 추가에 대응하는 동적 카탈로그 디스커버리](#dm7--향후-기기-추가에-대응하는-동적-카탈로그-디스커버리) ✅

---

## 프로젝트 개요

아파트 한 세대를 위한 스마트홈 LLM Agent 시스템.  
**Redis (TCP)** 비동기 메시지/공유 캐시와 **gRPC (TCP `service-name:port`)** 동기식 RPC를 결합한 고신뢰성 다국어 마이크로서비스 아키텍처로 구성.

- **사용자:** 가족 (owner + 가족 구성원)
- **배포 환경:** Linux 서버, GPU 탑재 단일 미니 PC 통합형 (i5/Ryzen 5급 CPU, RTX 3060/4060급 GPU, 32GB RAM, 1TB NVMe SSD 권장)
- **공간 구조:** 단순 방 목록 (거실, 안방, 주방 등)

---

## 전체 아키텍처 연동 맵

단일 PC(미니 PC) 내에서 구동되는 각 마이크로서비스들의 물리적 IPC 격리 및 통신 방식에 대한 전체 연동 맵입니다.

```mermaid
graph TD
    %% 외부 연동 및 클라이언트
    subgraph External Network
        WebUI[Vite React App]
        Telegram[Telegram Bot S2S]
    end

    %% 보안 게이트웨이 및 외부 어댑터
    subgraph Edge Layer
        Tyk[Tyk API Gateway]
    end

    %% 내부 마이크로서비스
    subgraph Internal Services
        GW[Gateway Service]
        AG[Agent Service]
        MAT[Matter Service]
        SCH[Scheduler Service]
        KMA[KMA Extension - extensions/kma]
        EXT[External Tools Service]
        MSG[Messenger Service]
        JP[Go job-proxy]
    end

    %% 공유 데이터베이스 및 캐시
    subgraph Data Stores
        Redis[(Redis Server TCP)]
        DB_GW[(gateway.db SQLite)]
        DB_AG[(agent.db SQLite)]
        DB_DDB[(agent.duckdb)]
    end

    %% 통신 채널 연결 (gRPC over TCP service-name:port)
    GW <-.->|gRPC| AG
    AG <-.->|gRPC| MAT
    AG <-.->|gRPC| EXT
    AG -.->|gRPC client| GW
    SCH -.->|gRPC client| AG
    MSG -.->|gRPC client| AG
    EXT <-.->|gRPC UDS| JP

    %% Redis Pub/Sub 및 공유 캐시 연동
    MAT -->|Pub: attribute_changed| Redis
    KMA -.->|relay: kma:current_updated| Redis
    SCH -->|Pub: trigger_fired| Redis
    %% 확장 데이터평면(relay/Supervisor·ext-net) 상세: design/extension-lifecycle.md §8.1
    AG -->|Pub: rules_updated| Redis
    Redis -->|Sub: sync state & triggers| AG
    Redis -->|Sub: trigger timing| SCH
    Redis -->|Sub: notify event| MSG
    
    %% 데이터 저장소 연결
    GW <---> DB_GW
    AG <---> DB_AG
    AG <---> DB_DDB
    GW -.->|Share Cache| Redis
    AG -.->|Share Cache| Redis

    %% 외부 연계망 연결
    WebUI <--->|WebSocket & REST| Tyk
    Tyk <---> GW
    MSG <--->|S2S HTTP API| Telegram
```

---

## 상세 설계 문서 카테고리 맵

프로젝트의 기능과 아키텍처 이해도를 높이기 위해, `design/` 하위에 위치한 상세 설계 파일들을 성격과 계층에 따라 분류하여 아래와 같이 인덱싱을 매핑합니다.

### 1. 코어 인프라 및 핵심 규약 (Core Infrastructure)
*   **[ipc-contracts.md](design/ipc-contracts.md)**: gRPC(TCP `service-name:port`) 인터페이스 및 프로토콜 버퍼 직렬화 규약 정의
*   **[db-schema.md](design/db-schema.md)**: Gateway/Agent의 SQLite 및 DuckDB 스키마, 데이터 소유권 분리 원칙
*   **[logging.md](design/logging.md)**: 교차 서비스 로깅 분석·정책 — 레벨/`event`/`src` 필드, `LOG_LEVEL` env(3 공유 로거), 서비스별 firehose 맵·통합 `event` taxonomy (전역 규약은 `CLAUDE.md` 로깅 규격 정본)
*   **[auth.md](design/auth.md)**: Zero-Trust 기반 인증 흐름 및 Passkey 연동 메커니즘
*   **[extension-lifecycle.md](design/extension-lifecycle.md)** (D20): 확장 서비스 생명주기 — Supervisor·relay 코어, 컨테이너 패키징, enable/disable 인가, 데이터 격리
*   **[god-module-decomposition.md](design/god-module-decomposition.md)** (2026-07-04): 갓모듈 분해 순수 코드이동 설계 — gateway `main.go`(2,724줄) 8파일 분할 + agent `main.py` DB 접근 `db.py` 통합. 동작·인터페이스 불변, 기존 테스트 무변경 통과가 증명. agent `core/` 패키지 전환은 이연 트랙
*   **[redis-degradation.md](design/redis-degradation.md)** (2026-07-04): Redis SPOF 저하 동작 명문화(P3b) — 8서비스 startup 의존 계층(A hard/B lazy)·runtime degradation 서비스별 표·의도된 degradation 6대 불변식(재연결 자가치유·소유키 멱등 재미러·구독 루프 불사·heartbeat fail-open·critical Stream 무손실 vs normal 유실·확장 격리). 키 계약 정본 = redis-keys.md
*   **[metrics-benchmarking.md](design/metrics-benchmarking.md)** (2026-07-04): 개발·벤치마킹 메트릭(P2a) — 1차 소비자=개발(운영 관측 아님). eval/ 하네스에 tokens/s 처리량 정규화(Part1) + 실 agent 파이프라인 스테이지 타이밍(Part2, 공유 logger `event=metric.stage`·AGENT_METRICS 게이팅·비-Redis). Redis 게이지/`/metrics`/회귀게이트 비채택(SPOF·범위). 구현 플랜 = plan-metrics-benchmarking.md

### 2. 마이크로서비스 개별 설계 (Microservices)
*   **[svc-gateway.md](design/svc-gateway.md)**: FastAPI 기반 WebSocket 클라이언트 인터페이스 및 API 라우터 설계
*   **[svc-agent.md](design/svc-agent.md)**: LangGraph 기반 LLM 추론 엔진 및 HomeContext 인메모리 자가 치유(Self-Heal) 설계
*   **[svc-matter.md](design/svc-matter.md)**: Node.js 기반 Matter 컨트롤러 초기화 및 기기 제어 연동 설계
*   **[svc-scheduler.md](design/svc-scheduler.md)**: 10초 주기 인메모리 맵 틱 폴링 기반 시간 트리거 이벤트 발행 서비스 설계
*   **[svc-kma.md](design/svc-kma.md)**: 기상청(KMA) API 연동 및 날씨 상태 정보 이벤트 발행 설계 (확장, relay 경유)

### 3. 지능형 기능 및 제어 흐름 (Intelligent Features & Flows)
*   **[member-profiles.md](design/member-profiles.md)**: 가족 구성원 프로필 설계 — 레이어별 정보 항목, 저장소 소유권 분리, aib-auth 동적 프로필 연동 방안
*   **[features.md](design/features.md)**: 스마트홈 특화 자동화 시나리오(에코세이버, 리마인더 등) 카탈로그
*   **[presence.md](design/presence.md)** (D23-2 G2 — ✅ 확정): 재실 판정 분석·근거·옵션 레이어 — HA `device_tracker` 참조모델, exit 분석, 옵션 1/2/3 트레이드오프·스캐너 사이드카 윤곽. **결정=옵션 1(앱 BSSID 자가보고+TTL)**, 정본 스펙은 svc-gateway 재실 §
*   **[mobile.md](design/mobile.md)** (고려사항 레이어): 개인 모바일 앱(Capacitor) 네이티브 측 고려사항 정리 — ① Matter 커미셔닝(BLE/PASE/OpCred = **플랫폼 SDK 프로비저닝 + matter.js IP 세컨드 어드민**, Model B 기각 근거 · **플랫폼별 credential 2종은 svc-matter DM2 §1 정본**) ② presence 네이티브 빌드(BSSID 읽기·iOS 백그라운드 wake·토큰 보안저장) ③ Capacitor 웹↔네이티브 능력 분할. 정본 스펙은 svc-matter §98·svc-gateway 재실 §·frontend.md §12
*   **[automation-predictive.md](design/archive/automation-predictive.md)** (아카이브): 시계열 패턴 분석 기반 능동형 자동화 제안 파이프라인 설계 (post-MVP)
*   **[flow-scheduling.md](design/flow-scheduling.md)** (D14): 예약 및 크론 자동화 3대 등록 경로 및 생명 주기 흐름 설계
*   **[automation-engine.md](design/automation-engine.md)** (D15): 200ms Debounce, 60s Cooldown 기반 반응/시간형 자동화 조율 엔진 설계
*   **[flow-device-event.md](design/flow-device-event.md)** (D16): 엄격한 피드백 루프 및 자가 치유 기기 제어 흐름 설계
*   **[implementation-plan.md](design/archive/implementation-plan.md)** (D17, 아카이브): 단계별 구현 로드맵 및 개발 단계 모조(Mock) 우회 설계 — 로드맵 전부 ✅ 완료로 `design/archive/`로 이관

---

## 모노레포 구조

```
omnihub/
├── services/
│   ├── gateway/        # Go (Golang) · gRPC(TCP) 프록시 및 WebSocket 고동시성 브로드캐스터
│   ├── matter/         # Node.js · matter.js · 기기 제어 (gRPC Matter Server, Redis Pub)
│   ├── agent/          # Python · LangGraph · LLM 추론 (gRPC Agent Server, gRPC Client)
│   ├── external-tools/ # Python · 외부 HTTP 어댑터 (gRPC Ext-Tools Server; MCP 어댑터는 구현 대상 제외)
│   ├── scheduler/      # Go · 10초 주기 인메모리 맵 틱 폴링 기반 초경량 단일 스케줄러
│   └── messenger/      # Python · Telegram·Discord 어댑터 (Redis Sub + gRPC Client)
├── extensions/         # 교체 가능한 도메인 확장 (D20 · Supervisor 관리 · relay 데이터 평면, Redis 직접접근 없음)
│   └── kma/            # Python · 기상청(KMA) API 폴링 · 확장(service name=kma)
├── packages/
│   ├── proto/          # Protobuf 정의 + gRPC 생성 코드 (Python·Node.js 공유)
│   └── shared-py/      # Python 공통 모듈 (gRPC/Redis 헬퍼, Pydantic 모델 등)
├── pyproject.toml      # uv workspace 루트
├── package.json        # npm workspace 루트
└── docker-compose.yml  # 풀스택 dev (aib-auth+Tyk+코어 통합, 실 인증)
```

- 패키지 관리: Python → uv, Node.js → npm, Go → go.mod
- 통신 인프라: `redis-server` 필수화 (제어망 `omnihub-redis:6379` TCP)

---

## 확정된 설계 결정 사항

| 항목 | 결정 |
|---|---|
| **통신 인프라** | **gRPC** (동기식 RPC) + **Redis** (비동기 이벤트 및 공유 캐시). 둘 다 **TCP `service-name:port`** (전면 컨테이너화 — UDS 폐기). Redis = `omnihub-redis:6379` |
| **gRPC 주소** | `gateway:50051`·`agent:50052`·`matter:50053`·`ext-tools:50054`·`relay:50055` (컨테이너 네트워크 DNS). 확장은 `{name}:{OMNIHUB_LISTEN_PORT}`. manifest `sockets.grpc` 자기서술(`host:port`). Scheduler는 gRPC 서버 없음. 상세 `design/ipc-contracts.md §9` |
| **gRPC 트랜스포트** | **TCP `service-name:port` 단일 모델** (격리된 내부 네트워크, service-name DNS, 외부 미바인딩 — D9 외부노출 차단 충족). **격리 = 네트워크 세그멘테이션**(`core-net`/`ext-net`, 신뢰경계=내부망 격리+Supervisor 네트워크 정책) — UDS 파일권한 폐기. 상세 `design/ipc-contracts.md §9` |
| **영속 DB 경로 규칙** | 기본: `/var/lib/omnihub/{db_name}` / 로컬 개발 폴백: `~/.omnihub/{db_name}` (FHS 영구 보존 규격) |
| **보안 경계** | Tyk API Gateway 최전방 배치 (RS256 서명 검증 및 헤더 주입) + 네트워크 세그멘테이션 격리(`core-net`/`ext-net`, `auth.md §4`) |
| **인증 플랫폼** | **AIBLab Zero-Trust Auth Platform (`aib-auth`)** 수동 S2S 프로토콜 규격 연동 (ETag 60s 캐시 포함) |
| **채팅 스트리밍** | gRPC **Server Streaming** (`Chat` RPC) 사용 → 연결 내에서 즉시 해결되어 req_id 관리 복잡도와 누수 전면 제거 |
| **상태 공유/일관성** | **Redis Shared Memory 캐시 (Hash 구조)**에 실시간 기기 속성 및 공간 정보 저장 → 동기화 복구/자가 치유 용이 |
| **Gateway SQLite** | spaces, device_registrations(label+space_id), household(세대명·주소·좌표 lat/lon·타임존·locale), setup_state (※ users 테이블 전면 제거. 프로필은 aib-auth 소유 → Redis `state:home:profiles` 미러, 로컬 테이블 없음) |
| **Agent SQLite** | automation_rules, execution_history(6개월), pending_suggestions(30일), thread_registry, checkpoints/writes (LangGraph, 1년) |
| **Agent DuckDB** | device_state_log(1년), extension_log(6개월), sensor_view(View) |
| **자동화 Cooldown** | 60초 고정. 모든 트리거(센서 및 scheduler 크론 발화) 통합 적용, 인메모리 캐시 관리 |
| **서비스 디스커버리** | Redis `omnihub:event:sys:service_manifest` 채널과 Redis Hash `omnihub:sys:services`를 이용해 동적 처리 |
| **서비스 Liveness** | self-heartbeat + 멀티 리더. 각 서비스가 `omnihub:sys:health:{svc}`를 5초 간격 SET(EX 15s), graceful 종료 시 DEL(TTL=하드크래시 백스톱). Agent는 의존(matter/scheduler) 생존을 인메모리 폴링해 LLM 도구 게이팅(matter↓→`control_device` 제외+안내, scheduler↓→예약 경고), Gateway는 `GET /api/health/services`로 집계(사람 표시용 — 게이팅 아님). 상세 `design/ipc-contracts.md §8.3` |
| **프론트엔드 스택** | **Vite + React + Vanilla CSS** · **3종 독립 클라이언트(별도 코드베이스) + 공유 `@omnihub/ui`**(2026-06-18, `frontend.md §1`): ① 월패드 앱 ② 관리자/사용자 웹 ③ 모바일 앱(Capacitor 네이티브 래핑 — iOS/Android Matter SDK·생체·presence wake) |
| **프론트엔드 레이아웃** | 클라이언트별 분리 — **월패드=싱글 캔버스 와이드 그리드**(좌 채팅·중 기기제어·우 가족상태, 고정 거치라 폰 리플로우 없음) · **웹=전용 라우팅**(role/scope-gated) · **모바일 앱=자체 네이티브 레이아웃**. 단일 SPA 반응형 1코드 폐기(`frontend.md §2·§11·§12`) |
| **대시보드 실시간성** | WebSocket을 통한 기기 상태 실시간 푸시 (Redis 변경 이벤트 발생 시 0.1초 만에 화면 UI 동기화) |
| **롱러닝 툴 격리** | **Go 기반 job-proxy**를 통한 CCTV 인코딩 및 백업 등 무거운 외부 도구 비동기 격리 실행 및 하이브리드(웹소켓+메신저) 중계 |
| **예약 및 자동화 흐름** | **Agent SQLite 정본 관리** + **Go 단일 스케줄러(10초 주기 인메모리 맵 틱 폴링)**로 설계 극대 단순화 및 Redis 실시간 동기화 |
| **확장 서비스 생명주기** | 통합사업자 **검증**(검증된 카탈로그) + 사용자 **프로비저닝·설치·enable/disable**(Supervisor 경유). 확장=**OCI 컨테이너**. 신규 코어 **`omnihub-supervisor`**(런타임 제어, 하드닝 컨테이너) + **`relay`**(확장→Redis 쓰기 중계, 확장은 Redis 직접접근 없음). **둘 다 Go** — supervisor=컨테이너 런타임 SDK 1급(Gateway→Supervisor gRPC는 **네트워크 격리 단독·토큰 없음** — option 2, gateway→agent/matter 동일 insecure dial), relay=데이터평면 fanin 동시성·토큰버킷·`crypto/ed25519` 검증, 양자 동일 토큰 포맷 라이브러리 공유(`shared-go/logger`·proto `go_package` 기반). 제어평면(gateway·scheduler·supervisor·relay) Go 단일 스택. **런타임 제어 표면 = Docker-compat Engine API**(Go `docker/docker/client`, 얇은 `Runtime` 인터페이스 — Docker·Podman 공통; 제품 선택은 가전 스파이크 후, `extension-lifecycle.md §57·§340`). provision·enable/disable=거주자, remove=critical(deprovision). 인바운드=아웃바운드 주도. 상세 `design/extension-lifecycle.md`·D20 |

---

## D1 — Redis & gRPC IPC 하이브리드 네트워크 설계 ✅

물리 제어 보안 격리 및 분산 상태의 자가 치유를 위해, **gRPC(TCP `service-name:port`)**와 **이중 Redis 격리(별도 인스턴스·별도 네트워크)망**을 결합한 하이브리드 1:N 허브-스포크 토폴로지를 수립합니다. 전 서비스 컨테이너화로 UDS는 사용하지 않으며 격리는 **네트워크 세그멘테이션**(`core-net`/`ext-net`)이 담당합니다(`auth.md §4`).

```
                      [ 외부망 (클라이언트) ]
                               │ JWT / Passkey 요청
                               ▼
                        Tyk API Gateway (Port 8080)
                               │
               ┌───────────────┴───────────────┐
               ▼ (TCP 루프백)                  ▼ (S2S RPC)
┌──────────────────────────────┐       ┌──────────────────────────────┐
│  인증망 Redis (TCP 6379)     │       │    auth-core (Port 3000)     │
│   - Tyk / auth-core 전용     │       │     - S2S SDK 연동           │
└──────────────────────────────┘       └──────────────┬───────────────┘
                                                      │
 ┌────────────────────────────────────────────────────┘
 │
 │                    ┌──────────────────────────────┐
 │                    │  제어망 Redis (TCP, core-net)│
 │                    │  omnihub-redis:6379          │
 │                    └──────────────┬───────────────┘
 │                                   │ TCP (1:N)
 │     ┌─────────────────────────────┼──────────────────────────────┐
 │     │ (Real-time Pub/Sub & Cache) │                              │
 ▼     ▼                             ▼                              ▼
Gateway                       Agent                         Matter
 gRPC Server/Client            gRPC Server/Client            gRPC Server
   │                             │                              ▲
   │                             └─────────── gRPC(TCP) ────────┘
   │                                          matter:50053
   └───────────────── gRPC(TCP) ─────────────────────────────────┘
                      agent:50052
```

### IPC 소켓 구성 사양

#### 1. gRPC Server 주소 맵
모든 RPC(원격 프로시저 호출)는 **TCP `service-name:port`**(컨테이너 네트워크 DNS)로 통신합니다 — UDS 미사용.

*   `GatewayService`: `gateway:50051` (Agent 기동 시 Profile 획득 등)
*   `AgentService`: `agent:50052` (Gateway의 채팅 요청 수신 등)
*   `MatterService`: `matter:50053` (Agent의 기기 제어 명령 수신 등)
*   `ExtToolsService`: `ext-tools:50054` (Agent의 외부 툴 호출 수신 등)
*   `RelayService`: `relay:50055` (확장 데이터 평면 — `extension-lifecycle.md §5`)

#### 2. 이중 Redis 격리 맵 (별도 인스턴스 + 별도 네트워크)
*   **제어망 Redis (TCP, `core-net`)**: `omnihub-redis:6379` (OmniHub 마이크로서비스 간 비동기 이벤트 Pub/Sub 및 HomeContext 공유 캐시 전용. `core-net` 멤버만 도달 — 외부·인증망·확장에서 라우트 없음)
*   **인증망 Redis (TCP, auth 네트워크)**: `auth-redis:6379` (Tyk Gateway 세션, Rate limiting 및 auth-core 토큰 세션 저장소 전용. 인증 네트워크 한정 — `core-net` 미합류)

---

## D2 — 메시지 플로우 설계 ✅

### 플로우 1 — 채팅 요청 (Server Streaming)
gRPC Server Streaming을 통해 Gateway req_id 인메모리 맵 수명 주기와 소멸 처리를 제거하여 구조적으로 가장 단순하고 완벽한 일관성을 확보합니다.

```
Client             Gateway                   Agent (gRPC)                Matter (gRPC)
  │ WebSocket 연결    │                           │                           │
  │ "거실 불 꺼줘"    │                           │                           │
  ▼                   │                           │                           │
Gateway ──────────────┼── gRPC Chat(Request) ───► │                           │
                      │                           │                           │
                      │                           │                           │
                      │ ◄── [Stream Token] ──────┤                           │
                      │     "거실등을"            │                           │
                      │                           │                           │
                      │                           │ ── InvokeCommandRequest ─►│
                      │                           │                            (기기 제어 실행)
                      │                           │ ◄── InvokeCommandResponse ┤
                      │                           │                            (ok=true)
                      │                           │                           │
                      │ ◄── [Stream Token] ──────┤                           │
                      │     " 오프합니다."        │                           │
                      │                           │                           │
                      │ ◄── [Stream Done Marker] ─┤                           │
                      │                           │                           │
```

1.  Gateway가 `agent:50052`(TCP)를 통해 `AgentService.Chat(ChatRequest)`을 호출합니다.
2.  gRPC Server Streaming 채널이 유지되는 상태에서, Agent가 LangGraph 추론 토큰을 수신하는 즉시 `ChatStreamResponse.token`으로 실시간 릴레이합니다.
3.  추론 중 기기 제어(`control_device`)가 감지되면, Agent가 `matter:50053`(TCP)을 통해 `MatterService.InvokeCommand()`를 호출하여 동기식 제어를 수행합니다.
4.  추론 및 제어가 모두 완료되면, Agent가 스트리밍 채널에 `done = true` 메시지를 반환하고 연결을 정상 종료(Close)합니다.

### 플로우 2 — 기기 이벤트 → Redis 공유 캐시 → 자동화
Redis HSET 원자적 상태 갱신과 PUBLISH 통지를 분리하여 이벤트 유실·정합성 문제를 원천 차단하는 흐름입니다.

```
Matter Service                 Redis Cache                     Agent (Automation Engine)
  │                              │                                 │
  │── (1) Redis HSET ───────────►│                                 │
  │   (기기 실시간 상태 캐시 갱신) │                                 │
  │                              │                                 │
  │── (2) Redis PUBLISH ─────────┼────────────────────────────────►│
  │   (omnihub:event:device...)  │                                 │ (HGETALL로 정합상태 보장)
  │                              │                                 │── AutomationEngine.evaluate()
  ▼                              ▼                                 ▼
```

1.  기기 속성 변화 콜백 감지 시, Matter Service는 Redis 공유 캐시 `omnihub:state:device:attr:(node_id):(ep)`를 `HSET`으로 즉시 갱신하여 최신 정합 상태를 보장합니다.
2.  동시에 `omnihub:event:device:attribute_changed` 채널에 속성 변경 이벤트를 `PUBLISH`합니다.
3.  Agent 및 Gateway는 이 이벤트를 `SUBSCRIBE`하여 자신의 로컬 `HomeContext` 캐시를 GIL 원자적으로 갱신하고, Agent `AutomationEngine`은 cooldown 검사(60초) 후 자동화 그래프를 stateless하게 트리거합니다.

### 플로우 5 — Home Profile 동기화 (자가 치유 시나리오)
Gateway가 기기 할당 등 프로필 변경 시 Redis Hash에 `spaces` 및 `device_registrations`를 영속 데이터 기반으로 캐싱합니다.
*   **시작 시**: Agent는 `GatewayService.GetHomeProfile` RPC를 동기식 호출하거나, Redis Hash 캐시 전체를 `HGETALL`로 동기적으로 읽어와 즉각 `HomeContext` 코어를 자가 치유(Self-Healing)합니다.
*   **변경 시**: Gateway가 `omnihub:event:home:profile_updated` 채널에 PUB하여 갱신합니다.

---

## 공간 / 사용자 / 기기 데이터 및 공유 캐시 설계 ✅

### 데이터 소유 및 캐시 저장소 (Redis)

```
[ Gateway SQLite (영속 DB) ]
  spaces:               id, name
  device_registrations: node_id, ep, label, space_id

              ▼ 동기화 적재

[ Redis Shared Cache (공유 메모리) ]
  omnihub:state:home:spaces ──────► Hash { "space-01": "거실", "space-02": "안방" }
  omnihub:state:device:reg ──► Hash { "node-0001:1": "{\"label\":\"거실등\",\"space_id\":\"space-01\"}" }
  omnihub:state:device:attr:node-0001:1 ──► Hash { "cl=6:onOff": "true", "cl=8:currentLevel": "128" }
```

*   **상태 불일치 방지 원칙**: 데이터 변경의 원천 진입점은 Gateway SQLite이며, 변경 즉시 Redis Shared Cache에 동기적으로 거울(Mirroring) 적재합니다. 모든 마이크로서비스는 Redis 캐시를 통해 O(1)로 일관된 상태를 상시 참조합니다.

### aib-auth 연동에 따른 사용자 및 가족 관리 상세 설계

#### 1. 사용자 신원 처리 및 동기화 소멸 흐름
OmniHub는 자체적인 가입 승인 화면을 소유하지 않고, `aib-auth` 플랫폼의 가입 파이프라인에 의존하며 로컬 `users` 테이블을 소유하지 않습니다. **단 "이 세대의 거주자로 만들기"(=`omnihub:resident` scope 부여 + `omnihub-residents` 그룹 추가, enterprise면 승인)는 OmniHub 관리자 웹이 담당**한다(2026-06-18, 3종 프런트 #2 — scope=aib-auth admin API·그룹=Gateway S2S(RP 전제 2), 가입·비밀번호·MFA 등 계정 라이프사이클은 aib-auth. 정본 `frontend.md §11`).

```
사용자: 가입 요청(username=로그인 아이디, v0.17.0) ──► auth-core (Port 3000) ──► 이메일 OTP 검증 완료 (ACTIVE 상태)
                                                       │
                                                       ▼ [JWT 발급 및 클라이언트 전달]
                                                  Tyk Gateway 최전방 통제 진입
                                                       │
                                                       ▼
                                     Tyk가 JWT 검증 후 X-User-Role 등 헤더 주입
                                     OmniHub는 로컬 DB 조회 없이 헤더로 즉각 권한 인가
```

1.  **가입 및 인증**: 사용자가 클라이언트 앱을 통해 `auth-core`에 가입하고(로그인 식별자=**username**, v0.17.0 — email 은 연락·복구용) 이메일 인증을 통과하면 계정이 `ACTIVE` 상태가 됩니다. 로그인 후 refresh token 은 **httpOnly 쿠키**로만 운반된다(`auth.md §2.10`).
2.  **동기화 소멸**: OmniHub가 로컬 DB에 사용자를 직접 저장하지 않으므로, 백채널을 통한 번거로운 사용자 데이터 동기화(Sync) 코드 및 API 파이프라인이 존재하지 않으며 원천적으로 데이터 정합성 충돌이 예방됩니다.
3.  **헤더 신뢰 인가**: Gateway와 Agent는 오직 Tyk Gateway가 주입하는 신뢰 헤더(`X-User-Id`, `X-User-Role`)만을 읽어 도메인 인가를 동기적으로 실시간 처리합니다.

#### 2. 가족 접근 제어 — Group & Scope 인가 모델 (2계층: 거주자/critical)

> **2026-06-13 개정 (D23-2 G1, 모델 A):** 기존 "3계층(L1 그룹 / L2 owner / L3 critical)"을 **단일 거주자 계층 + critical 승격**으로 정합화한다. `omnihub:resident`가 전 거주자 공통 부여 scope로 정의된 이상 "그룹 기반 L1 / owner 기반 L2" 분리는 성립하지 않으므로(아무 거주자나 owner를 통과 → L1=L2), 일반 작업을 단일 거주자 계층으로 합치고 **물리·파괴적 소수만 critical로 승격**한다. D21-12의 "조회·제어=residents 그룹 게이팅" 결정은 본 개정으로 대체된다.

세대 내 사용자 인가는 aib-auth의 **Scope를 단일 근거**로 처리한다. aib-auth의 `role` 필드는 표시용 레이블이며 OmniHub 도메인 인가에 사용하지 않는다(고정 enum 폐지 — 특정 역할값에 의존하지 않음).

**Group**

| 그룹명 | 용도 |
|---|---|
| `omnihub-residents` | 세대 거주자 전체. **파싱만 하며 인가 게이팅에는 사용하지 않는다**(§2.6 확장 포인트). 거주자 판별은 `omnihub:resident` scope 보유로 한다 |

**Scope**

| 스코프 | 발급 방식 | 용도 |
|---|---|---|
| `omnihub:resident` | aib-auth seed가 전 거주자에게 부여 (로그인 JWT 항시 포함) | **거주자 baseline — 모든 보호 라우트의 단일 게이트**(조회·제어·일반 CRUD). ※ **aib-auth seed config 요구사항**: `omnihub:resident` scope를 전 거주자에게 부여. 역할 `resident`(소문자)는 표시용 레이블일 뿐 인가 미사용. 구 scope `omnihub:owner`·역할 `OMNIHUB_RESIDENT`에서 개명(D23-2 G1) |
| `omnihub:critical` | `POST /idp/auth/token/elevate` PIN/MFA 승격 (5분 단기 토큰) | **고위험 승격** — 게스트 도어 PIN·파괴적 삭제·확장 remove(deprovision). ※ 커미셔닝은 2026-06-22 resident로 하향(아래 매트릭스 주석) |

**인가 매트릭스 (2계층)**

| 레이어 | 판단 근거 | 허용 작업 |
|---|---|---|
| **거주자** | JWT scope ∋ `omnihub:resident` | 조회 전반 · 기기 제어(on/off, WS chat¹) · presence 하트비트 · 공간 생성/이름변경 · 기기 할당 · **기기 커미셔닝**(2026-06-22 critical→resident 하향) · 자동화 규칙 CRUD · 자동화 제안 승인/거절 |
| **critical** | JWT scope ∋ `omnihub:critical` | 게스트 도어 PIN 발급/회수 · DELETE 기기·공간 · **확장 서비스 remove(deprovision)**(D20 — `extension-lifecycle.md §4`). 킬스위치는 제거됨(elevation 메커니즘 보존) |

> **개정 (2026-06-22 — 커미셔닝 critical→resident):** Matter 커미셔닝은 느리고(PASE·네트워크) 실패-재시도가 빈번해, critical의 **5분 단기 승급 토큰**이 커미셔닝 도중 만료→재승급을 강요하는 실패 모드가 실재한다. 커미셔닝은 *additive*(물리 기기+페어링 코드+온넷 필요)라 파괴적/프라이버시 op보다 위험이 낮아 거주자 계층으로 하향한다. **나머지 4종(DELETE 기기·공간, 게스트 도어 PIN, 확장 deprovision)은 critical 유지**(승급 실용적·공용 월패드 구조적 제외 §9 실질 보호 유지). 여파: 월패드가 *기기 추가*는 가능(수용), 삭제·도어코드·deprovision은 여전히 제외. 정본 정합: auth.md §2.5(매트릭스·§148 load-bearing·§196 표). 코드: `services/gateway/main.go` `handleCommission` `omnihub:critical → omnihub:resident`.

¹ WS chat의 `omnihub:resident` scope 강제는 in-band OTT 핸드셰이크 시 verify가 반환하는 `user_scopes`로 scope를 바인딩해 성립한다(D23-2 G4·G5 확정 — verify가 user_scopes 반환).

**aib-auth RP 전제 사항 (2건)**
1.  **User-level scope grant**: Admin이 특정 user에게 scope를 부여하면 이후 발급되는 로그인 JWT에 해당 scope가 자동 포함됨.
2.  **S2S 그룹 멤버 관리 API**: Gateway S2S 클라이언트(Client Credentials)가 그룹 멤버 추가/제거를 직접 호출 가능한 내부 API 제공 (예: `POST /internal/groups/:id/members` — auth-server 직접 백채널, native 경로).

#### 3. 세션 킬스위치 (Session Killswitch) — ⚠️ 제거됨

> **제거 결정 (2026-06):** aib-auth S2S API에 토큰 revoke 백채널 엔드포인트가 존재하지 않는다(`/internal` 그룹에 revoke 라우트 부재 — 2026-06-15 `swagger.json` 대조 확인). 이에 따라 OmniHub D9 세션 킬스위치 관련 코드(`RevokeUserSessions`, `handleAuthRevoke`, `/api/auth/revoke/` 라우트)와 S2S `revokeToken(userId)` 호출은 전면 제거되었다.
>
> 현행 스펙에서 가능한 세션 폐기 수단: `/auth/logout`(사용자 본인 세션), `PATCH /admin/users/{id}/status`(관리자 계정 비활성화), 운영 플레이북의 직접 DB UPDATE. **S2S service 토큰으로 특정 사용자 전체 세션을 강제 폐기하는 엔드포인트는 부재**한다. 킬스위치 재도입이 필요하면 별도 설계 주제로 다룬다(L3 elevation 메커니즘은 위 매트릭스에 보존).

---

## D3 — HomeContext 및 공유 캐시 연동 설계 ✅

### HomeContext 2단계 캐시 아키텍처

```python
class HomeContext:
    def __init__(self, redis_client):
        self.redis = redis_client
        self.spaces: list[dict] = []
        self.devices: dict[tuple, dict] = {}
        self.unassigned_devices: list[dict] = []
        self.user_profiles: dict[str, dict] = {}  # user_id -> profile_data (가족 동적 프로필 캐시)
        self.extensions: dict[str, Any] = {}
        self.presence: dict[str, dict] = {}  # user_id -> {present, last_seen} (추정 재실 — Gateway 단일 writer, D21-7)

    async def self_heal(self):
        """기동 시 또는 유실 발생 시 Redis 캐시 전체를 조회하여 메모리 캐시를 원자적으로 강제 일치"""
        # Redis omnihub:state:home:spaces, omnihub:state:device:reg, omnihub:state:home:profiles, omnihub:state:device:attr:* 쿼리
        # spaces, devices, user_profiles 원자적 적재
```

*   **이점**: Redis HGETALL 동기식 복구를 통해 Split-Brain 취약점을 원천 제거하고, 기동·장애 시 Redis 메모리 캐시를 정본으로 원자적 자가 치유가 가능합니다.
*   **토큰 절약 필터링**: 제어/센서 클러스터가 전혀 존재하지 않는 Root Node(endpoint 0)는 시스템 프롬프트 주입 대상에서 영구적으로 필터링하여 LLM 토큰 비용을 최소화합니다.

---

## D4 — LangGraph 그래프 설계 ✅

gRPC Server Streaming 연동 및 Tool 무한 루프 폭주를 완벽하게 제어합니다.

### chat_graph 및 automation_graph 분리 규칙

| 그래프 | 진입점 | Checkpointer | 스트리밍 방식 | temperature |
|---|---|---|---|---|
| `chat_graph` | gRPC Chat (Streaming RPC) | `SqliteSaver` (세션 유지) | gRPC Server Stream (`yield`) | 0.1 |
| `automation_graph` | AutomationEngine 내부 기동 | 없음 (Stateless) | 없음 (단발성) | 0.0 |

### Tool Call 에러 피드백 및 무한 루프 차단 (`R12`)
*   `ToolNode(handle_tool_error=True)`를 적용하여 Tool 예외를 LLM이 `ToolMessage`로 직접 수신하여 보완 추론하게 유도합니다.
*   `ChatState` 및 `AutomationState`에 `tool_call_count: int` 카운터를 포함합니다. LLM 재시도 횟수 누적이 **5회 이상**(`tool_call_count >= 5`)일 경우, 예외 없이 추론을 강제 종료하고 사용자에게 정중한 에러 메시지를 반환합니다.

---

## D5 — Tool 설계 ✅

### `control_device` 단일 추상화 및 런타임 검증
LLM에게는 단일 추상화된 `control_device(targets[], action, value)` 도구 하나만 제공합니다. `targets`는 `{node_id, ep}` 배열(1~N) — 멀티 기기 발화("거실 불 다 꺼줘")를 1콜로 처리합니다(D21-4).

```
LLM: control_device(targets=[{node-0001,1}, {node-0005,1}], action="turn_off")
                  │
                  ▼ [Agent 내부 라우터 — 항목별]
    HomeContext (Redis 캐시) 조회 및 지원 메타데이터(min, max, enum·오프라인) 검증
                  │
                  ├─► 항목 검증 실패: 해당 항목 reject 기록 (나머지 계속 — best-effort)
                  └─► 항목 검증 성공: rpc InvokeCommand(InvokeCommandRequest) 호출
                  │
                  ▼ ToolMessage: 항목별 성공/실패 목록 반환
```

---

## D6 — DB 및 Redis 스키마 설계 ✅

### Redis 공유 상태 스키마

#### 1. 공간 프로필 (`omnihub:state:home:spaces`)
*   **구조**: Hash
*   **필드**: `[space_id] → space_name` (예: `"space-01" → "거실"`)

#### 2. 기기 등록 데이터 (`omnihub:state:device:reg`)
*   **구조**: Hash
*   **필드**: `[node_id:ep] → JSON string` (예: `"node-0001:1" → "{\"label\":\"거실등\",\"space_id\":\"space-01\"}"`)

#### 3. 미할당 기기 (`omnihub:state:device:unassigned`)
*   **구조**: Hash
*   **필드**: `[node_id] → catalog_json` (커미셔닝 완료 후, assign_device 시 HDEL)
*   **관리**: Matter 서비스가 HSET/HDEL. Agent self_heal 시 HGETALL로 복구.

#### 4. 실시간 기기 클러스터 상태 (`omnihub:state:device:attr:(node_id):(ep)`)
*   **구조**: Hash
*   **필드**: `[cl:(attribute)] → raw_value` (예: `"6:onOff" → "true"`, `"1026:measuredValue" → "2250"`)

### Agent DB 데이터 보존 정책 ✅

**목적**: 패턴 분석(자동화 제안 생성) 품질 확보를 위한 중장기 데이터 보존.

| 데이터 | 저장소 | 보존 기간 | 삭제 기준 |
|---|---|---|---|
| `checkpoints` (대화 이력) | SQLite | **1년** | `thread_registry.last_active_at` < 1년 전 |
| `device_state_log` (센서/기기) | DuckDB | **1년** | `ts` < 1년 전 |
| `execution_history` (자동화 실행) | SQLite | **6개월** | `executed_at` < 6개월 전 |
| `extension_log` (확장 서비스) | DuckDB | **6개월** | `ts` < 6개월 전 |
| `pending_suggestions` (자동화 제안) | SQLite | **30일** | `expires_at` 만료 또는 `status = rejected` |

**`thread_registry` 테이블**: `checkpoints` 기간 기준 삭제를 위한 보조 테이블.  
LangGraph 내부 `checkpoints` 테이블에 타임스탬프가 없으므로 Chat 요청마다 `thread_id → last_active_at`을 UPSERT하여 시간 기준을 별도 관리한다.

**cleanup 실행 시점**:
- 서비스 기동 시 1회 (`checkpointer.setup()` 이후)
- 매일 03:00 KST 정기 실행 (`run_periodic_cleanup`)

---

## D7 — Service Manifest 디스커버리 설계 ✅

백엔드·확장 서비스(matter·scheduler·kma 등)가 시작 시 자신의 manifest 정보를 등록하는 디커플링 설계입니다(코어=직접 HSET / 확장=Supervisor, 아래 note).

```
코어 서비스(matter·scheduler) 시작                    ← 확장은 Supervisor가 등록(아래 note)
  ├── (1) Redis HSET omnihub:sys:services [service_name] [manifest_json] 적재
  └── (2) Redis PUBLISH omnihub:event:sys:service_manifest [service_name] 발행
                                  │
                                  ▼
Agent (SUBSCRIBE) ────────► manifest 수신 시 즉시 gRPC Client(`sockets.grpc` — TCP `host:port`) 생성 및 툴 동적 갱신
```

> **확장(D20)의 등록 경로**: 확장은 `omnihub:sys:services`에 직접 쓰지 못한다(Redis 미접근). **manifest 전체(능력 필드 tools·context·events + 주소 필드 `sockets.grpc`)는 `Supervisor`가 통째 HSET** + `service:manifest` 발행 → Supervisor가 `sys:services` 단일 writer. 레코드 형태는 코어와 동일하여 위 Agent 소비 로직은 무변경. 상세 `design/extension-lifecycle.md §5·§7.3`.

*   **Slow-Joiner 방어(HGETALL 동기 복구)**: Agent 기동 시 `omnihub:sys:services` 해시를 `HGETALL`로 동기 획득하여 manifest를 완전 복구하므로, 서비스 기동 순서/지연으로 인한 불완전 수신을 원천 방어합니다.
*   **동적 컨텍스트 기여 프레임워크 (Dynamic Context Contribution - 확정)**: 
    - 확장 서비스는 `context_contributions` 블록에 시맨틱 섹션명(`section_title`), 상태 슬롯(`slot` — Supervisor가 `redis_cache_key=omnihub:state:ext:{name}:{slot}` 도출, 확장은 키 직접 명명 금지), 자연어 포맷(`format_template`)을 선언합니다(`extension-contract.md §8.5`). 코어 서비스(matter 등)만 `redis_cache_key`를 직접 명명합니다.
    - **가드레일 및 최적화 (Fail-Safe & High Performance)**:
      1. **100% 인메모리 조립**: 매 LLM 요청 시 제어망 Redis 아웃바운드 쿼리 병목을 피하고자 백그라운드 이벤트로 동기화된 인메모리 캐시(`self.extensions`)만 독취하여 동적 조립을 초고속(O(1))으로 실행합니다.
      2. **KeyError 방어 (`SafeFormatter`)**: JSON 속성이 일시 누락되어도 Agent가 크래시되지 않도록 `{N/A: key 누락}`으로 우회하는 커스텀 Formatter를 적용합니다.
      3. **Prompt Overflow 방어**: 단일 서비스 렌더링 글자 수 한도를 **최대 1,000자**로 제한하여 비정상적인 덤프 데이터 주입 시 강제 자르기(Truncate)로 시스템을 철저히 방어합니다.

---

## D8 — 에러 처리 & 타임아웃 전략 ✅

### gRPC 네이티브 타임아웃 및 예외 정책

| 호출 경로 | 타임아웃 | 초과 시 gRPC Status Code | 복구 및 사용자 피드백 |
|---|---|---|---|
| Gateway → Agent `Chat` | 60초 | `DEADLINE_EXCEEDED` | Gateway가 클라이언트에 스트림 중단 고지 |
| Agent → Matter `InvokeCommand` | 5초 | `UNAVAILABLE` | LLM에 에러 반환 → 사용자에게 "기기 응답 없음" 안내 |
| Agent → Ext-Tools | 10초 | `DEADLINE_EXCEEDED` | LLM에 에러 반환 → 대체 지식 추론 |
| Gateway → Redis (HSET+PUBLISH, MULTI/EXEC 원자) | 2초 | Redis ConnectionError | DB 롤백 후 HTTP 500 에러 처리 (부분적용 없음 — G8) |

*   **Redis 연결 유실 복구 정책**: 모든 마이크로서비스 내 Redis 클라이언트는 최대 30초 동안 **지수 백오프 재시도**를 수행하며 연결 자동 복구를 시도합니다.
*   **gRPC(TCP) 연결 유실 및 크래시 복구 정책 (ServiceConfig Retry)**:
    *   TCP 채널은 마이크로서비스(컨테이너) 재기동이나 프로세스 크래시 시 일시적인 연결 끊김(`UNAVAILABLE`, `Broken Pipe` 등)이 발생할 수 있습니다.
    *   이를 코드 단의 번거로운 예외 래핑 없이 투명하고 무중단으로 복구하기 위해, **Go 및 Python gRPC 클라이언트 다이얼 시 네이티브 `ServiceConfig` 재시도 정책(Retry Policy JSON)**을 강제 바인딩합니다.
    *   *재시도 설정*: 최대 5회 시도, `UNAVAILABLE` 및 `ABORTED` 에러 코드 대상, 지수 백오프(초기 100ms, 최대 1.5s, 곱하기 2.0). 이를 통해 선언적이고 완벽한 gRPC IPC 탄력성(Resilience)을 확보합니다(service-name DNS 재해석 포함).

---

## D9 — 인증 & 보안 ✅

### 1. 최전방 API 게이트웨이 (Tyk Gateway) 경계 보안
모든 외부 클라이언트 요청(HTTPS/WSS)은 최전방의 **Tyk API Gateway**를 거치도록 통제합니다. auth-core 엔진과 OmniHub 내부 서비스들은 외부망에 직접 노출되지 않고 Tyk 가드 내에서 보호됩니다.

*   **API별 경계 경로 분리 및 권한 통제**:
    *   **Debug UI API (`/debug`)**: `"use_keyless": true` 설정으로 무인증 개방하여 로컬/샌드박스 개발을 위한 Debug HTML 및 에셋 서빙을 보장합니다.
    *   **WebSocket API (`/ws`)**: `"use_keyless": true`. 연결은 keyless로 열고, **연결 후 in-band `{type:"auth", token:<OTT>}` 메시지**로 인증한다(URL에 토큰 비노출). Gateway가 OTT를 S2S verify로 검증·scope 바인딩(verify가 name+user_scopes 직접 반환 → getUserScopes 불요), ~15분 창 in-band 재인증(D23-2 G4·G5, auth.md §2.1). 미인증 데드라인 5초.
    *   **재실 하트비트 (`/api/presence/heartbeat`)**: `"use_keyless": true` (D23-2 G2). 백그라운드 보고가 단기 JWT에 의존하지 않도록, Gateway가 `X-Presence-Token`(기기 presence 토큰, SQLite `presence_devices` 해시 조회)을 직접 검증한다. `/ws` OTT와 동형 패턴. (발급 라우트 `/api/presence/device/register`는 일반 JWT 경로.)
    *   **메인 Gateway API (`/api/*`)**: `"use_keyless": false` 설정으로 완벽 통제하고, RS256 JWT 서명 검증을 의무화합니다. (gateway listen이 구 catch-all `/`에서 `/api/`로 이동 — `/`는 프론트 정적 진입으로 분리. 전체 ingress 토폴로지·`/idp` 분리 정본 = `svc-gateway.md` "Tyk Ingress 라우팅 토폴로지".)
*   **RS256 JWT 서명 검증 및 식별 필드 매핑**: Tyk Gateway가 `auth-core`의 JWKS 엔드포인트(`/idp/auth/.well-known/jwks.json`)에서 RS256 공개키를 실시간 폴링하여 JWT 서명을 완벽하게 검증합니다 (`enable_jwt: true`, `jwt_jwks_url` 바인딩). 특히, Tyk의 세션 및 클라이언트 정책 식별자가 JWT Header의 `kid`값으로 오인되어 캐시 룩업 에러(`key not found`)를 내는 것을 방지하기 위해, `"jwt_identity_base_field"`와 `"jwt_client_base_field"`를 모두 사용자 고유 UUID인 **`"sub"`**로 정확히 매핑하여 인가를 완성합니다.
*   **위조 헤더 제거 및 신뢰 헤더 주입**: 외부에서 인입된 `X-User-*` 헤더를 즉시 제거하고 (`global_headers_remove`), JWT 검증 성공 시 Tyk가 신뢰할 수 있는 사용자 정보 헤더(`X-User-Id`, `X-User-Username`(v0.17.0), `X-User-Role`, `X-User-Email`)를 `$tyk_context` 변수를 통해 안전하게 주입하여 내부망으로 릴레이합니다.
*   **분산 트레이싱 헤더 (`X-Request-Id` & `X-Correlation-Id`) 안전 격리 및 전파**:
    *   **`X-Request-Id`**: 클라이언트로부터 유입되는 외부 트레이스 ID를 강제로 제거(`global_headers_remove`)하여 인젝션 및 변조 위협을 차단한 뒤, Tyk가 매 요청마다 고유하게 발급한 보안 고유 요청 UUID(`$tyk_context.request_id`)를 `X-Request-Id` 헤더로 주입해 다운스트림 gRPC 트레이싱 사슬에 전달합니다.
    *   **`X-Correlation-Id`**: **비즈니스 트랜잭션 단위** 인과 ID다(aib-auth v0.11.0). 브라우저 SDK는 기본적으로 발급하지 않으며 `withTransaction()`/`beginTransaction()`으로 묶은 요청들에만 동일 값을 실어 보낸다 — 즉 "세션 전체 하나의 ID"가 아니라 명시적 트랜잭션 경계 단위다. 인입 시 임의 제거 대상에서 제외해 백엔드로 pass-through 전파하되, **부재 시(평시 단일 요청·raw WebSocket·S2S 직접호출) 백엔드가 `X-Request-Id` 값으로 폴백**해 흐름 연속성을 보장한다(정본 계약 `ipc-contracts.md §8.5`).

### 2. AIBLab Zero-Trust Auth Platform (`aib-auth`) 및 S2S SDK 연동
OmniHub는 자체 JWT 발급 및 서명 관리를 배제하고, `aib-auth` 플랫폼의 `auth-core` 서비스와 백채널로 연동합니다.

*   **S2S (Server-to-Server) 백채널 신원 검증** (D23-2 G4·G5 정합):
    *   WebSocket 인증은 **in-band OTT 핸드셰이크**다(연결 후 `{type:"auth", token:<OTT>}` — §1 `/ws`). Gateway가 OTT를 **`VerifyOneTimeToken`**(S2S verify)으로 동기 검증하며, verify가 `user{id,name}` + `user_scopes[]`를 **단일콜**로 반환해 세션 scope를 바인딩한다(별도 `getUserScopes` 불요 — G5). REST(`/`)는 Tyk RS256 JWT 검증(§1)이라 S2S verify 비경유.
    *   Gateway는 **Go 서비스**이므로 S2S 클라이언트는 **`packages/shared-go/auth_s2s`**(aib-auth 수동 연동 가이드 기반 자체 구현, v0.11.0 와이어 snake_case 정합)를 공통 의존성으로 쓴다. (구 "Python S2S Server SDK `verifyUser`·`shared-py` 의존" 서술은 폐기 — Gateway=Go, OTT verify=`VerifyOneTimeToken`.)
*   **메신저 신원 바인딩 = 웹 프로필 self-assert (D23-4 N1 — OTT 페어링 폐기)**:
    *   ~~OTT 페어링 흐름~~은 폐기되었다(aib-auth OTT enum에 메신저/기기 페어링 scope 미존재). 바인딩은 **로그인 사용자가 웹에서 자기 프로필에 메신저 ID를 입력**하는 self-assert로 만든다 — 정본 = aib-auth `profile_data.accounts`(`{telegram, discord, ...}`), Gateway가 유일성 검사. 상세 `integration-messengers.md §2.3`·`auth.md §2.2`.
*   **OmniHub `users` 테이블 완전 제거 및 아키텍처 초단순화**:
    *   OmniHub Gateway SQLite DB 내에서 `users` 테이블을 완전히 삭제하여 데이터 중복 소유권 및 동기화 오류 리스크를 원천 차단합니다.
    *   가족 구성원의 스마트홈 인가는 Tyk Gateway가 주입하는 JWT scope 클레임(`omnihub:resident`=거주자 baseline, `omnihub:critical`=고위험 승격)을 100% 신뢰하여 동기식으로 즉각 처리합니다(그룹은 게이팅 미사용). 상세 매핑은 D9 §2(가족 접근 제어 — 2계층) 참조.
    *   알림 전송을 위한 메신저 페어링 정보(`telegramId`, `discordId`)는 **aib-auth `profileData.accounts`가 정본**이다(D23-4 N1 — Messenger 자체 SQLite `messenger_links` 폐기). Gateway가 민감정보 제외 투영 `state:home:messenger_routing`으로 미러링하고 Messenger는 **무상태**로 그 투영만 소비한다.
    *   **인가 scope**: Messenger는 역할을 캐시·동기화하지 않는다. 인가 scope=`omnihub:resident` 하드코딩이다(S2S getUserScopes 폐기, 2026-06-24 — 메신저는 critical 구조적 제외·단일 세대 균일 거주자·`messenger-s2s` 시드 비대상이라 client_credentials 불가. `integration-messengers.md §2.5`). `omnihub:critical`은 elevatable이라 메신저 경로로 발동 불가(웹 승격 전용 — 의도된 보안 경계). **groups(수평 권한) 도입 시 per-message getUserScopes 재도입 = seam.**

### 3. 이중 Redis 인스턴스 물리적 격리 체계 구축
Tyk/인증망이 해킹당할 때의 물리 제어망 침투(Lateral Movement) 위험을 원천 방어하기 위해, Redis 프로세스를 두 종류로 완벽 격리합니다.

*   **인증망 Redis (TCP, auth 네트워크)**: 
    *   Tyk 및 auth-core 전용 세션 보관소로, `auth-redis:6379`에 바인딩합니다(인증 네트워크 한정).
    *   Tyk 침해 시에도 해당 격리 인스턴스만 오염되며, **`core-net`에 합류하지 않아** 스마트홈 제어망으로의 침투가 차단됩니다(라우트 부재).
*   **제어망 Redis (TCP, `core-net`)**: 
    *   스마트홈 물리 제어 및 이벤트 전파 전용으로, `omnihub-redis:6379`에 바인딩하며 **`core-net` 전용**(외부·인증망·확장 미합류)으로 격리합니다.
    *   **네트워크 멤버십**이 실제 접근 경계다 — `core-net` 비합류 시 라우트 부재. `protected-mode`는 비인증 외부 연결 거부의 보조 수단일 뿐(인터페이스 바인딩 후엔 멤버십이 정본).

### 4. 네트워크 세그멘테이션 신뢰 경계 구축
전 서비스 컨테이너화로 **UDS 파일권한 격리를 폐기**하고, 내부 gRPC·Redis 통신 경계를 **컨테이너 네트워크 멤버십**으로 강제합니다(`auth.md §4` 정본).

```
auth 네트워크   : Tyk · auth-core · auth-redis            (인증 도메인 폐쇄)
core-net        : gateway·agent·matter·scheduler·
                  ext-tools·relay·omnihub-redis           (제어망 데이터 평면)
ext-net         : 확장 컨테이너 + relay·agent(듀얼홈) + 인터넷 NAT  (확장 격리)
```

*   **경계 강제 = 멤버십**: 다른 네트워크 컨테이너끼리는 기본 라우트가 없다(방화벽/프록시 불요). 제어망 Redis·코어 gRPC는 `core-net` 전용이라 인증망·확장에서 도달 불가.
*   **코어-코어 gRPC**: Gateway↔Supervisor 포함 코어 간 gRPC는 **네트워크 세그멘테이션 격리 단독**(별도 S2S 토큰 없음 — option 2, 2026-06-20). 인가(Remove=critical 등)는 Gateway가 웹 인증·elevate로 집행(`extension-lifecycle.md §8.4`).

---

## D10 — LLM 인프라 및 다중 백엔드 설계 ✅

*   세부 드라이버 추상화 및 백엔드(**LM Studio**(현행 운영 핀) / Ollama / vLLM / SGLang RadixAttention) 설정 정책은 기존 규격과 동일합니다.
*   **격리 경계 강화**: 외부 LLM 호환 엔진(HTTP/TCP)과의 통신은 오직 `AgentService` 내부 드라이버 내에서만 로컬 루프백(`127.0.0.1`)으로 제한되며, 타 서비스는 오직 `core-net` 격리된 gRPC(TCP `agent:50052`)를 통해서만 대화합니다.
*   **기본 LLM 모델 락인(Lock-in)**: 에이전트 서비스가 이용하는 기본 LLM 모델은 **qwen3.5 9B MLX**(+ 시스템 프롬프트 정적부 `LLM_PROMPT_LANG=en` + 하이브리드 thinking 오프 `LLM_REASONING_EFFORT=none`)로 고정하며, `LLM_MODEL` 환경 변수가 누락되었을 때의 Fallback 값으로 지정합니다. (2026-07-05 모델 교체 — 구 gemma4:latest→gemma4:26b-mlx→현행. 근거 = 표준 3발화·약국 ext·난이도 사다리 3종 벤치 종합: 전건 정확·무토큰 폴백 0·합산 최속권, 정본 `design/plan-agent-prompt-tuning.md` §P12. ⚠️ qwen 은 ko 프롬프트에서 L5 능력경계 우회 실측 — en 세트 유지)
    *   **2026-07-17 서빙 백엔드 교체(§P14)**: Ollama → **LM Studio**(동일 qwen3.5 9B MLX). 이에 따라 Fallback 값 표기도 LM Studio 식별자 `qwen/qwen3.5-9b`, 엔드포인트 `:1234/v1` 로 갱신. thinking 오프는 `reasoning_effort` 파라미터만 유효(`chat_template_kwargs`·`/no_think` 무동작 실측) — 재검증 = ab 1런 + 난이도 사다리 3런, 판정 축 전건 유지·라운드 평균 지연 3~4×↓. 정본 = `design/plan-agent-prompt-tuning.md` §P14
*   **최종 에이전트 아키텍처 확정 (단일 7B LLM + Fast-Path Bypass)**: 
    *   로컬 GPU 자원(VRAM 8GB~12GB) 보호 및 CCTV NVENC 인코딩 프로세스와의 안정적 공존을 위해 **단일 고성능 LLM(7B, gemma4:latest) 기반의 LangGraph 아키텍처(옵션 1)**를 최종 기둥으로 삼습니다. (상시 VRAM 점유 약 5.5GB 이하)
    *   단일 7B 모델 통과에 따른 단순 물리 제어 명령 지연(1.2s~1.8s)을 원천 차단하기 위해, Gateway 진입로 또는 Agent 초입 레이어에 **초경량 정규표현식(Regex)/딕셔너리 기반 Fast-Path Bypass Parser**를 통합합니다.
    *   "거실 불 켜줘", "안방 온도 조절해줘" 등 정형화된 1단계 제어 발화는 LLM 추론을 거치지 않고 **50ms 이내에 즉각 홉(Direct Matter RPC)**으로 실행 처리하고, "날이 더운데 알아서 조절해줘" 같은 고난도 복합 발화는 **Slow-Path(LangGraph 7B 추론망)**로 안전하게 Fallback합니다.


---

## D11 — 아키텍처 제약 조건 및 장기적 개선 방향 ✅

### 하이브리드 아키텍처 도입에 따른 신규 제약 조건 및 예방책

1.  **Redis 브로커 SPOF (R25)**
    *   **제약**: 단일 머신 구조에서 Redis 데몬 중단 시 이벤트 전파 및 공유 캐시 갱신이 전면 마비됩니다.
    *   **예방책**: compose `depends_on: {omnihub-redis: {condition: service_healthy}}`로 Redis(NATS 대비 풋프린트가 현격히 낮고 안정적)를 최우선 크리티컬 종속성으로 강제 결합 — Redis healthcheck 통과 전 종속 서비스 기동 보류(D12, 구 systemd `Requires=` 대체).
2.  **gRPC(TCP) 클라이언트 채널 생명주기 관리**
    *   **제약**: 서비스(컨테이너) 크래시 및 재기동 시 gRPC TCP 채널이 일시 차단(Broken pipe·`UNAVAILABLE`)될 수 있습니다.
    *   **예방책**: gRPC Client Stub에 커넥션 풀 및 자동 재시도 헬퍼(gRPC retry policy `serviceConfig`)를 바인딩하여 투명하게 복구합니다.

---

## D12 — 배포 및 프로세스 관리 ✅

> **프로세스 관리 모델 = docker-compose 단일 (확정 2026-06-24, A).** 프로덕션·dev 모두 `docker-compose.yml` 단일 스택으로 구동한다(MOCK_AUTH 제거 시 "docker compose 단일 경로" 확정의 연장 — **단 matter·presence 스캐너 네트워크와 dev 전용 서비스는 환경별 override, 아래 "환경별 분기"**). **구 systemd unit 모델은 폐기** — 재시작·기동 의존성·런타임 디렉터리 관리는 전부 compose가 담당한다. 본 절이 배포·프로세스 관리 정본이다. **타 문서의 systemd 참조는 compose로 재정합 완료(2026-06-24)** — svc-gateway.md·svc-agent.md(systemd 절→compose 포인터)·risks R05/R09/R25(결정 compose화)·db-schema 백업(cron/사이드카)·extension-contract(`depends_on`·순차재시작). risks R05/R25 등 일부 **제목**은 과거 위험명으로 보존(본문 결정은 compose 정본).

### 컨테이너 프로세스 관리 (재시작 정책)

- **재시작 정책 = `restart: unless-stopped`**(2026-06-24 가산). 프로세스 크래시 시 Docker가 자동 재시작(backoff 100ms→~1분 캡, **give-up/cap 없음** — 명시 `stop`/`down`까지). 구 systemd `Restart=on-failure`(StartLimitBurst 후 give-up)와 달리 무한 복구라 단일 세대 무인 운영에 적합. 확장 컨테이너의 `unless-stopped`(`extension-lifecycle.md §57`)와 **동일 정책으로 코어·확장 회복탄력성 통일**.
- **적용 범위 = 상시 서비스 14종**(auth-redis·auth-server·tyk·web·omnihub-redis·gateway·agent·matter·scheduler·ext-tools·supervisor·relay·messenger-telegram·messenger-discord). **제외**: 일회성 seed(ext-seed·home-seed — `--rm` 1회 실행), 빌드전용(kma — Supervisor가 카탈로그로 실행), **dev 전용**(mailpit 메일캐처·matter-sim 시뮬레이터).
- **기동 의존성 = `depends_on` + healthcheck**(구 systemd `Requires=`/`After=` 대체). 코어는 `omnihub-redis: {condition: service_healthy}`, gateway는 추가로 `auth-server: {condition: service_healthy}`. **Redis SPOF 완화(R25)를 compose 의존성으로 실현** — Redis 미기동 시 종속 서비스 기동 보류.
- **런타임 디렉터리**(구 R05 `/var/run/omnihub` systemd `RuntimeDirectory`)는 컨테이너 내부 경로·named volume(supervisor-data 등)·tmpfs로 대체.

### 환경별 분기 — base(dev) + prod override (확정 2026-06-24)

"단일 compose"는 **base = `docker-compose.yml`(dev), 프로덕션 = `docker-compose.prod.yml` override**로 해석한다 — byte-identical이 아니다. **matter 네트워킹과 dev 전용 서비스가 환경별로 갈린다.**

**matter 서비스 네트워크 = 환경 종속**:
- **dev(macOS)**: `core-net` bridge + **matter-sim(컨테이너)**. macOS 호스트 `lo0`는 mDNS 멀티캐스트 미지원(`svc-matter.md §57`)이라 컨트롤러+가상기기를 같은 mac 호스트에서 못 돌리지만, **OrbStack Linux VM 내부 bridge는 멀티캐스트 지원** → matter+matter-sim 둘 다 컨테이너로 띄워 그 사이 mDNS로 검증(host network 불요).
- **prod(Linux 어플라이언스) = `network_mode: host`** (확정 2026-06-24). 실 Matter 기기는 물리 LAN mDNS 멀티캐스트 + IPv6 link-local로 discover/operational-reconnect → bridge NAT로 L2 도달 불가. Linux 호스트의 host net은 실 WiFi LAN(wlan0)에 직접 닿음(macOS와 달리 VM 아님 → mac에선 실기기 불가, dev=sim으로 충족). **macvlan 멀티홈(격리 무손상)은 채택 안 함** — 세대 어플라이언스는 **WiFi가 다수일 전망**이고 WiFi AP는 association당 단일 MAC만 허용해 macvlan 차단(유선 배포 시 대안으로만 보류).

**host network의 귀결 — core-net 상실 + 격리 의도적 완화(수용 2026-06-24)**: `network_mode: host`와 bridge(core-net)는 **상호 배타**(한 컨테이너 동시 부착 불가)라 prod matter는 core-net을 잃는다. override로 메우되, **core-net "Redis 내부 전용" 격리를 prod matter에 한해 완화함을 명시 수용**한다(단일 세대·단일 테넌트 어플라이언스라 실질 노출면 작음):
- **matter → Redis**: omnihub-redis가 prod override에서 **`127.0.0.1:6379` 호스트 발행**(LAN 미노출 loopback 바인딩) → host-net matter가 `localhost:6379`로 접속.
- **gateway/agent → matter gRPC**: prod env `OMNIHUB_MATTER_GRPC=host.docker.internal:50053`(`extra_hosts: host-gateway`). `matter:50053` Docker DNS는 host-net이라 소멸.
- **하드닝 사안**: host-net이라 matter gRPC(50053)가 호스트 전 인터페이스(wlan0 포함)에 노출 → 어플라이언스 방화벽/바인드 한정으로 LAN 노출 제한.

**presence 스캐너(옵션 2 후속)**: 채택 시 동일 계열 — L2/ARP 접근 필요(`presence.md §155`), WiFi면 host net. dev는 mock 스캔 한정.

**dev 전용 서비스 = prod 제외**: `matter-sim`·`mailpit`은 prod override에서 제외(restart 정책 제외 대상과 동일).

**패턴**: base = dev 기본값, `docker-compose.prod.yml`이 matter `network_mode: host`·Redis loopback 발행·`OMNIHUB_MATTER_GRPC` 재지정·sim/mailpit 제거·실 인프라 주입을 override. (override 파일 작성은 배포 트랙 — 본 절은 분기 규약 정본.)

### crash-loop 가시성 (코어+확장 통합 — 설계 확정 2026-06-24 · read-only pull 구현 완료 2026-06-25)

재시작 정책(`unless-stopped`)이 **반복 크래시(thrashing)** 가능성을 만든다. 깨끗한 다운은 liveness로 이미 보이지만(`ipc-contracts.md §8.3` `sys:health` → 헬스 pill·`/admin/system`), "반복 재시작 중"은 구분되지 않는 **코어·확장 공통 갭**이다.

- **신호 = Docker `RestartCount`/exit-code/last-failed** — 코어가 컨테이너라 네이티브 카운터 보유(A 모델의 직접 귀결, per-service 자가-계측 불요). heartbeat-flap 추론 기각(EX 15s/heartbeat 5s라 빠른 재시작은 키 미만료 → flap 불가시).
- **생산자 = Supervisor read-only inspect**(docker.sock 보유 → 코어든 확장이든 `Inspect`). **Supervisor 역할 = "확장 제어 평면" + "전 스택 컨테이너 read-only 관찰자"** — 코어는 inspect만(제어 권위는 compose 불변), docker.sock 내 read-only라 신뢰 경계 추가 0.
- **자기관찰 (watch-the-watcher) = Supervisor self-inspect + Gateway liveness 백스톱**: `RestartCount`는 컨테이너 프로세스가 아니라 **Docker 데몬이 유지**하는 메타데이터라, 갓 재시작한 Supervisor가 **자기 컨테이너를 `inspect`해 누적 카운트를 그대로 읽는다** → Supervisor는 **자기 포함 전 컨테이너**를 보고(열거에 자기 compose 라벨 자연 포함, 예외처리 0). 유일 사각=**Supervisor가 완전히 죽어 RPC를 못 줄 때**인데 이는 RestartCount가 아니라 **liveness 문제**라 ① `sys:health:supervisor` TTL(Supervisor도 코어 자가-heartbeat, §8.3) ② Gateway의 `GetContainerStatus` RPC 실패 → "Supervisor down/unreachable" 표면화로 커버. **두 번째 docker.sock 보유자(Gateway·워치독)는 두지 않는다** — docker.sock=root 인접 특권의 단일 감사 컴포넌트 국한 원칙(`extension-lifecycle §58`) 보존. 잔여=Supervisor 자기 RestartCount는 자기 생존 구간에만 갱신(약간 stale 가능)이나 그 구간은 liveness가 메움.
- **전달 = on-demand RPC** `Supervisor.GetContainerStatus`(상시 채널·신규 Redis 키 없음, `ipc-contracts.md §8.3`). Gateway가 `/admin/system` 진단 서빙 시에만 호출, 열거=compose 프로젝트 라벨 ∪ ext 라벨(Supervisor 자기 포함).
- **표면 = `/admin/system`**(admin·read-only, `frontend.md §11-8`): 재시작 횟수+마지막 실패+crash-loop 배지. liveness pill(resident)은 불변.
- **회로차단기(eventual give-up)는 보류**(가시성만·자동 차단 없음 — 단일 세대엔 과설계).
- **구현 현황(2026-06-25)**: **read-only pull 백엔드 완료** — ① `Supervisor.GetContainerStatus(Empty)→{repeated ContainerStatus{name,restart_count,last_exit_code,last_failed_at,state}}`(`supervisor.proto`, runtime `ListAll`: 자기 `com.docker.compose.project` 라벨 self-inspect 발견 → 코어 ∪ `omnihub.managed` 확장 합집합·자기 포함, Docker `RestartCount`/`State.{ExitCode,FinishedAt,Status}` 매핑) ② `GET /api/admin/system/containers`(Gateway, **admin:*** · `state=="restarting"` → `crash_loop` 배지 파생 · Supervisor RPC Unavailable → `supervisor_reachable:false` 표면화). 이름 출처=라벨 동적 발견(정적 코어목록 불요, 서비스 추가 시 코드 무변경). **`container.crash_loop` 로그 event 도 구현 완료(2026-06-25)**: reconcile tick(10s) 주기 관찰자(`crashLoopDetector`, `crashloop.go`)가 전 스택 RestartCount 델타 추적 → 연속 K틱(env `SUPERVISOR_CRASHLOOP_TICKS` 기본 3) 증가 시 `error`+`event:"container.crash_loop"` edge-trigger 1회(안정 틱 재무장, `logging.md §6-6`). **잔여(별도 트랙)**: 프론트 `/admin/system` 표현뿐(웹 MVP 미착수 — 최하위 우선순위).

### 이중 Redis 구동 (네트워크 격리·비영속)

**제어망 — `omnihub-redis`(core-net)**: 스마트홈 물리 제어·이벤트망 전용. compose `command`로 구성(구 `/etc/redis/redis-omnihub.conf` 대체) — `redis-server --save "" --appendonly no`(**의도적 ephemeral** D23-6 X1: 정본=SQLite/DuckDB, Redis=캐시·전송. device-attr 고빈도 churn은 이미 DuckDB에 적재되므로 AOF는 플래시 마모만 가중, Redis 유실=캐시는 정본서 재구축 X2). 네트워크 세그멘테이션(`core-net` 한정)으로 외부·인증망·확장 도달 차단, `tmpfs:[/data]`로 익명 볼륨 회피.

> **Redis 영속성 정책 (D23-6 X1):** 제어망 Redis는 **의도적으로 비영속**이다. `redis-keys.md §1.2`의 "영속" 열은 *정본(authoritative copy)이 DB에 존재함*을 뜻하지 *Redis가 AOF로 디스크 보존함*을 뜻하지 않는다(두 개념을 분리). 따라서 `state`·`cache`는 SQLite/DuckDB 정본에서 재구축 가능(X2), 정본 없는 **critical 알림 Stream의 무손실 보장은 "Redis 생존(소비자/메신저 재시작 한정)"까지로 범위가 한정**된다(N5). Redis 자체 유실은 **카타스트로피 등급**(이벤트 파이프라인 전면 다운 — 다운 중엔 신규 critical도 생성 안 됨; 복구 시 matter Active Scan 재독으로 **진행 중 비상은 재발화**, 창 내 일시 critical만 손실 수용). 감사·dead-letter는 Redis가 아니라 **DB sink가 정본**(아래 N5).

**인증망 — `auth-redis`(auth-net)**: Tyk + auth-server 토큰 스토어 전용. `auth-net` 한정(core-net·외부 미합류)으로 격리(compose `command`·`tmpfs` 동일 패턴).

### 백업

매일 03:00 `sqlite3 .backup`으로 `/var/lib/omnihub` 하위 핵심 DB(matter.db·gateway.db·agent.db) 무중단 백업·7일 보존(R09). compose 환경에선 호스트 cron 또는 백업 사이드카로 스케줄(구 `systemd.timer` 폐기 — R09 재정합 대상).

> 구 systemd unit 구성 절은 폐기됐다 — 재시작 정책·기동 의존성(`depends_on`)·런타임 디렉터리는 위 **"컨테이너 프로세스 관리"** 절의 compose 모델이 정본.

---

## Matter Hub 설계 (gRPC & Redis 이벤트 연동)

### DM1 — Controller 초기화 & Storage
*   **자체 SQLite 스토리지 연동**: `matter.js`(0.17.x 라인 — 버전 정본 svc-matter DM1) 패키지가 기본 제공하는 `SqliteStorageDriver`를 활용하며, 설정 시 `storageDriver: "sqlite"` 값을 주입하여 드라이버 컴파일 없이 자동으로 기동되도록 셋업합니다. (Node.js v22+ 의 내장 `sqlite` 모듈을 우선 탐색 및 연동)
*   **지능형 디렉토리 폴백**: `storageDirectory` 경로는 기본 **/var/lib/omnihub**으로 구성하되(재부팅 시 페어링 유실 방지용 영구 데이터 저장 FHS 규격), 일반 권한 로컬 개발 환경일 경우 **~/.omnihub**으로 자동 폴백하도록 환경 변수 및 동적 체크 코드를 내장합니다.
*   **DB 백업**: 매일 03:00 `sqlite3 /var/lib/omnihub/matter.db ".backup /backup/matter-YYYYMMDD.db"` · 7일 보존 (R09)

### DM2 — Commissioning 및 Multi-Admin 양방향 흐름
*   Gateway `POST /devices/commission` 요청 시, Gateway가 `MatterService.Commission` gRPC를 호출합니다. (최초 기기 등록과 타 플랫폼으로부터 공유받은 기기 등록 모두 대칭적으로 동일한 이 gRPC 경로를 타고 네이티브 작동)
*   **플랫폼별 credential 2종 (2026-07-28 확정)**: 모바일 OS 가 네트워크 프로비저닝 후 앱에 넘기는 값이 플랫폼별로 다르므로, 요청 body 는 **필드 존재로 분기**하는 2종 택1이다 — iOS `{pairing_code}`(불투명 onboarding payload) / Android `{passcode, ip, port, vendor_id?, product_id?}`. Android(Play Services)는 **discriminator 를 주지 않아** pairing code 로 표현이 불가능하며, matter.js `discovery.knownAddress` 로 매핑된다. 구 설계의 "앱이 commissioning window 를 열어 임시 pairing code 를 얻는다"는 전제는 **폐기**(플랫폼이 credential 을 직접 건네줌). 정본 = `svc-matter.md DM2 §1`·`ipc-contracts.md`.
*   **`commission_id` 상관관계 + 단일 in-flight (2026-07-28 확정)**: Gateway 가 UUID 를 발급해 `202 {commission_id}` 로 반환하고, `CommissioningResultEvent`·WS 메시지가 이를 반향한다. Matter 가 `state:device:commission:{id}`(TTL 10분, writer-owns)에 진행 상태를 쓰고 Gateway 가 `GET /api/devices/commission/{id}` 로 노출 — **REST 단독으로 실패를 관측하는 유일 경로**(WS 미사용 모바일 전제). 진행 중 커미셔닝이 있으면 신규 요청은 `409`(단일 in-flight). `202` 는 접수이지 성공이 아니라는 것이 응답 의미론 불변식이다.
*   기기 탐색 및 페어링 완료 결과는 Redis Pub/Sub `omnihub:event:device:commissioning_result` 채널로 비동기 전파됩니다.
*   **페어링 타임아웃 및 실패 감지 (자체 통제)**: Matter Service는 페어링 시작 시 최대 **60초**의 strict한 내부 타임아웃 타이머를 구동합니다. 시간 초과 또는 실패 시 Matter Service가 직접 세션을 끊고 `success = false, reason = "TIMEOUT"` 에러 이벤트를 Redis로 즉각 발행하여 Gateway/Agent가 명확히 인지하도록 처리합니다.
*   **타 플랫폼 기기 전파 (Open Multi-Admin)**: OmniHub에 이미 연동된 기기를 Apple/Google Home으로 공유하기 위해 Gateway가 `OpenCommissioningWindow(node_id, 300)` gRPC를 호출하면, Matter Service가 페어링 모드를 열어 생성된 일회용 수동 코드/QR 스트링을 UI에 표출해 줍니다.

### DM2.1 — 가용상태(availability) 정규화·전파 및 LLM 격리 (D23-1 M4)
*   가용상태는 Matter 두 신호(직접노드 `NodeStates` / 브리지 하위 cl57 `reachable`)와 브리지 토폴로지·ICD 여부가 결합돼야 결정되며, 이 입력은 **svc-matter만** 관측 가능합니다. 따라서 svc-matter가 전부를 정규화해 단일 3-상태 `availability ∈ {online, offline, sleeping}`(노드·ep별)을 산출·전파합니다(Agent는 받은 값 그대로 사용).
*   **브리지 offline 캐스케이드**: 브리지 노드가 끊기면 하위 `reachableChanged`가 도착하지 않으므로, 브리지 非Connected 시 하위 전 endpoint를 offline 캐스케이드(죽은 브리지 뒤 기기의 stale online 고착 방지).
*   **Reconnecting debounce**: matter.js 상태기계를 재사용 — `Reconnecting`은 직전값 유지, `WaitingForDeviceDiscovery` 도달 시 전환. ICD는 예외(非Connected 즉시 sleeping).
*   **전용 채널**: HSET `state:device:attr`의 `availability` 필드(기존 online·sleeping 2-불리언 통합) + PUBLISH `omnihub:event:device:availability`(`AvailabilityChangedEvent`). attribute_changed에 의사-속성으로 싣지 않음(cl=0 안 폐기 — M2/M3와 동일 "관심사 1개=채널 1개").
*   **Agent 격리**: `offline`(고장)→"(오프라인 - 조작 불가)" + `control_device` 원천 차단. `sleeping`(ICD 절전)→**차단 안 함**, 제어는 DM5.1 pending 큐로 `queued:true` 접수("절전(명령 예약됨)" 표기).
*   **M3 결합**: 방전 ICD ≡ sleeping(NodeStates에 sleeping 값 없음)이라 영구 offline 미표시 → 지속 불가 ICD는 M3 큐 만료(`EXPIRED`→`queued_result`)로만 사후 노출.

### DM3 — 지원 클러스터 범위 (22개 클러스터 확장)
*   기존의 16개 클러스터 외에 **5대 고도화 클러스터**를 새로 수용하고, D23-1 M1 정정으로 IasZone(Zigbee 잔재)을 BooleanState(69)·SmokeCoAlarm(92)으로 대체, M2로 Switch(59, 무선 버튼)를 추가하여 총 **23개** 매터 클러스터를 지원합니다.
*   **2026-06-13 D23-1 M1 정정**: 클러스터 ID 8건을 Matter 표준으로 정정(Occupancy 1030/Illuminance 1024 스왑 복원, CO2 1037, PM2.5 1066, PM10 1069, AirQuality 91, PowerSource 47, WindowCovering 258, IasZone 1280 제거). **ID 정본은 svc-matter.md DM3 표**이며 db-schema.md §4.4 sensor_view와 정합.
*   **신규 추가**:
    1.  `Electrical Power Measurement` (Active Power 실시간 전력량 계측)
    2.  `Operational State / Laundry Washer Mode` (세탁기/건조기 가사 완료 알림 연동)
    3.  `Valve Configuration & Control` (침수 감지 시 급수 밸브 긴급 자동 차단 연계)
    4.  `PM2.5 / PM10 Concentration Measurement` (정밀 실내 미세먼지 공기질 케어)
    5.  `Door Lock (게스트 시간한정 임시 출입)` (손님용 방문 기간 한정 현관 PIN 발급 — `GrantGuestAccess`, Matter YearDayScheduleUser, D23-1 M7 / svc-matter DM5.3)

### DM4 — 속성 구독 & 이벤트 발행
*   Matter Service는 속성값 수신 시 Redis 공유 캐시 Hash `omnihub:state:device:attr:(node_id):(ep)`를 원자적으로 `HSET` 갱신합니다.
*   동시에 Redis Pub/Sub `omnihub:event:device:attribute_changed` 채널에 직렬화된 `AttributeChangedEvent` 페이로드를 발행합니다.
*   **Matter 프로토콜 Event 전량 패스스루 (D23-1 M2)**: 세탁 완료(OperationCompletion)·도어락 조작(LockOperation)·버튼(InitialPress) 등 일회성 발생은 attribute가 아닌 Matter Event로 도착하므로, 별도 채널 `omnihub:event:device:matter_event`(`MatterEventMsg`)로 **PUBLISH only**(상태 캐시 미갱신) 전량 릴레이합니다. 트리거는 `attribute:"evt:{event_name}"` 표기로 매칭(comparison 생략 — 발생=참, payload 필드 비교는 보류), DuckDB에는 `attribute="evt:{event}"`·`source='device'`로 적재되어 lookback도 성립합니다.

### DM5 — gRPC 서비스 메서드 정의
*   상세한 메서드 및 요청/응답 메시지 구조는 [ipc-contracts.md](design/ipc-contracts.md)의 규격을 100% 충족하여 엄격하게 구동됩니다.

### DM6 — 기기 카탈로그 구조
*   신규 발견되거나 할당 대기 중인 기기 명세를 JSON 규격화하여 Redis 해시 `omnihub:state:device:unassigned`에 임시 적재하고 `CatalogEvent`를 Agent로 전송합니다.

### DM7 — 향후 기기 추가에 대응하는 동적 카탈로그 디스커버리
*   향후 Matter 표준 신규 기기 타입(태양광, 로봇청소기 등) 등장 시 코드의 재컴파일/재배포 없이 기기를 즉시 지원하기 위해 **동적 메타데이터 주입 패턴 (Metadata-driven Dynamic Integration)**을 확립합니다.
*   **Introspection**: 런타임에 Endpoint가 가진 클러스터 목록과 피처 맵을 탐색하여 메타데이터화합니다.
*   **Agnostic Cache**: Redis 상태 키를 `cl:(cluster_id):(attribute_id)` 규격으로 범용 릴레이하여 데이터베이스 변경 없이 캐싱합니다.
*   **Dynamic UI / Prompt**: Agent는 기기가 가진 클러스터 조합 메타데이터를 기반으로 런타임에 기기 역량을 해석해 프롬프트에 주입하고, 프론트엔드는 클러스터 특성별로 컴포넌트를 동적으로 Compose하여 렌더링합니다.

---

## D13 — External Tools 롱러닝 태스크 격리 및 job-proxy 연동 설계 ✅

> ⚠️ **구현 대상에서 제외(2026-11-12 확정):** job-proxy 드라이버·CCTV/백업 도구·콜백 ingress·`tools:` 채널은 구현하지 않는다(설계만 유지). 이하 "차기 운영" 표현은 이 결정 이전의 서술이다.
>
> (이전 서술) job-proxy 드라이버·CCTV/백업 도구·콜백 ingress·`tools:` 채널은 차기 운영 대상이다. **재사용 가능한 비동기 디스패치 원시(manifest `tools[].dispatch:async`)는 D23-5 E4에서 일반 계약으로 확정**됐고(job-proxy 비종속), 본 D13은 그 원시의 한 드라이버 사례다. 설계는 유지하되 구현·운영은 차기. 콜백 수신=ext-tools·내부 전용 원칙은 E5(`svc-ext-tools.md §10.4`).

LLM Agent가 CCTV 녹화본 요약 트랜스코딩(`cctv_transcode`), 대용량 시스템 백업 및 아카이빙(`system_backup`) 등 자원 소모가 크고 장시간 실행되는 도구를 트리거할 때, 이를 마이크로서비스 내부에서 동기 실행할 경우 마이크로서비스가 응답 불능에 빠지거나 gRPC 연결이 타임아웃됩니다.

이러한 성능 저하와 런타임 불안정성을 해결하기 위해, `external-tools` 마이크로서비스는 롱러닝 태스크 수신 즉시 Go 컴파일 바이너리인 `aib-jobproxy`를 비차단으로 로컬 프로세스 기동(Local Driver)하여 격리 실행하고, Agent에게는 즉시 Job ID와 함께 접수 완료 응답을 돌려주어 런타임 신뢰성을 보장합니다.

### 1. job-proxy 기동 제어 및 Spec JSON 설계

`external-tools`는 요청받은 롱러닝 도구 파라미터를 기반으로 임시 Spec JSON을 작성하고 프록시를 띄웁니다.

*   **실행 CLI Command**:
    ```bash
    job-proxy --job-id "job-ext-cctv-1716898492" --spec-file "/var/run/omnihub/specs/job-ext-cctv-1716898492.json"
    ```
*   **Spec JSON 스펙 예시 (`job-ext-cctv-1716898492.json`)**:
    ```json
    {
      "job_id": "job-ext-cctv-1716898492",
      "created_at": "2026-05-29T11:25:00Z",
      "callback_url": "http://localhost:8080/internal/api/tools/callback",
      "driver": {
        "type": "local",
        "config": {
          "working_dir": "/Users/wempi/Documents/nextomnihome/services/external-tools",
          "user": "omnihub"
        }
      },
      "command": {
        "entrypoint": "ffmpeg",
        "args": [
          "-y",
          "-i", "/var/lib/omnihub/media/cctv_raw.h264",
          "-c:v", "libx264",
          "-preset", "fast",
          "-progress", "pipe:1",
          "/var/lib/omnihub/media/cctv_processed.mp4"
        ]
      },
      "environment": {
        "env_vars": {
          "PYTHONUNBUFFERED": "1"
        },
        "limits": {
          "timeout_seconds": 300
        }
      }
    }
    ```

### 2. 하이브리드 진행 상황 피드백 아키텍처 (WebSocket + Messenger)

잡의 기동부터 완료까지, 모바일(외출) 및 대시보드(귀가) 환경 모두 최적의 상태 알림 경험을 지원하도록 하이브리드 중계 채널을 구축합니다.

```
+─────────────+                 +─────────────+               +─────────────+
|  job-proxy  | ──(1) Webhook ─►|  ext-tools  | ──(2) Redis ─►|   Gateway   | ──(3) WS ─► Vite SPA (Progress)
+─────────────+   (Progress %)  +─────────────+       Pub     +─────────────+
       │
 (4) Success & logs
       ▼
+─────────────+                 +─────────────+
|  ext-tools  | ──(5) Redis ──► |  Messenger  | ──(6) S2S Push ──► Telegram / Discord (MP4 Clip)
+─────────────+       Pub       +─────────────+
```

#### ① 실시간 진행률 파싱 및 웹 UI 연동 (WebSocket)
*   `job-proxy`는 실행 자식 프로세스(ffmpeg, python 백업 스크립트 등)의 stdout 스트림에서 `Progress:\s*(\d+)%` 정규식 패턴을 실시간 캡처합니다.
*   캡처된 진행률은 콜백 엔드포인트(`POST /internal/api/tools/callback`)를 통해 `external-tools` 서비스로 전송되며, `external-tools`는 Redis Pub/Sub 채널 `omnihub:event:tools:progress`에 상태 변경 정보를 `PUBLISH`합니다.
*   Gateway가 이 이벤트를 `SUBSCRIBE`하여 웹소켓(WebSocket) 브로드캐스트로 즉시 릴레이하며, 사용자가 켜놓은 Vite SPA 화면 구석에 진행 중인 인코딩/백업 진행률이 실시간 프로그레스 바 및 토스트 알림으로 시각화됩니다.

#### ② 최종 완료 및 모바일 파일 푸시 (Telegram / Discord)
*   작업 완료 시 `job-proxy`는 전체 원본 로그를 `POST /internal/api/tools/callback/logs`로 자동 업로드하고 최종 `SUCCESS` 상태 웹훅을 발송합니다.
*   `external-tools`는 Redis Pub/Sub 채널 `omnihub:event:tools:job_completed`에 완료 데이터(예: 생성된 비디오 파일 경로 `/var/lib/omnihub/media/cctv_processed.mp4` 등)를 담아 `PUBLISH`합니다.
*   `Messenger` 서비스가 이 완료 이벤트를 구독하여 사용자의 Telegram/Discord 메신저 봇으로 알림 메시지와 함께 **실제 인코딩 완료된 비디오 파일(.mp4) 또는 백업 완료 문서(.zip)를 직접 첨부(S2S API)하여 즉각 모바일 푸시**를 수행합니다. 이를 통해 사용자는 화면을 보고 있지 않아도 모바일에서 원스톱으로 결과를 획득할 수 있습니다.

---

## D14 — 예약 및 자동화 데이터 흐름 설계 (Flow & Scheduling) ✅

스마트홈의 예약 및 시간 기반 자동화(cron, 캘린더)는 데이터 정합성과 신뢰성을 위해 **Agent 서비스(영속 데이터 보관)**와 **Scheduler 서비스(무상태 타이머 실행)**의 물리적 결합으로 수행됩니다.

상세 시퀀스 및 예외 처리 흐름은 아래 문서를 참조합니다.

*   **상세 설계 및 아키텍처 다이어그램**: [flow-scheduling.md](design/flow-scheduling.md)

### 1. 3대 규칙 등록 방식의 통합 관리
*   **사용자 직접 등록**: 웹 UI $\rightarrow$ Gateway $\rightarrow$ Agent gRPC $\rightarrow$ Agent SQLite (`agent.db`)
*   **자연어 발화 등록**: 메신저/대화 $\rightarrow$ Agent `chat_graph` LLM 분석 $\rightarrow$ `create_*_rule` Tool(클래스별 3종 — svc-agent.md) $\rightarrow$ Agent SQLite
*   **예측 자동화 패턴 등록**: DuckDB 시계열 로그 분석 $\rightarrow$ 제안 $\rightarrow$ 웹/메신저 승인 $\rightarrow$ Agent SQLite (`source='predicted'`)
*   모든 경로는 데이터가 데이터베이스에 최종 입력되는 즉시 Redis Pub/Sub(`omnihub:event:automation:rules_updated`)을 통해 Scheduler의 메모리 예약 규칙 맵을 실시간으로 전체 갱신(Delta 복잡성 없이 교체)합니다.

### 2. 무소급 타이머 및 자가 치유(Self-Healing)
*   **시간 발화**: Scheduler가 10초 주기 틱 폴링(Tick Polling) 루프에서 현재 시각(분 단위 일치)에 발화할 예약 규칙이 존재할 시, Redis로 `trigger_fired` 이벤트를 발행하고, Agent가 SQLite 정본의 규칙 상태를 검증(Graceful Ignore)하여 기기를 제어합니다.
*   **예외 복구**: Scheduler 서비스의 크래시 후 복구(Cold Start) 시, 단발성 과거 예약(`datetime` 타입 중 `at < now`)에 한해 지정된 유예 시간(`grace_period_minutes`) 내인 경우에만 1회 소급 발화하고, 그 외의 경우에는 중복 방지를 위해 무시하며 gRPC 연결을 통해 규칙 리스트를 동기식으로 일괄 동적 재건합니다.

---

## D15 — 자동화 판단 엔진 및 타이밍 필터 설계 (Automation Engine) ✅

스마트홈 내부의 센서 상태 변화에 따른 반응형 제어와 Scheduler 기반 시간 제어가 최종적으로 수렴되어 안전하게 작동하도록 보장하는 자동화 조율 엔진입니다. 

상세 소프트웨어 연동 흐름은 아래 문서를 참조합니다.

*   **상세 설계 및 아키텍처 다이어그램**: [automation-engine.md](design/automation-engine.md)

### 1. Unified Source & Entity 기반 일반화 트리거 조건 DSL
*   자동화 트리거 조건을 물리 기기 필드에 고정하지 않고, `source`(`device` | `automation` | `home` | **`"ext:{name}"`**), `entity_id`(식별자 — `device`는 `"{node_id}:{ep}"`, `home`은 user_id|`"household"`), `attribute`(속성명), `comparison`("EQUAL" | "GREATER_OR_EQUAL" | "LESS_OR_EQUAL" | "RANGE"), `value` 형태(`type:"event"` 항목, `db-schema.md §3.1` 정본 DSL)로 일반화하여 통합 스캔합니다. **`type:"absence"`**(무활동 — N분 이벤트 부재)는 Agent 내 5분 스캔 루프 + DuckDB lookback으로 평가한다(D21-7). **trigger_events 배열은 OR**(any-of 발화)이며 AND 복합 조건은 현 엔진 미지원이다(후속 여지). (날씨는 별도 소스가 아니라 `ext:kma` — 확장은 모두 `ext:{name}`.)
*   **확장 이벤트(`ext:{name}`)**: 엔진은 확장을 코드로 알지 못하고 **manifest 선언으로 일반화**한다. attribute 권위가 두 갈래다:
    *   **이벤트-페이로드 기반**(예: `ext:parking` 입/출차 — 휘발성·discrete): `entity_id`=이벤트 `type`, `attribute`=payload 필드(권위 = `events[].payload_schema.fields[].name`).
    *   **상태 기반**(예: `ext:kma` 날씨 "기온>30"): 이벤트는 갱신 신호일 뿐, 룰은 HomeContext **캐시 상태값**을 평가한다. `attribute` 권위 = `context_contributions` 상태 JSON 필드(예 `temp`), payload_schema 아님. 상세 `extension-contract.md §3`·`automation-engine.md §4`.

### 1.5. 액션 클래스 — control vs direct_control vs notify
*   매칭된 룰은 같은 Matcher를 공유하되 `action_type`로 갈린다. **`control`**=`automation_graph`(LLM)→`control_device`, 60s Cooldown(캐스케이드 차단). **`direct_control`**=구조화 명령 시퀀스(invoke/write)를 D5 검증 후 Matter gRPC 직접 실행(**LLM 미경유** — 비상·일상 예약 등 판단 불필요 룰, best-effort, 선택 결과 통지는 notify 컬럼 재사용. `db-schema.md §3.1`). **`notify`**=템플릿 렌더→기존 notify 이벤트 PUBLISH(**LLM 미경유**), 60s Cooldown 대신 **payload dedup**(다른 사건은 각각 전달).
*   **거주자 매칭 경계(2단)**: 확장은 도메인 필드(plate/dir)만 안다 → **Agent가 audience(`household | user:{user_id}`)를 `profiles`로 user_id 집합 전개** → 정본 `NotificationEvent{target_user_id, message, severity}` 발행(다중 구성원=N건; **transport 분기 — normal=`event:notify:dispatch`/critical=durable `stream:notify:dispatch`**, D23-4 N5) → **Messenger가 `messenger_routing` 투영으로 user_id→전송수단** 해석(D23-4 N1 — 자체 `messenger_links` SQLite 폐기, Gateway 미러 투영 소비). membership 진실=`profiles`(Agent 캐시), 전송 매핑=`messenger_routing` 투영(Gateway 소유·Messenger 소비) — 상호 비복제. 확장 `events[].notify.default=true`는 enable 시 기본 notify 룰로 시드. 상세 `automation-engine.md §3.2·§4`, `integration-messengers.md §2`, `extension-lifecycle.md §5`.

### 2. 200ms Debounce (반응형 이벤트 대상)
*   아날로그 센서 데이터의 짧은 연속 튐이나 기상 데이터의 짧은 반복 변경에 따른 중복 LLM 추론 부하를 제거하기 위해 **반응형 이벤트에 한해 200ms Debounce 필터링**을 적용합니다. 
*   동작 중 추가 이벤트 유입 시 이전 대기 타이머를 즉시 취소하고 최신 값 기준으로 루프를 재설정하여 안정성을 높입니다.

### 3. 60초 Cooldown (모든 규칙 공통 대상)
*   자동화 액션 실행 결과로 인한 센서 변화가 다시 자기 자신을 트리거하는 **무한 순환 연쇄 루프(Cascading Loop)를 완벽히 격리 및 방지**합니다.
*   실행 완료 후 60초 이내에 동일한 `rule_id`가 트리거되는 경우, 평가가 일치하더라도 실행을 즉시 스킵하고 SQLite `execution_history`에 `skipped_cooldown` 상태로 이력을 남깁니다.

### 4. 일관된 LangGraph 추론 제어
*   `automation_graph` 구동 시 `temperature=0.0`으로 정밀 제어하여 지연을 최소화합니다.
*   추론 중 에러 피드백 루프를 차단하기 위해 툴 호출 횟수가 **5회 이상** 중복될 시 즉각 중단 조치를 수행하고, `control_device` 단일 추상화 툴만 노출시킵니다.

---

## D16 — 기기 제어 및 실시간 상태 동기화 피드백 루프 (Device Control & Event Loop) ✅

스마트홈의 조작 신뢰성을 극대화하기 위해 엄격한 기기 중심 비동기 피드백 루프와 정밀 시계열 텔레메트리 분류체계를 확립합니다.

상세 시퀀스 및 예외 처리 흐름은 아래 문서를 참조합니다.

*   **상세 설계 및 아키텍처 다이어그램**: [flow-device-event.md](design/flow-device-event.md)

### 1. 엄격한 피드백 루프 및 낙관적 UI 2초 롤백
*   백엔드(Gateway/Agent)는 기기 제어 gRPC 호출 성공 시에도 캐시를 미리 갱신하지 않고 오직 실제 기기의 동작 완료 이벤트(`attribute_changed`)만을 **진실의 원천(Source of Truth)**으로 삼아 Redis/메모리 캐시를 갱신합니다.
*   Vite UI는 빠른 사용자 조작성을 위해 낙관적 UI 업데이트를 하되, **2초 이내에 기기 변경 이벤트 비동기 수신 누락 시 원래 상태로 롤백하고 에러 알림**을 수행합니다.

### 2. gRPC Context 전파를 통한 시계열 분석 텔레메트리 추적
*   호출자가 Matter Service 제어 API를 호출할 때 **gRPC Metadata 헤더에 `caller` 정보(`"user"` | `"rule:{id}"`)를 주입 및 전파**합니다 — Gateway(UI 수동 제어, Agent 미경유 — D21-11)와 Agent(chat·자동화) 모두 동일 규약.
*   Matter Service는 디바이스로부터 비동기 상태 완료 보고 수신 시 해당 `caller` 정보를 `triggered_by` 필드에 동봉하여 이벤트를 발행하고, Agent는 이를 파싱해 DuckDB `device_state_log`에 `source` 필드로 정밀 적재하여 예측 자동화의 정확도를 확보합니다.

### 3. 능동적 스캔 및 온디맨드 자가 치유(Self-Healing)
*   **기동 리셋**: Matter Service가 켜지거나 재연결 시 전체 디바이스 상태를 쿼리하여 Redis를 완전 동기화하고 카탈로그 이벤트를 발행해 Agent/Gateway의 원자적 캐시 자가 치유(`self_heal()`)를 트리거합니다.
*   **실시간 예외 복구**: 런타임 제어 에러 감지 시, Agent가 `GetNodeState(node, ep)` gRPC 동기 API를 호출하여 특정 기기의 실제 속성을 물리적으로 즉시 리프레시(능동 Read Attribute + 캐시 갱신)하고 불일치를 복구합니다(D23-1 M6: 구 ScanDeviceState 통합, 선택 `ep`).

---

## D17 — 단계별 구현 로드맵 및 변동성 유연화 전략 (Implementation Plan) ✅

물리 장치 및 외부 연동망의 수시 변경에 민첩하게 대처하기 위해 독립적인 내부 통신 뼈대 우선 구축과 런타임 우회 모드를 골자로 하는 구현 전략입니다.

상세 마일스톤 및 예외 처리 흐름은 아래 문서를 참조합니다.

*   **상세 설계 및 아키텍처 다이어그램**: [implementation-plan.md](design/archive/implementation-plan.md) (아카이브)

### 1. Phase 1: 통신 뼈대 및 Mock 제어망 구성 (최우선 순위)
*   gRPC(TCP) 및 Redis(TCP) 이벤트 버스 등 서비스 간 핵심 IPC 통신 뼈대부터 확보합니다.
*   물리 기기 연동부에는 Mock 가상 기기를 탑재해 검증합니다. (초기 병렬 개발용 **`MOCK_AUTH=true` Gateway 바이패스**는 실 aib-auth+Tyk 통합 완료 후 **2026-06-24 제거** — 인증은 항상 실 경로, `decoupled-development-strategy.md §3`.)

### 2. Phase 2: 10초 주기 인메모리 틱 폴링 스케줄링 및 동기화 (2순위)
*   동적 힙 변경 및 동시성 채널 취소(Timer Stop) 복잡성을 원천 소멸시키기 위해, **10초 주고로 메모리 맵 전체를 스캔하여 분 단위로 정밀 발화하는 인메모리 틱 폴링(Tick Polling)** 구조를 확립합니다.
*   Go 단일 프로세스 내부에서 `github.com/robfig/cron/v3` 패키지를 직접 네이티브 임베딩하여, 복잡한 Python 헬퍼 프로세스 포킹 오버헤드를 제거하고 초경량화를 달성합니다.

### 3. Phase 3: 최종 연동 및 수동 S2S 이식 (최종 통합)
*   가상 바이패스를 해제하고 실제 Tyk 및 인증망을 연결한 뒤, Gateway(Go)와 Agent(Python)에 ETag 60초 캐싱 및 이중 트레이싱 전파 로직을 수동으로 완벽 이식 완료합니다.
*   Vite 웹 UI 대시보드와 WebSocket 브로드캐스트 릴레이 및 2초 낙관적 UI 업데이트 정책을 최종 적용합니다.

---

## D18 — Fast-Path Bypass Parser 설계 ✅

스마트홈 사용자 경험을 극대화하기 위해, 단순 기기 제어 명령을 50ms 미만으로 초고속 처리하고 무거운 LLM 추론망의 연산 자원 및 레이턴시 낭비를 원천 차단하는 이중 실행 패스(Dual-Path) 설계입니다.

### 1. 물리적 배치 및 격리 (Agent 초입 탑재)
*   **배치 위치**: Gateway의 단일 책임 격리성을 준수하고 데이터 소유권 일관성을 유지하기 위해, **Agent 서비스 gRPC Chat 진입로의 초입 레이어**에 파서를 탑재합니다.
*   에이전트는 이미 `HomeContext` 캐시(spaces, devices)와 Matter gRPC(TCP) Stub을 인메모리에 완전히 보유하고 있으므로, O(1) 수준의 고속 파싱 및 direct 홉 제어 호출이 무중단 기동합니다.

### 2. 키워드 이원화 관리 및 무중단 Hot-Compile 캐싱 (Zero-Downtime)
*   **동적 도메인 키워드**: 공간명(거실, 안방 등) 및 기기 라벨명(거실등 1 등)은 런타임 자가 치유(`self_heal`) 시점에 인메모리 `HomeContext` 프로필에서 **동적으로 실시간 스캔 및 추출**합니다.
*   **정적 시맨틱 키워드 (Hot-Compile 하이브리드 캐싱)**: 
    *   제어 액션 동사 및 기기 지칭 유류어는 에이전트 서비스 내부 로컬 파일(`fast_path_config.json`)에 기본 정적 사전으로 내장하여 오프라인 생존성(Fail-Safe)을 방어합니다.
    *   동시 튜닝 및 런타임 변경 사항은 Redis Shared Cache `omnihub:state:request:fast_path` 해시맵에 실시간 적재되며, `omnihub:event:request:fast_path_updated` 이벤트를 구독하여 **다운타임 없이 런타임에 메모리 사전을 합성(Merge) 및 정규식 객체를 Hot-Compile** 처리합니다.

### 3. 예외 및 Fallback 가드레일 (Fail-Safe)
*   **다중 매칭 모호성 방어**: "거실에 불 켜줘" 발화 시 거실에 복수의 조명 기기가 존재할 경우, 단일 제어 Target 지정이 불가능하므로 즉각 Fast-Path를 기각하고 **Slow-Path (LangGraph 7B LLM)**로 Fallback하여 보완 질문 처리를 유도합니다.
*   **의도 분류 실패 방어**: 정규식 및 딕셔너리 매칭 조건이 단 1개라도 불완전하거나 매치되지 않을 경우, 즉각 **무중단 Slow-Path 추론망**으로 포워딩합니다.

---

## D19 — 세대 부트스트랩 & 초기 설정 (Household Bootstrap & Onboarding) ✅

> 결정일: 2026-06-11. aib-auth seed가 인증 도메인(admin·role·group·scope)을 자동 구성한다는 전제 위에서, OmniHub 자체의 세대(Household) 초기 설정 소유 모델과 온보딩 흐름을 확정한다.
>
> **OmniHub auth 도메인 = SEED_FILE 사전 프로비저닝 (2026-06-18 확정 · S2S client 개정 2026-06-21):** OmniHub 기본 auth 도메인 primitive — **scope**(`omnihub:resident`·`omnihub:critical`)·**role**(`resident` 표시 레이블, 소문자)·**group**(`omnihub-residents`)·**S2S client**(`gateway-s2s` 클라이언트(PIN 위임용 `impersonation_ceiling: ["omnihub:resident"]` — **Gateway 중개**, `auth.md §2.9` (B)) + **`wallpad-s2s` 클라이언트**(맨 SERVICE — 식별 전용, baseline은 **Gateway 신원-매핑**이라 scope·ceiling 불요, `auth.md §2.1`)) — 는 전부 `SEED_FILE`로 사전 정의한다(런타임 admin API 생성 아님). client_id/secret 등 비밀 값은 배포시점 env로 주입(`${ENV_VAR}` 치환, §1 소유표 — auth-server가 seed 치환에 쓰는 `GATEWAY_S2S_*`·`WALLPAD_S2S_*` env를 **소비 서비스(gateway)와 동일 `.env` 소스로 동기**, `.env.example`). **seed 스키마(aib-auth `seed_file.go`) = snake_case 강제**(`service_clients`·`auto_grant`·`assign_on_activation`·`client_id`·`impersonation_ceiling`). **런타임은 per-user 멤버십 할당만**(신규 세대원을 seed 정의 거주자 role/group에 추가 → `omnihub:resident` autoGrant 전파 — 온보딩 §4·`frontend.md §11`). **admin 능력**: bootstrap admin은 aib-auth 예약 role `__admin__`로 `admin:*` 자동 획득(seed 무관). **Gateway S2S는 admin scope 불요(2026-06-21 1차소스 검증)**: member 읽기(SearchUsers·profile·group 멤버십)는 aib-auth `/internal/*` **coarse S2S**로 scope 없이 가능, 프로필 write는 `/internal/users/{id}/profile` PUT(**B3** — aib-auth 신설 능력), 타 세대원 **계정 write**(createUser·role 멤버십)는 caregiver **USER `admin:*` 세션**(Browser SDK 직접). aib-auth `/admin/*`는 service 토큰을 aud/typ로 거부하므로 Gateway 자체 S2S로 호출 불가(구 "admin API proxy"·`AssignClientScope` 후속안 폐기). **월패드 baseline=Gateway 신원-매핑**(client 토큰 식별→`omnihub:resident` 세션 주입; 구 per-client scope·audience D-1 폐기 — aib-auth 무변경, `auth.md §2.1`). **월패드는 `/internal` 미접근**(PIN 위임도 Gateway 중개). aib-auth 측 신규 능력 = **B3(`PUT /internal/users/{id}/profile`) 하나뿐**. 정본: 본 D19 · `auth.md §2.1·§2.5·§2.9` · `deploy/auth/config/omnihub-seed.json`.

### 1. 설정 소유 모델 — 성격별 분리 (D1)

설치 직후 OmniHub는 자기 집이 어디인지(주소·타임존), 방 구성(공간), 외부 서비스 자격을 모르는 "집 없는 두뇌" 상태다. 초기 설정 항목을 **성격에 따라 소유를 분리**한다.

| 분류 | 항목 | 소유/위치 | 편집 주체 |
|---|---|---|---|
| **거주자 설정** | 세대명, 주소, 타임존, 공간, 기기 라벨, 구성원 프로필 | **Gateway SQLite → Redis 미러** | 세대주/구성원 (웰패드) |
| **운영 비밀** | KMA_API_KEY, BRAVE_SEARCH_API_KEY, WEBHOOK_SIGNING_SECRET, S2S client_id/secret | **배포시점 env** | 운영자 (웰패드 비노출) |

원칙: 같은 데이터를 두 곳에서 관리하지 않는다. 주소·타임존이 서비스별 `config.yaml`에 흩어져 있던 정합성 위반을 Gateway 단일 소유로 해소한다. 자격증명은 거주자 화면에 노출하지 않는다(D9 자격증명 격리).

> **자격증명 격리 제한 — 우선 완화 (2026-06-18):** 위 "운영 비밀 = 배포시점 env·웰패드 비노출" 보안 제한을 **우선 폐기(완화)**한다. **S2S client는 `SEED_FILE` 등록 전담**이되, **admin 웹(운영자 강인증)에서 등록 client 목록 조회·확인 + 웰패드용 client secret 회전**을 허용한다(내부 백엔드 S2S(Gateway 등)는 UI 비관리, seed/env). 공용 웰패드 비노출은 별개로 유지. 정본 `frontend.md §11-4`. 재검토 예정(보안 재강화 시 본 완화 철회).
>
> **확장 서비스 API 키 배치 확정 (2026-06-18):** KMA 등 **확장 서비스 API 키는 bootstrap 대상이 아니다** — 확장은 통합사업자 검증 + 사용자 프로비저닝·enable/disable(D20) 단위이므로, 키 입력은 **admin 웹의 확장 서비스 설정(provision/enable/config) 단계**에서 처리한다(`frontend.md §11-2` 확장 설정). bootstrap은 OmniHub **코어 구동 필수**(세대 주소·OmniHub 필수 키)와 가족 등록만 다룬다(확장 키 제외). **저장 = Supervisor `supervisor.db`의 env 값**(비밀/일반 구분 불가 → **일반으로 가정**: GetConfig로 재조회·편집, write-only·마스킹 없음 — API 키도 admin 웹에 재노출됨, 2026-06-20 개정) → 확장 컨테이너 기동 시 **env로 주입**(확장은 Redis·자격저장소 미접근, extension-lifecycle 모델 정합). 자격증명이 env에 섞일 수 있어 `supervisor.db` 백업 암호화 권장. 확장 config.yaml 평문 금지(D20 보안 §1016 유지 — 자격은 Supervisor env 경로만). 정본 `frontend.md §11-2` · `extension-lifecycle.md §7.1`.
>
> **완화 범위 확정 (2026-06-18, 확장 env 추가 2026-06-20):** 본 완화는 **자격증명-UI 격리 두 곳 — ① admin 웹 client 자격 관리 + ② 확장 env 재노출(§960 — 비밀/일반 구분 불가 → 일반 가정)** 에 한정된다. 그 외 보안 자세는 **전부 유지**된다 — 제어망/세션 **dual-Redis 격리**(별도 인스턴스·별도 네트워크), scope 기반 **2계층 인가**(`omnihub:resident`/`omnihub:critical`, G1), 내부 IPC **네트워크 세그멘테이션**(`core-net`/`ext-net`, `auth.md §4` — UDS 폐기), **공용 웰패드 자격·민감정보 비노출**(§9 마스킹), critical 승격 PIN 불가(v0.11.0). 완화는 위 두 곳의 자격-UI 격리 한정이며 보안 모델 전반의 완화가 아니다.

### 2. 주소 파생값의 도출 위치 (D2)

Gateway는 **사실(주소·타임존)만** 소유하고, 벤더 특수 가공은 소비자가 수행한다(단일 책임).

- **주소** → Gateway `omnihub:state:home:household.address` (단일 진실 공급원). weather 서비스가 Redis에서 주소를 읽어 **자체 `kma_grid.csv`로 nx/ny 격자 도출**(KMA 벤더 지식은 weather가 소유). 주소 변경 시 `omnihub:event:home:household_updated` 구독으로 자동 재도출(D23-3 S2).
- **타임존** → 파생 대신 **명시 설정**(기본 `Asia/Seoul`). scheduler가 `omnihub:state:home:household.timezone`을 단일 정본으로 소비(`config.yaml`·`TZ` env 미사용), `household_updated` 구독으로 변경 재로드(D23-3 S2).
- **좌표(lat/lon)** → **주소 저장 시 Gateway가 Kakao 지오코딩으로 파생·캐시**(`household.lat/lon`, read-only — 사용자 미입력). 날씨·일출/일몰 자동화·presence 소비(weather의 nx/ny 격자 도출과는 별개 — 격자는 weather가 주소로 자체 도출, 좌표는 범용 위치값). 주소 변경 시 `household_updated`로 재파생. (frontend.md §11-10 M2 이관, 2026-06-21.)
- **locale** → 세대 기본 언어(`ko`/`en`, 명시 설정). UI·agent 응답·알림 템플릿 기본값(멤버별 override 후속). (frontend.md §11-10 M2 이관.)

### 3. 데이터 모델

```
[ Gateway SQLite (소유) ]                    [ 제어망 Redis 미러 ]
  household (단일행)                           omnihub:state:home:household ──► {household_name, address, lat, lon, timezone, locale}
  spaces                                       omnihub:state:home:spaces    ──► {space_id: name}
  device_registrations (label+space_id)        omnihub:state:home:profiles  ──► {auth_user_id: {...}}  (aib-auth S2S 미러)
  setup_state (setup_completed)
                                               [ 소비자 ]
                                               weather   ─► household.address → kma_grid.csv → nx/ny
                                               scheduler ─► household.timezone
```

구성원 프로필(D4)은 aib-auth 소유이며 Gateway가 S2S로 가져와 `omnihub:state:home:profiles`(auth user id 키)로 미러한다. 프로필이 없어도 시스템은 기본값으로 완전 동작한다(개인화는 점진적).

### 4. 온보딩 마법사 — 단일 흐름 (D3·D4·D5)

세대주가 웰패드에서 진행하는 **단일 온보딩**이다. 사용자 관점에서는 하나의 흐름이며 내부적으로만 단계가 있다.

```
First-Run 마법사  (세대주 진행 — 웹 admin /setup 실현 frontend.md §11-12, 또는 웰패드)
  ├─[감지] GET /api/setup/status → configured? ── 예 ──► 일반 홈 화면
  │            │ 아니오 (missing[] 단계부터 재개)
  ├─① 관리자 생성   POST /setup/bootstrap (AuthSetupClient, keyless — admin{username,email,password,name}) → admin + RBAC seed(SEED_FILE)
  ├─② 로그인        POST /auth/login {username,password} → JWT(omnihub:resident)  (이후 인증 호출; refresh=httpOnly 쿠키 §auth 2.10)
  ├─③ 세대 설정      PUT /api/household   (거주자; 세대명·주소·타임존·locale — 좌표 lat/lon 서버 파생)
  ├─④ 공간          POST /api/spaces (바디 {name})→서버 id  ← 기본 아파트 템플릿 제안 후 편집 (D3)
  ├─⑤ 세대원 등록    admin.createUser(SDK, admin:*) + 거주자 role/group 멤버십  (건너뛰기 가능 — 평시 M7서 추가)
  ├─⑥ owner/본인 보안 PUT /api/member-profiles/me (D4) + setPin·passkeyRegister(SDK)  (건너뛰기 가능)
  └─► 설정 완료 ───► 일반 홈 화면
```

- **first-run 감지 (D5)**: Gateway `GET /api/setup/status`(keyless)가 aib-auth `/setup/status`(admin 존재) + 자체 household(주소·공간)를 **복합 집계**하여 `{configured, missing:[admin|address|spaces]}` 반환. 웰패드는 한 번 호출로 마법사 재개 지점을 안다(resumable). 프론트는 얇게 유지(로직은 Gateway).
- **완료 조건**: `bootstrapped(aib-auth)` ∧ `address` ∧ `spaces>0`. owner 프로필은 선택.
- **인증 전환**: ①은 토큰 전이라 keyless. ①은 토큰을 반환하지 않으므로 ②에서 별도 로그인해 `omnihub:resident` scope JWT 획득 후 ③부터 인증 호출.
- **재개 판정 = 3입력 합성 (2026-06-22 명문화)**: `missing[]`은 `bootstrapped+address+spaceCount`만 담고 **로그인 여부는 미인코딩**(keyless). ①직후 종료 시 admin존재·토큰부재라, 재시작 status `{configured:false, missing:[address,spaces]}`를 보고 ③(authed PUT)로 점프하면 **401**. 따라서 재개는 ① `missing[]` ② **세션 유효성(SDK `restoreSession()` — refresh 쿠키 서버 왕복, v0.17.0)** ③ `getStatus().bootstrapped` 3입력으로 판정하고, **불변식 `bootstrapped && 세션없음 → ② 강제 로그인`**(authed 스텝 진입 전제). 각 컬렉션/폼 스텝은 진입 시 서버 GET-우선 prefill/reconcile(맹목 재-POST 금지 — ④ spaces append-only `db.go:253`·⑤ createUser 중복 username/email은 GAP A/B reconcile로 차단). 상세 규격 `frontend.md §11-12` 진입 가드. **완료 경계**: `configured`는 `spaces>0`(④)에서 true → ⑤⑥은 동일 세션 tail, 중단 시 `/admin/members`·`/profile`로 이연(의도).

### 5. API 표면

| 엔드포인트 | 인증 | 용도 |
|---|---|---|
| `GET /api/setup/status` | keyless | auth+household 복합 readiness |
| `GET /api/household` | 거주자(`omnihub:resident`) | 세대 설정 조회(폼 prefill) — `GetHouseholdSnapshot` wrap, 확장 필드+파생 lat/lon 반환 (**신설**, frontend.md §11-10 M2) |
| `PUT /api/household` | 거주자(`omnihub:resident`) | 세대명·주소·타임존·**locale** 수용, **address 변경 시 lat/lon Kakao 서버 파생**(클라 미수용), 검증 확장 필드 기준 |
| `POST /api/spaces` | 거주자(`omnihub:resident`) | 공간 생성 — **`{name}`만 받고 서버가 불투명 id(`space-<uuid>`) 생성·`{id}` 반환**(✅ 갭B 구현 완료 2026-06-22 — 클라 id 무시·append-only, frontend.md §11-10 M3) |
| `PUT /api/member-profiles/me` | owner/member | 본인 프로필 (self-service) |
| `GET /api/member-profiles` | admin(`admin:*`) | **전 세대원 프로필 조회**(caregiver B — 단일세대 홈오너, frontend.md §11-10 M6/7·§9-B) |
| `GET·PUT /api/member-profiles/{user_id}` | admin(`admin:*`)/본인=self | **타 세대원 프로필 조회·편집**(admin caregiver) — Gateway가 scope 게이트 통과 후 자체 S2S로 aib-auth `/internal/users/{id}/profile` GET/PUT(B3) 호출 + write-through 미러(`/admin/*` 아님 — service 토큰 거부, `auth.md §2.9 B3`) |
| `DELETE /api/member-profiles/{user_id}` | admin(`admin:*`) | **✅ 세대원 삭제 후 미러 정리(구현 완료 2026-06-25, D26 #4)** — `admin.deleteUser`(SDK 직접·Gateway 미관측) 성공 후 웹이 호출 → `state:home:profiles`·`messenger_routing`·`presence` HDEL + `presence_devices` 행 삭제 **+ `profile_updated` 발행**(L2 — messenger 역색인 재구성 트리거). **멱등**(204·대상 없으면 no-op). promptness 최적화이고 정합 backstop은 re-mirror/로스터의 status=`DELETED` 제외(§7 생명주기) — call 실패 시 고아는 저위험(로스터 미표시·agent 무참조)·cold-start 재미러 자가치유 |

### 6. 떨어지는 구현 작업

- weather: `config.yaml`의 `address` 제거 → Redis `omnihub:state:home:household.address` 소비 + `event:home:household_updated` 구독 (격자 도출은 자체 CSV 유지)
- scheduler: `config.yaml`·`TZ` env의 `timezone` 제거 → Redis `omnihub:state:home:household.timezone` 소비 + `event:home:household_updated` 구독 (D23-3 S2, svc-scheduler §7)
- 🔴 보안: kma `config.yaml`의 `KMA_API_KEY` 평문 제거 → env 전용 (svc-kma.md §보안 미시정 해소)

### 7. NOT in scope / 후속

- **UI 화면 설계 — 웹 /setup 실현 확정(2026-06-21)**: 마법사 화면 흐름은 `frontend.md §11-12`(6-스텝, 웹 admin /setup)에서 확정. 웰패드 UI는 별도(프론트 최하위 정책).
- **공간 스텝 "기본 아파트 템플릿 제안" — post-MVP 상위집합(2026-06-21 · JSON 개정 2026-06-29, frontend.md §13-7)**: 현재 스텝④ 템플릿은 **방 이름만** 제안(D3). 평면도 기능 ship 시 **+벽·방 폴리곤 geometry**(`plan.json`) 번들로 확장 — 템플릿 선택 시 `POST /api/spaces`(이름·space_id) + `PUT /api/floorplan`(geometry JSON 원자 1콜) 일괄 구성. 템플릿=프론트 정적 자산, **백엔드 무변경**(gateway.db v2 의존). **2026-06-29 JSON 전용 개정**: 이미지 업로드/BLOB·`space_geometry` 테이블 폐기(geometry=단일 JSON 문서, 좌표 미터). MVP는 이름만 동결.
- **다른 가족 구성원 등록·프로필 — 갱신(2026-06-21, frontend.md §11-10 M6/7 이관)**: 구 "합류 후 자가설정"을 폐기. **관리자가 `admin.createUser`(SDK)로 세대원 계정을 직접 생성**(setup ⑤ 또는 평시 M7) + 거주자 멤버십 할당. **세대원은 본인 자격(비밀번호·PIN·Passkey)만 self-service**(`/profile`, frontend.md §11-6-b). **프로필 데이터는 admin:* caregiver가 전원 열람·편집**(단일세대, §9-B 정정 — 공용 월패드는 admin:* 구조적 제외로 §9-A 마스킹 유지).
- **세대원 계정 생명주기 — reset-password · status · delete (2026-06-25 확정, frontend.md §11-10 M7)**: 세 op 전부 **aib-auth Browser SDK 직접 호출**(admin:* 세션) — `/admin/*`는 service 토큰을 거부하므로 Gateway 미경유·**Gateway 신규 0**(단 delete 미러 정리만 §5 `DELETE /api/member-profiles/{user_id}` 가산). 동사 구분: 비밀번호 재설정(자격 복구) / status INACTIVE(계정 비활성·가역) / 멤버십 제거(role/group 해제·계정 유지) / delete(영구 익명화·비가역).
    - **reset-password** (`admin.resetUserPassword` → `PATCH /admin/users/{id}/reset-password`, `new_password` min 8): admin이 임시 비번 지정→직접 핸드오프→세대원이 `/profile` 변경. **대상자 전 세션 폐기**(재로그인 강제). 메일 인프라 없는 단일세대의 유일 복구 경로. ⚠️ **본인 비번 금지**(자기 로그아웃 footgun — 본인은 `/profile` `changePassword`).
    - **status** (`admin.updateUserStatus` → `PATCH /admin/users/{id}/status`, enum `ACTIVE|INACTIVE|SUSPENDED`): 떠난 가족=INACTIVE(가역), 보안 정지=SUSPENDED. 🔒 **웹 가드(load-bearing)**: **본인·마지막 admin 비활성 차단**(aib-auth는 status에 last-admin 가드 부재 — delete만 보호) → 세대 lockout 방지 1차 방어선.
    - **delete** (`admin.deleteUser` → `DELETE /admin/users/{id}`, soft delete=익명화: email→`deleted-{id}@deleted`·status=`DELETED`·UserRole/UserGroup/Passkey 행 제거): 비가역 → 클라 명시 확인 + **클라이언트 측 step-up advisory**(`/auth/token/elevate`). ⚠️ **`omnihub:critical`(D9 §2)이 아님** — 본 op은 browser→aib-auth `/admin/*` 직접이라 Gateway Tyk scope-gate를 안 거쳐 서버 강제점이 없다(DELETE 기기/공간과 대비). **실 서버 보장 = aib-auth 마지막 `__admin__` 삭제 409 거부**(`db.go AnonymizeAdminSafe`) + 웹 self/last-admin 사전 비활성.
    - **로스터 필터 불변식(✅ 구현 2026-06-25, `filterLiveProfiles` denylist)**: aib-auth `SearchUsers`/`ListUsers`는 status=`DELETED` 행을 **미필터**(WHERE 없는 전량 `Find`) → Gateway가 클라이언트 측에서 status=`DELETED`(익명화 묘비)를 제외한다. **세 SearchUsers 소비자 전부 적용**: ① admin 프로필 로스터(`ListMemberProfiles`) ② 프로필 best-effort 재미러(`BootstrapProfiles`, X2 §299) ③ 월패드 chat 이름 선택기(`ListMembers`, "멤버선택 UI" — 삭제된 세대원이 선택 가능한 chat 신원으로 남는 것 차단). denylist(DELETED만 제거)라 빈/미상 status는 보존(status-부재 응답에서 실멤버 은닉 방지).
    - **approve 범위 외**: `POST /admin/users/{id}/approve`는 Enterprise approval 모드 전용 → OmniHub는 `createUser` 즉시 ACTIVE라 `PENDING_ADMIN` 미발생, MVP 미사용.
- ✅ **`omnihub:state:home:household` 필드 스키마 확정(2026-06-21)**: `{household_name, address, lat, lon, timezone, locale}`(§3). lat/lon=주소 지오코딩 파생 read-only, locale=`ko`/`en`. Redis 미존재 시 fallback은 구현 직전.
- 운영 비밀 런타임 회전/관리 UI
- **확장 카탈로그 추가 메커니즘** → D20(아래) 이관.

---

## D20 — 확장 서비스 생명주기 (Extension Lifecycle) ✅

> 결정일: 2026-06-11. 사용자가 도메인 확장 서비스(입차·엘리베이터·헬스케어 등)를 select·enable·disable 하는 생명주기. **전체 상세는 [design/extension-lifecycle.md](design/extension-lifecycle.md)** 참조.

**확장 서비스 정의**: 외부 도메인을 LLM Agent에 연결하는 어댑터(① 정보 제공 ② 명령 수행). 판별 기준 = **교체 가능한 도메인 공급자 vs 고정 플랫폼/인프라**. 코어 = `gateway`(엣지)·`matter`(프로토콜)·`scheduler`(시간)·**`ext-tools`(외부 도구 호스트)**. 확장 = `kma`(기상)·입차·엘리베이터·헬스케어.

**확장 모델(단일)**: 모든 확장은 **Supervisor 관리 OCI 컨테이너 + relay 데이터 평면(publish_state·emit_event·heartbeat)** — 등급 구분 없음. 일부 확장(예: KMA)은 OmniHub 부트스트랩 시 설치/enable되고, 나머지는 운영 중 추가된다 — 설치 시점의 차이일 뿐 타입·등급 차이가 아니다. (아래 D1~D6은 확장 공통 기준)

| # | 결정 | 요지 |
|---|---|---|
| D1 | 공급/신뢰 | **통합사업자 검증(검증된 카탈로그) + 사용자 프로비저닝·설치·enable/disable** (마켓플레이스 아님 — 검증된 카탈로그 한정). **신뢰 2축**: 코드 신뢰=벤더 검증(불변, 보안 결정 근거) / 설치·프로비저닝 권한=사용자 |
| D2 | 패키징 | **독립 OCI 컨테이너** (벤더가 런타임·의존성 패키징) |
| D3 | 제어 평면 | **신규 코어 `omnihub-supervisor`** (런타임 독점·narrow API·reconcile·샌드박스 강제. 컨테이너 하드닝으로 격리, rootless 강제 아님 — 능력 우선. 현 적용분 = cap-drop ALL·no-new-privileges·readonly-rootfs·tmpfs·userns 상속·리소스 한도(`services/supervisor/runtime_docker.go`); **`seccomp` 는 의도적 미적용 결정(2026-06-23 — 단일 세대엔 과도, Docker 기본 프로파일로 충분)** — `extension-lifecycle.md §57`) |
| D4 | 인가 | **provision·enable·disable·config=거주자**(코드 신뢰=카탈로그 단계 벤더 검증, enable=운영·새 권한부여 아님), **remove=critical**(deprovision·파괴적). 권한 매니페스트=enable 화면 비-게이팅 표시. consent-once 비트 없음 |
| D5 | 데이터 격리 | **신규 비특권 `relay`가 확장→Redis 쓰기 중계**(키=신원 도출, 확장은 Redis 직접접근 없음) + 네트워크 멤버십 격리(확장=ext-net 전용, **코어 서비스 도달 불가**)·자원 컨테이너 강제. **인터넷 egress 비통제**(allowlist 제거 — 상세 `extension-lifecycle.md §6·§7.3`) |
| D6 | 자격증명 | **사용자가 admin 웹에서 env 입력**(일반 가정 — 재조회·편집, write-only 아님, §960·`extension-lifecycle §7.1`; volume은 카탈로그 관리·사용자 입력 없음) → **Supervisor가 컨테이너 env로 주입**. 사용자별 외부 인증은 확장 내부 OAuth. **Supervisor가 relay 인증용 신원 토큰(claim=`service_name`)도 env 주입** |
| — | 인바운드 | 확장 각자 처리 = **아웃바운드 주도**(폴링/구독, LAN 기기 포함). 외부 인바운드 포트 금지(Agent gRPC CallTool 내부 경로만, LAN 예외 없음) |
| — | gRPC 주소 | Supervisor가 canonical service-name+포트 할당 → **manifest 전체(능력+주소)를 Supervisor가 `omnihub:sys:services` 해시에 통째 HSET**. 확장 self-claim 없음. teardown 시 Supervisor가 키 DEL. Agent 내부TCP 직접 dial(무변경) |

**신규 컴포넌트 2개**: `omnihub-supervisor`(특권·콜드패스, 런타임 제어) + `relay`(비특권·핫패스, 확장→Redis 중계). 명령 경로(gRPC CallTool)는 relay 미경유 직접 호출. Agent 소비 측 무변경.

**카탈로그 추가 메커니즘 (frontend.md §11-10 M9 이관, 2026-06-21 — URL+프리뷰 A):** 세대주가 **외부 공개 카탈로그 사이트(향후 개발 — discovery UI 전용, OmniHub 비결합)**에서 엔트리 URL을 받아 admin 웹 "확장 추가"에 입력 → OmniHub가 **fetch·파싱·프리뷰**(manifest 능력·요구 env_schema·자원·image) → 확인 후 `AddCatalogEntry`. **① 카탈로그 파일 규격**: §8.5 엔트리(`image_url`·`env_schema`·`volume_spec`·자원한도·manifest tools/context/events)를 **배포 가능 단일 파일(YAML/JSON)+버전 필드**로 직렬화(규격 정의 필요). **② `AddCatalogEntry` REST**: URL fetch·파싱·정적검증(**이미지 allowlist**+image pull+필수 env+manifest+자원) 후 Supervisor 적재. **보안=이미지 allowlist+정적검증, 벤더 서명 생략**(D1 통합사업자 신뢰·Greenfield — 추후 재검토). 상세 `extension-lifecycle.md §8.5`.

**후속 미결**: ~~카탈로그 등록~~(위 메커니즘 확정·서명 생략), relay 프로토콜 API, Supervisor 런타임 능력 요건·하드닝 셋 확정+스파이크, Redis 전송(컨테이너), Redis ACL 승격(relay로 필요성 감소), inter-service mTLS. (상세 문서 §9) — R16 코어/확장 분리는 완료(risks.md).

---

## D21 — LLM Agent 작업 수행성 보강 (Agent Capability Gaps) ✅

> 출처: 2026-06-12 설계 문서 전수 분석 — "LLM Agent가 원하는 작업을 실제 수행할 수 있는가". 단일 기기 제어·상태 질의·외부 정보 조회는 설계 완결이나, 아래 갈래는 도구·트리거·데이터 중 최소 한 축이 비어 있다. 추후 일괄 진행("D21 시작해줘").

### 21.1 설계 주제 (결정 필요)

| # | 주제 | 요지 | 상태 |
|---|---|---|---|
| 1 | 센서 이력·통계 도구 | sensor_view 11종 확장 + 단일 도구 집계 내장(kwh·duration_on 파생 포함) + 뷰 단 정규화. **2026-06-13 확정·반영 완료** (요약: 아래 21.1-1) | ✅ |
| 2 | 규칙 등록 도구 명세 | `create_*_rule` 3종 도구·trigger DSL·시각 주입·L2 인가 전달. **2026-06-13 결정 4건 확정·계약 문서 반영 완료** (요약: 아래 21.1-2) | ✅ |
| 3 | 대화형 규칙 관리 도구 | 규칙 list/update/toggle/delete의 chat 도구 노출 + `UpdateAutomationRule` RPC 신설. **2026-06-13 확정·계약 문서 반영 완료** (요약: 아래 21.1-3) | ✅ |
| 4 | 멀티 기기 제어 | `control_device`를 `targets[]` 배열로 확장 — N기기 1콜. **2026-06-13 확정·반영 완료** (요약: 아래 21.1-4·5) | ✅ |
| 5 | 즉석 알림 도구 | `send_notification(target, message)` — normal 고정·L1. **2026-06-13 확정·반영 완료** (요약: 아래 21.1-4·5) | ✅ |
| 6 | notify 룰 스키마 착지 | `automation_rules` notify 전용 컬럼 설계 — automation-engine.md §1.5 ↔ db-schema.md §3.1 충돌 해소. **2026-06-12 결정 9건 확정·계약 문서 반영 완료** (요약: 아래 21.1-6) | ✅ |
| 7 | 부재(absence) 트리거·presence 인프라 | `type:"absence"` DSL + Agent 스캔 루프, presence = 앱 재실 판정 + 기기 토큰 + Gateway 단일 writer. **absence·presence 인프라(기기토큰·heartbeat·단일 writer)는 확정·구현 완료**이며, **presence 판정 메커니즘은 2026-06-21 G2 확정 — 옵션 1(앱 BSSID 자가보고+TTL)**(`design/presence.md`; 옵션 2 서버 스캐너는 seam 덕에 무비용 후속 업그레이드로 보류). **2026-06-13 (인프라) 확정·반영 완료** (요약: 아래 21.1-7) | ✅ |
| 8 | 무LLM 비상 control 경로 | features §5.4 ↔ automation-engine.md 모순 해소 — `direct_control` 액션 클래스 도입. **2026-06-13 결정 6건 확정·계약 문서 반영 완료** (요약: 아래 21.1-8) | ✅ |
| 9 | writable attribute 제어 경로 | **D21-8에 흡수 완료** — direct 액션 `op:"write"` 항목으로 `WriteAttribute` 룰 표면 확보(db-schema.md §3.1). 잔여: chat `control_device` 도구의 write 라우팅 노출은 D21-2 도구 명세에서 같은 D5 라우터 경로를 재사용 | ✅ |
| 10 | `assign_device` 도구 정의 | `GatewayService.AssignDevice` 배선, L2, unassigned·space 실재 검증. **2026-06-13 확정·반영 완료** (요약: 아래 21.1-10·11) | ✅ |
| 11 | UI 기기 제어 경로 충돌 | **Gateway→Matter 직접으로 확정** — `ControlDevice` RPC 신설 없이 다이어그램·caller 규약 정정. **2026-06-13 확정·반영 완료** (요약: 아래 21.1-10·11) | ✅ |
| 12 | Gateway·auth 인가 표 정렬 | **DESIGN.md D9 매트릭스로 정렬 확정** — 조회·제어=L1(residents 그룹), 변경 CRUD=L2(owner), L3=확장 최초 enable consent 전용(D20). svc-gateway·auth.md 표 정렬, auth.md §2.7 킬스위치 잔존 서술 제거. **2026-06-13 확정·반영 완료** · **⚠️ 2026-06-13 D23-2 G1로 대체** — `omnihub:resident`가 전 거주자 공통 부여라 "L1 그룹/L2 owner" 분리 불성립 → 모델 A(단일 거주자 계층 + critical 승격)로 재정의. 정본: D9 §2 | ✅→G1 |

### 21.1-6 결정 기록 — notify 룰 스키마 ✅

> 2026-06-12 결정 9건 확정, 계약 문서 반영 완료. **정본**: db-schema.md §3.1(스키마·시드 멱등 규약) · ipc-contracts.md §5/§8.2(proto) · automation-engine.md §1.5·§5(엔진 동작) · extension-contract.md §3.1(manifest notify 블록) · extension-lifecycle.md §9(역할 타깃팅 보류만 잔존).

**요약**: notify는 안전 경보 포함 — `severity` = `normal | critical` 폐쇄형(critical=전 채널 강제·quiet hours 관통) · 단일 테이블 + 명시 nullable 컬럼(`action_type` CHECK, `action` NULL 허용) · 시드 `source='ext:{name}'` + `seed_key` UNIQUE 멱등(커스터마이즈 보존, disable 시 무변경) · 사용자 직접 생성 허용(L2, 시드와 동등) · audience = `household | user:{user_id}`(역할 타깃팅 보류) · template = SafeFormatter + 1,000자 가드 · dedup_window 기본 60초.

### 21.1-8 결정 기록 — direct_control (무LLM 결정론 제어) ✅

> 2026-06-13 결정 6건 확정, 계약 문서 반영 완료. **정본**: db-schema.md §3.1(action 시퀀스 형식·검증·실패 규약) · ipc-contracts.md §5(proto) · automation-engine.md §2·§4 단계 1.5·§5(엔진 분기) · features.md §5.4(문구 정정) · DESIGN.md D15 §1.5.

**요약**: 범용 결정론 제어 클래스 `direct_control`(비상은 대표 사용처 — 비상성은 트리거의 속성) · action = 명령 시퀀스 JSON `[{op:"invoke"|"write", ...}]`(**D21-9 흡수**) · 생성·실행 시점 모두 D5 라우터 검증(LLM만 생략, 의존성 = Redis + Matter gRPC) · 타이밍은 control과 동일 상속(200ms Debounce + 60s Cooldown) · 사후 브리핑 = 무LLM 결과 통지(notify 컬럼 `severity`·`audience`·`template` 선택 재사용, critical=전 채널 강제) · 실패는 전 항목 best-effort + `partial_failure` 이력 · 생성 권한 L2 통일·전 경로 허용.

### 21.1-1 결정 기록 — 센서 이력·통계 도구 ✅

> 2026-06-13 확정, 계약 문서 반영 완료. **정본**: db-schema.md §4.4(sensor_view) · svc-agent.md(query_sensor_history 명세).

**요약**: 메트릭 11종 폐쇄형(온습도·재실·전력·CO₂·PM2.5/10·조도·on_off·lock·contact — `(cluster_id, attribute)` 쌍으로 등재) · **단일 도구 확장**(전 파라미터 optional — 대상 space/기기, `agg`에 파생 통계 `kwh` 시간가중 적분·`duration_on` 상태 지속시간 포함, bucket hour/day, raw는 limit 50 가드로 §5.1 원칙 준수) · **뷰 단 정규화**(온습도 /100, 전력 mW→W, 불리언/enum 0/1 — 원본 로그 무변경·R19 유지. illuminance는 로그스케일 원시값, lux 변환 후속). 에너지 시나리오(features §1.3·§3.3)의 데이터 접근 수단 확보.

### 21.1-2 결정 기록 — 규칙 등록 도구 (create_*_rule) ✅

> 2026-06-13 결정 4건 확정, 계약 문서 반영 완료. **정본**: svc-agent.md(도구 명세 표·시각 주입) · db-schema.md §3.1(trigger_events 정본 DSL) · ipc-contracts.md §3(User proto).

**요약**: 클래스별 3개 분리 `create_control_rule`/`create_notify_rule`/`create_direct_rule`(평탄 스키마, 7B 친화 — `register_automation_rule` 명명 폐기) · trigger_events = type discriminator 통일(`cron|datetime|rrule`=Scheduler, `event`=엔진 — source/entity_id/attribute/comparison/value, device entity_id=`"{node_id}:{ep}"`, 배열=OR·AND 미지원) · 현재 시각·타임존은 시스템 프롬프트 주입(household.timezone) · `User`={id, name, scopes[]} 개편(role 제거 — 웹=Tyk 헤더, 메신저=S2S getUserScopes (2026-06-24: getUserScopes→resident 하드코딩, S2S 제거), 도구 실행 직전 L2 검사).

### 21.1-3 결정 기록 — 규칙 관리 도구 ✅

> 2026-06-13 확정, 계약 문서 반영 완료. **정본**: svc-agent.md(관리 도구 명세) · ipc-contracts.md §5(UpdateAutomationRule RPC).

**요약**: chat 도구 4종 노출 — `list_automation_rules`(L1, 기존 매트릭스 "자동화 조회") / `update_automation_rule`·`toggle_automation_rule`·`delete_automation_rule`(L2) · **`UpdateAutomationRule` RPC 신설**(rule_id 외 전 필드 optional 부분 수정 — `seed_key`·`source`·`action_type`은 불변, 클래스 변경은 삭제+재생성) — 시드 룰 커스터마이즈(extension-contract §112)가 seed_key 보존으로 재시드 중복 없이 성립 · 식별은 rule_id 기반(LLM이 list 조회 후 매칭, 모호 시 보완 질문) · 삭제 안전장치는 시스템 프롬프트 지침(명시 요청 시에만, 모호하면 비활성화 제안 — 메커니즘 0).

### 21.1-4·5 결정 기록 — chat 도구 표면 잔여 ✅

> 2026-06-13 확정, 계약 문서 반영 완료. **정본**: svc-agent.md(도구 명세) · DESIGN.md D5 · redis-keys.md §6.

**요약**: **(4)** `control_device(targets[], action, value)` — 대상을 `{node_id, ep}` 배열(1~N)로 확장, 멀티 기기 발화 1콜 처리(5회 한도 × 기기당 1콜 곱셈 문제 해소). 실행 의미론은 D21-8 재사용(항목별 D5 검증·best-effort·항목별 결과 ToolMessage). scene 저장·호출은 보류 — `direct_control` 룰이 표현 가능, 수동 실행 경로는 후속. **(5)** `send_notification(target, message)` — target=audience 어휘 재사용(`household | user:{user_id}`, 이름→user_id는 `user_profiles` 해석), `severity="normal"` 고정(critical은 비상 시스템 소관 — LLM 오발사 차단), 인가 **L1**(가족 간 전언은 일상 기능), dedup 없음(발화당 1건), 발행은 기존 `notify:dispatch` 정본 계약.

### 21.1-10·11 결정 기록 — assign_device·UI 제어 경로 ✅

> 2026-06-13 확정, 계약 문서 반영 완료. **정본**: svc-agent.md(assign_device 명세) · svc-gateway.md(`POST /api/devices/control` 라우트) · flow-device-event.md §2·§3.1 · DESIGN.md D16 §2.

**요약**: **(10)** `assign_device(node_id, ep, label, space_id)` → `GatewayService.AssignDevice` 배선 — unassigned·space 실재 검증, L2, 후속 흐름(profile_updated→self-heal→hot_compile) 무변경. **(11)** UI 수동 제어 = **Gateway→Matter 직접**(`InvokeCommand`, `caller="user"` Gateway 주입) — `ControlDevice` RPC 신설 없음, Agent(LLM) 다운 시에도 수동 제어 생존(D21-8 무LLM 원칙과 일관). D16 caller 주입 주체를 "호출자(Gateway/Agent)"로 일반화. 부수: svc-gateway.md의 stale `/api/auth/revoke` 라우트 제거(D9 킬스위치 제거 정본 정렬).

### 21.1-7 결정 기록 — 부재 트리거·presence ✅

> 2026-06-13 확정, 계약 문서 반영 완료. **정본**: db-schema.md §3.1(absence 평가·에피소드 규약) · redis-keys.md §2(presence 키·이벤트)·§4(source enum `+home`) · svc-gateway.md(heartbeat 라우트) · automation-engine.md §2·§4 · svc-agent.md(HomeContext.presence·트리거 분류) · member-profiles.md §3.

**요약**: **(absence)** `type:"absence"` 트리거 — `{source, entity_id?, attribute, window_minutes, active_window?}`. Agent 내 5분 스캔 루프(absence 룰 보유 시만) + DuckDB 마지막 이벤트 lookback(재시작 견고, Scheduler 무변경). 평가식 `now − max(마지막 이벤트, 당일 창 시작) ≥ window`, 에피소드(`rule_id`+마지막 이벤트 ts)당 1회 발화. 시니어 비활동(features §2.1)·"외출 절전" 성립. **(presence)** Capacitor 앱(기확정 스택)이 `POST /api/presence/heartbeat`로 재실 보고 — 본문 `{present}`. **D23-2 G2(✅ 2026-06-21 확정 — 옵션 1 + BSSID 보정, `design/presence.md`)**: 메커니즘 = **앱이 현재 BSSID ∈ 홈 BSSID 집합인 동안 주기 하트비트**(온넷·프록시 IP 무관; SSID는 비고유→BSSID 식별, `presence_devices.home_bssids`). **외출=하트비트 침묵 last-seen TTL(기본 30분) 추론**(off-network exit 전송 불요, 1차 메커니즘). 지오펜스(region monitoring ~100m)는 폐기 않고 **iOS 백그라운드 wake 보조로만 강등**(집 단위 정밀 불가; Android는 foreground service/WorkManager로 wake 의존 약함). 옵션 2(서버 스캐너, exit ~180초)는 seam 덕에 생산자만 교체하는 무비용 후속 업그레이드로 보류. **백그라운드 인증(Path 2)**: 등록(`/api/presence/device/register`, 인증) 시 Gateway가 장수명 **기기 presence 토큰** 발급(`presence_devices` SQLite 해시→user_id, HA webhook식) → 하트비트는 **Tyk keyless + `X-Presence-Token`**로 단기 JWT·refresh 무의존(재로그인 없음). 신원=토큰 바인딩(위치/BSSID는 신원 미포함). **Gateway 단일 writer**가 보고 flag + TTL 만료로 `state:home:presence` Hash(last-known-value, TTL 없음 — §11.2 준수) + 전환 시 `event:home:presence_updated`. 트리거 source enum에 `home` 추가(entity_id=user_id|`"household"`). 앱 권한: 백그라운드 Location(D21-7 "권한 0"에서 상향). **추정 재실 등급 — 보안성 판단 사용 금지**(건물 단위 정밀도·지나가다 오탐 가능). absence와 보완 관계(재실 중 무활동 ≠ 외출).

### 21.2 정합성 정정 ✅ (전체 해소)

> 2026-06-12~13 D21-6·8·2 진행 중 전부 처리 완료 — notify 스키마·result enum·페이로드 표기(D21-6), §5.4 모순·3클래스 표기(D21-8), source 어휘·messenger role 잔재·도구명 통일·trigger_events 예시(D21-2).

---

## D22 — 코드-설계 정렬 백로그 (Code Alignment Backlog) ✅

> 출처: 2026-06-13 — D21로 계약(proto·DB 스키마·도구 표면·인가)이 대폭 개정되어 기존 코드와의 갭이 누적됨. 문서=목표, 코드=현재. 추후 일괄 진행("D22 시작해줘" 또는 "D22-N 시작해줘").
>
> **확인된 갭 증거(2026-06-13)**: `types.proto`에 `User.role` 잔존(scopes[] 미전환) · `agent.proto`에 `UpdateAutomationRule`·`targets[]` 부재 · `gateway.proto`는 `AssignDevice` 기반영(부분 갱신 상태) · `services/agent/*.py`에 `action_type`/`seed_key`/`severity` 전무(신 자동화 모델 0% 반영) · 스키마는 `db.py` 생성식 — **현재 코드 상태(dev 단계 DROP&CREATE)**. 정책 정본은 **R14**(durable=마이그레이션·휘발=재생성, D23-2 G7): D22 재생성 결과가 **마이그레이션 v1 baseline**으로 동결되고, 이후 `automation_rules` 등 durable 테이블은 순번 마이그레이션. ("Greenfield=하위호환 미고려"는 dev 단계 한정 — 배포 세대 데이터 파기 아님.)
>
> **D23 델타 반영(2026-06-15)**: 아래 22.1 표는 D23(M·G·S·E·N·X 시리즈) 점검이 바꾼 계약을 의존성 항목별로 접어 넣어 갱신했다. D23이 추가한 주요 코드 작업 — proto(TraceContext·trace 필드·신규 이벤트·guest RPC)·notify Stream substrate·확장 health-gating·Redis reconnect 재미러·공유 logger trace·메신저/ext-tools 서버 신규 구현 등 — 이 각 항목에 표기됨. **횡단 인프라(X2·X5)는 전 서비스 공통이라 9번 항목으로 분리**.

### 22.1 작업 순서 (의존성 순 — 계약 → 데이터 → 진입점 → 두뇌 → 주변 → UI)

| # | 작업 | 요지 | 상태 |
|---|---|---|---|
| 1 | proto 정렬 + 재생성 | `types.proto` User `{id,name,scopes[]}`(role 제거) · `agent.proto` UpdateAutomationRule RPC·Create 신필드·AutomationRuleMsg 9~15 · `events.proto` NotificationEvent severity → `generate.sh` 재생성. **컴파일 에러가 전 서비스 갭 목록이 됨**. **+D23**: events.proto `MatterEventMsg`(M2)·`QueuedCommandFailedEvent`(M3)·`AvailabilityChangedEvent`(M4)·`TraceContext`+`TriggerFiredEvent`/`NotificationEvent`에 `trace` 필드(X5)·`triggered_by` rrule 주석(S6) / matter.proto `GetNodeStateRequest` 선택 `ep`(M6)·`GrantGuestAccess`·`RevokeGuestAccess` RPC(M7)·`WriteAttributeRequest` `string_val`(oneof)+`transaction_id`(M8) / ext-tools.proto `call_webhook` 폐기→목적별 어댑터(E7). `ws_active_changed`는 JSON `{user_id,active}`(proto 선택, N6). **2026-06-15 완료** — 4개 proto(types·matter·agent·events) §3~8 정본 정렬, `UnassignedDeviceEvent` 제거(M5), trace 필드 활성+`TraceContext` 신설. ext-tools.proto는 E7가 proto 무변경(CallTool 단일 추상)이라 미변경. `generate.sh` 재생성 성공. 갭 표면 수집: gateway `main.go:1012`(Role)·agent `main.py:218·323`(user.role)·matter 런타임(M2~M8)·trigger_fired 채널(D24 §1275). 인벤토리: `.omc/plans/D22-1-gap-inventory.md` | ✅ |
| 2 | DB 스키마 + sensor_view (`agent/db.py`) | automation_rules 신스키마(action_type CHECK 3클래스·notify 5컬럼·seed_key UNIQUE·trigger_events DSL·source enum) · execution result enum · sensor_view 정규화 재작성(db-schema.md §3.1·§4.4 정본). **이 재생성 스키마가 마이그레이션 v1 baseline으로 동결**(R14·G7). **+D23**: `execution_history` rule_id FK 제거+`rule_name` 스냅샷(S4) · `messenger_links` DROP(N1) · **dead-letter SQLite 테이블**(전달불가 critical 기록, X1) · guest_credential은 Redis(M7). **2026-06-15 착수 전 결정**: Q6 — `presence_devices`는 **Gateway SQLite로 이관**(G2 정본, agent/db.py 미생성 → step4 gateway 소관) · Q8 — `schema_migrations` v1 baseline **전면 재작성**(기존 히스토리 폐기, dev prod 데이터 0 전제). **2026-06-15 완료** — `agent/db.py` 재작성: SQLite v1 baseline(automation_rules 15컬럼·CHECK·seed_key UNIQUE / execution_history rule_id FK 제거+rule_name / pending_suggestions / thread_registry / `notification_dead_letter` X1) + dev pre-D22 리셋 가드 + 공유 로거 전환 · DuckDB sensor_view 정정 ID(co2=1037·pm25=1066·illuminance=1024·occupancy=1030)+정규화 재작성. dead-letter 스키마 정본 `db-schema.md §3.5` 신설. 단품 검증 통과(fresh·리셋·멱등). 다운스트림 갭: `main.py:604`(execution_history rule_name 누락=D22-6)·automation_rules INSERT 신필드 미설정(D22-5). | ✅ |
| 3 | Matter 서비스 (Node, M1~M8) | DM3 클러스터 ID 표 정정(`cluster_meta` 추출, M1) · **Matter Event 전량 패스스루** 구독→`matter_event` 발행+DuckDB `evt:` 적재(M2) · **pending 큐**(노드별 {tx,caller,명령} wake 시 순차 전달)+`queued_result` **실패만** 발행(M3) · **availability 3-상태** 산출(`NodeStates`·브리지 cl57·ICD cl70)→`availability` 발행·HSET(M4) · RemoveNode **writer-owns 정리**+`node_removed`(M5) · `GetNodeState` **능동 read**+선택 `ep`(M6) · `GrantGuestAccess`/`RevokeGuestAccess`+credential 60s sweep(M7) · BLE 비활성 환경변수·attribute 표기 통일·`WriteAttributeRequest` transaction_id(M8). gRPC=`matter-grpc.sock`(당시 표기; 현행=`matter:50053` TCP — UDS 폐기, ipc-contracts §9). Gateway·Agent·Engine이 의존하므로 선행. **2026-06-15 세부 실행계획 수립**(`.omc/plans/D22-3-execution-plan.md`, ~465 LoC·복잡도 HIGH·Phase A 전역 rename→B M3+M4→C M2·M5·M6·M7→D triggered_by). **착수 전 결정**: Q1 — 레지스트리 키 matter도 `sys:services`+`event:sys:service_manifest`로 rename(임시 split-brain, scheduler/gateway는 D22-7/4) · Q2 — FIFO 추적 큐+caller metadata+triggered_by 결합 D22-3 포함(M3 완전체, flow §3.1 전량) · Q3 — 브리지 cl57 코드 작성·직접노드만 단품검증 · Q4 — GetNodes는 M4 캐시 availability 재사용. **2026-06-15 Phase A 완료·커밋**(전역 rename `event:device:*`·`state:device:attr`+attr:index·`state:device:unassigned`·`cluster_meta`(M1)·`sys:services`/`sys:health`/`event:sys:*`(Q1)·`availability` 응답 필드·M8 value 분기·신규 lookupType. OrbStack 컨테이너 단품검증 전항 통과). **2026-06-15 D22-3 전체 완료**(커밋 4fa84b1·ae28b39·4b281b3·0c16273·b428394 — B1 M4 availability·B2 M3 pending+FIFO·C M5/M6/M2/M7·D triggered_by 선반영). 단품검증 통과: availability online/offline·attribute(FIFO caller→triggered_by)·cluster_meta·sys:·RemoveNode writer-owns·GetNodeState 능동read·matter_event(lockOperation payload). **실하드웨어/완전sim 이연**: M3 pending(ICD 부재)·M4 sleeping·M4 브리지 캐스케이드·M7 DoorLock 전체 시퀀스(sim 용량 0). 상세 `.omc/plans/D22-3-execution-plan.md`. | ✅ |
| 4 | Gateway 인가·라우트 | scopes 기반 `authorize()` **모델 A 2계층**(거주자=`omnihub:resident` / critical=게스트 PIN·DELETE 기기·공간·커미셔닝, auth.md §2.5·D9 §2 — G1) · 그룹 게이팅 미사용 · `POST /api/devices/control`(GW→Matter 직접, caller="user") · presence heartbeat/register+`presence_devices`·`state:home:presence`·`presence_updated`(G2) · revoke 라우트 제거 · Update 프록시. **+D23**: guest-access 라우트(M7) · `/api/health/services` 집계(G6) · HSET+PUBLISH `TxPipeline` 원자화·dev 포트 8081(G8) · WS hub 패턴+in-band OTT 핸드셰이크+verify 단일콜(G3·G4·G5) · `ws_active` 신호(refcount·TTL~30s·`ws_active_changed` 발행)+웹 notify 토스트 소비(normal SUBSCRIBE·critical XREAD tail)(N6) · `messenger_routing` 투영 작성(N1) · `household_updated` 발행(S2) · devices/control Matter↓ `UNAVAILABLE`→503(X3). **2026-06-15 완료** — Phase0(파손복구: scope체인·redis-keys 정렬·sys:health/services 횡단·string_val/node_removed)→P1(G1 2계층)·P2(control/X3/M7)·P3(presence)·P4(household/G8/포트)·P5(ws_active/토스트/messenger_routing)·P6(X2 재미러), 커밋 11건. 이연: in-band OTT(G4 보류)·guest PIN 완전시퀀스(sim capacity0)·notify E2E(Agent/Messenger 후속) | ✅ |
| 5 | Agent 도구 표면 | `control_device(targets[])` · `query_sensor_history` · `create_control/notify/direct_rule` 3종 · `list/update/toggle/delete_automation_rule` · `send_notification` · `assign_device`(svc-agent.md 도구 명세 정본). **+D23**: `grant_guest_access` 도구(M7) · **health 폴링 맵에 ext-tools+확장 추가**(health-alive JOIN: `sys:health` 부재 시 도구 제외+`context_contributions` 드롭, X3·X4) · getUserScopes active만 사용(N8) (2026-06-24: 메신저 인바운드는 getUserScopes→resident 하드코딩, S2S 제거). **2026-06-16 완료** — services/agent/core.py·main.py 5-phase. P0(N8: `User.role` 제거로 깨진 `user.role`→`user.scopes` 복구·ChatState `current_user_scopes`·모델 A authz `_action_node`(grant=critical·변경/제어=resident·읽기/ext=무검사·automation 스킵)·X3·X4 health-alive JOIN: liveness deps 동적 확장+`_get_tools` ext JOIN+`build_dynamic_extension_context` 드롭, 커밋 5467f07) → P1(control_device targets[] best-effort·action→cl 라우터(`_ACTION_CL`=apply_optimistic_state 동일출처)·param 정본화 `level`(구 currentLevel 버그수정), ea90641) → P2(query_sensor_history: analyze_sensor 교체·집계내장 kwh 적분/duration_on/bucket·메트릭-집계 호환검증·실외=context_contributions 이전, 5a56653) → P3(create_control/notify/direct_rule 3클래스·trigger_events DSL 등록시점 검증·direct D5 전수검증·source='user'·rules_updated·scheduler 게이팅, 0b61602) → P4(list/update/toggle/delete·부분수정·폐쇄형·rowcount notfound, 0d638bb) → P5(send_notification 리터럴/root trace·assign_device GatewayService·grant_guest_access MatterService PIN, 3d853c8). 검증: 단위 85/85(P0~P5) + OrbStack 단품(agent+redis: 정상부팅·gRPC기동·liveness·health TTL) + **라이브 Chat E2E**(`User.scopes` RPC → user.role 에러 없이 그래프 진입 + gemma4 토큰 스트리밍 실동작). 상세 `.omc/plans/D22-5-agent-tool-surface-execution-plan.md` | ✅ |
| 6 | AutomationEngine 3클래스 실행기 | 단계 1.5 분기(control/notify/direct_control) · notify 렌더(SafeFormatter)·dedup · direct_control 시퀀스·partial_failure · absence 5분 스캔 루프 + DuckDB lookback · event 트리거 평가기(automation-engine.md 정본). **+D23**: notify **severity transport 분기**(critical→`xadd` Stream/normal→`publish`, N5) · device 이벤트 구독·평가(`matter_event`→`evt:` 트리거·`queued_result` 처리·`availability` 격리, M2·M3·M4) · datetime **DELETE-게이트 원자 소비**(S4) · trace 계승(trigger_fired→notify, X5) · **2026-06-15 완료** — Phase0(fix-broken 채널·state로더·health, 커밋 2150b83)→P1(3클래스 분기 골격: process_rule_execution·이력 일원화 rule_name·set-before-await 게이트)→P2(notify N5 transport flat 5필드·dedup·X5 자기루트/계승, redis-keys §141 갱신)→P3a~d(Unified DSL source/entity/comparison·M2 evt: DuckDB source='device'·M4 availability 격리·home presence 갱신-먼저-집계·M3 queued_result 이력보정)→P4a~c(S4 DELETE-RETURNING·direct_control D5검증→Matter Invoke/Write·caller=rule:{id}·partial_failure·결과통지 단일행·absence 5분 lookback 에피소드억제). 검증: 각 단계 경계 단품(temp DB·라이브 redis/DuckDB·proto 역직렬화 라운드트립)·import smoke. **이연(decision B·풀스택 패스)**: 리슨루프 런타임 E2E(agent 부팅+라이브 이벤트 소비)·control LLM E2E(gemma4)·라이브 matter Invoke 귀속. 상세 `.omc/plans/D22-6-execution-plan.md` | ✅ |
| 7 | Scheduler | 부팅 시 GetScheduledRules + `rules_updated` 리로드 · `cron\|datetime\|rrule` 3형. **+D23**: rrule 발화 경로(`Job.Rrule`·TickerLoop 분기, S1) · timezone 정본=`state:home:household.timezone`+`household_updated` 구독(S2) · 반복 catch-up 없음(S3) · **mark-after-success**·occurrence-instant 창(S5) · health heartbeat liveness+graceful teardown·manifest(S6) · **발화당 root trace 생성**→`trigger_fired.trace`(X5) · **2026-06-15 완료** — main.go 재작성(occurrence-instant 창·mark-after-success·atomic.Pointer·tzdata 임베드) + 채널 정본화 Q1(trigger_fired)·Q1-bis(rules_updated) producer+consumer 원자(scheduler+agent), 커밋 `ea7334a`. 검증: cold/household_updated 타임존·datetime 1회 발화·automation 채널 단독 전달·X5 trace | ✅ |
| 8 | 메신저 어댑터 + ext-tools 서버 | **메신저(현재 0%)**: `messenger_routing` 투영 소비·무상태·역색인(N1) · last-active 채널 선택(N3) · **bounded 재시도**(`send_with_retry`, E2 분류, N4) · **critical Stream consumer-group 소비**(XREADGROUP·ack·XAUTOCLAIM·poison-cap·dead-letter→SQLite)+normal pub/sub(N5) · **WS-active 보류·릴레이**(held-list·`ws_active_changed` 구독·만료 재확인, N6) · **per-user DM 전용**(`dc-{author.id}`·DMChannel 가드·Message Content Intent, N7) · 루트 trace 생성(X5). **ext-tools 서버 — 2026-06-15 완료(8a)**: 프레임워크+KakaoLocalAdapter 구현(`services/ext-tools/`). 8a-1 골격(gRPC over UDS·cold start manifest HSET+PUBLISH after-bind·`sys:health` self-heartbeat 5s/TTL15s·graceful teardown DEL+HDEL+service_down) → 8a-2(AdapterRegistry·BaseAdapter·E2 taxonomy 9종·E1 데드라인 예산 전파 per-attempt/GET≤1·POST0·비멱등 delivery_uncertain) → 8a-3(E7 SSRF baseline `_resolve_safe_ips`: 스킴 allowlist·is_global default-deny·IP-pin·redirect 비추종) → 8a-4(KakaoLocalAdapter `search_local_places` §9: Pydantic·category 매핑·dapi.kakao.com GET·documents 매핑·size5 + 세대주소 1회 지오코딩·`household_updated` 재지오코딩 E8). 검증: 단위 20/20(taxonomy·SSRF 차단/공인·kakao 매핑·deadline) + OrbStack 단품(redis+ext-tools: manifest 등록·health TTL 갱신·CallTool unknown_method round-trip·graceful service_down+키 정리 결정론). `docker-compose.yml`에 ext-tools 등재(TCP 50054). **이연**: MCP 어댑터(E8 — 구성 MCP 서버 부재)·async dispatch(E4·job-proxy §10.4 Phase-2)·kakao 라이브 E2E(`KAKAO_REST_API_KEY` 부재). 상세 `.omc/plans/D22-8a-ext-tools-execution-plan.md`. **메신저(8b) — 2026-06-16 완료**: `services/messenger/` 신설(공유 코어 + provider별 서비스 2개 telegram·discord, 사용자 확정). **P0**(dead-letter 쓰기 경로 확정=Agent gRPC `RecordDeadLetter` RPC — 사용자 확정: Messenger 무상태·단일-writer 보존, **XACK는 RPC 성공 후에만**=durable-write-gated ack, Agent 다운 시 PEL 잔류·재청구; db-schema §3.5 동결·agent.proto+servicer·stub 재생성, 커밋 12fceb1) → **P2 코어**(config UDS/TCP·pubsub socket_timeout=None X2 / routing 역색인 무상태 N1·messenger_active N3·quiet hours(세대 tz=`household.timezone` 정본·wraparound·tz 미상 시 오抑制 회피 §6.2) / s2s getUserScopes client-credentials active만 N8 라이브 graceful (2026-06-24: getUserScopes→resident 하드코딩, S2S 제거) / trace X5 루트 correlation=provider:conversation / errors E2 재사용 / lifecycle sys:services pure-consumer 자가등록·sys:health·X2 ReconnectHealer·graceful, aa99a2c) → **P3 인바운드**(역색인 user_id 미스거부·last-active·getUserScopes active·Chat 스트리밍 누적·Agent↓ 정제 X3, 05ff5b5) → **P4 normal**(N3 채널선택 결정론 critical=fan-out/normal=last-active·부재 시 우선순위 tiebreak telegram>discord·N4 bounded 재시도 E2 분류·N6 WS-hold held-list/ws_active_changed flush/만료 재확인, c55b33c) → **P5 critical**(XGROUP/XREADGROUP/XAUTOCLAIM·poison-cap K=5→RecordDeadLetter·ack 게이팅 성공/permanent/수신자부재/poison ack·transient 미-ack PEL 잔류, 43ed4e7) → **P6 provider+배선**(core/runtime 공통 배선·telegram_bot 평문·discord_bot DM 가드 N7·Embed·Message Content Intent·`dc-{author.id}`·Dockerfile·compose 2서비스). 검증: 단위 74/74(core30·inbound11·outbound20·critical13) + dead-letter SQLite INSERT 스모크 + **OrbStack 단품**(redis+messenger-telegram, 토큰 없이 구조 부팅): manifest 등록(sys:services pure-consumer)·health TTL·critical consumer group 생성·**critical 라이브 소비**(미연동 user XADD→no_recipient silent XACK, pending 0)·**X2 재미러**(redis 재시작→manifest 재미러+health 자동복구+NOGROUP self-heal 그룹 재생성+역색인 재구성)·graceful teardown(DEL health+HDEL services 결정론). **이연**: 텔레그램/디스코드 라이브 E2E(봇 토큰·Message Content Intent 부재)·S2S getUserScopes 라이브(aib-auth·자격 부재) (2026-06-24: getUserScopes→resident 하드코딩, S2S 제거 — 이 이연 항목 소멸)·critical XAUTOCLAIM poison-cap→dead-letter 풀 루프(agent 연동 라이브). 상세 `.omc/plans/D22-8b-messenger-execution-plan.md` | ✅ |
| 9 | frontend / debug.html | 설계 정합성 및 보안 아키텍처 연동(scopes 2계층, Keyless + In-band OTT 핸드셰이크) 반영 정렬 완료 ([frontend.md](file:///Users/wempi/Documents/nextomnihome/design/frontend.md) 개정). CLAUDE.md 명시 최하위 우선순위 | ✅ |
| 10 | **횡단 인프라 (X2·X5)** | 전 서비스 공통(proto 1번 후 적용): **Redis client reconnect 핸들러**(소유자=`HSET→PUBLISH` 재미러 / 소비자=`SUBSCRIBE→HGETALL` self-heal, Matter=인메모리 재HSET vs 물리 Active Scan 분리, Gateway=gateway.db 무조건+aib-auth best-effort, X2) · **공유 logger ambient trace 컨텍스트**(Go `context.Context`+slog handler / Python `contextvars`+structlog processor / Node `AsyncLocalStorage`+pino mixin — ingress 확립·매 로그 `trace.{request_id,correlation_id}` 자동 방출, X5) · gateway-code-review L1 context 키 채움. **2026-06-16 완료** — X5(P1 Go: shared-go 커스텀 ambient `traceHandler`(Handle(ctx)→trace 그룹) **기구비 + gateway ingress `ContextWithTrace`(L1 키 채움·요청처리 요약 InfoContext)**; Go 는 goroutine-local 부재로 핸들러별 `InfoContext(ctx,…)` 점진 전환이 필요한 구조라 "매 로그 자동"이 아닌 "메커니즘+ingress" 범위, 914f849 / P2 Node: shared-js AsyncLocalStorage+pino mixin+matter 핸들러 일괄 ALS 래핑(**단위 4/4 검증·matter 부팅 무오류; 라이브 핸들러 trace 방출은 단위검증 범위**), cf51c7f / P3 Python: ext-tools CallTool ingress bind_trace(agent·structlog logger 기구비, ambient 방출 스모크 실증), 2b23591) → X2(전 언어 reconnect 훅·폴링 sentinel 없음·canon 일치 — P6 scheduler: go-redis OnConnect+sentinel, 39dfb9f / P7 matter: ioredis 'ready' skip-first 인메모리 재미러+`node.connectionState` 수정, 1e2f237·44aab91 / agent·ext-tools: redis-py `register_connect_callback`(pubsub `socket_timeout=None`), 47b009e·1aba389; gateway 는 step-4 P6 기완료). agent=소비자 self_heal(SUBSCRIBE→HGETALL), ext-tools=소유자 manifest 재미러(센티넬 멱등)+health heartbeat 자동복구. **오진 정정(사용자 지적)**: 초기엔 "redis-py 가 reconnect 미노출"로 오판해 heartbeat-sentinel(8415492)+문서 일탈을 도입했으나, 실원인은 **redis-py 8.0 기본 `socket_timeout=5`** 가 idle pubsub read 를 5s 타임아웃→내부 재연결 폭주(콜백 5s 루프)시킨 것(결정적 실험: timeout=5→idle 13s 콜백 2회 / None→0회). `socket_timeout=None` 으로 register_connect_callback 이 진짜 재연결에만 발화 → Python 도 Go/Node 와 동형 canon-준수. redis-keys §11.6 에 socket_timeout 캐비엇 명시. 검증: 단위(Go ambient 3·Node ALS 4·Python bind 스모크) + OrbStack 불변식·루프부재 E2E(agent·ext-tools·scheduler·matter 각 redis restart→idle 콜백 0회·재시작 후 1회 발화·소유 키 sys:services·sys:health 재출현·서비스 생존). **이연**: matter per-node cluster_meta/availability 재미러는 sim 노드 부재로 라이브 이연(코드 검증·`connectionState` 소스 대조). 상세 `.omc/plans/D22-10-cross-cutting-x2-x5-execution-plan.md` | ✅ |

### 22.2 진행 원칙

- **선행 조건: D23(서비스별 임무 수행성 점검) — 2026-06-15 전건 완료 ✅** (M·G·S·E·N·X 시리즈). 백로그는 D23 계약 변경을 반영해 갱신됨(위 표 `+D23`·신규 3·10번). 코드 착수 가능.
- 각 단계 종료 시 `design/decoupled-development-strategy.md`의 단품 검증 통과 후 다음 단계로 이동.
- 단계 중 설계 문서와의 모순 발견 시 임의 타협 금지 — 즉시 중단하고 질문(CLAUDE.md 원칙).
- **의존성**: 1(계약 proto)·2(데이터 DB)가 확정되기 전 3~6 시작 금지. **3(Matter)은 4(Gateway)·5(Agent)·6(Engine)의 선행**(RPC·이벤트 생산자). 5·6은 작업 단위가 다르면 병렬 가능. **10(횡단 X2·X5)은 1 이후 전 서비스에 수평 적용**(각 서비스 작업에 reconnect 핸들러·logger trace 포함). 8(메신저·ext-tools)은 신규 서비스라 가장 큰 단위.

---

## D23 — 서비스별 임무 수행성 점검 (Per-Service Capability Audits) ✅

> 출처: 2026-06-13 — D21은 "LLM Agent가 원하는 작업을 실제 수행할 수 있는가" 단일 렌즈의 점검이었고, 다른 서비스는 그 렌즈에 걸린 접촉면만 정정됨(인가 표·라우트·caller 표기·DSL 분류 등). 각 서비스에 동형의 질문 — "이 서비스가 자기 임무를 실제 수행할 수 있는가, 설계에 도구·데이터·흐름 중 빈 축이 없는가" — 을 던지는 전수 점검을 수행한다. 설계 문서만을 기준으로 분석하며(D21과 동일 방법론), 발견된 공백은 D21처럼 하위 주제로 등재 후 하나씩 확정한다. **실행 순서: D23 → D22**(점검이 계약을 바꾸면 코드 정렬이 이중 작업이 됨). 추후 진행("D23 시작해줘" 또는 "D23-N 시작해줘").

### 23.1 점검 대상 (위험도 순)

| # | 대상 | 점검 렌즈 (예시 질문 — 점검 시 전수 도출) | 상태 |
|---|---|---|---|
| 1 | svc-matter | 물리 계층, 실패 비용 최대. 커미셔닝 실패·재시도 흐름, ICD 큐잉(`queued=true`) 이후 결과 전달 경로, 노드 오프라인 감지·재구독 견고성, 16개 클러스터 매핑의 누락 케이스. **2026-06-13 점검 완료 — 주제 8건(M1~M8) 전건 확정·반영(23.1-1)** | ✅ |
| 2 | svc-gateway | 전 트래픽 진입점. WS 연결 생명주기(재연결·세션 만료 중 스트림 처리), 헬스 집계·표면화, 부트스트랩 흐름(D19)과 평시 라우트의 정합, presence 판정 경계(홈 WiFi BSSID 자가보고+TTL — **G2는 2026-06-21 확정(옵션 1)**, `design/presence.md`). **2026-06-13~14 점검 완료 — G1~G8 전부 확정·반영(G2 2026-06-21 종결, 23.2-1)** | ✅ |
| 3 | svc-scheduler | **2026-06-14 점검 완료 — S1~S6 전건 확정·반영(23.3-1)**. rrule 경계 계약(DST·윤일·월말, S1), 타임존 단일정본(S2), 미발화 보상 비대칭(S3), datetime 원자 소비·idempotency(S4), PUBLISH 실패 거동·occurrence-instant 창 모델(S5), minor 묶음+health heartbeat 갭(S6). | ✅ |
| 4 | 메신저 어댑터 | **2026-06-14 점검 완료 — N1~N8 전건 확정·반영(23.4-1)**. 신원 바인딩 self-assert·`messenger_links` 폐기(N1), 페어링 lifecycle(N2), 동적 last-active 채널 선택(N3), 발송 실패 bounded 재시도(N4), critical durable Stream 전달(N5), 옴니채널 fabric·웹 토스트·WS-active(N6), per-user·DM 전용 세션 격리(N7), getUserScopes·critical 경계·transport 정합(N8) (2026-06-24: getUserScopes→resident 하드코딩, S2S 제거) | ✅ |
| 5 | svc-ext-tools | **2026-06-14 점검 완료 — E1~E8 전건 확정·반영(23.5-1)**. 타임아웃 데드라인 전파·비멱등 의미론(E1), 통일 에러 taxonomy·결과 캡(E2), manifest 전체 swap(E3), 비동기 디스패치 일반 원시(E4), 콜백 ingress 원칙·job-proxy 차기(E5), ext-tools sys:health(E6), call_webhook 폐기·SSRF 하드닝(E7), MCP lifecycle·kakao S2 정합(E8). | ✅ |
| 6 | 횡단(cross-cutting) | **2026-06-15 점검 완료 — X1~X5 전건 확정·반영(23.6-1)**(4개 렌즈 병렬 분석). Redis 영속성·critical Stream durability 모순(X1), 캐시 전체 유실 cold-start 재구축 소유권·휘발 상태(X2), 서비스 부분 다운 거동 매트릭스(X3), 확장 health-gating(G6 이월, X4), trace 전파 정본화·비동기 경계(X5) | ✅ |

> frontend는 CLAUDE.md 원칙(최하위 우선순위)에 따라 점검 대상에서 제외.

### 23.1-1 svc-matter 점검 결과 — 주제 등재 (2026-06-13) ✅ M1~M8 전건 확정

> 방법론: D21 동형 — 설계 문서만 기준(svc-matter.md DM1~7 · DESIGN.md Matter Hub 절 · flow-device-event.md · ipc-contracts.md §4 · redis-keys.md §2 · db-schema.md §4), 코드 미참조. 확정은 한 주제씩 진행("M1 시작해줘").

| # | 주제 | 요지 | 상태 |
|---|---|---|---|
| M1 | **DM3 클러스터 ID 표 정오 (8건)** — ⚠️ 문서 간 모순 | svc-matter.md DM3 표가 Matter 표준·db-schema §4.4 sensor_view와 충돌했음(sensor_view 쪽이 표준 정합): Occupancy↔Illuminance 스왑(1024↔1030) · CO2 1067→**1037** · PM2.5 681→**1066** · PM10 682→**1069** · AirQuality 64636→**91** · PowerSource 91→**47** · WindowCovering 259→**258** · **IasZone 1280 제거** → BooleanState(69)·SmokeCoAlarm(92) 대체(21→22개). **2026-06-13 정정 완료** — svc-matter.md DM3 표(ID 정본)·DESIGN.md DM3 반영 | ✅ |
| M2 | Matter 프로토콜 Event 구독 부재 | **2026-06-13 결정 3건 확정·반영 완료** — ① 별도 채널 `event:device:matter_event` + `MatterEventMsg` proto 신설(PUBLISH only, 상태 캐시 미오염) ② 전량 패스스루(DM7 철학 — 하드코딩 목록 금지) + DuckDB 적재(`attribute="evt:{event}"`, `source='device'`) ③ Switch(59) 추가(22→23종). 트리거 DSL `attribute:"evt:{event_name}"` 규약(발생=참, payload 비교 보류). 정본: ipc-contracts §8 · redis-keys §2 · db-schema §3.1·§4.1 · svc-matter DM3·DM4 · automation-engine §3.1 · svc-agent | ✅ |
| M3 | ICD queued 후속 결과 미전달 + 추적 큐 시간 충돌 | **2026-06-13 결정 확정·반영 완료** — ① FIFO 추적 큐 TTL 5초→**20초**(명령 타임아웃 15초+5초 마진 정렬) ② Matter Service **pending 큐** 신설(노드별 {tx, caller, 명령, 만료}, 인메모리, **TTL 5분**, wake 시 순차 전달 + caller FIFO 재주입 → ICD도 user/rule 추적 성립) ③ **실패만 발행** `event:device:queued_result`(`QueuedCommandFailedEvent`, EXPIRED·DELIVERY_FAILED — 성공은 attributeReport 자연 전파) → Agent: rule=이력 보정 행+결과 통지, user=notify(household). 정본: svc-matter DM5.1 · flow-device-event §3.1 · ipc-contracts §8 · redis-keys §2 · db-schema §3.2 · svc-agent. **⛔ ICD 신뢰 제어 미지원 정리(2026-06-18, R26)**: wake 트리거가 matter.js `stateChanged→Connected`인데 matter.js 0.17.3은 check-in(0x50) 양측 미구현 → 실 ICD wake 미감지(LIT-ICD 큐 명령 TTL 만료). check-in 자체 포크 안 함(matter.js 지원 전제) — M3 구조는 유지(upstream 구현 시 무수정 신뢰 동작), 현재 공식 미지원. `isIcdNode`는 matter.js 네이티브 `isIntermittentlyConnected` 플래그로 정렬(탐지 정확 — 구 getDevices() 순회는 root 클러스터 못 보던 버그). 정본 svc-matter DM5.1 경계 박스·risks R26 | ✅ |
| M4 | online 복귀·표현 규약 공백 | **2026-06-13 결정 확정·반영 완료** — svc-matter가 가용상태를 단일 정규화(입력이 svc-matter에만 있음). ① 3-상태 `availability ∈ {online,offline,sleeping}` 산출 — 직접노드=`PairedNode.stateChanged`(NodeStates) / 브리지하위=`(브리지 Connected) AND (cl57 reachable)` + **브리지 offline 캐스케이드** / ICD(cl70 `isIntermittentlyConnected`)=非Connected→sleeping ② Reconnecting debounce는 matter.js 상태기계 재사용(WaitingForDeviceDiscovery에서 전환, ICD 즉시 sleeping) ③ **전용 채널** `event:device:availability`+`AvailabilityChangedEvent`, HSET `availability` 필드(online·sleeping 2-불리언 통합) — cl=0 의사-속성안 폐기 ④ Agent: offline=조작 차단 / sleeping=차단 안 함(DM5.1 큐) ⑤ 방전 ICD는 M3 큐 만료로만 노출(M4+M3 결합). 정본: svc-matter DM2.1 · ipc-contracts §8 · redis-keys §2 · svc-agent · message-flows · DESIGN DM2.1 | ✅ |
| M5 | RemoveNode 정리 책임 + unassigned_new 발행자 | **2026-06-13 결정 확정·반영 완료** — ① **소유자별 분산 정리**(writer-owns): Matter가 자기 키(`attr`·`attr:index` SREM·`unassigned` HDEL) 정리 후 `node_removed` 발행 → Gateway가 구독해 `reg` `node:*` HDEL(소유권 준수, Matter cross-write 금지) + Agent가 HomeContext 제거 ② **DuckDB 이력 보존**(node_id stale 참조 유지 — 통계·lookback 가치, 재커미셔닝 시 새 node_id로 충돌 없음) ③ **unassigned_new 폐기 확정** — svc-gateway가 이미 제거(catalog 중복)했는데 redis-keys·ipc-contracts에 잔존하던 stale 참조 3곳(채널 행·토픽 행·`UnassignedDeviceEvent` 메시지) 제거. 정본: svc-matter DM5.2 · svc-gateway 기기삭제정리 · svc-agent · redis-keys §2·§11.3 · ipc-contracts §8 | ✅ |
| M6 | ScanDeviceState RPC 계약 미반영 | **2026-06-13 결정 확정·반영 완료** — **GetNodeState로 통합**(신규 RPC 미도입, 7개 유지). ① `GetNodeState`를 캐시 조회가 아닌 **능동 read(Read Attribute)+캐시 HSET 갱신**으로 정의 ② `GetNodeStateRequest`에 **선택 `ep`**(미지정=노드 전체, 지정=단건) 추가 ③ **PUBLISH 없음**(caller가 응답으로 자기 상태 동기화 → 불필요 트리거 회피) ④ **sleeping ICD=캐시 last-known 반환**(force-read 블로킹 회피) ⑤ 구 `ScanDeviceState` 폐기 — flow-device-event §4.2·DESIGN §884를 GetNodeState로 교체. 정본: ipc-contracts §4 · svc-matter DM5 · flow-device-event §4.2 | ✅ |
| M7 | DoorLock 임시 출입증 호출 표면 부재 | **2026-06-13 결정 확정·반영 완료** — matter.js 검증으로 Matter 네이티브 지원 확인(YearDayScheduleUser·DisposableUser·ExpiringUser). 결정: ① **만료=시간한정만**(YearDayScheduleUser+SetYearDaySchedule, 락이 윈도우 밖 거부) ② **Matter 고수준 RPC 2개 신설**(`GrantGuestAccess`/`RevokeGuestAccess`, 7→9 — 슬롯 할당+PIN 생성+명령 시퀀스 캡슐화, PIN 평문 미보존) ③ **인가** — M7 시점 L2(owner)로 정했으나 **D23-2 G1에서 critical(`omnihub:critical`)로 승격**(모델 A: 물리 출입 부여=고위험) ④ **표면=Agent 도구 `grant_guest_access` + Gateway `POST .../guest-access` 둘 다** ⑤ **회수=Matter 자체 레지스트리(`state:device:guest_credential`, PIN 제외)+60s sweep**(ClearUser, native가 보안 enforce하므로 sweep는 슬롯 위생). 입장 통지는 M2 LockOperation 재사용(선택). 정본: ipc-contracts §4·§8 · svc-matter DM3·DM5.3 · redis-keys §2 · svc-gateway · svc-agent · features §3.4 | ✅ |
| M8 | minor 묶음 | **2026-06-13 결정 확정·반영 완료** — ① BLE 비활성 커버리지 한계 명문화(IP 도달 기기만 커미셔닝, 신규 Thread/Wi-Fi는 BLE 필요 — svc-matter 환경변수) ② 버전 **0.17.x 라인 정본화** — 정확 패치를 prose에 박지 않고 svc-matter DM1 caret 범위(`^0.17.1`) 단일 선언으로 일원화(타 문서는 "0.17.x 라인"만 참조 → 패치 릴리스 0.17.2 등은 문서 무수정, 해석 버전은 package-lock). DESIGN §690·risks 정정 ③ attribute 표기 통일 — `cl`=숫자·`attribute`=matter.js 이름(DM7 §447 outlier 정정, AttributeChangedEvent·redis-keys·sensor_view 관례) ④ `string_val` 추가(WriteAttributeRequest+AttributeChangedEvent oneof) ⑤ WriteAttributeRequest에 `transaction_id` 추가(write→report 추적, InvokeCommand 대칭). 정본: ipc-contracts §4·§8 · svc-matter DM1·DM7 · DESIGN · risks | ✅ |

### 23.2-1 svc-gateway 점검 결과 — 주제 등재 (2026-06-13) ✅ G1~G8 전부 확정 (G2 2026-06-21 종결 — 옵션 1+BSSID)

> 방법론: D23-1 동형 — 설계 문서만 기준(svc-gateway.md · auth.md · DESIGN.md D9·D19 · ipc-contracts.md · redis-keys.md · db-schema.md), 코드 미참조. 확정은 한 주제씩("G1 시작해줘").

| # | 주제 | 요지 | 상태 |
|---|---|---|---|
| G1 | 부트스트랩(D19) vs 평시 라우트 인가 정합 | **2026-06-13 결정 확정·반영 완료** — ① chicken-and-egg는 **거짓 경보**: D19 흐름 ②(로그인→`omnihub:resident` scope JWT)가 ④(spaces) 전에 부여하므로 성립. §984 "owner 프로필 선택"은 D4 member-profile(개인화)이지 scope 아님. 부트스트랩 재진입 잠금은 aib-auth `/setup/bootstrap`(keyless) 소관. ② 단, 더 깊은 모순 발견 → **인가 모델 A로 재정의**: 거주자 scope가 전 거주자 공통 부여라 구 "L1 그룹/L2 owner" 분리 불성립(L1=L2 붕괴) + L1 판정 3중 진술 → **단일 거주자 계층(`omnihub:resident`) + critical 승격**으로 정합화하고 scope를 `omnihub:owner`→`omnihub:resident`로 개명. ③ A 부작용(L2→거주자 격하로 게스트 PIN 등 무승격) 차단: **게스트 도어 PIN·DELETE 기기/공간·커미셔닝을 `omnihub:critical`(L3)로 승격**, 그 외 거주자(owner), 그룹 게이팅 폐기. 정본: DESIGN D9 §2 · auth.md §2.5 · svc-gateway 라우트표 (D21-12·D22 step3 정합 갱신, WS scope 전파는 G5). **⚠️ 2026-06-22 갱신**: 커미셔닝은 critical→`omnihub:resident`로 하향(느린·재시도 커미셔닝 vs 5분 승급 토큰 만료 — D9 §2 개정 노트). 본 G1 결정 중 커미셔닝 부분만 대체, 나머지 4종(게스트PIN·DELETE 기기/공간·deprovision)은 critical 유지 | ✅ |
| G2 | presence 판정 경계 — Tyk 프록시 뒤 source IP | **✅ 확정 (2026-06-21 — 옵션 1 + BSSID 보정):** 재실 판정 메커니즘 = **옵션 1(앱 자가보고 + TTL)**. 결정은 1 vs 2 단일 축(exit 지연)으로 수렴 — 옵션 1은 신원이 더 깔끔(토큰 vs MAC 귀속 드리프트)·신규 인프라 0·dev 검증 가능, **유일 약점=exit 지연 ~30분**. 옵션 2(서버 스캐너)의 유일한 우위=exit ~180초이나, **seam(`state:home:presence`)이 옵션 1→2를 "생산자만 교체"하는 무비용 후속 업그레이드로 보장**(소비자·신원 레이어·heartbeat 라우트 전부 mechanism-agnostic 재사용; 온프렘 호스트 존재로 `network_mode: host` 스캐너 배포 실재 가능) → **한 방향 문 아님**이므로 가장 단순한 옵션 1로 시작. 옵션 3=옵션 2+지오펜스 away 정밀화는 옵션 2의 진화 종착지로 보류. **자가보고 식별자 = SSID→BSSID(집합) 보정 확정**: SSID는 고유하지 않아(흔한 이름 충돌·로그 AP) 판정 불가 → 접속 AP MAC(BSSID, iOS `NEHotspotNetwork.fetchCurrent`/Android `WifiInfo.getBSSID()`, Location 권한 이미 요구)으로 식별, `presence_devices.home_bssids` 집합 등록·앱 로컬 매칭. ——— *확정 메커니즘:* 앱이 **현재 BSSID ∈ 홈 BSSID 집합인 동안 주기 하트비트**(`/api/presence/heartbeat {present:true}`, 온넷 LAN 도달), **외출=하트비트 침묵 last-seen TTL(기본 30분) 추론**(off-network exit 전송 불요, 1차 메커니즘). 지오펜스(~100m)는 폐기 않고 **iOS 백그라운드 wake 보조로만 강등**(iOS 앱 백그라운드 주기실행 제한→region monitoring OS-특권 wake로 하트비트 촉발; Android는 foreground service/WorkManager로 wake 의존 약함). **백그라운드 인증(Path 2, HA webhook식)**: 등록(`/api/presence/device/register`, 인증) 시 Gateway가 불투명 **기기 presence 토큰** 발급·`presence_devices`(SQLite 해시→user_id) 저장, 하트비트는 **Tyk keyless + `X-Presence-Token`**(`/ws` OTT 선례)로 단기 JWT·refresh 무의존. 신원=토큰 바인딩(BSSID/위치는 신원 미운반). **추정 재실·저위험**(보안 판단 금지)·**exit 전환 지연 가변(메커니즘 의존)**으로 소비자 타이밍 하드코딩 금지. 정본: svc-gateway 재실 §·기기토큰 § · db-schema §2.4 · auth.md §2.4·§2.5 · redis-keys §2 · DESIGN §21.1-7·keyless. **분석·근거·옵션 레이어 = `design/presence.md`**(HA device_tracker 참조모델·exit 분석·옵션 1/2/3 트레이드오프·스캐너 사이드카 윤곽 §7 — 결정 근거 보존). | ✅ |
| G3 | WS 동시 쓰기 안전성 + 스트림 취소 | **2026-06-13 결정 확정·반영 완료** — 갭 실재(토큰 릴레이 + commissioning_result·node_removed 브로드캐스트가 한 연결에 동시 Write → Gorilla 단일 writer 위반). **연결당 hub 패턴**: ① 단일 writer goroutine + 버퍼 `send` 채널(모든 출력·브로드캐스트 enqueue, writer만 `WriteMessage`) ② read pump goroutine(close/ping 처리, 종료 시 연결 ctx 취소+`send` 닫음) ③ **Chat ctx=연결 ctx 파생** → WS 종료 시 Agent Chat 스트림·LLM 추론 중단(orphan 차단), 같은 연결 신규 메시지는 직전 턴 취소(활성 턴 1개) ④ 느린 클라=연결 종료(producer 비블로킹) ⑤ 재개 없음(드롭 시 재질의). 정본: svc-gateway WS §(연결 동시성·생명주기) | ✅ |
| G4 | WS 장수명 세션 재인증 부재 | **2026-06-13 결정 확정·반영 완료(G5와 통합)** — **연결 keyless + in-band OTT 핸드셰이크/재인증**: 연결 후 `{type:"auth", token:<OTT>}` 메시지로 인증(URL 노출 제거), **~15분 창 in-band 재OTT**로 신선도 유지(연결 유지·끊김 없음). 세션 무효(로그아웃/만료) 시 새 OTT 발급 실패 → 재인증 누락 → 창 만료 시 close(staleness 15분 상한, aib-auth 세션상태로 자연 강제). 미인증 데드라인 5초 + 미인증 동시연결 상한(DoS 방어). 정본: auth.md §2.1 · svc-gateway WS § · DESIGN keyless | ✅ |
| G5 | role→scopes stale + WS 경로 scope 전파 | **2026-06-13 확정 → 2026-06-14 aib-auth verify 능력 반영 단순화** — OTT verify의 `roles[]`는 무시(인가=scope). **verify가 `user.name`+`user_scopes[]`를 직접 반환** → WS 핸드셰이크/재인증이 verify **단일콜**로 name+scope 바인딩(별도 `getUserScopes` 불요 — 당초 백로그 최적화가 현행 스펙에서 실현). → 세션 바인딩 → `ChatRequest.user{id,name,scopes}`로 Agent 도구 인가. critical은 elevatable이라 active(user_scopes) 미포함 → 승격 후 재인증 시 반영. (메신저는 2026-06-24 getUserScopes→resident 하드코딩으로 변경 — messenger-s2s 시드 비대상·critical 구조적 제외. integration-messengers §2.5.) 정본: auth.md §2.1·§2.5 · svc-gateway WS § | ✅ |
| G6 | health 집계 출처·표면화 깊이(게이트웨이-로컬) | **2026-06-14 결정 확정·반영 완료** — 용도 규명: `/api/health/services`는 **사람 표시용**(거주자 상태판) 단일 용도, **기계 게이팅 소비자 없음**(Agent는 `sys:health`를 직접 인메모리 폴링해 도구 게이팅 — §8.3, HTTP API 경유 아님). ⓐ **열거 출처 확정**: 고정 코어목록(agent·matter·scheduler) ∪ `HKEYS sys:services`(집합 dedup) — gateway·agent는 `sys:services` 미등록이라 코어목록 보강 필수, 각 `sys:health:{name}` pipelined `EXISTS`, Gateway self=`up`. ⓑ **이진맵 + `overall` 롤업**(코어↓=`down`/확장만↓=`degraded`/전부=`healthy`); per-service degraded는 신호원(heartbeat 이진)·소비자 모두 없어 불채택. **확장 health-gating 갭(확장 도구·HomeContext `context_contributions`를 health로 게이팅 — 현재 Agent는 코어만)은 D23-6 이월**(extension-lifecycle §228). 정본: ipc-contracts §8.3 · svc-gateway 서비스 상태 § | ✅ |
| G7 | 스키마 관리 정책 정합 | **2026-06-14 결정 확정·반영 완료** — "정책 충돌"이 아니라 **권위 위계 + 경계 미명세**로 규명: R14(✅)가 steady-state 정본(Gateway/Agent 둘 다 `schema_migrations`), §1118의 "DROP&CREATE"는 "문서=목표·코드=현재" 하위의 **코드 현황+dev 편의**라 정책을 덮지 못함. **두 축 분리로 정합화** — ① **durable→마이그레이션 보존**(Gateway SQLite 전체 + Agent `automation_rules` 유저작성 규칙) / **휘발·파생→재생성**(`checkpoints` R22 Auto-Truncate · DuckDB 7일 롤링·파생 뷰; DuckDB 마이그레이션 머신 부재는 정상) ② **dev/prod 위상**: 릴리스前 dev·D22는 DROP&CREATE 허용(prod 데이터 0) → 결과 스키마가 **마이그레이션 v1 baseline**으로 동결, 이후 durable 테이블은 순번 마이그레이션. "Greenfield=하위호환 미고려"는 dev 단계 한정(배포 세대 데이터 파기 아님). 정본: R14(경계·위상) · db-schema §3.5 · DESIGN §1118 재프레이밍 | ✅ |
| G8 | minor 묶음 | **2026-06-14 결정 확정·반영 완료** — ① OTT URL 쿼리 노출은 **G4로 이미 해소**(keyless+in-band, URL 비노출). ② 브로드캐스트 스코핑: **단일 세대**라 홈 전역 이벤트(`commissioning_result`·`node_removed`)는 전 WS 연결 push가 정본(멀티테넌시·per-user 격리 비해당, 전 연결=동일 홈 거주자) — 근거 명문화. ③ 2-phase: **HSET+PUBLISH를 Redis MULTI/EXEC(`TxPipeline`)로 원자화** → 부분적용 제거 + 기존 "Redis 실패→DB 롤백"이 DB↔Redis 완전 정합 보장. ④ **Gateway 비컨테이너/dev 기본 포트 8081**(Tyk 8080 분리; 컨테이너는 namespace 격리라 8080 무방). 정본: svc-gateway 커미셔닝/삭제 §·§198·에러표·아키텍처도 · DESIGN §533 | ✅ |

### 23.3-1 svc-scheduler 점검 결과 — 주제 등재 (2026-06-14) ✅ S1~S6 전건 확정

> 방법론: D23-1·2 동형 — 설계 문서만 기준(svc-scheduler.md · flow-scheduling.md · DESIGN.md D15·D6 · ipc-contracts.md §5·§8 · redis-keys.md · risks R15), 코드 미참조. 확정은 한 주제씩("S1 시작해줘").

| # | 주제 | 요지 | 상태 |
|---|---|---|---|
| S1 | rrule 타이머 루프 미구현 + 반복 트리거 경계 공백 | **2026-06-14 결정 확정·반영 완료** — ① rrule 발화 경로 추가(순수 갭): `Job.Rrule` 필드 · `TickerLoop` rrule 분기(`rrule-go .After(now-1min,true)`, cron 동형) · §6.1 cold start 반복 트리거에 rrule 포함. ② **발화 경계 계약(§8.1 신설)**: DST **spring-forward 존재하지 않는 시각 → skip(전 타입 통일, roll-forward 금지)** · DST fall-back 중복 시각 → **at-most-once**(dedup은 occurrence-instant 키, 벽시계 문자열 firedCache는 DST 미보장·재시작 지속성은 S4) · 윤일 2/29·월말 31 → 리터럴("말일"은 rrule `BYMONTHDAY=-1`). 구현 권고: 발화 판정을 `(직전 틱, now]` 인스턴트 창으로 통일(무상태). 스코프: 타임존 정본=S2, 재시작 idempotency=S4. proto 주석 rrule 누락=S6. 정본: svc-scheduler §4·§6.1·§8·§8.1 | ✅ |
| S2 | 타임존 정본 3중 모순 | **2026-06-14 결정 확정·반영 완료** — "모순"이 아니라 **D2(§946)가 이미 권위 결정**(config.yaml 분산=정합성 위반→Gateway 단일 소유)했고 svc-scheduler §7/§8이 stale였음. **정본 = `state:home:household.timezone`**(Gateway 소유, 온보딩 ③ `PUT /api/household` 설정, Redis 미러) — `config.yaml`·`TZ` env 폐기, fallback `Asia/Seoul`(온보딩 전·miss). **변경 전파(A)**: `event:home:household_updated` 채널 신설 — Gateway가 household 변경 시 발행, scheduler 구독→Location 재초기화(무중단)·weather 주소 재도출(§952 약속 실현). 발견: kma config.yaml에 stale `scheduler.timezone` 블록 잔존 → 제거. 정본: svc-scheduler §2·§7·§8·§10 · redis-keys §67 · svc-gateway 캐시관리 § · DESIGN D2 §952·§1002 · svc-kma config | ✅ |
| S3 | cron/rrule 미발화 보상 정책 미확정 | **2026-06-14 결정 확정·반영 완료** — **반복(cron·rrule)=catch-up 없음**(놓친 회차 영구 스킵, 다음 회차 재개): 근거 ① 자가치유 ② 늦은-발화 부작용+중복발화 회피(인메모리 `firedCache` 크래시 유실 → 영속 발화상태 없이는 catch-up 불가, 무상태 §6.2 훼손). **1회성(datetime)=grace_period 유지**(다음 회차 없어 영구손실, 발화후 제거로 중복 차단). 비대칭은 의도된 정본 — "전 타입 grace 통일" 불채택. (idempotency 일반론은 S4.) 정본: svc-scheduler §9 | ✅ |
| S4 | datetime "1회 발화 후 제거" 주체·시점 + 재시작 중복발화 idempotency | **2026-06-14 결정 확정·반영 완료** — **(가) Agent 원자 DELETE-게이트 / at-most-once**: 삭제 주체=Agent(DB 소유, Scheduler 무상태). datetime trigger_fired 시 `DELETE ... RETURNING`으로 원자 소비 — 1행=실행, 0행=이미 소비(중복 흡수). 이 DELETE가 영속 idempotency 토큰(firedCache는 intra-process best-effort로 강등). consume→execute 순서(중복 물리작동 회피, 크래시 손실은 R15 수용). **실행 결과 무관 기록**(success/partial_failure/error 전부 1행). **발견·해소: `execution_history.rule_id` FK가 DELETE를 차단/CASCADE 소실 → FK 제거**(감사 로그는 규칙보다 장수) + **`rule_name` 스냅샷 추가**(소비·삭제된 규칙 가독). 무시(0행·Graceful Ignore)는 행위 없어 미기록. cron/rrule은 소비 없음(S3). 정본: db-schema §3.2 · svc-scheduler §4 · flow-scheduling §4 · automation-engine `handle_scheduler_event` | ✅ |
| S5 | trigger_fired PUBLISH 실패 거동 미명세 | **2026-06-14 결정 확정·반영 완료 (B안)** — **근본 원인=마킹·발행 디커플링**: §8이 `firedCache`를 먼저 찍고 PUBLISH는 미문서 `triggerChan` 소비자에서 일어나 "마킹됐으나 미발행→그 분 영구 유실" 버그. **해소 ① mark-after-success**: PUBLISH를 인라인화(triggerChan 제거)하고 `err==nil`일 때만 마킹 → 실패 시 다음 10초 틱이 같은 창에서 무료 재시도(≈6회/분). **② 재시도 안전 근거=하위단 at-most-once**(datetime DELETE-게이트 S4·control Cooldown·notify dedup·direct_control best-effort) → firedCache는 best-effort로 강등. **③ R15 위반 해소(B)**: datetime 발화 판정을 exact-minute→**창 `[at, at+grace]`**로 확대 → Scheduler 살아있어도 grace 내내 재시도(R15를 생애주기 무관 보장, cold start grace 소급은 이 창의 특수예). cron/rrule 창은 `(lastScan, now]` 불변(S3 no-catch-up·late-fire 몰림 방지). firedCache 키=occurrence-instant(UTC)로 §8.1 권고 정본화(DST fall-back 양분 구분). 정본: svc-scheduler §8·§8.1·§6.1·§9 · flow-scheduling §4 | ✅ |
| S6 | minor 묶음 | **2026-06-14 결정 확정·반영 완료** — **① health heartbeat 문서 갭 발견·해소**: redis-keys §229·§233은 전 서비스에 `sys:health` self-heartbeat(5s/TTL15s/graceful DEL)를 요구하나 svc-scheduler엔 0건 → §10에 Liveness 라이프사이클(코어=직접 heartbeat·종료 시 DEL+HDEL+service_down) 반영(코드는 D22). manifest는 계약 확정·코드 D22. **② proto 주석 rrule 정렬**: `events.proto:67`+`ipc-contracts §540` 주석을 `"cron"|"datetime"|"rrule"`로 수정, svc-scheduler §75 헷지 제거. **③ 틱 분-누락 신뢰성=S5가 해소**: occurrence-instant 창 매칭이라 틱이 목표 분에 착지 불요(구 exact-minute 취약점 제거), 다중 회차 겹침은 fire-once(S3) — §8 도입부 cross-ref만 추가. **별도 발견·해소: `events.proto:64`+`events.pb.go:515` 채널 주석이 stale `event:scheduler:trigger_fired` → 정본 `event:automation:trigger_fired`로 정정**(redis-keys §104 정본; .pb.go의 triggered_by 주석도 rrule 정렬). 정본: svc-scheduler §8·§10·§75 · ipc-contracts §540 · events.proto · events.pb.go | ✅ |

### 23.4-1 메신저 어댑터 점검 결과 — 주제 등재 (2026-06-14) ✅ N1~N8 전건 확정

> 방법론: 동형 — 설계 문서 기준(integration-messengers.md · auth.md §2 OTT · automation-engine §4 notify · ipc-contracts §8.2 · redis-keys §6 · member-profiles). 메신저 서비스는 전체 미구현(계획 단계). 확정은 한 주제씩("N1 시작해").

| ID | 주제 | 핵심 갭/모순 (분석) | 상태 |
|---|---|---|---|
| N1 | 페어링 OTT scope 정합 (D23-2 이월) | **2026-06-14 결정 확정·반영 완료 (재구성)** — scope 교체가 아니라 **OTT 페어링 자체 폐기 + 신원 바인딩을 aib-auth 프로필로 이전**. 근거: aib-auth `GET /internal/users/search?profileKey=...`(역방향 조회) + `state:home:profiles`(이미 aib-auth 미러) 존재. **① 바인딩 정본 = `profileData.accounts`(provider 맵 {telegram,discord,...}), 웹 self-assert**(OTT·scope 갭 소멸). **② `messenger_links` SQLite 폐기 → Messenger 무상태**. **③ Gateway가 민감정보 제외 투영 `state:home:messenger_routing`(accounts+quiet) 작성**(건강 등 §308 격리=최소권한). **④ 채널 선택=Messenger 동적 last-active**(`state:home:messenger_active`): normal=최근 대화채널/critical=전채널 → **N3 내장 해결**. ⑤ Discord=Telegram 동형(DM 기준). 유일성 (provider,external_id)→user_id 1:1. 정본: integration-messengers §2·§3·§5 · auth §2.2·§2.3·§2.4 · redis-keys §6(2키 신설) · db-schema §5(폐기) · automation-engine/extension-contract/extension-lifecycle(2단 경계 정합) | ✅ |
| N2 | 페어링 lifecycle | **2026-06-14 N1에서 해결·반영** — 바인딩이 프로필 필드(`profileData.accounts`)라: 재페어링=프로필 편집(Gateway 유일성 검사), unpair=계정 제거, **member 삭제 시 프로필째 사라져 자동 정리**(별도 cleanup 불요). 정본: integration-messengers §2.3 · auth §2.3 · db-schema §5 | ✅ |
| N3 | notify 채널 선택 (normal 다중 링크 중복) | **2026-06-14 N1에서 해결·반영** — Messenger **동적 last-active**(`state:home:messenger_active`): normal=최근 대화채널에만(중복 제거)/critical=연동 전채널. 각 provider 서비스가 `critical이거나 자기==last-active`일 때만 발송. 정적 preferred 불요, Agent 무관. 정본: integration-messengers §2.2·§3.3·§4.3 · redis-keys §6 | ✅ |
| N4 | 발송 실패 폴백·재시도 | **2026-06-14 결정 확정·반영 완료** — **폴백은 신규 메커니즘 없음**(per-provider 독립 서비스라 in-service cross-channel 전환 불가): critical=N3 fan-out(전 채널 독립 발송)이 곧 이중화 / normal=last-active만, 재시도 소진 시 **best-effort 손실 수용**. **재시도=provider-local bounded + E2 taxonomy 재사용**(transient=rate_limited·upstream_*·unavailable·네트워크/timeout 지수백오프 / permanent=auth_failed·봇차단·삭제계정 중단; 권고 3회·0.5→1→2s, 정확값 D22). **재시도 소진 후 무손실 보장=N5 이연**(substrate 결정 전 escalation 로직 미작성). **emergency_contacts escalation=범위 밖**(거주자 아닌 외부 contact·전달 모달리티 SMS/전화 부재 → 미래 항목). permanent 실패=stale-binding 신호(로그 표면화, N8 정렬). 정본: integration-messengers §2.6·§3.3·§4.3 | ✅ |
| N5 | critical 알림 전달 내구성 | **2026-06-14 결정 확정·반영 완료 (B안)** — **severity가 transport를 가름**: **critical → durable Redis Stream `stream:notify:dispatch`**(at-least-once) / **normal → ephemeral pub/sub 유지**(best-effort — N4 손실 수용·§6.2 now-or-never; 고빈도 normal에 durability 불요). **consumer-group fan-out**: Agent가 provider 모른 채 단일 Stream `XADD` 1회, 각 provider가 자기 group(telegram·discord·향후 web) 자가등록 → 모든 group 독립 수신(2단 경계 보존, list-per-provider는 위반이라 Stream 유일정합). **ack**: 성공·N4 permanent(봇차단→ack+stale로그)·수신자부재·poison-cap에서 `XACK`. **재전달=XAUTOCLAIM sweep**(재시작 시 PEL 재청구 → 다운 중 적재된 critical 무손실 복구). **poison/delivery-count cap K**: K회 초과 시 dead-letter(`XACK`+DB sink 기록, X1) — N4 이연 "재시도 소진 후 종착", 무한 XAUTOCLAIM 차단. **내구성 경계=retention**(`MAXLEN~1000` 인라인 trim, Agent 소유, 무한 아님). 중복 허용(at-least-once, critical은 중복≫누락). **N6 전방**: web=동 Stream 추가 group, normal pub/sub 유지라 §6.2 hold는 best-effort. **내구성 범위 한정(D23-6 X1)**: 제어망 Redis 비영속이라 무손실은 "Redis 생존+소비자 재시작"까지 — Redis 유실=카타스트로피(파이프라인 다운, 진행 중 비상은 Active Scan 재발화); dead-letter 정본=Agent SQLite(Redis "audit Stream" 비의존). 정본: redis-keys §6·§11.3 · integration-messengers §2.2·§2.7·§3.3·§4.3 · automation-engine notify 분기 · ipc-contracts §8.2·NotificationEvent | ✅ |
| N6 | 옴니채널 라우팅 fabric (§6.2 깨짐) | **2026-06-14 결정 확정·반영 완료** — §6.2를 **신호기반 소유분리 fabric**으로 정합화(가용성 근거: Gateway-중앙라우터면 사용자 외출 시 Gateway 다운=normal 미도달 → Messenger 직접소비로 Gateway 독립생존). **① 웹 소비자(Gateway 신설)**: normal=`event:notify:dispatch` SUBSCRIBE / critical=`stream:notify:dispatch` **groupless `XREAD` tail($)**(best-effort live toaster) → 활성 WS에 토스트 `{type:notify,…}` push. **웹 critical=live-only·replay 없음**(이력 UI는 범위 밖). **② WS-active 신호(Gateway 소유)**: `state:home:ws_active:{user_id}` 개별키+**짧은 TTL ~30s**(refcount, 키존재⟺대시보드응시; liveness-tied라 TTL 정합·크래시 자동치유) + `event:home:ws_active_changed` 전환발행. **물리 재실 presence(G2 — 홈 BSSID+TTL)와 별개 — §6.2 "재실"=WS-active로 용어 정정**. **③ home-hold 집행(Messenger 보류/Gateway 토스트)**: normal·last-active provider가 `ws_active` EXISTS면 5분 보류(held-list), `ws_active_changed=inactive` 시 flush, **만료=재확인(blind-drop 금지·크래시 견고)**, 크래시 중 유실=best-effort. critical=보류 우회 즉시(N5 durable). 정본: svc-gateway WS-active § · integration-messengers §2.2·§6.2 · redis-keys §2·§11.3 · ipc-contracts §8.2 · message-flows | ✅ |
| N7 | Discord session_id 채널 공유 | **2026-06-14 결정 확정·반영 완료** — **양 provider를 per-user·사적 DM 전용으로 통일**: ① discord session_id `dc-{channel.id}`→**`dc-{author.id}`**(telegram `tg-{user}`와 동형, 메모리 누수 해소) ② **DM/개인대화 전용** — 길드(discord)·그룹(telegram) 채널 메시지는 "DM으로 말씀해 주세요" 1회 안내 후 무시(공유 채널 회신=presence/health/device 누수, session 격리 무관). **Discord API 제약 반영**: 봇 DM은 봇·사용자 공통 길드 1개 필요(없으면 `Forbidden`) → 온보딩 전제 **세대 비공개 서버+봇 초대+구성원 가입**(길드=DM 배관, 대화는 DM) + Message Content Intent(privileged) 필요. 텔레그램은 전제 없음(`/start`). `§5.4` 세션격리 주장이 참이 됨. 정본: integration-messengers §2.4·§4.1·§4.2·§3.2·§5.4 | ✅ |
| N8 | minor 묶음 | **2026-06-14 결정 확정·반영 완료** — ① **getUserScopes per-message 유지가 정답**(메신저=Tyk·OTT verify 미경유라 G5 단일콜 최적화 비적용, scope 실시간 변동 → 매 요청 조회) **(2026-06-24: getUserScopes→resident 하드코딩으로 번복, S2S 제거 — messenger-s2s 시드 비대상·critical 구조적 제외·단일 세대 균일 거주자. integration-messengers §2.5)**. endpoint `/internal/users/{id}/scopes` 정합 확인. **§2.5 정정**: 구 "X-User-Scopes 신뢰"는 오류(Tyk 미경유) → getUserScopes로 정정. ② **active scope만 전달**(`{active,elevatable}` 중 active를 `ChatRequest.user.scopes`로 — 코드 `.active`). ③ **`omnihub:critical` 메신저 발동 불가 = 의도된 보안 경계**(critical=elevatable·active 미포함, 승격은 웹 전용; auth §110). ④ **Messenger=순수 transport**(본문은 Agent LLM/automation 템플릿이 작성, Messenger는 포맷 wrapping만; 토큰은 누적 후 일괄 발송 — 양 provider 스트리밍 미사용). ⑤ **(N5 발견) stale `messenger_links` 정정**: DESIGN §571·§855·§565-567(OTT 페어링) 3곳이 N1 폐기분을 정본으로 서술 → `messenger_routing` 투영·self-assert·notify transport 분기로 정정. 정본: integration-messengers §1·§2.5 · DESIGN §565-567·§571·§855. **잔여 플래그(N8 범위 밖) — 해소(2026-06-19)**: DESIGN §563-565의 WS 핸드셰이크 `verifyUser`·"Python S2S SDK/shared-py" 서술(G5 이전 stale)을 **in-band OTT `VerifyOneTimeToken` 단일콜 + Go `shared-go/auth_s2s`**로 정정 완료. | ✅ |

### 23.5-1 svc-ext-tools 점검 결과 — 주제 등재 (2026-06-14) ✅ E1~E8 전건 확정

> 방법론: 동형 — 설계 문서 기준(svc-ext-tools.md · extension-contract.md · ipc-contracts §7·§8.3 · ext-tools.proto · DESIGN D13 job-proxy)+ 구현 스텁(`core.py make_ext_tool`, ext-tools 서버는 미구현) 교차. D13(job-proxy)·D20(생명주기)은 기점검 — E4·E5는 재설계가 아니라 **이미 확정된 D13을 svc-ext-tools.md/redis-keys.md에 정합 반영**. 확정은 한 주제씩("E1 시작해").
> **선결 확인:** ext-tools는 **코어 백엔드**(extension-contract §9·§24 — 직접 HSET 정당, 확장-relay 모델과 무관). § 참조는 svc-ext-tools.md 기준.

| ID | 주제 | 핵심 갭/모순 (분석) | 상태 |
|---|---|---|---|
| E1 | CallTool 타임아웃 예산·재시도·비멱등 의미론 | **2026-06-14 결정 확정·반영 완료 (A)** — **예산 비중첩 모순**(gRPC 10s vs HTTP 8s×재시도=16s) 해소: **데드라인 전파** — gRPC 데드라인이 단일 master 예산, 서버가 `time_remaining()`에서 per-attempt 타임아웃·재시도 가부를 잔여 예산−margin(1s)에서 도출, 재시도는 `잔여 ≥ 다음 시도`일 때만. 고정 8s는 *선호값*으로 강등(잔여로 clamp). **비멱등 timeout 의미론**: POST/webhook 서버 재시도 0회 유지(더블파이어 차단) + 데드라인 시 httpx best-effort 취소 + timeout을 "실패"가 아닌 **"전송 불확실(at-most-once 시도·전달 미보장)"**로 구분 표면화 → **LLM 자동 재호출 방지**(멱등 GET timeout은 안전 재시도 대상이라 구분). 에러 토큰 형식은 E2. 정본: svc-ext-tools §7·§9.6 | ✅ |
| E2 | CallTool 에러·검증 피드백 계약 | **2026-06-14 결정 확정·반영 완료 (A)** — **통일 에러 계약**: 모든 실패를 단일 ToolMessage `{ok:false, error_code, message, retriable}`로. 와이어는 `error`=닫힌 taxonomy 코드 + `result.detail`(선택)만 운반, **`retriable`은 Agent가 코드→가부 닫힌 표에서 도출**(proto 무변경, 렌더링 D22). taxonomy 9종(invalid_args·timeout·delivery_uncertain·rate_limited·auth_failed·blocked_url·unknown_method·upstream_*·unavailable), 각 retriable 지정(E1 delivery_uncertain=X). **검증 2층(A)**: 클라 ArgsModel=값싼 타입/필수 선검사, 서버 Pydantic=권위 → 실패는 `invalid_args`+`detail`로 통일, LLM 1왕복 자가수정. input_schema는 거친 타입 유지(제약 피드백 주도, 스키마 강화 B 불채택). **결과 크기 하드 캡 4000자**(truncate 마커; 어댑터 자체 제한 1차). §7 토큰 정렬(rate_limited·invalid_args). 정본: svc-ext-tools §5.1·§5.2·§7 · ipc-contracts §7 · ext-tools.proto | ✅ |
| E3 | manifest 부분 갱신 시 도구 재등록 = additive-only | **2026-06-14 결정 확정·반영 완료** — `handle_manifest`(§5.1)가 additive(추가만)라 부분 갱신 시 빠진 tool/구독/캐시가 stale 잔존. **해소: manifest 수신 = 그 서비스 capability 전체 swap**(scheduler `rules_updated` §6.2와 동일 철학) — 기존 tools `unregister_ext_tools` + 구독 `unsubscribe_service` + `cached_states` 초기화 후 manifest 기준 재구성. add/remove/change 균일·멱등, delta 불요(단일 세대). **swap 범위 = tools + events 구독 + cached_states 전부**(동일 additive 버그 공유). 정본: extension-contract §5.1 · svc-ext-tools §3 | ✅ |
| E4 | D13 비동기 job-proxy 모델 svc-ext-tools 미반영 | **2026-06-14 결정 확정·반영 완료 (A)** — D13(✅, "즉시 job_id+접수응답")을 svc-ext-tools.md에 반영(§10 신설). **디스패치 모드 = manifest `tools[].dispatch`(`sync` 기본\|`async`)** — Agent가 async를 보고 fire-and-notify 처리, 도구설명에 "완료 시 알림" 노출(LLM이 "시작됨" 안내). **CallTool 비동기 반환**: 롱러닝은 데드라인 내 즉시 `{ok:true, result:{job_id, status:"accepted"}}`(CallToolResponse 재사용, 별도 RPC 없음) — spec JSON 작성+aib-jobproxy 비차단 기동. **결과는 ToolMessage 아닌 이벤트**(`tools:progress`→Gateway WS, `tools:job_completed`→Messenger) — LLM 호출은 accepted에서 종료. **일반 원시로 확정**: 비동기 디스패치는 job-proxy 비종속 — manifest `tools[].dispatch`라 도구 노출 서비스/확장 누구나 사용(느린 API·롱러닝 MCP·미래 확장). **job-proxy는 한 드라이버 사례로 강등, 운영 차기 예정**(D13 Phase-2 마커). 정본: svc-ext-tools §10(일반)·§10.4(job-proxy 차기) · extension-contract §3.1 `tools[].dispatch` · DESIGN D13 | ✅ |
| E5 | job 콜백 ingress 소유·포트 모순 + tools: 채널 미등재 | **2026-06-14 결정 확정·반영 완료 (원칙 확정·구체 이연)** — 콜백·`tools:` 채널은 **job-proxy 전용**이고 job-proxy 운영이 **차기 예정**(E4 재구성)이므로 구체 해소를 차기로 이연. **원칙만 명문화**: 콜백 수신 주체=**ext-tools**(격리 잡→Redis 소유 코어의 좁은 신뢰 경계, relay 잡 버전)·**내부 전용**(Tyk:8080 아님 — D13 §759 `:8080`은 stale). **구체 ingress 주소(loopback TCP vs UDS)와 `tools:progress`·`tools:job_completed`의 redis-keys 등재는 차기(Phase-2)** — 현재 redis-keys 미등재 유지. 정본: svc-ext-tools §10.4 · DESIGN D13(Phase-2 마커) | ✅ |
| E6 | ext-tools liveness/sys:health 갭 (S6① 평행) | **2026-06-14 결정 확정·반영 완료 (A)** — ext-tools는 코어 백엔드(Redis 직접)이므로 **`sys:health:ext-tools` self-heartbeat**(5s/TTL15s/graceful DEL) — scheduler(S6①)와 동형. §8.3 코어 writer 목록·대상에 ext-tools 추가, svc-ext-tools §8에 heartbeat 단계+graceful teardown(DEL+HDEL+service_down) 반영(코드 미구현=서버 자체 미구현). **롤업 criticality 명문화**: "코어 누락=down"의 코어=**필수 3종**(agent·matter·scheduler); ext-tools는 아키텍처상 코어지만 보조 기능이라 누락 시 **`degraded`**(홈 제어 코어 루프 생존) — ipc-contracts §8.3·svc-gateway §94 동시 정정. **§7 모순 해소**: "단발 gRPC 타임아웃→전체 도구 해제"는 폐기 → 개별 호출 실패는 그 호출만 ToolMessage 에러, 서비스 사망 판정은 `service:down`/`sys:health` TTL 부재로만(transient≠사망). 부수: §8 cold start 순서를 §417(바인딩 완료 후 등록)로 정렬. 정본: svc-ext-tools §7·§8 · ipc-contracts §8.3 · svc-gateway §94 | ✅ |
| E7 | call_webhook SSRF (LLM 공급 URL — 최고위험면) | **2026-06-14 결정 확정·반영 완료** — **근본 해소: generic `call_webhook`(임의-URL POST) 폐기.** 호출자가 LLM(인젝션 영향권)인데 목적지 없는 범용 POST가 최고위험 SSRF/exfil 표면 → 외부 연동은 **목적별 전용 어댑터**(고정/구성 엔드포인트·타입 검증·서명·자격증명, kakao §9 레퍼런스)로만. LLM은 url 자유지정 불가 → A/B(allowlist vs 임의) 논쟁 소멸. **SSRF 하드닝 baseline**(호스트 성분 받는 잔여 어댑터용): ①스킴 allowlist(http/https) ②`is_global` default-deny(denylist 폐기 — 169.254 메타데이터·100.64·IPv4-mapped 등 자동 차단) ③해석 IP pin(rebinding TOCTOU 차단) ④리다이렉트 비추종. 정본: svc-ext-tools §4·§7 · extension-contract §4 · ext-tools.proto·ipc-contracts §7(예시 메서드명 정렬) | ✅ |
| E8 | minor 묶음 | **2026-06-14 결정 확정·반영 완료** — **① kakao §9.7 S2 채널 정합**: "household 변경 이벤트" 모호 표기 → `event:home:household_updated`(S2 정본) 구독으로 명시(§952 weather 주소 재도출의 소비자). **② MCP 어댑터 lifecycle**(기존 메커니즘 합성): tool 목록 변경/크래시/복구 → ext-tools manifest 재발행 → Agent E3 전체 swap reconcile; 크래시 시 드롭+bounded 재연결; **MCP 장애는 ext-tools `sys:health` 무관**(E6 — adapter 가용성 ≠ liveness). 부수: `unknown method`→`unknown_method`(E2 taxonomy 정렬). 정본: svc-ext-tools §4·§9.7 | ✅ |

### 23.6-1 횡단(cross-cutting) 점검 결과 — 주제 등재 (2026-06-14) ✅ X1~X5 전건 확정

> 방법론: D23 동형 — 설계 문서만 기준(전 서비스 .md · ipc-contracts §8.3 · redis-keys §11 · risks · extension-lifecycle · CLAUDE.md 로깅 규격), 코드 미참조. **"코드 미구현"은 D22 영역이라 갭으로 세지 않고, 설계 자체의 침묵·모순만 추렸다.** 4개 렌즈(부분 다운·Redis 유실·trace 전파·확장 health-gating)를 병렬 분석해 X1~X5로 종합. 확정은 한 주제씩("X1 시작해").

| ID | 주제 | 핵심 갭/모순 (분석) | 상태 |
|---|---|---|---|
| X1 | Redis 영속성 정책 + critical Stream durability 모순 | **2026-06-15 결정 확정·반영 완료 (ⓑ — AOF 기각)** — **모순 진단 정정**: §1.2 "영속"이 3개념(eviction / **정본 위치** / Redis-재시작 durability)을 뭉쳐 모순을 과장했음. "영속"=*정본이 DB에 존재*(state=SQLite/DuckDB 재구축 가능)이지 *Redis AOF*가 아님 → state엔 AOF 불요. **AOF 기각 근거**: 제어망 Redis는 device-attr churn 지배적·이미 DuckDB(`device_state_log`) 적재 → 전체 AOF는 정본 없는 rare 케이스(critical 알림·audit) 보호 위해 플래시 마모만 가중. **결정**: 제어망 Redis **의도적 비영속**(`appendonly no`·`save ""` 명문화) + **§1.2 3개념 분리 재프레이밍**. **N5 내구성 범위 격하**: 무손실=`"Redis 생존+소비자/메신저 재시작"`까지 — **Redis 유실=카타스트로피 등급**(파이프라인 전면 다운→다운 중 신규 critical 미생성, 복구 시 matter Active Scan 재독으로 **진행 중 비상 재발화**, 창 내 일시 critical만 손실 수용; R09가 DB정본 백업). **audit/dead-letter 정본=DB sink**(Agent SQLite, Redis "audit Stream" 비의존). 캐시 전체 유실 재구축은 X2. 정본: DESIGN §632(redis.conf)·X1 박스 · redis-keys §1.2·§6·§11.3 · integration-messengers §2.7 · N5 행 | ✅ |
| X2 | Redis 캐시 전체 유실 시 cold-start 재구축 소유권 + 휘발 상태 정책 | **2026-06-15 결정 확정·반영 완료** — **근본 진단**: 기존 self-heal(Matter Active Scan·Gateway 미러·Agent self_heal)이 모두 **서비스 생명주기**(자기 기동/크래시)에 묶여 **Redis만 재시작(서비스 생존)** 시 아무도 재미러 안 하는 갭. **트리거 = Redis client reconnect 핸들러(전 서비스)** — Redis 생명주기에 묶인 재미러(폴링 sentinel 불요; 비-TTL state는 LRU 불가→유일 전체유실=재시작=항상 disconnect). **순서 규칙(race-closing, 필수)**: 소유자 `HSET→PUBLISH`(필수) / 소비자 `SUBSCRIBE→HGETALL` — pub/sub replay 부재 race 증명적 차단. **비용 분리**: Matter는 Redis-reconnect(생존) 시 **인메모리 구독상태서 재HSET**(기기 I/O 0), 물리 Active Scan은 자기 재시작에만; Gateway는 gateway.db 미러=무조건, **aib-auth 미러=best-effort 비블로킹**(외부 의존, 빈 profiles graceful §975). **휘발 상태(정본 없음)=재구축 안 함·손실 수용**: presence(⚠️ `source:"home"` 자동화 일시 오작동, 저위험 수용)·messenger_active(N3 fallback)·ws_active(≤30s refresh)·fast_path(기본값). **경계**: FLUSHALL-while-connected=admin-op(수동 재시작). 정본: redis-keys §11.6 · flow-device-event §4.1 · svc-gateway Redis 재미러 § · svc-agent §1 · X1(Redis 비영속) | ✅ |
| X3 | 서비스 부분 다운 거동 매트릭스 (미명세 경로) | **2026-06-15 결정 확정·반영 완료** — **부분 다운 거동 매트릭스 신설(ipc-contracts §8.4)**, 단일-서비스-다운 기준(다중=합집합). **조직 원리=기기 제어 이중 경로**: Gateway-direct REST(Agent 우회·D21-11) + messenger→Agent→Matter(Gateway 우회·N7) → 제어는 {Gateway,Agent} 한쪽 다운에 생존, **Matter↓만 둘 다 무력화**(유일 actuator). **"raw 실패 금지" 원칙**: Agent 경로=선제 게이팅 / 결정론 경로=fail-fast→정제 오류. **구체 결정**: ① **Matter↓ 비대칭=의도**: Chat=선제 도구 제외, Gateway-direct=`InvokeCommand` 실패→**503 매핑**(헬스 선검사 아님, TOCTOU 회피·게이팅=Agent only 유지; hung은 deadline 대기) ② **ext-tools↓→Agent 게이팅 맵에 추가**(matter 동형, 코어 루프 생존; X4와 계층 합성 — ext-tools=relay 전체/per-ext=개별) ③ **Gateway↓→메신저·notify·메신저 경유 제어 생존**(직접 Agent gRPC+투영 읽기; 웹 토스트·REST·presence ingest만 사망) ④ **Agent↓→자동화+전 notify *생산* 정지**(생산자 전원 Agent측, redis-keys §6 — 메신저는 N5 적재분만 배출; advisor 정정), 수동 제어(Gateway-direct) 생존, messenger gRPC 실패→"점검 중" 정제. ⑤ **Scheduler↓→예약 발화 정지**(S3/S4 경계), 반응형 event 룰 무관. 정본: ipc-contracts §8.3·§8.4 · svc-gateway 라우트 · integration-messengers §2.1 | ✅ |
| X4 | 확장 health-gating (D23-2 G6 이월) | **2026-06-15 결정 확정·반영 완료** — Agent 게이팅을 코어(matter·scheduler·ext-tools, X3)와 **동형으로 개별 확장에 확대**. **활성화 규칙=health-alive JOIN**: `sys:services`(manifest=무엇을) ⋈ `sys:health:{ext}`(살아있나) → **health 키 존재 엔트리만** ① 도구 노출 ② HomeContext `context_contributions` 주입 활성화. 하드 크래시(`service:down` 불발)는 health TTL 만료가 유일 신호 → **도구 unregister + context 드롭**(stale-as-live 금지 — matter↓ 동일 원칙). **manifest reap과 디커플**(게이팅=health 기준이라 stale manifest 무해, reap은 §9 위생 후속). **양방향**(복구 시 Supervisor register+heartbeat→재활성). svc-agent §176 "크래시 자동 격리"를 하드 크래시 경로(health TTL)로 실현. 코드=D22. 정본: ipc-contracts §8.3·§8.4 · svc-agent §1·§3 · extension-lifecycle §228(갭 해소) | ✅ |
| X5 | trace 전파 — 정본 문서화 + 비동기 경계 | **2026-06-15 결정 확정·반영 완료** — **정본 통합 = `ipc-contracts.md §8.5` 신설**(CLAUDE.md·auth.md §75·flow-device-event §3.1 종합). **범위 제어(advisor — over-build 방지)**: 비동기 trace 필드는 **`trigger_fired`·`notify:dispatch` 2개에만**(저빈도·인간 디버깅 체인) — device 이벤트는 제외(고빈도·물리 기원·`rule_id`+execution_history+device_state_log+ts로 재구성). **메커니즘=per-message `TraceContext` 필드**(envelope는 §12.3에서 이미 금지). **루트 ID 생성(핵심 공백 해소)**: 세션 없으면 `correlation_id=request_id` — Scheduler tick(발화당)·relay 발행(발행당)·messenger(correlation=chat id·request=메시지당)·presence(Tyk keyless도 X-Request-Id 발급). **공유 logger ambient 계약**: Go `context.Context`+slog / Python `contextvars`+structlog / Node `AsyncLocalStorage`+pino — ingress 확립, 매 로그 자동 방출(수동 스레딩 0). **코드(proto 필드·context 키 채움)=D22**. 정본: ipc-contracts §8.5(+NotificationEvent·TriggerFiredEvent 주석) · auth.md §75 · svc-scheduler §5 · integration-messengers §1 | ✅ |

## D24 — 외부 의존 실현 가능성 대조 검증 (External-Dependency Feasibility) ✅

> 출처: 2026-06-15 — D21·D23은 모두 **코드/소스 미참조**(설계 문서만 기준)였다. 실현 가능성("이대로 구현 가능한가")은 그 방법론이 단 한 번도 열어보지 않은 **외부 능력 단언**(matter.js·aib-auth·rrule-go API)에 달려 있다. 이를 **실제 소스에 file:line 대조**하는 별도 검증 패스. 결론: **load-bearing 외부 단언 전건 실재 — 설계는 실현 가능**. 내부 계약 정합성도 가벼운 패스로 dangling·모순 0건 확인. 정정은 버전 라벨 1종(아래)만 발생.

### 24.1 외부 능력 대조 결과

| 의존 | 대조 소스 | 핵심 단언 | 판정 | 증거 |
|---|---|---|---|---|
| **matter.js** | `~/Documents/matter.js`(로컬 dev 체크아웃 `0.0.0-git` — 검증 심볼은 안정 API 영역; 핀 `^0.17.1`은 실릴리스라 유지) | M1 클러스터 ID 11종 · M2 Event 패스스루(`subscribeAllAttributesAndEvents`) · M4 availability(`PairedNode.NodeStates`·cl57 reachable·`isIntermittentlyConnected`) · M6 능동 Read · M7 DoorLock 임시증(`SetYearDaySchedule`+UserType `YearDay/Disposable/Expiring`) · M8 BLE-옵셔널 IP 커미셔닝 | ✅ | M1 11종 ID 정확 · M2 `PairedNode.ts:801/672/689` · M4 `PairedNode.ts:83/267`·`NodePhysicalProperties.ts:33`(=설계 매핑과 동일) · M6 `ClusterClient.ts:88` · M7 `door-lock.d.ts:1148/3888/3903` · M8 `CommissioningController.ts:399` |
| **aib-auth** | `~/Documents/aib-auth/docs`(정본 스펙 `swagger.json`=`0.0.0-dev`) | verify→`{active,user{id,username,email,name},roles,groups,user_scopes[],scope}`(username 가산 v0.17.0)(G5/N8 단일콜) · getUserScopes `{active,elevatable}` · `search?profileKey`(N1 역조회 폴백) · elevate(step-up) · `/setup/bootstrap` keyless · Tyk `X-Request-Id`/`X-Correlation-Id` · **S2S 강제 세션 revoke 부재**(킬스위치 제거 근거) | ✅ | verify `swagger.json:1517-1600` 필드 단위 일치 · getUserScopes `:1944` · search `:1760`(flat key) · elevate `api_reference.md:1591` · bootstrap `:133` · trace guide `:19` · revoke=`/auth/logout`(self)·MFA-disable 부수효과뿐, S2S `/internal` revoke 라우트 부재 확인 |
| **rrule-go** | `~/go/pkg/mod/.../rrule-go@v1.8.2` | S1 발화 경로 `.After(now-1min, true)` | ✅ | `RRule.After(dt time.Time, inc bool)` `rrule.go:933` · `Set.After` `rruleset.go:205` — 시그니처 정확 일치 |

### 24.2 검증 중 발생한 정정·주의

| 항목 | 내용 |
|---|---|
| **버전 핀 제거(유일 정정)** | aib-auth 문서엔 `v0.7.0`/`v0.8.0`/`v0.9.0` 라벨이 **부재**(정본=`0.0.0-dev`, 직전 릴리스만 CHANGELOG v1.1.0). CLAUDE.md 핀(v0.7.0)·설계 가정(v0.9.0)·킬스위치 라벨(v0.8.0) 모두 **근거 없는 라벨**이나 *능력*은 실재 → **사용자 결정: 버전 핀 제거, 능력 기준 의존**. CLAUDE.md·DESIGN.md·auth.md·integration-messengers.md·svc-gateway.md 21곳 정정. |
| **M4-c 거짓 음성 회피** | 1차 분석이 `isIntermittentlyConnected` "부재"로 오판(cluster `.d.ts`만 검색). 실제 `NodePhysicalProperties.ts:33`에서 IcdManagement 존재로 파생되는 boolean으로 **실재** — 설계가 정확. 수정 전 소스 재확인으로 멀쩡한 설계 훼손 회피. |
| **N1 S2S 폴백 정밀화(주의)** | aib-auth `search?profileKey`는 **flat key 매칭**만 문서화. 런타임 인바운드 신원해소는 `messenger_routing` Redis 투영 역색인이라 영향 없으나, 선택적 S2S 폴백을 쓸 경우 provider별 **flat key 저장** 필요(중첩 `accounts.telegram` 직접 역조회 비보장). auth.md §2.3 주석. |
| **D22 코드 우선 플래그** | 구현 코드 3곳(`scheduler/main.go:33·389`·`agent/main.py:798`)이 구 `event:scheduler:trigger_fired` 잔존 — design/proto는 정합. D22 착수 시 동반 정정 안 하면 trigger_fired 전달이 깨짐. |

---

## D25 — 기기 능력·명명 모델 (Device Capability & Naming Model) 🚧

> 출처: 2026-06-20 — 정합성 감사 중 발견. fast_path·agent control 맵이 WindowCovering을 **stale `259`**로 보유(D23-1 M1이 정본을 `258`로 정정했으나 agent 4곳 미반영) → 블라인드 제어가 Fast-Path·LLM control·control 자동화 전 경로에서 단절. 근본 원인 = **cluster ID 단일 정본 부재**: 같은 매핑이 `svc-matter.md` DM3 표(문서)·agent 코드 4맵(`_get_required_cluster`·`CLUSTER_NAMES`·`_ACTION_CL`·`apply_optimistic_state`)·matter `cluster_meta`(런타임)로 분산. 추가로 fast_path의 `device_type→단일 cl` 가정이 멀티-cluster 기기(디밍 조명=OnOff+LevelControl 등)에서 누수.

### 25.1 식별자 vs 표현 — 2축 분리 (채택 ✅)

이전엔 "단일 정본 1개"로 뭉쳤으나, 성격이 다른 두 축으로 가른다. Matter가 커미셔닝 시 이미 캡처하는 정보(`services/matter/index.js buildCatalog`): `device.deviceType`(Matter Device Type ID), 엔드포인트별 cluster 목록, BasicInformation 자기보고(`vendor_name`·`product_name`).

**축 ① 구조 식별자 (고정·Matter 파생, 구성 대상 아님)**
- `cluster_id`(258)·`device_type_id`(0x202=514) + **영문명**(`cl_name`·`device_type_name`). Matter introspection이 정본 — matter.js 표준이라 불변.
- **device-type = Matter Device Type ID(네이티브 분류)** 로 확정 — cluster-set 추측 폐기. **타입(분류)·능력(cluster set)·해석(action→cl)** 을 분리. fast_path의 `device_type→단일 cl` 가정 폐기.
- **주의**: device-type ID 공간 ≠ cluster ID 공간(WindowCovering = device-type `0x202`·514 vs cluster `0x102`·258). 능력의 진실은 **device_type이 아니라 endpoint의 실제 cluster set**(required+optional 중 구현분; `getAllClusterClients`). device_type은 분류·표시 + 보장 베이스라인.
- agent는 cluster ID를 **하드코딩하지 말고 matter 파생을 소비** → **259 드리프트 근본 해소**.

**축 ② 표현/지역화 (구성 가능·OmniHub)**
- `device_type_id ↔ 한국어 친화명`(블라인드·조명·도어락 — **UI·사용자 응답용**). Matter 영문명도 기술 용어("WindowCovering")라 인간 친화 X → 한글 맵 필요. 키 = **숫자 device_type_id**.
- **한국어 cluster명·action 동사(`올려→258`)는 agent NL 로컬**(fast_path + LLM 컨텍스트)에 유지 — 횡단 정본 아님.
- 이 표현층은 **별도 구성 가능 데이터**(코드 밖)로 둔다 — 위치·형태는 **§25.4 확정**(공유 JSON canon).

**인스턴스 명칭(축② 위에 얹힘)**: 자기보고 `vendor_name`·`product_name`(커미셔닝 캡처, 기본 제안값) + 사용자 라벨(`AssignDevice`→`state:device:reg`, per-`(node,ep)`).

### 25.2 역할 모델 + 컨트롤러 (채택 ✅)

device **역할은 실제 cluster set에서 파생**(device_type은 표시 힌트, 능력 진실=cluster):

| 역할 | 판별(cluster) | 자동화에서 | 예 |
|---|---|---|---|
| target(제어 대상) | 제어용 server cluster(OnOff·WindowCovering·DoorLock·Valve·Thermostat…) | **액션 대상** + chat 제어 | 조명·블라인드·도어락 |
| controller(입력) | Switch(59)/이벤트 방출 | **트리거 소스** | 무선버튼·디머스위치 |
| sensor(관측) | 측정 cluster만 | **트리거 소스** + 상태표시 | 온도·재실·문열림 |
| infra(은닉) | 제어/측정 cluster 없음 | 미표시 | RootNode·Aggregator |

**컨트롤러 = 자동화 트리거 (Matter 바인딩 미채택):**
- OmniHub는 Matter 네이티브 바인딩(Binding 0x1e, 기기↔기기 직결)을 **쓰지 않는다**(설계·코드 부재 확인). 제어기는 Switch(59) 이벤트(M2 패스스루)를 내는 **트리거 소스**일 뿐.
- "제어기를 다른 기기에 연결" = **자동화 룰**(트리거=버튼 이벤트, 액션=대상). 기존 룰 생성 표면(`create_control_rule` + 웹 UI) 재사용 — 별도 바인딩 UI 불요. LLM 대화 생성 가능.
- **Matter 서비스는 제어기 특별 지원 불요** — 커미셔닝 + 이벤트 패스스루로 충분(이미 구현). "컨트롤러"는 agent/automation 레이어 역할 개념.
- **트리거의 액션 대상은 Matter 기기에 국한되지 않음** — 자동화 액션 공간(`control`·`direct_control`·`notify` + 향후 scene/extension)이 Matter·비-Matter(알림 등)를 통합 표현. 바인딩으론 비-Matter 대상 불가 → **자동화가 유일하게 충분**(④ 대상 선택 범위 = 액션 공간, "Matter 기기 목록" 아님).
- **범위 밖**: Switch 이벤트 없이 client 클러스터만 가진 순수 바인딩형 제어기(OmniHub 이벤트 모델로 관측 불가).

### 25.3 device_type 전파 = (b) 결정 (채택 ✅)

matter는 device_type을 경계(proto·GetNodes·카탈로그)에서 **숫자로** 제공하나, **하류(reg·HomeContext)는 보존 안 함**(AssignDevice가 label+space만) — Redis 값 경로엔 device_type이 없다. 결정:

1. **`AssignDevice` 시 `device_type`(숫자) 을 `state:device:reg`에 스냅샷**(unassigned 카탈로그에서, 삭제 직전). device_type은 불변이라 스냅샷 안전. matter proto/출력 무변경(숫자 그대로).
2. **HomeContext가 reg에서 `device_type`(숫자) 로드** → 공유 canon(§25.4) 조회로 **en(LLM 추론)·ko(UI) 동시 획득**.
3. **`device_type_name`(영문) 별도 전파 불요** — canon이 숫자 키로 en을 주므로 matter가 이름을 실어 나를 필요 없음(proto 변경·cl_name 대칭 작업 폐기). LLM은 canon en("DimmableLight")으로 추론, 숫자 257 직접 노출 안 함.

### 25.4 타입 canon — (a) 결정 (채택 ✅)

`device_type_id → {en, ko}` **공유 정적 JSON canon** 도입:
- **위치**: 중립 공유 경로(`packages/…`) — agent·UI 공통 로드. 키 = **숫자 device_type_id**.
- **`en`** = matter.js 표준명 미러("WindowCovering") → LLM 추론 + 기술/폴백 표시. **`ko`** = OmniHub 작성("블라인드") → UI·사용자 응답.
- **en 출처 = matter.js 생성/동기화 권장**(전 표준 device_type 커버 → canon-miss 최소화), ko는 수기 추가(미번역 시 en 폴백).
- **구성 형태 = (가) 파일 기본값**(운영자 편집). 타입명은 세대별 커스터마이즈 수요가 낮고 개인화는 **인스턴스 label**이 담당 → 런타임/UI 오버라이드(나)는 과투자. 단 키 구조는 (나) 호환(후일 file=default + override 얹기 가능).
- **canon-miss**(canon에 없는 미지의 device_type): 숫자 ID / 일반 라벨로 **graceful degrade** — matter가 이름을 보내지 않으므로 영문 폴백은 없음(표준 타입은 canon이 커버하므로 실무 영향 미미).
- **endpoint→device_type 매핑**은 reg 스냅샷(§25.3)으로 확보: agent가 `reg[node:ep].device_type`(숫자) 읽고 → canon 조회로 en(추론)/ko(표시) 획득. (Redis 값 경로엔 device_type이 없으므로 reg 스냅샷이 유일 경로 — cluster-set 추론 금지 §25.1.)

**이름 레이어 최종 3종**: ① 타입 canon(`device_type_id`→en+ko, 공유 JSON) · ② 인스턴스 label(`(node,ep)`, 등록 시 사용자 지정, 기존) · ③ fast_path 키워드·cluster 한글명(agent 로컬, 기존).

### 25.5 미결 — 구현 (✅)

| # | 작업 | 상태 |
|---|---|---|
| c | **(b)+(a) 구현 + 259 해소**: `AssignDevice`→reg `device_type`(숫자) 스냅샷 · HomeContext reg 로드 · 공유 타입 canon(en/ko, matter.js 생성) JSON 도입 + agent/UI 소비 · agent 4맵(`_get_required_cluster`·`CLUSTER_NAMES`·`_ACTION_CL`·`apply_optimistic_state`) matter 파생 cluster ID 소비로 리팩터 + stale `259→258` · fast_path `device_type→단일 cl` 가정 제거. (matter proto/출력 무변경 — device_type_name 불요.) | ✅ |

**구현 완료(2026-06-20) — 검증:** Gateway Go build/vet/test(마이그레이션 v7·device_type 라운드트립·카탈로그 파싱·롤백) · agent import·canon 흐름·블라인드 258 fast_path 회귀 가드·E2E 전 시나리오 PASS · 259 전수 제거. **변경**: `proto/types.proto`(DeviceRegistration.device_type)·gateway `{redis,db,db_test,remirror}.go`·agent `{control_cl.py(신규),core,fast_path,test_fast_path,Dockerfile}`·`design/svc-agent.md`.

**구현 범위 확정(2026-06-20):**
- **fast_path cl 해소 = action→cl 단일 정본 통합.** `_get_required_cluster(category→단일 cl)` 폐기, LLM 경로의 `_ACTION_CL`(action→cl)로 일원화 → 멀티-cluster 기기(디밍 조명 `moveToLevel`=cl 8) 누수 근절·매핑 1곳.
- **`_infer_device_label`(core.py:2207, cluster-set→표시명 추측)도 범위 포함.** §25.4 "cluster-set 추론 금지"와 정합 — label 미지정 기기 표시명을 `device_type→canon ko`로 교체(5번째 canon 소비점).
- **device_type 스냅샷 = Gateway 소유.** `types.proto DeviceRegistration`에 `device_type` 필드 추가(matter proto 아님 → §25.3 "matter 무변경" 불위배) · `device_registrations` SQLite 컬럼(신규 마이그레이션) · `AssignDeviceTx`가 `HDelUnassignedDevice` 직전 unassigned 카탈로그에서 `(node,ep)` device_type 스냅샷 · `GetHomeProfileSnapshot` SELECT/Scan + reg JSON 동반(gRPC 주경로 누락 방지). agent `self_heal`은 gRPC·Redis 폴백 **양 경로** 모두 device_type 채움.
- **259-as-cluster 전수**: `fast_path.py:324`·`core.py:102,1139,2211,2269,2271` + 문서 `design/svc-agent.md:402` → `258`. (canon JSON의 `259`=OnOffLightSwitch **device_type**은 무관 — 불변.)
- **action→cl 정본 위치 = 경량 공유 모듈 `services/agent/control_cl.py`**(`ACTION_CL`). core(LLM 라우터·`apply_optimistic_state`)·fast_path 양쪽이 import → 진짜 단일 출처. core의 무거운 의존성(langchain/duckdb)을 fast_path 단위테스트에 전이시키지 않으려는 분리.
- **⚠️ action 키 = matter.js ClusterClient **메서드명** (2026-08-21 추가 확정)**. `ACTION_CL` 의 키는 라우터가 `InvokeCommand.command` 로 **그대로 전달**한다 → 메서드명이 아닌 "친화 동사"를 키로 쓰면 `Command 'X' not found on cluster N` 으로 **항상** 실패한다(런타임 전까지 무증상). 실사고 2건: ① WindowCovering 정지 `stop`(matter.js 미존재) → `stopMotion`, ② **DoorLock `lock`/`unlock` → `lockDoor`/`unlockDoor`**(2026-08-21 실측 `Command 'unlock' not found on cluster 257` — 도어락 제어가 **LLM 경로·fast-path 양쪽에서 늘 실패**하고 있었다. 웹 복합기기 상세 구현 중 명령명 대조에서 발각). **어휘 생산자가 셋**(ACTION_CL 라우터 · `control_device` 도구 설명=LLM 어휘 · `fast_path_config.json`=바이패스)이고 하나만 어긋나도 그 경로만 조용히 죽으므로, `test_invoke_params.py` 가 **생산자 전건이 ACTION_CL 에 해소되는지** 검사한다(`test_action_vocabulary_is_single_sourced`) + 두 사고 각각의 회귀 가드. 새 action 추가 시 matter.js 클러스터 메서드명을 반드시 대조할 것.
- **canon 런타임 배포**: agent Dockerfile이 `packages/device-canon` 를 COPY해야 함(미포함 시 `_load_device_canon` 가 silently `{}` → en/ko 소비 무력화). 반영 완료.
- **"UI 소비" 경계 = 데이터 가용으로 마감(사용자 확정).** device_type 이 `/api/devices` payload(HomeProfile reg)로 흐르고 canon JSON 이 공유 경로에 존재 → 어떤 UI도 로드·조회 가능. 단 현 `debug.html` 은 raw 디버그 콘솔(친화명 렌더링 surface 부재, 프론트=최하위 우선순위) → 친화명 렌더링 배선은 실 UI 구축 시점으로 이연.

---

## D26 — 웹·월패드 백엔드 구현 델타 (Web/Wallpad Backend Implementation Delta) 🚧

> 출처: 2026-06-21 — 웹·월패드 인증 설계가 Gateway-중심으로 확정된 뒤(신원-매핑·B3·member-roster·home-seed), **설계 정본 ↔ 코드 현재 상태**를 3영역(`services/gateway/*.go` · `packages/shared-go/auth_s2s` · `starter-kit`·`tools`) 병렬 대조해 떴다. **"설계는 확정, 구현만 미완"인 항목만** ledger로 고정한다(추가 설계 결정 불요 — 잔여 미확정 흐름이던 #4 OTT 민팅은 2026-06-21 `auth.md §2.9` Option A로 확정·소스검증). aib-auth 측 신규 능력 **B3는 v0.13.0에 구현 완료**(`PUT /internal/users/{id}/profile`).

> **변경 불요(이미 정합, 검증됨):** seed(`deploy/auth/config/omnihub-seed.json` — scopes·role(auto_grant)·group·gateway-s2s(`impersonation_ceiling`)·wallpad-s2s(bare SERVICE)·snake_case 전부 정상; 단 **deploy compose의 S2S env 누락은 2026-06-22 정정** — 아래 §26.2) · Tyk 라우팅(✅ **2026-06-22 ingress 재설계 구현+라이브 검증 완료** — `/idp/*` 단일 앱(구 `/api/auth|setup|admin` 3앱 대체)·gateway `/api/*`·`/` 프론트 디스패처. 정본 `svc-gateway.md` "Tyk Ingress 라우팅 토폴로지", Phase 1~3 결과는 §26.2 배포/이연) · auth_s2s 대부분(`SearchUsers`·`IssuePinToken`·`GetUserProfile`·`VerifyOneTimeToken`·`GetUserScopes`·`InvalidateUser` 구현; batch/peers/roles/groups는 소비자 없어 의도적 생략).

### 26.1 구현 델타 — 10건 (설계 정본 → 현재 상태 → 작업)

| # | 영역 | 항목 | 설계 정본 | 현재 상태(근거) | 작업 |
|---|---|---|---|---|---|
| 1 | SDK | `auth_s2s.UpdateUserProfile` (B3 caller) | `handoff-aib-auth-B3-profile-write.md` · `auth.md §2.9 B3` · svc-gateway 구성원프로필 | ✅ **완료(2026-06-21)** | SDK `UpdateUserProfile`(`endpoints.go` — `PUT /internal/users/{id}/profile`, body `{profile_data}` merge, 성공 후 `InvalidateUser(id)`, retryOn401) + **Gateway write-through 래퍼**(`auth_s2s.go` — `mirrorToRedis` 동기 호출로 `state:home:profiles` 반영, #6 소비 경로) + 테스트(write→read 캐시 무효화·snake_case·null 보존·401 재시도). 빌드·vet·테스트 통과 |
| 2 | Gateway | REST `authenticate()` 월패드 SERVICE 신원-매핑 | `auth.md §2.1` | ✅ **완료(2026-06-21)** | **단일 Tyk 앱 강화**(별도 앱 불요 — 공유 경로는 토큰종류 이중라우팅 불가·둘 다 동일 RS256 JWT): Tyk `omnihub-gateway.json`(+starter-kit) `X-Client-Id ← jwt_claims_client_id` 주입 1줄+remove. Gateway `authenticate()` AND 분기 — `X-User-Role=="SERVICE"`(1차소스: client=`role`단수 / user=`roles`복수→빈값, `token.go:248`vs`:509`)`&& X-Client-Id==WALLPAD_S2S_CLIENT_ID` → `omnihub:resident` 기기세션 합성(`user=null`,`IsWallpad=true`); 비-월패드 SERVICE는 401 fail-closed. `WALLPAD_S2S_CLIENT_ID` config(기본 `wallpad-s2s`). 테스트 3(매핑통과·비월패드거부·critical제외) + 빌드·vet·전체 통과 |
| 3 | Gateway | WS `[B]` client-토큰 로컬 검증·매핑 | `auth.md §2.1` W1 ④[B] · **정본 `aib-auth s2s_manual_integration_guide §5`(v0.14.0)** | ✅ **완료(2026-06-21)** — SDK 검증기 ✅ + Gateway WS 배선 ✅ | **① SDK 검증기**(`auth_s2s/verify.go`): `VerifyServiceToken`(§5③ 권장 라이브러리 `golang-jwt/jwt/v5`+`MicahParks/keyfunc/v3`) · 계약 §5①~⑥ 전부(JWKS kid캐시·unknown-kid refetch·동시성=keyfunc / `alg=RS256`pin / sig / `iss` / `aud⊇internal` / `exp`~30s / `typ` / `role`) · fail-closed · iss/aud 배포 불변식 주석. 테스트 10. `requireServiceToken`(미들웨어형)은 WS in-band 문자열이라 불요. **② Gateway WS ④ 분기**(`main.go`): `resolveWSToken`(공유 헬퍼, first-auth·재인증 양쪽) — `looksLikeJWT`(2 dots=client JWT / 0=OTT UUID)→`VerifyServiceToken`(래퍼 `auth_s2s.go`)→`client_id==WallpadS2SClientID`→`omnihub:resident` 기기 세션(`id=client_id`,user=null,`isWallpad`). **chat 게이트**: device 세션은 sync·control만, chat은 `pin_required` 거부(§2.1 — PIN 없는 resident 우회 차단, advisor 차단점). prefetch는 실사용자만(device 프로필 없음). **신원 전환=재연결**: 재인증 ⑤는 같은 신원 갱신만(끊김 없음), device→user 승급은 id-불일치로 close되어 **새 WS first-auth**로 한다(single-use OTT 강제). 권장 클라이언트 = baseline device WS 상시 + chat user WS 오버레이(같은 `/ws`, endpoint 분리 아님). 테스트 4(looksLikeJWT·[B]세션·비월패드거부·위조거부) + 빌드·vet·전체 통과 |
| 4 | Gateway | `POST /api/wallpad/chat-auth` (PIN 위임) | `auth.md §2.9` ①~⑥ (Option A, 2026-06-21 확정·소스검증) | ✅ **완료(2026-06-21)** | `handleWallpadChatAuth`(POST만·`IsWallpad` 게이트=월패드 기기 전용) → SDK 래퍼 `IssueChatAuthOTT`(③`IssuePinToken` gateway-s2s S2S → ④ user-token 헬퍼 `issueWSOTT`로 `/auth/ott/issue` 호출, PIN 토큰을 user Bearer로). **PIN 토큰은 래퍼 내부 폐기·미반환·미캐시, OTT만 escape**. PIN 도메인 에러(`invalid_pin`·`pin_locked` 등)는 `AsS2sError` 코드·상태 그대로 전파(재시도 금지). user-token HTTP 헬퍼는 `auth_s2s.go`(SDK 밖, trace relay 포함). OTT 발급 1차소스 확인(`ott.go` IssueOTT: `/auth/ott/issue` user Bearer·`201 {token}`·scope `tmp:auth:ws:execute`). 라우트 `/api/wallpad/chat-auth` 등록. seed `gateway-s2s.impersonation_ceiling` 기존 정합(변경 불요). 테스트 4(해피·PIN에러전파·비월패드403·405/400) + 빌드·vet·전체 통과. 승급=월패드가 OTT로 **새 WS first-auth**(§2.1 ⑤ 재연결·오버레이 권장); WS 코드는 #3-② 무변경 |
| 5 | Gateway | `GET /api/wallpad/members` (로스터) | svc-gateway 인증관련 · `frontend.md §2` | ✅ **완료(2026-06-21)** | `handleWallpadMembers`(GET만·resident 게이트) + SDK 래퍼 `AuthS2SClient.ListMembers`(무필터 `SearchUsers` take≤50, 단일 세대=전체 거주자) → `{"members":[{id,name}]}` 투영(email·profile_data 등 PII 절대 미투영). 라우트 `/api/wallpad/members` 등록. 테스트 3(PII투영검증·405·403 비-resident) + 빌드·vet·전체 통과 |
| 6 | Gateway | `GET·PUT /api/member-profiles/{id}` | D19 §5(본문 §5 표) · `auth.md §2.9 B3` | ✅ **완료(2026-06-21)** | `handleMemberProfiles`(라우트 패밀리): `GET /api/member-profiles`(목록, **admin:* 전용** — 첫 admin:* 게이트) → SDK `ListMemberProfiles`(무필터 SearchUsers, profile_data 포함 전원) · `GET·PUT /{user_id}`(**admin:* OR self**) → GET=`GetUserProfile`·PUT=#1 `UpdateUserProfile`(B3 merge + `state:home:profiles` write-through) · `/me`=self id alias. 월패드 기기 세션은 admin:*·self 둘 다 불성립 → 구조적 제외(§9-A). targetID `/` sanitization(traversal·세그먼트 오염 차단). upstream 에러(user_not_found 등) `AsS2sError`로 상태·코드 충실 전파. **부수 수정**: `mirrorToRedis` nil-Redis 가드(async 경로 nil client 패닉 방지·방어적). 테스트 11(목록admin·목록비admin403·self GET·타인403·admin타인 GET·admin타인 PUT(M6 핵심)·self PUT B3 forward·me alias·월패드제외·PUT바디400·traversal400) + 빌드·vet·전체 통과. ✅ **admin:* 프로비저닝 검증(1차 소스 2026-06-21)**: `admin:*`는 **aib-auth 플랫폼 시스템 시딩**이 제공한다(앱 `omnihub-seed.json` 아님): `ScopeAdminAll="admin:*"`(constants) + `__admin__` role이 `admin:*`를 **`AutoGrant:true`**로 보유(seeder.go:106). `/setup` Bootstrap이 초기 admin 생성 시 `AddUserToSystemRole(__admin__)`(setup.go:132) + assignOnActivation `resident` 적용 → **홈오너(부트스트랩 admin) scopes = `[omnihub:resident, admin:*]`**(autoGrant 합산 `GetAutoGrantRoleScopesForUserTx` db.go:441 → JWT scopes claim → Tyk `X-User-Scopes`). 따라서 admin 경로(목록·타 세대원 편집)는 **홈오너에게 정상 동작**, literal `admin:*` exact-match 게이트 정합. (단일 세대 일반 거주자는 resident만 → admin 경로 403 = 의도된 caregiver 경계.) |
| 7 | Gateway | `GET /api/setup/status` (집계) | D19 §5(§3 first-run·§5 표) | ✅ **코드 완료(2026-06-21)** · ⚠️ Tyk overlap 우선순위 배포 실측 대기 | `handleSetupStatus`(`main.go`, GET·keyless·`s2sClient.IsBootstrapped`로 aib-auth `/setup/status` `{bootstrapped}` 직조회) + household `address` + `spaces` count → `{configured, missing:[admin\|address\|spaces], core}`. (MOCK_AUTH 분기는 2026-06-24 제거 — bootstrapped는 항상 aib-auth 직조회.) **비게이팅 `core` health 동봉**(2026-06-21): first-run 클라이언트(keyless·토큰 전)가 1콜로 "설정됐나+서비스 떴나"를 안다 — `core={overall:healthy\|degraded\|down\|unknown}` **coarse 롤업만** 노출. `coreHealthSummary` 공유 헬퍼(기존 `handleHealthServices`와 DRY·nil-safe, Redis 미구성 시 `unknown`)로 best-effort·bounded(2s) 집계하되, **keyless라 per-service/확장 이름 열거는 금지**(무인증 정보노출 차단, 보안리뷰 2026-06-21 — sibling-path gate parity). 상세 `{services:{name:bool}}`는 **resident-gated `/api/health/services`에만** 유지. **`configured`는 health에 미영향**(온보딩 완료 ≠ 런타임 가동; 온보딩 자체는 코어서비스 불요) — 코어 다운이어도 configured는 온보딩 신호만 반영. 평시 거주자 상태판은 authed `/api/health/services` 유지. **부수: household.go 수정**(D19 ③ 정합) — `locale` 필드 신설 + `timezone`·`locale` 기본값(Asia/Seoul·ko) **set-if-missing**(기존 값 미덮어쓰기, SQLite DO NOTHING + Redis HSetNX) → household 존재 ⇒ tz·locale set 불변식. 테스트 8(setup 4: all-missing·configured·partial·503 / household 4: 기본값·명시값우선·미덮어쓰기·400) + miniredis 테스트 의존 추가. **잔여 결정 2건 해소(2026-06-21)**: ① **1-(A) Tyk keyless 라우팅** — `omnihub-setup-status.json`(deploy→`gateway:8080` / starter-kit→`host.docker.internal:8083`) 신설: `/api/setup/status` keyless 앱(status=gateway 복합집계·bootstrap=aib-auth 분리, X-User-* strip 안티스푸핑). ⚠️ **Tyk overlap 우선순위 미검증(배포 실측)**: `/api/setup/status`(신규)와 `/api/setup/`(`auth-setup.json`→aib-auth)가 겹치는데, Tyk OSS v5.8.14는 longest-prefix 우선을 기본 보장하지 않을 수 있다(tyk.conf에 `enable_strict_routes`·prefix-matching 미설정). 우선순위가 반대로 풀리면 `/api/setup/status`가 aib-auth로 가 `{bootstrapped}`(200, `configured` 부재)를 **조용히** 반환 → 마법사 오작동. **배포 시 라이브 Tyk로 실측 필수**. 실패 시 폴백=**1-(B)** 비충돌 keyless 경로(예: `/api/onboarding/status`, 동일 핸들러·새 listen_path). · **무인증 probe 의도적**: keyless `/api/setup/status`는 매 호출 aib-auth `IsBootstrapped`를 재조회한다(토큰 전 first-run 감지 — 단일세대 가전·경량 쿼리라 수용; 추후 "인증 추가"로 고치지 말 것). ② **2-(B) spaces 시드 제거** — db.go Version 8 마이그레이션이 기본 아파트 템플릿 11 space(Version 3 시드)를 삭제 → 빈 spaces 출발, 공간은 마법사가 POST 생성(D19 §4 ④) → `spaces>0` 신호 유의미화(`space_id`는 FK 아닌 string이라 device 참조 무해). ✅ **#7 완결** |
| 8 | 배선 | gateway-s2s 자격 정렬 | `auth.md §2.9` · seed | ✅ **완료(2026-06-21)** — 정정: 델타의 "credential 미설정"은 과장(에이전트가 `main.go` 기본값만 보고 compose 미확인) | 실상 (a) `docker-compose.yml:114-115`가 이미 `S2S_CLIENT_ID=gateway-s2s`+secret 주입(메신저와 동일 "서비스별 S2S_CLIENT_ID" 패턴 — 코드의 `S2S_CLIENT_ID` 읽기는 정상·일관). 잔여 = (b) **silent 기본값 `test-client-cc` 제거 + fail-fast 가드**(`main.go` — 비-mock에서 `S2S_CLIENT_ID`/`SECRET` 미설정 시 `os.Exit(1)`, `AUTH_SERVER_URL` 가드 동형). 이로써 "미정렬→런타임 403, MOCK 미포착" 함정 차단(기존 `gateway-code-review-2026-06-03 §S2S` 지적 해소). starter-kit엔 gateway 서비스 없음(auth 인프라 전용) |
| 9 | 인프라 | `tools/home-seed` 부트스트랩 툴 | `test-bootstrap-tool.md` (B 하이브리드, **본문 전수 정정 2026-06-22**) | ❌ 미구현 — `tools/`에 ext-seed·matter-sim만 | **순수 외부 클라이언트**(Go, ext-seed 레이아웃 참조 · `TYK_URL` 단독 — `/idp/*`+`/api/*` 전부 Tyk 도달, 구 init 컨테이너 강제·`AUTH_DIRECT_URL` 소멸) · P0~P8 멱등 오케스트레이션(D19 §4 ①~⑤ 헤드리스 재실행 + 테스트 fixture) · `docker-compose.yml` `profiles:[seed]` 일회성 서비스. 경로=`/idp/auth\|setup\|admin` + gateway `/api/*`. **선결 갭C presence register 정본화 ✅ 완료(2026-06-22)**(home_bssids 컬럼 db v9 + 바디 `{device_id, home_bssids[]}` + X-Presence-Token in-place upsert, 테스트 6 통과 — `presence.go`·`db.go`·`presence_test.go`). 구 "starter-kit auth-setup/admin sync 보강"은 `/idp/*` 토폴로지로 불요. **P8 매터 시드(2026-06-22 범위 안)**: matter-sim 기기 커미셔닝(기기별 직렬·라벨 멱등) + 시드 공간 할당(`sim.space ⟶ spaces[].sim_space` 매핑 (i)). **잔여 선결 갭D**: commission 게이트 `critical→resident`(`handleCommission`) + 동반 agent `MOCK_MATTER` 제거(E2E full-real matter). **갭A·B·C ✅ 충족, 갭D 후 착수** |
| 10 | 테스트(선택) | ~~MOCK_AUTH 세션 `admin:*`~~ | `test-bootstrap-tool.md` (B 하이브리드) | 🔄 **제거됨(2026-06-24)** | ⚠️ **2026-06-24 MOCK_AUTH 전면 폐지로 이 기능(`MOCK_AUTH_SCOPES`)도 제거** — 단위 테스트 인증은 Tyk 주입 헤더(`X-User-*`) 직접 모사로 대체(`test-bootstrap-tool.md §8`). 이하 역사적 기록: `MOCK_AUTH_SCOPES` env로 mock 세션이 `admin:*`까지 합성해 admin 라우트를 mock 검증했었음(커밋 f5c2312, 2026-06-22). |

### 26.2 현황·재개 (2026-06-21 세션 종료 시점)

**✅ 완료(코드+테스트+커밋): #1·#2·#3·#4·#5·#6·#7·#8 + 갭A** — 월패드 인증/chat·member-profiles·setup/status·신원매핑 전부. 부수 완료: household `locale`+tz 기본값(set-if-missing), spaces 기본 템플릿 시드 제거(2-B), setup/status에 비게이팅 coarse `core.overall` 동봉(보안리뷰로 per-service 열거는 resident-gated `/api/health/services`에만).

**✅ 갭A `GET /api/household` + lat/lon 서버 파생 완료(2026-06-22, 선택지 A)**: `handleHousehold`를 GET/PUT 디스패처로 분리 — GET=`GetHouseholdSnapshot` wrap(확장 필드+파생 lat/lon, 빈 세대=`{}`, resident), PUT=`household_name` 수용 추가 + **주소 제공 시 Kakao 주소검색(`geocode.go`)으로 lat/lon 서버 파생**(best-effort, 키 부재·미매칭·네트워크 실패는 graceful degrade — 주소·tz·locale 저장 무영향). 파생값은 SQLite UPSERT + Redis 미러(presence 소비)에 동반. ⚠️ Kakao 관례 `x=경도/y=위도`라 `lat=y, lon=x`(뒤집힘 회귀 가드 테스트). `KAKAO_REST_API_KEY` env(비밀·미로깅, docker-compose.yml gateway 패스스루). 라이브 실측(창업로 43→lat 37.4117815, lon 127.0964665, 2026-06-22). 테스트 11(geocode 2: x/y매핑·degrade / household 9: GET빈·GET prefill·lat/lon파생·키부재degrade·405 등). 정본 svc-gateway §86·§279. **➕ 조용한 degrade 제거(2026-08-18)**: 파생 실패가 아무 신호 없이 통과해 세대가 lat/lon 없이 `configured` 판정되던 문제 — PUT 응답에 `geocode`(`ok`|`skipped_no_key`|`failed`, 주소 제출 요청에만 동봉) 추가 + `event:"household.geocode_failed"`·`reason`(`no_key`|`lookup_failed`) 로깅(키 부재도 이제 로깅). 클라는 **비차단** 안내만 띄운다(저장은 성공) — web setup 스텝3 배너·`/admin/household` persist 토스트, 문구 정본 `frontend/web/src/geocodeNotice.ts`. 테스트 +5(Go 4 결과분기·vitest 4 문구), 라이브 4종 실측(ok/failed/skipped_no_key/주소미제출).

**✅ 갭B `POST /api/spaces` 서버-id 전환 완료(2026-06-22)**: 바디 **`{name}`만 수용**(구 `{id,name}` 둘 다 필수 폐기), 서버가 불투명 `space-<uuid>` 생성·`{id}` 반환. **클라 id 무시**(서버 권위), **append-only**(중복 이름 허용 — `db.go` INSERT 무변경). 매 POST 가 새 공간이라 마법사 재진입 멱등은 **클라 reconcile(GET→리스트→낱개 POST/DELETE)** 책임(frontend.md §11-12). 소비자 0(클라가 `{id}` 보내는 곳 없음 → 안전 전환). home-seed(#9) P4의 `{name}` 전제 충족. 테스트 4(서버id생성·클라id무시·name누락400·append-only) + 빌드·vet·전체 통과. 정본 frontend.md §11-10 M3·D19 §5.

**⬜ 잔여 작업 (다음 재개 시작점):**

0. ✅ **갭C presence register 정본화 완료(2026-06-22, #9 선결)**: db Version 9 `ALTER TABLE presence_devices ADD COLUMN home_bssids TEXT NOT NULL DEFAULT '[]'` + register 바디 `{device_id, home_bssids[]}` JSON 저장 + `X-Presence-Token` 동봉·본인행 → home_bssids in-place UPDATE(토큰 재발급 없음·기존 토큰 200), 미동봉·무효·타인 → 신규 토큰. 정본 svc-gateway §186-187·db-schema §2.4(2026-06-21 G2)에 back-implement 누락됐던 갭 해소. 테스트 6 + 빌드·vet·전체 회귀 통과(`presence.go`·`db.go`·`presence_test.go`).
1. ✅ **갭D commission 게이트 `critical→resident` 완료(2026-06-22)**: `services/gateway/main.go` `handleCommission` `omnihub:critical→omnihub:resident`. 근거=critical 5분 토큰 vs 느린·재시도 커미셔닝 만료 실패 모드, 커미셔닝=additive 저위험. 나머지 4종(DELETE·게스트PIN·deprovision) critical 유지. 정본 반영 완료(auth.md §2.5·DESIGN D9 §2·svc-gateway·svc-matter·frontend·messengers). 테스트 3(`commission_test.go`) + 빌드·vet·전체 회귀 통과. **부수**: `docker-compose.yml` 메신저 서비스(telegram·discord) `profiles:[messenger]` 게이팅(기본 up 제외·leaf 서비스 안전).
2. ✅ **agent `MOCK_MATTER` 제거 완료(2026-06-22, 동반)**: `core.py`(run_direct_item·control_device 분기 + `apply_optimistic_state` 함수)·`main.py`(fast-path) 제거 + `control_cl.py` docstring. E2E full-real matter 통일. py_compile·fast_path 테스트 통과. dev 전략 문서(decoupled·test-prereq)도 matter-sim 경유로 정합.
3. ✅ **#9 `tools/home-seed` 구현 완료(2026-06-22, 빌드·검증; 라이브 E2E 이연)** — 순수 외부 REST 부트스트랩 툴(ext-seed 형제). **P0~P8 멱등**: bootstrap·login·household·spaces·residents(D19 §4 ①~⑤) + PIN 전원·presence fixture + **P8 매터 시드**(sim 기기별 직렬 커미셔닝→`GET /api/devices` 폴링 상관→`sim_space` 매핑 공간 할당, 라벨 멱등). 산출=`tools/home-seed/{main.go,Dockerfile}`·`deploy/seeds/home.json`(세대원3·5공간·presence2)·`docker-compose.yml`(home-seed `profiles:[seed]`·양 평면 브리지 + matter-sim 5공간 정렬). **부수 게이트웨이 수정**: commissioning_result 구독자가 `devicesCache.invalidate()`(선재 버그 — 커미셔닝이 60s TTL간 GET /api/devices에 미반영; P8 폴링·웹 UI 즉시반영 전제). 검증=go build·vet·gofmt·전체 gateway 테스트·seed JSON·compose config 통과. 정본 `test-bootstrap-tool.md` §12.
3. 🔄 **#10 (MOCK_AUTH_SCOPES) — 2026-06-24 제거됨**: MOCK_AUTH 전면 폐지로 반전. 단위 테스트 인증은 Tyk 주입 헤더(`X-User-*`) 직접 모사로 대체(`test-bootstrap-tool.md §8`).
4. ✅ **M7 계정 생명주기 백엔드 — `DELETE /api/member-profiles/{user_id}` + 재미러 status 게이트 완료(2026-06-25, 빌드·vet·gofmt·테스트 통과)**: 생명주기 3종 op(reset-password·status·delete) **자체는 web Browser SDK 직접**(admin:* — `admin.resetUserPassword`/`updateUserStatus`/`deleteUser`)이라 **Gateway 무관**. 백엔드 **2건 구현**: **(a)** `DELETE /api/member-profiles/{user_id}`(admin:* 전용·`handleMemberProfiles` DELETE case + `purgeMemberMirror`) — `admin.deleteUser`가 Gateway 미관측이라 delete 후 `state:home:profiles`·`messenger_routing`·`presence` HDEL + `DELETE presence_devices WHERE user_id`(**멱등** 204·HDEL=0/DELETE=0 rows, nil Redis/db degraded-skip), **+ purge 후 `TriggerProfileUpdateEvent` 발행**(L2 정합 — `messenger_routing` HDEL은 역색인 재구성을 자동 트리거 안 함, 소비자 `routing.py`는 `profile_updated`에만 HGETALL REPLACE → 발행 없으면 삭제 user의 (provider,external_id)→user 매핑 잔존·고스트 라우팅). 라우트는 기존 `/api/member-profiles/` 트레일링 핸들러가 디스패치(신규 등록 불요·scope는 핸들러 내 게이트, svc-gateway §78). self(비-admin)는 403. **(b)** `filterLiveProfiles`(denylist status=`DELETED`·비-DELETED는 빈/미상 포함 보존) → **세 SearchUsers 소비자 전부 배선**: `ListMemberProfiles`(admin 로스터)·`BootstrapProfiles`(재미러)·`ListMembers`(월패드 chat 이름 선택기) — aib-auth `SearchUsers` 무필터 전량 Find라 묘비가 미러·로스터·선택기에 부활하는 것 차단(D19 §7 "멤버선택 UI" 불변식). **부수**: 공유 `cors()`를 패키지 레벨 `withCORS`로 추출 + **`Access-Control-Allow-Methods: GET,POST,PUT,DELETE,OPTIONS` 추가**(기존 누락 — DELETE/PUT 프리플라이트가 SPA에서 차단되던 잠복 결함 해소). (a)=promptness purge·(b)=self-heal backstop 이중화. 테스트 **9 신규**(`member_lifecycle_test.go` 4: purge전수·profile_updated발행·멱등·admin게이트 / `member_lifecycle_filter_test.go` 4: 필터단위·nil/all-dead·로스터제외·월패드선택기제외 / cors 1) + 빌드·vet·gofmt·전체 gateway 통과. 정본 DESIGN D19 §5·§7 · svc-gateway §299 · frontend §11-10 M7. **web M7 UI(폼·self/last-admin 가드·로스터 DELETED 필터·delete 클라 step-up)는 프론트 트랙**(D26 백엔드 범위 외).

**⚠️ 배포/이연:**
- **✅ S2S 자격 env 정정(2026-06-22)**: seed 기준 재점검에서 `docker-compose.yml`(deploy)의 S2S env 불일치 2건 수정. ① **`WALLPAD_S2S_CLIENT_ID/SECRET`이 auth-server env에 누락** — seed가 `${WALLPAD_S2S_*}`를 참조하는데 full compose가 안 줘 wallpad-s2s가 **빈 자격으로 시드**(latent: 월패드 컨테이너 부재로 미발현, 실접속 시 client_credentials 인증 실패)됐음 → 추가. ② **`GATEWAY_S2S_*` 리터럴 → `${VAR:-dev기본}`** 파라미터화(auth-server seed 소스 + gateway 소비자 동일 `.env` 동기; 구 리터럴 2곳 수동 일치 → 단일 소스). `.env.example`/`.env`에 `GATEWAY_S2S_*`·`WALLPAD_S2S_*` 추가, 미설정 시 dev 기본 유지(동작 무변경). **seed는 무변경 — gateway-s2s + wallpad-s2s 유지(9b8dd19 결정)**. ⚠️ **messenger-s2s는 시드 비대상**(9b8dd19에서 의도적으로 제거됨) → full compose auth-server의 **orphan `MESSENGER_S2S_*` env 제거**. (messenger 서비스의 S2S `getUserScopes` 라이브 배선은 별도 D22 잔여 — messenger-s2s 시드 등록 여부 미결. **2026-06-24: getUserScopes→resident 하드코딩으로 변경, S2S 제거 — 이 잔여 항목 소멸·messenger-s2s 시드 등록 불요.** integration-messengers §2.5.) `docker compose config` 치환 검증 완료.
- **✅ Tyk ingress 라우팅 재설계 — 구현+라이브 검증 완료(2026-06-22, Phase 1~3. 정본 `svc-gateway.md` "Tyk Ingress 라우팅 토폴로지")**: aib-auth를 별도 top-level `/idp/*` 단일 앱으로 분리(구 `/api/auth|admin|setup` 3앱 대체), gateway listen `/`→`/api/`, `/`는 프론트 정적 진입(web 컨테이너 디스패처).
  - **Phase 1**: Tyk 앱 재구성(deploy+starter 동기). idp 타겟 **BASE_PATH=/api 정합**(`/idp/auth/*`→`auth-server:3000/api/auth/*`) — 구 auth-service도 같은 결함이라 *라우팅이 라이브 검증된 적 없었음* 확증.
  - **Phase 2**: `web` 정적 컨테이너(nginx SPA fallback + `/wallpad/` + `/assets/`).
  - **Phase 3 (docker-compose.yml 라이브 probe — 전부 통과)**: `/idp/auth/.well-known/jwks.json`→auth-server(200, JWKS) · `/api/setup/status`→gateway keyless(200, **coarse `core.overall`만 — 열거 누출 없음**) · `/api/spaces`→gateway JWT 게이트(400 missing-auth) · `/ws`→101 Switching Protocols · `/`·`/admin/users`→web(200, SPA 폴백). **longest-prefix 실증**: `/api/setup/status`(구체 keyless 앱)가 `/api/`(JWT 앱)를 이기고, `/admin/users`는 `/`(frontend)로 — **역전 없이 정확 분기 → `enable_strict_routes` 불요**. auth-server **v0.14.0** 현 env로 healthy.
  - **⚠️ 배포 운영 주의**: 배포 gateway 이미지가 stale(예: 2026-06-15 빌드)이면 D26 신규 라우트(`/api/setup/status` 등)에서 **gateway가 404**(Tyk 라우팅은 정상·이미지가 핸들러 미보유) → **배포 시 gateway 재빌드 필수**.
  - **Phase 4 잔여 항목 (ingress 재설계 후속)**:
    - **A. 액션 가능(지금)** — ① **배포 gateway 재빌드 규율**: stale 이미지=D26 라우트 404(위 운영주의) → CI/배포 파이프라인 반영. (※ 앞서 거론한 `/health` Tyk carve-out은 **불요로 정정(2026-06-22)** — gateway `/health`는 **컨테이너 healthcheck·직접 probe**용이고(Tyk 미경유), 단일세대 가전이라 외부 ingress liveness 모니터가 없다. 따라서 Tyk 노출이 불필요하며, Tyk ingress에서 `/health`가 web으로 가는 것은 정당한 소비자가 없어 무해.)
    - **B. 이연(프론트 빌드 의존) — ✅ 전건 해소(2026-06-30).** **✅ ⑥ 무효(2026-06-30)**: starter-kit 디렉터리 전체가 커밋 `ad901ef`(aib-auth v0.16.0·런타임 설정 deploy/ 통합)에서 제거됨 → `host.docker.internal:5173` Vite 타겟을 갖던 `starter-kit/tyk/apps/omnihub-frontend.json` 소멸. 현 Tyk 앱 정본=`deploy/tyk-apps/`(컨테이너 타겟 `web:80`, host.docker.internal/5173 참조 0건). **✅ ③ 완료/무효(2026-06-30 코드 대조)**: web `auth.ts`가 이미 `AuthClient({pathPrefix:'/idp'})`+`AuthSetupClient('/idp')` 신경로 사용 · 월패드는 aib-auth Browser SDK 미사용(Gateway `/api/wallpad/*` 라우트만) · 양 프론트 src 구 `/api/auth` 잔존 0건 → ledger stale 정정. **✅ ④⑤ 완료(2026-06-30, 옵션1 dist 바인드마운트)**: compose `web`(nginx) 볼륨을 placeholder(`deploy/web/html`)에서 실 빌드 산출물로 전환 — `frontend/web/dist`→`/usr/share/nginx/html`(base=`/`) + `frontend/wallpad/dist`→`/usr/share/nginx/wp/wallpad`(base=`/wallpad/`). 월패드는 **중첩 ro 바인드마운트 회피** 위해 web 루트 밖에 마운트하고 nginx `/wallpad/`를 `root /usr/share/nginx/wp`로 매핑(`deploy/web/nginx.conf`). 라이브 스모크 검증(`/`·`/assets/*`·`/wallpad/`·`/wallpad/assets/*` 200·미존재 에셋 404·`nginx -t` OK). 갱신=각 프론트 `npm run build`(dist 라이브 반영). orphan placeholder(`deploy/web/html`)는 제거 완료(2026-06-30).
    - **C. 이연(post-MVP·자산 제작)** — ⑦ 장치 아이콘 SVG 세트(`packages/device-canon/icons/*.svg`+`@omnihub/ui`, §13-6, 빌드 번들) ⑧ 평면도 템플릿 자산(`packages/floorplan-templates/…`→web `/assets/` 배포복사, §13-7, 온디맨드 서빙).
    - **D. 확인 완료(불요)** — Tyk longest-prefix 실측 ✅(Phase 3)·v0.14.0 env 호환 ✅·멀티홈 gRPC 바인딩 ✅(transport `:port` 분리).
- **✅ #7 Tyk overlap 우선순위 — 완전 종결(2026-06-22 라이브 실측)**: aib-auth가 `/idp/setup/`로 빠져 구 `/api/setup/status` vs `/api/setup/` zigzag 소멸 + longest-prefix 라이브 확인(위 Phase 3). 폴백(`enable_strict_routes`) 불요로 확정.
- **평면도(§13) post-MVP** — 스텝④ 템플릿은 MVP=**방 이름만 동결**. 평면도(벽·방 폴리곤 geometry) ship 시 `PUT /api/floorplan`(geometry JSON 원자)·`PUT /api/devices/{node}/placement`+gateway.db v2 스키마 신설(`floorplan` JSON·`device_placement`)(설계 §13 확정 · **백엔드 + live-bound 구현·검증 완료 2026-06-29** — 마이그레이션 v10·HTTP 핸들러·G1 가드·`db_test.go`(publish 신호 포함) + `setup.tsx` 오서링 PUT + **live-bound 3단**(게이트웨이 `floorplan_changed` 전용 채널 발행 → WS `broadcastToAll` 팬아웃 → `@omnihub/ui WSFloorplanChangedMsg`·wallpad refetch); **FloorplanView 렌더 surface = web ✅(2026-06-29 홈 DevicePane 그리드⇄평면도 토글·/admin/spaces 3모드 오서링) + 월패드 ✅(2026-06-30 ControlCanvas 평면도 1차뷰·핀 직접제어·onFloorplan live-sync)**, frontend.md §13 상태노트). **2026-06-29 JSON 전용 개정**: 이미지 BLOB·`space_geometry` 테이블·`PUT /api/spaces/{id}/geometry` 폐기 / geometry=단일 JSON 문서(좌표 미터, 기준=`packages/ui CartesianData`) / 기기↔방 정본=`space_id`(placement 시각 오버레이) / 공간 삭제 G1 가드(배정 기기 있으면 `409`). **✅ 결정 종결(2026-06-30) — "지금 구현" 채택**: 백엔드·web·월패드 평면도 렌더/오서링 전부 구현·검증 완료. **잔여 = post-MVP뿐**(setup 스텝3 평면도 템플릿/작도 2경로 §13-7 · 장치 아이콘 SVG 세트 · 평면도 템플릿 자산 · sandbox). "방 이름만 동결"은 이제 setup 스텝3 MVP 기본값으로만 잔존(작도는 후속).

**미해소 질문(사용자):** `/api/household` 엔드포인트 "위치" 우려 — 구체 지점 미확정(경로네이밍/그룹핑/소유/인증계층 중 무엇인지 질문 상태). 현 canon=`/api/household`(resident, GET신설+PUT).

**기준 커밋:** `af8224c`(보안 fix) ← `4377bd6`(core health) ← `615b60d`(#7 1A+2B) ← … `cae7719`(#2). 빌드·vet·전체 테스트 통과 상태.

---

## D27 — 라이브 E2E 검증 발견 갭 (Live-E2E Robustness Gaps) ✅

> 2026-06-24 텔레그램 메신저 + 기기제어 라이브 E2E 검증(봇 토큰 발급·세대원 telegram 바인딩·"거실 불" 제어) 중 발견한 robustness 갭 5건. **L2·L3·L4는 본 세션에서 수정 완료(✅)** — L3=agent 이벤트 구독을 죽이는 HIGH 버그(태스크 GC), L2=프로필 변경의 messenger/agent 미통지, L4=L3 후속(재연결 시 옛 pubsub/redis 미close 연결 누수), L5=gateway 재미러가 messenger_routing 투영 누락(redis 재시작 후 메신저 라우팅 단절). **L1도 수정 완료(✅, 2026-06-24): matter-측 콜드스타트 active-read 백필+publish 단일 mechanism**(재구축 캐시 유지 + 콜드스타트 감지 시 matter가 attr 값 백필·publish → 멤버십·값·프론트 WS 표시 일괄 해소 + agent 자동화 억제 가드 1줄). 값-갭 검토 귀결로 A2 폐기·line-173 의식적 개정(콜드스타트 한정 I/O). **D27 5건(L1~L5) 전부 수정 완료.** 정본 코드=각 서비스, 본 절은 추적 ledger.

| ID | 갭 | 근거·증상 (file:line) | 발현 조건 | 수정 방향 | 상태 |
|---|---|---|---|---|---|
| L1 | matter 콜드스타트 cluster-attr 백필 누락 | redis 콜드스타트 후 matter 재구독이 `availability`+`cluster_meta`만 재기록하고 cluster 속성값(`cl:6:onOff` 등)은 미백필 — `activeReadNode`(능동 read)가 `GetNodeState` RPC에서만 호출됨(`services/matter/index.js:738`, startup/reconnect 경로에 없음). agent self-heal도 redis attr를 **읽기만** 하고 matter 능동 read 미호출(`services/agent/core.py:409~445`). 결과: agent `devices[*].clusters={}` → `control_device`가 `cl not in clusters` 게이트에서 "지원하지 않음"으로 **조용히 실패**(RPC 미도달, `core.py:1792`) | `omnihub-redis` 볼륨 부재(ephemeral)로 재시작/flush 후, 커미셔닝이 이전 redis 인스턴스에서 된 경우. 첫 속성변경 또는 `GetNodeState` 호출 전까지 지속. (2026-06-24 E2E는 15노드 `GetNodeState` 수동 호출로 우회) | **✅ 설계 확정(2026-06-24) — matter-측 콜드스타트 active-read 백필+publish 단일 mechanism.** ① **영속 vs 재구축 = 재구축 캐시 확정**: redis는 기존 X2 재미러 설계(index.js:170-173)·CLAUDE.md("비동기 이벤트/캐시")가 이미 캐시로 규정. volume 영속(C)은 matter-data와 **이중 정본**·최초부팅/재커미셔닝 갭 미해소로 기각. ② **mechanism**: 콜드스타트(노드 redis attr **부재**) 감지 시 matter가 commissioned 노드를 `activeReadNode`로 능동 read → `cl:N:attr` **값**을 redis 백필 **+ attribute_changed publish**. 이로써 (a) agent self-heal이 값에서 **멤버십을 공짜로 재구성**(core.py:436-441, control 게이트 해소) (b) agent 상태질의 값 확보 (c) gateway WS `device_state` 브로드캐스트로 **프론트 라이브 표시**까지 일괄 해소. **agent = 자동화 억제 가드 1줄**: backfill 이벤트(`triggered_by='backfill'`)는 상태·멤버십·값만 갱신하고 `engine.evaluate` **skip**(main.py) — engine.evaluate가 edge-trigger 아닌 현재값 평가라, 콜드스타트 현재값 재발행이 "켜져 있음"→"켜짐" 오발화를 일으킬 수 있어 필수(구현 중 발견, 옵션 1 확정). **A2(agent GetNodes) 폐기** — 백필이 멤버십을 포섭하므로 불필요(2026-06-24 값-갭 결정의 귀결, A2 명시결정·line-173 암묵결정 의식적 개정). **line-173 개정**: 재미러가 콜드스타트에 한해 기기 I/O 수용(평시 I/O 0은 콜드스타트-only 가드로 보존). **구현 가드(필수)**: ⓐ `activeReadNode`의 no-publish 계약 불변(GetNodeState는 RPC 응답 동기화) → publish는 재미러 경로 **별도 단계**(read→publish 래퍼). ⓑ 진짜 콜드스타트에만(`redis.on('ready')` blip 제외 — 노드 attr 부재 시만) → 평시 I/O·이벤트 폭주 차단. ⓒ sleeping/ICD skip(`avail !== 'sleeping'`, 737행). ⓓ agent 인메모리 attribute_changed 핸들러의 미지 cluster `clusters[cl]` 생성 여부 검증(미생성 시 즉시성은 redis self-heal read가 담당). 정본: redis-keys §11.6(X2)·svc-matter reMirror/activeReadNode·svc-gateway WS device_state. **✅ 구현·검증 완료(2026-06-24)**: matter `backfill.js`(주입식 단위 모듈, `backfillColdStartState`) + `reMirrorOwnedState` 배선(가드 ⓐⓑⓒ 적용) + agent `engine.evaluate` 가드(가드 ⓓ=오발화 억제로 귀결). 단위 RED→GREEN `backfill.test.js`(콜드스타트 감지·skip-on-present·sleeping·typed oneof 4건). 라이브 E2E: omnihub-redis 재시작(ephemeral 유실) → matter 15노드 콜드스타트 backfill 발화(skipped 0)·redis attr 재충전(index 15·cl:6:onOff 복구)·agent self-heal "populated"·gateway+agent NUMSUB=2(프론트 WS 배선)·에러 0. ⚠️ 환경 정정: 검증 중 agent가 기본 yml `redis`에 분리돼 있던 것 발견→full.yml(omnihub-redis)로 일관 재배포 | ✅ |
| L2 | member-profile PUT이 `profile_updated` 미발행 | `PUT /api/member-profiles/{id\|me}` write-through(`services/gateway/auth_s2s.go:75` `mirrorToRedis`)가 `state:home:messenger_routing` 미러링만 하고 `profile_updated`를 **미발행**. `PublishProfileUpdated` 호출자는 `remirror.go`(startup 재미러)·`db.go:253`(`TriggerProfileUpdateEvent` = spaces/device 변경)뿐. 결과: **프로필로 메신저 ID를 등록/변경해도 messenger 역색인·agent self-heal이 자동 갱신 안 됨** → 재시작/재미러 전까지 stale | 웹 `/profile` 또는 API로 `accounts.{telegram,discord}` 등록/변경 시 매번. (2026-06-24 아빠 telegram API 등록 E2E는 수동 `profile_updated` 발행으로 역색인 갱신=entries 2 확인) | **✅ 수정 완료(2026-06-24)** — member-profile PUT 핸들러(`services/gateway/main.go`) 성공 후 정본 발행 경로 `TriggerProfileUpdateEvent(ctx, s.db)` 호출(best-effort·db nil 가드). write-through 가 messenger_routing 미러링 후 `profile_updated` 발행 → 소비자 즉시 재조회. 검증: PUT 1회로 messenger 역색인·agent self-heal 자동 증가(수동 발행 불요). gateway 단위테스트 전건 통과. N1 정본(integration-messengers §2.5) 정합 | ✅ |
| L3 | agent redis 이벤트 구독 조기 사망(태스크 GC) | `start_redis_subscription` 등 백그라운드 태스크가 **참조 미저장** `asyncio.create_task`(`services/agent/main.py:1406` 외)로 생성됨 → 이벤트 루프는 약참조만 보유. chat 등 할당-유발 작업이 GC 를 유발하면 `pubsub.listen()` async-generator 에 suspended 된 구독 태스크가 **수거**됨(`Task was destroyed but it is pending` + `aclose(): asynchronous generator is already running`, main.py:852). except 재시도·reconnect healer 둘 다 미경유(0회). 결과: **전 redis 이벤트 구독 영구 정지** → ① device `attribute_changed`(인메모리 기기상태 동결) ② device→`engine._evaluate_event`(기기 트리거 자동화 미발화) ③ `profile_updated`(self-heal/L1·L2 악화) ④ `service_manifest/down`(확장 게이팅 stale) ⑤ `fast_path_updated`·`presence_updated` 정지. heartbeat 등 sleep 기반 태스크는 타이머 핸들 강참조라 생존(→ async-gen 경로만 취약). 실증: chat 1회 후 NUMSUB 2→1·publish 무처리·전 프로세스 동일(세션 전 22:46 프로세스 포함=재시작 무관) | 정상 운영 중 첫 chat/self-heal 시점(GC 유발)에 발생. 빈도는 GC 타이밍 의존이나 라이브에서 **첫 chat 직후 재현**. | **✅ 수정 완료(2026-06-24)** — 모듈 레벨 `_background_tasks` 강참조 set + `_spawn()` 헬퍼(완료 시 done_callback 자동 해제) 도입, 15개 `create_task` 사이트 전부 전환. 검증: chat 3회+GC 후 NUMSUB=2 유지·`profile_updated` 처리·Task destroyed 0회. 회귀 가드 `test_background_task_tracking.py`. **후속 누수는 L4로 분리·수정 완료**(while-retry except의 옛 pubsub/redis 미close) | ✅ |
| L4 | 구독 루프 재연결 시 옛 pubsub/redis 미close(연결 누수) | `start_redis_subscription` while 루프가 매 반복 새 `redis`/`pubsub` 생성(`services/agent/main.py:830·836)하나, 연결 에러로 except 경로(`retrying in 5 seconds`)를 밟고 재시도할 때 직전 반복의 pubsub/redis를 **aclose 미호출** → 재연결 누적 시 소켓·연결 객체·등록된 connect-callback이 누수. L3(태스크 GC=정확성)와 직교한 **자원 위생** 결함(except 경로가 밟혀야만 발생, 처리는 정상). | except(재연결) 경로가 실제로 밟히는 환경 — redis 일시 단절·flush·재시작 반복. 장시간·다수 재연결 누적 시에만 발현(잠복). | **✅ 수정 완료(2026-06-24)** — `_aclose_quietly(*closeables)` best-effort 헬퍼 도입 + 루프를 `try/except/finally`로 재구성: `redis`/`pubsub`를 try 밖 `None` 선언, `finally`에서 직전 연결 close 후 재시도 sleep. **불변식**: `async for pubsub.listen()`이 무한이라 try는 예외로만 탈출 → healthy-path(살아있는 연결)는 닫히지 않음(X2 self-heal same-connection 재연결 무영향). 검증: RED(미close→aclose 0회 단언 실패)→GREEN(pubsub·redis 각 1회 aclose)·L3 회귀 무손상·live 재기동 후 `Successfully subscribed`. 회귀 가드 `test_subscription_connection_cleanup.py` | ✅ |
| L5 | gateway 재미러가 messenger_routing 투영 누락 | `reMirrorAll`(redis 재시작·콜드스타트 트리거, `services/gateway/remirror.go`)이 `BootstrapProfiles`로 `state:home:profiles`만 복구하고 **`messenger_routing` 투영을 누락** — `BootstrapProfiles`가 `mirrorToRedis`(write-through)와 달리 `projectMessengerRouting` 미경유(`services/gateway/auth_s2s.go`). 결과: ephemeral omnihub-redis 재시작 후 메신저 역색인 소스(`state:home:messenger_routing`)가 비어 텔레그램/디스코드 `external_id→user_id` 매핑 단절 → 다음 프로필 PUT까지 **메신저 인바운드 라우팅 깨짐**(정본 aib-auth는 무손상). L1/L4와 동일 "재미러가 파생 투영 누락" 클래스. | omnihub-redis 볼륨 부재(ephemeral) 재시작 시마다. (2026-06-24 L1 검증용 redis 재시작이 실측 유발 — 아빠 telegram 라우팅 단절) | **✅ 수정 완료(2026-06-24)** — `mirrorProfileToPipe(ctx,pipe,userID,profileData)` 헬퍼 추출(profiles+messenger_routing 동시 투영, `mirrorToRedis`와 동형) + BootstrapProfiles 경유. 단위 RED→GREEN `bootstrap_test.go`(투영 有/계정無 2건, miniredis). 라이브: omnihub-redis 콜드스타트 → gateway 재미러가 messenger_routing 복구(HLEN 2: 아빠 8999559820+엄마)·messenger `routing index rebuilt entries=2`·정본 무손상. gateway 전체 회귀 통과 | ✅ |

**검증된 정상 동작(참고)**: 메신저 인바운드/발송·resident scope 하드코딩·per-user thread 격리·matter `InvokeCommand`(OnOff) 제어·B3 coarse merge(`PUT /api/member-profiles/me` accounts 교체·타 키 유지)·gateway write-through 미러는 모두 라이브 E2E 통과. 두 갭은 **자동 알림/백필**의 구멍이지 기능 부재가 아님.

### D27-INV — 재미러 완전성 불변식 (X2 Re-mirror Completeness)

> L1·L5의 공통 근본을 일반화한 **설계 불변식**. `omnihub-redis`는 ephemeral(volume 없음)이라 재시작/콜드스타트 시 전체 유실된다. **새 redis 상태 키·파생 투영을 추가할 때마다 아래 체크리스트를 통과시킨다.** 정본: redis-keys §11.6(X2)·각 서비스 재미러 경로.

**불변식.** 어떤 서비스가 omnihub-redis에 *소유 상태*를 쓴다면, 그 서비스의 재미러(X2 reconnect 콜백 + 콜드스타트 1회 호출)는 **자기 소유의 모든 키와 그 파생 투영을 빠짐없이** 재구축해야 한다. "평시 write 경로가 채우는 것"과 "재미러가 채우는 것"의 집합이 어긋나면 곧 콜드스타트 갭이다.

**신규 redis 키/투영 추가 시 체크리스트:**

1. **위치** — 이 키가 ephemeral omnihub-redis에 사는가? (auth-redis·matter-data 등 *영속* 스토어면 해당 없음.) 그렇다면 재시작 시 유실되므로 재미러 대상이다.
2. **소유자** — 이 키를 누가 write 하는가? 그 서비스가 재미러 책임자다(단일 writer 원칙). 소비자는 재미러하지 않는다.
3. **경로 대칭(핵심)** — *최초 기록 경로*(리소스 생성)·*평시 write 경로*(write-through·이벤트 핸들러)·*재미러 경로*(reconnect·콜드스타트) **셋이 동일 키 집합**을 채우는가?
   - D30 M6 패턴(**진입로 누락**): 채우는 로직은 하나뿐인데 그것이 **에지 트리거**(`stateChanged` online 전이) 안에 있어, 전이가 없는 진입로(커미셔닝 — 완료 시점에 이미 Connected)가 통째로 비었다. 로직 공유만으로는 부족하고 **호출 지점을 전수**해야 한다. 채우는 코드가 조건부 블록 안에 있으면 "그 조건이 성립하지 않는 진입로"를 먼저 열거할 것.
   - L5 패턴: write-through(`mirrorToRedis`)는 `messenger_routing`을 채우나 재미러(`BootstrapProfiles`)는 누락 → 투영 로직을 **공유 헬퍼**(`mirrorProfileToPipe`)로 단일화해 양 경로가 같은 코드를 타게 한다.
   - L1 패턴: 재미러가 *원본*(cluster_meta·availability)만 채우고 *파생값*(attr `cl:*`)은 누락 → 재미러가 파생까지 포함.
4. **콜드스타트 자기제한** — 재미러는 **전체 유실에만** 동작하고 평시 재연결·pool 성장·blip엔 no-op여야 한다(I/O·이벤트 폭주 차단). 센티넬(L5: `spaces` 존재 검사) 또는 필드 부재 감지(L1: `cl:*` 부재)로 가드.
5. **재발행 부작용** — 재미러가 `publish`를 동반하면 소비자 부작용을 검토한다. 상태 동기화용 재발행이 *행위 트리거*(자동화·알림)로 오인되지 않도록 분리한다(L1: `triggered_by='backfill'` → agent `engine.evaluate` skip).
6. **순서** — HSET(상태) → PUBLISH(트리거) 순서 준수(§11.6) — 소비자가 이벤트 수신 후 HGETALL 시 최신 보장.
7. **소비자 재구축 보장** — 재미러 후 in-memory 소비자(역색인·HomeContext 등)가 갱신되는가? 발행(`profile_updated` 등) 또는 소비자 자신의 reconnect-rebuild(messenger `ReconnectHealer(extra=_reindex)`) 중 하나로 **반드시** 트리거되어야 한다.

**현재 소유자별 재미러 정합 상태(2026-06-24, matter 프라이밍 2026-08-21 갱신):** matter — 초기 attr/availability 프라이밍 호출 지점 **3곳 전수**(`reMirrorOwnedState` · `stateChanged` online 전이 · **Commission 성공 직후**, D30 M6) · `reMirrorOwnedState`(manifest·cluster_meta·availability·**attr 콜드스타트 백필** L1) · gateway `reMirrorAll`(spaces·reg·household·profiles·**messenger_routing** L5) · messenger `ReconnectHealer`(manifest·역색인 rebuild). 신규 키 추가 시 본 표에 소유자·재미러 포함 여부를 갱신한다.

## D28 — 브라우저 E2E 하네스 (Playwright) ✅

> `home-seed`(REST 쌍둥이, D26 §9)가 못 보는 **UI 레벨**(마법사 코드·화면 렌더·WS 구동 갱신·scope 게이팅)을 실 브라우저로 검증한다. **단일 하네스**(`frontend/web/playwright.config.ts`, 워크스페이스 단일 `@playwright/test`) + **project 분리**(빌드/baseURL × 스택상태 × auth 신원). 정본=`frontend/web/e2e/README.md`. **하네스 코드 완결 + 라이브 검증 완료(2026-06-30, 21/21 green — 아래)**.

**✅ 라이브 검증 완료(2026-06-30)**: 클린 슬레이트(`down -v`→재기동) 상태에서 setup(1/1) → home-seed 시드 후 web-admin·web-user·wallpad(20/20 deps 포함) 전 project 그린. **읽기 11 + mutation 10(아래)**. 첫 라이브 실행이 하네스 버그 3건 적발·수정: ⓐ `page.getByDisplayValue`는 Playwright 미존재 API(@testing-library 것) → `toHaveValue`로 교체 · ⓑ `getByText('아빠')` strict 위반(셸 계정명 `.shell-user` ⋈ 로스터 `.roster-name`) → `getByRole('button',{name:/아빠/})`로 로스터 스코프 · ⓒ HouseholdAdmin 주소 placeholder는 `서울시 강남구 …`(setup 마법사 `서울특별시…`와 다름). 선결: chromium build 1208→1228 매칭 설치(`npx playwright install chromium`).

**4 project (6 project 노드 / 21 test, 2026-06-30):**

| 스택 상태 | project | auth 신원 | 검증 핵심 |
|---|---|---|---|
| **클린**(미부트스트랩) | `setup` | 무인증 | `/setup` first-run 마법사 6스텝(부트스트랩→keystone 로그인→세대→평면도→세대원→완료+PIN 안내) |
| **시드**(configured) | `auth-admin`→`web-admin` | admin(아빠, `admin@omnihub.test`) | 세대 설정(M2)·구성원(M6) 시드 prefill, **'관리' 내비 노출** |
| **시드** | `auth-user`→`web-user` | resident(엄마, username `mom`) | 홈 2-pane·프로필(이메일 read-only 시드값), **'관리' 내비 부재**(scope 게이팅) |
| **시드** | `wallpad` | client 토큰(자동 부트스트랩) | 셸·제어 캔버스([평면도\|그리드])·chat PIN 드로어(이름선택 아빠·엄마→PIN) |

**mutation 커버리지(2026-06-30 추가, 쓰기·승격·CRUD — 읽기 spec과 분리):** 읽기 spec(렌더/prefill)은 멱등·무한재실행이고, 상태변경은 별 spec(`admin/mutations.spec.ts`·`user/mutations.spec.ts`)으로 분리(읽기보다 알파벳 뒤 → 읽기 먼저). 전략=단방향(재시드 전제)이나, 각 테스트가 **원복(이름변경) 또는 자기정리(create→delete)**라 실제로는 재시드 없이 재실행 가능. ① **critical 승격(step-up)** = 빈 공간 생성→삭제 시 `fetchWithStepUp` 403→`StepUpModal` 비밀번호 재입력→elevate→DELETE 재시도 성공(행 소멸로 검증). repo 밖 aib-auth 승격 정책(비밀번호→`omnihub:critical` 발급·PASSWORD 메서드 제공)을 실증하는 유일 경로라 **단독 최우선 실행**으로 검증. ② **쓰기+토스트** = 세대 설정 저장(admin)·프로필 이름 변경(resident) → 토스트 + 재진입 영속 확인 후 baseline 원복. ③ **자동화 CRUD(3 action_type 전수)** = control(자연어)·notify(severity/audience/template)·direct_control(node-1 invoke on, 기본 ep1/cl6) 각 규칙 생성(기본 recurring 08:00=유효 cron)→목록 반영→삭제(행 소멸). ④ **기기 제어 토글 WS 왕복** = 거실등 토글 → 낙관적 갱신(`store.optimistic` 2000ms 롤백창) → `ws.sendControl` → matter-sim `device_state` 확정. **롤백창 경과 후 토글 상태 유지**가 WS 왕복 도착 증거(낙관적 단독과 구분) + 에러배너(`응답 없음`) 부재 단언 → 원복. **web(home DevicePane)·월패드(grid, device 세션=client 토큰·sync+control 허용·PIN 불요) 양쪽** 검증(공유 `DeviceCardView` → 동일 선택자; 월패드는 `wallpad/control.spec.ts`). 토스트는 auto-dismiss(3s) 라 단언은 **durable outcome(행 소멸·영속값·토글 상태)** 중심. ⑤ **2-탭 교차화면 동기(WS 왕복 결정적 증명)** = 같은 context 두 페이지(독립 WS) → 탭 A 토글 시 무조작 탭 B 가 **오직 Gateway `device_state` 브로드캐스트로만** 반영(B 는 낙관적 갱신 없음 → 교차클라 실시간 동기 입증) → 원복. ⑥ **월패드 chat PIN 위임 인증(전체 흐름)** = 대화→이름 선택(엄마)→PIN(`1234`)→`POST /api/wallpad/chat-auth`(Gateway gateway-s2s→aib-auth `IssuePinToken`→OTT)→chat WS OTT 핸드셰이크→phase `active`(composer 노출)로 검증. repo 밖 aib-auth PIN 검증 의존이라 **단독 우선 검증**. 발화(send)는 인증 성공까지만(발화 자체 제외). **chat 발화 LLM 경로는 의도적 제외(검증 불가 아님)**: "거실등 켜줘"→agent→LLM→`control_device`→matter-sim→`device_state`의 **도구 부작용(기기 상태)은 결정적으로 단언 가능**(LLM 문구는 비결정이라 미단언)이나, ⓐ Ollama+모델 환경 의존 ⓑ 추론 지연(수 초~)·flaky 이유로 빠른 결정적 suite에서 분리 보류(필요 시 별도 opt-in project). **commissioning_result 토스트는 범위 제외**(web 유일 WS→토스트지만 실 커미셔닝 유발 필요·flaky) — web 제어 성공 경로엔 토스트 없음(실패만 인라인 에러).

**설계 결정:**

1. **auth 패턴 = storageState(웹) vs 자동 부트스트랩(월패드).** web-admin/web-user 는 의존 project(`auth-admin`/`auth-user`)가 실 `/login` UI 로 로그인 → `e2e/.auth/*.json` storageState 저장 → 각 테스트가 재로그인 없이 재사용. **월패드는 로그인 폼이 없다** — 앱이 Gateway 네트워크-게이트에서 client 토큰을 자동 부트스트랩(`wallpadAuth.ts`)하므로 storageState/의존 불요, baseURL 만 `/wallpad/` 로 분기.
2. **신원 분기 불변식(web-admin ⊥ web-user).** 같은 web 빌드를 admin/resident 두 신원으로 구동해 admin:* scope 게이팅을 **양방향**으로 고정 — admin 은 '관리' 내비가 **보이고**, resident 는 **안 보이는** 것을 각각 단언.
3. **단일 하네스에 월패드 포섭.** 월패드는 별도 vite 빌드(`/wallpad/` 서빙)지만 E2E 는 `frontend/web/e2e/wallpad/` 에 두고 web 의 config 가 baseURL 분기로 일괄 구동(별도 config·node_modules 없음). 별도 빌드는 **서빙 관심사**, 단일 하네스는 **테스트 관심사**로 분리.
4. **스택 상태 반대 → `--project` 분리 실행 강제.** `setup`(클린) ↔ 시드 3종(`web-admin`·`web-user`·`wallpad`)은 부트스트랩 상태가 반대라 전 project 동시 실행 시 한쪽 필연 실패. 바레 `e2e` 스크립트 의도적 제거, `e2e:setup`/`e2e:admin`/`e2e:user`/`e2e:wallpad` 만 노출. 시드 3종은 같은 스택 공유 → 함께 실행 가능. **CI 2단계**: ① 클린→setup → ② `down -v` 후 시드→나머지.

**전제·이연:** web 시드 데이터 = `deploy/seeds/home.json`(home-seed 가 적재) · 월패드 = 부트스트랩 신뢰 네트워크(`WALLPAD_BOOTSTRAP_TRUSTED_CIDR`+Tyk XFF) 통과 전제(미통과 시 헤더만·데이터 빔) · 라이브 실행 = `npx playwright install chromium` + 클린/시드 스택 기동 필요(코드 완결, 실행 이연).

## D29 — 대화 이력 웹 표출 (Chat History Web Surface) ✅

> **확정 2026-07-01.** Agent는 대화를 **checkpoints(SQLite)** 에 durable 저장하나(D6 §Agent DB — `thread_id="{user.id}:{session_id}"`, `add_messages` 리듀서로 턴 누적, 365일 미활동 cleanup), **웹에서 조회·표출하는 경로가 3계층 모두 부재**다: agent 조회 RPC 없음(`Chat` 라이브 스트림만) · gateway 이력 라우트 없음(WS 라이브 프록시만) · web `ChatPane` `SESSION_ID`가 **로드마다 랜덤 UUID**(`web-{crypto.randomUUID()}`)라 새로고침 시 같은 thread 재개조차 불가·화면 메시지는 React state 휘발. **데이터는 있으나 꺼낼 길이 없음.** → **B안(세션 목록 포함) 확정.** 정본 상세는 `frontend.md`(UI 흐름)·`svc-agent.md`(RPC)·`svc-gateway.md`(라우트). 상태 = ✅ **구현 완료(2026-07-01)** — agent RPC 2종(`ListChatSessions`·`GetChatHistory`)·gateway 라우트 2종(`/api/chat/sessions`·`/api/chat/history`)·web(세션 영속·이력 복원·`SessionDrawer`). 검증 = agent 통합 테스트(`services/agent/test_chat_history.py` — 목록·최근순·preview·role 매핑·본인 격리·LEFT JOIN)·gateway build/vet/test·web tsc/vite. per-message ts 는 미저장(`add_messages` 특성)이라 `ts=""`(프론트 `ChatEntry` 미소비).

### 29.0 이력 범위 — 사용자 chat 대화 **전용** (자동화 제외, 불변식 ✅)

D29 대화 이력은 **사용자↔agent chat 대화만** 포함한다 — 자동화 실행은 **구조적으로 배제**된다. checkpoints(SQLite)의 **유일한 writer는 `chat_graph`**(`checkpointer`로 compile — `core.py` `_build_chat_graph`)이며, `thread_id="{user.id}:{session_id}"`로만 기록한다.

- **`automation_graph`는 stateless**(`builder.compile()` — checkpointer 없음)이고 `thread_id` config 없이 `ainvoke`되므로 **checkpoint를 한 줄도 남기지 않는다**. 무인 실행이라 `user` 자체가 없다(`current_user_id` 미설정). 설계 의도 = *"무인 자동화 실행은 chat 과 별도 그래프다"*.
- **`analysis_graph`(주기 분석)도 stateless** — checkpoints를 **읽기만** 하고 쓰지 않는다.
- **이중 안전장치:** 설령 비-chat 경로가 checkpoint를 남겨도 D29 필터 `WHERE thread_id LIKE '{user_id}:%'`는 user_id 접두 스레드만 잡으며, 자동화는 user_id가 없어 목록에 낄 수 없다.
- **자동화 실행 기록의 정본은 별도** — `execution_history`(SQLite, db-schema §3.2)이며 `/api/automation/*`가 다룬다. checkpoints(대화)와 완전 분리 → 대화 이력에 무인 자동화 잡음이 섞이지 않는다.

### 29.1 본인 격리 — 무료 성립 (채택 ✅)

`thread_id`에 `user.id`가 포함 → Gateway가 **토큰의 `user.id`를 서버측 강제 주입**(클라이언트 지정 무시)하면 타인 이력 접근이 원천 차단된다. 클라이언트는 `user_id`를 보내지 않는다. 신규 보안 표면 없음 — 없는 것은 순전히 조회 경로·UI뿐.

### 29.2 ① Agent gRPC — 신규 RPC 2종

- **`ListChatSessions(user_id, limit) → [{session_id, last_active_at, preview}]`** — `SELECT DISTINCT thread_id FROM checkpoints WHERE thread_id LIKE '{user_id}:%'` + `thread_registry.last_active_at` JOIN·내림차순. `preview` = 세션 마지막 메시지 요약(= **자동 세션 제목**).
- **`GetChatHistory(user_id, session_id) → [{role, content, ts}]`** — `checkpointer.aget_tuple(thread_id)` 그래프 상태의 messages 추출(기존 `extract_messages_for_user` 로직의 단일 세션판 재사용).
- 읽기 전용 · PII(content) 로깅 금지(Chat 핸들러 규약 동형) · `thread_id` 분리는 `rpartition(":")`(현 `f"{user.id}:{session_id}"` 생성 규칙과 대칭 — `user.id` 내 `:` 안전).

### 29.3 ② Gateway REST — 신규 라우트 2종

- `GET /api/chat/sessions` → `ListChatSessions`
- `GET /api/chat/history?session_id=…` → `GetChatHistory`
- 인가 = Tyk `omnihub:resident`, **`user.id`는 토큰에서 주입**(클라 지정 무시 → §29.1). 기존 `/api/` Tyk 앱(`omnihub-gateway.json`) 포섭이라 **별도 Tyk 앱 불요**. gRPC 프록시 패턴은 automation CRUD 라우트(`ListAutomationRules` 등)와 동형.

### 29.4 ③ Frontend Web — `ChatPane` 개편

- **세션 영속** — `SESSION_ID`를 `localStorage`에 지속(새로고침 시 같은 thread 재개) + **"새 대화" 버튼**으로 명시적 신규 세션.
- **이력 복원** — 마운트 시 `GET /api/chat/history?session_id=현재` → `entries` 초기화(대화 복원).
- **세션 목록 드로어** — 좌측 드로어: `GET /api/chat/sessions` → 마지막 메시지 preview·시각 표시 → 클릭 시 해당 세션 로드·전환.

### 29.5 결정 기록 (채택 ✅)

- **범위 = B안**(세션 목록 포함 — 과거 대화 여러 개 열람·전환). A안(단일 세션 새로고침 복원만) **기각**.
- **세션 제목 = 자동**(마지막 메시지 preview). 사용자 지정 제목 미도입.
- **보존 UI 표기 = 없음**(365일 cleanup은 침묵 처리 — 오래된 세션 소멸 안내 UI 불요).
- **구현 순서** = agent RPC 2종 → gateway 라우트 2종 → web(세션 영속·이력 로드·목록 드로어). 각 계층은 기존 동형 패턴 재사용이라 규모 소~중.

## D30 — 콜드스타트 후발 접속·agent 내성 갭 (Incident 2026-07-06) ✅

> 2026-07-06 라이브 chat 기기제어 실패 원인 분석에서 확정한 갭 3건. **인과 사슬(전 구간 실측):** 02:06 전 스택 콜드스타트(omnihub-redis ephemeral → 빈 상태) → agent self-heal이 빈 `attr:index`를 적재(`clusters={}`, "Successfully populated" 성공 로그가 공백을 가림) → matter 부팅 백필(D27 L1)이 **기기 미접속**(matter-sim 02:47 기동)으로 빈손 종료 → 02:47 노드 접속 시 백필 재발화 트리거 부재 → 자연 변화하는 센서 측정값만 이벤트로 유입되고 액추에이터(조명·에어컨·블라인드) clusters 영구 공백 → 03:51 `control_device` 능력 게이트(`cl not in clusters`)가 정당한 명령까지 전면 오탐("해당 기기는 명령을 지원하지 않음" ok:0/fail:3 ×3콜) → 직후 LLM의 4번째 잘못된 스키마 호출이 pydantic ValidationError로 **채팅 스트림 전체 사망**. Redis attr 해시는 웹 기기 조회(`GetNodeState`→`activeReadNode` 무발행 직쓰기)로 채워져 있어 "redis엔 있는데 agent 메모리엔 없는" 불일치가 진단을 지연시킴. D27-INV(재미러 완전성 불변식)의 후속 사례 — 본 절이 추적 ledger.
>
> **✅ M1~M5 구현·검증 완료(2026-07-06) · M6 추가·완료(2026-08-21 — M1 의 트리거 가정 구멍, 커미셔닝 경로).** 단위 = matter 15/15(`backfill.test.js` +ep0/occupancy 2건·`normalize.test.js` 5건 신설·serialize) + agent 5/5(`test_tool_guard_turn_scope.py` 신설). **라이브 E2E(사고 시나리오 재현)** = sim 정지→omnihub-redis 콜드스타트→sim 후발 기동: 15노드 전건 on-online 백필 발화(**중복 0**)·attr index=15(**ep0 오염 0**)·`occupancy=false`(bool 정규화, "[object Object]" 소멸) → chat "거실등이랑 안방등 켜줘" 동일 세션 2턴 연속: 양 턴 모두 `control_device ok:2 fail:0` 실행(가드 미발동 — M4 턴 스코프 성립)·onOff=true 실측. **구현 중 발견·해소 2건**: ⓐ 백필 호출 지점 2곳(reMirror·on-online) 경합 → 노드당 in-flight 공용 래퍼 `runColdStartBackfill`(중복 publish 라이브 실측 2회→0), ⓑ 루트 엔드포인트(ep0) 인덱스 오염(cl51 진단 구독 이벤트) → `publishAttributeChange` 초크포인트 + `activeReadNode`·백필 루프에서 ep0 차단(소비자는 전부 ep≥1).

| ID | 갭 | 근거·증상 (file:line) | 수정 방향 | 상태 |
|---|---|---|---|---|
| M1 | 후발 접속 노드 백필 미발화 | L1 백필 트리거가 `reMirrorOwnedState`(부팅·redis 재연결)뿐 — 그 시점에 노드 미접속이면 빈손 종료 후 재시도 없음(`services/matter/index.js:208~236`). 노드가 뒤늦게 connect 되면 availability 이벤트만 발행되고 attr 백필은 영영 미발화. 부수: `primeNodeState`(index.js:709)가 백필과 겹치는 이중 메커니즘인데 ①skip 가드 없음(평시 재시작에도 재발행) ②`triggered_by='device'`(index.js:723)라 L1이 막은 콜드스타트 자동화 오발화 구멍이 잔존 ③PRIME 서브셋만 커버(ColorControl 0x300 누락 — 색온도 제어 게이트 오탐의 공범) | **✅ 설계 확정(2026-07-06, A안 — 트리거 확장+메커니즘 통합):** `backfillColdStartState`를 유일한 초기상태 선기록 메커니즘으로 승격. 트리거 = ⓐ 기존 reMirror 콜드스타트 + ⓑ **노드 connect/online 전이 시**(신규). `primeNodeState` 폐기(구독 등록 `setupNodeSubscription`과 선기록의 결합 해제). 기존 가드 그대로 멱등 보장 — ep별 `cl:*` 존재 시 skip(평시 재접속 blip no-op)·sleeping/ICD skip·`triggered_by='backfill'`(자동화 억제). **agent 변경 0줄**(백필 이벤트로 멤버십·값 자동 재구성, D27 L1 ⓓ 검증 완료 경로 재사용) | ✅ |
| M2 | tool 인자 검증 오류가 채팅 스트림 전체를 죽임 | `services/agent/core/agent_core.py:808` `t.invoke(tool_args)` 무방비 — LLM이 잘못된 스키마로 호출(실측: `control_device`에 top-level `action` 누락, targets 내 중첩) 시 pydantic ValidationError가 그래프 밖까지 전파 → "Error occurred in Chat stream handler" → 사용자에겐 대화 전체 실패. E6 결정("개별 호출 실패는 그 호출만 ToolMessage 에러") 원칙과 불일치 | **✅ 설계 확정(2026-07-06, A안 — 전 예외 → ToolMessage):** `t.invoke(tool_args)`를 try/except로 감싸 **모든 예외**를 해당 호출의 ToolMessage 오류로 변환(E6 동형 — 개별 호출 실패는 그 호출만, 스트림 불사). ① pydantic `ValidationError` → 오류 요약 + "도구 스키마에 맞춰 인자를 수정해 재호출" 지시(LLM 자가교정 — 기존 5회 캡·중복 호출 가드가 폭주 차단, 오류 ToolMessage도 `seen_this_round` sig에 기록되므로 동일 오인자 재호출은 중복 가드가 잡음) + `warn` 로그 `event="tool.args_invalid"`(인자 값 미로깅 — PII 규약 유지, 키 목록만). ② 그 외 예외 → 일반 오류 문구("도구 실행 중 내부 오류") + `error` 로그 `event="tool.invoke_failed"`. 도구 내부 개별 방어는 현행 유지 — 본 가드는 최종 안전망 | ✅ |
| M3 | 비스칼라 속성 `String(value)` 직렬화 오염 | `publishAttributeChange`(`services/matter/index.js:315~`)가 object 값을 `String(value)`→`"[object Object]"`로 HSET·oneof `string_val` 발행. 실측: 재실센서 `occupancy: [object Object]`가 agent 프롬프트에 유입 — LLM 노이즈·자동화 조건 평가 무의미 | **✅ 설계 확정(2026-07-06, A안 — 알려진 속성 정규화 + JSON 폴백):** 단일 정규화 헬퍼 `normalizeAttrValue(cl, attribute, value)`를 `publishAttributeChange` 진입점에 적용(백필도 동일 함수 경유라 공통 적용). ① **정규화 테이블**: 알려진 struct/bitmap 속성을 소비자 관점 의미 스칼라로 — `occupancy`(0x406) → `occupied` bool 추출(bool oneof 발행 → agent `str().lower()`·자동화 bool 비교·UI 기존 경로 무변경). 추후 필요한 struct는 테이블에 항목 추가. ② **폴백**: 미지 object/array → `JSON.stringify`(bigint-safe, 기존 `jsonSafe` 재사용) — 정보 보존·`[object Object]` 소멸. scalar(boolean/number/string)는 현행 그대로. `activeReadNode`의 scalar-only HSET도 동일 헬퍼 경유로 정합(정규화 후 스칼라면 기록) | ✅ |
| M4 | tool-loop 가드 턴 경계 누수 — stale 실패 재생 | `_prior_tool_sigs(state["messages"])`(`agent_core.py:772`)가 **스레드 전체 이력**(add_messages 리듀서+체크포인터, 턴·재시작 초월 누적)을 근거로 삼음 — 주석 의도는 "직전 라운드들"(같은 턴 내). 실측(2026-07-06 04:10 agent 재시작 후): clusters 정상 복구됐는데도 이전 턴의 실패 ToolMessage("'on' 미지원")와 동일 인자 호출이 가드에 차단돼 **옛 실패 결과가 재생** → LLM이 "켤 수 없다"로 응답, `tool.control_executed` 0건. 정당한 반복 제어("다시 켜줘")도 차단되는 구조 | **✅ 설계 확정(2026-07-06, A안 — 턴 스코프):** `_prior_tool_sigs` 입력을 **마지막 HumanMessage 이후 메시지 슬라이스**로 한정. 같은 턴 내 다중 라운드 폭주 차단(원래 의도)은 온전히 보존, 턴이 바뀌면 동일 인자도 정상 재실행(물리 제어 반복 요청은 사용자 의도). M2 상호작용: 같은 턴 내 동일 오인자 재호출만 차단 — 교정된 인자는 통과 | ✅ |
| M5 | M1 부작용 — WS sync 스냅샷이 backpressure 가드를 즉발(웹 "연결 중" 루프) | M1 백필로 기기당 attr 이 44~122필드(전체 ~1000+)가 되자, `handleSync`(`ws_hub.go`)가 필드당 1프레임을 CPU 루프로 논블로킹 enqueue → 송신 버퍼(64) 즉시 만석 → `WriteMessage` backpressure 가드가 "느린 클라"로 오판·연결 종료. 실측: 접속(인증 성공)→3ms 내 "use of closed network connection"→3s 재연결 무한 루프, 웹 채팅 "연결 중" 고착. 종전엔 기기당 필드 소수(prime 서브셋)라 미발현 | **✅ 수정 완료(2026-07-06):** `WriteMessageBlocking`(버퍼 자리 대기, 10s 상한 초과 시 기존과 동일 격리) 신설, **sync 경로(`sendDeviceState`)만 전환** — 브로드캐스트 경로는 느린-클라 격리(논블로킹) 유지. 검증 = `TestWS_SyncBurstBlockingEnqueue`(버퍼 2·500프레임 전량 도달·연결 생존) + `TestWSAuth_SlowClientBackpressure` 회귀 무손상 + 라이브(브라우저 재접속 후 연결 유지·disconnect 0) | ✅ |
| M6 | **M1 후속 — 커미셔닝 경로 초기 상태 미기록**(2026-08-21 실사고) | M1 이 `primeNodeState` 를 폐기하며 "online 전이 백필이 초기 상태 선기록을 대체한다"고 가정했으나, **커미셔닝 경로엔 그 전이가 없다** — 커미셔닝은 완료 시점의 노드가 이미 Connected 라 `stateChanged` 가 발화하지 않고, 백필은 `setNodeAvailability` 의 `becameOnline` 안에서만 돈다(`services/matter/index.js:517`). 결과: 커미셔닝 직후 `availability` 와 `cl:*` 가 **둘 다** 미기록 → `attr:index` 미등재 → `handleSync` 스냅샷 공백 → 프론트 기기 카드 "상태 정보 없음". 조명·콘센트·도어락·밸브처럼 자발적 변화가 없는 기기는 **영영** 빈다. 실측(home-seed 15대 콜드 시드): attr 키 5개뿐 — 값이 보이던 5대는 순전히 matter-sim 의 주기적 변경 리포트였고, `availability changed` 로그 0건·백필 로그 0건. "센서는 되고 제어기기는 안 된다"로 보이지만 아님 — TV콘센트는 10초 타이머가 **있는데도** off 상태 `activePower=0` 반복이라 동일값 미리포트로 비었고, 누수센서는 센서인데 300초·p=0.05 라 미발화로 비었다(같은 BooleanState 인 모션센서는 30초·p=0.25 로 채워짐). D27 L1 → D30 M1 로 이어진 "백필 호출 지점 누락" 클래스의 3번째 사례 | **✅ 수정 완료(2026-08-21)** — Commission 성공 핸들러가 catalog 발행 직후 `enqueueNodeAvailability(node, nodeId, node.connectionState)` 를 1회 호출(availability 기록 + `becameOnline` 경유 백필). 멱등 = 후속 실전이 시 availability 무변화 미발행 + 백필 `cl:*` skip 가드 ⓑ + 노드당 in-flight 래퍼(M1 ⓐ). catalog **뒤**에 두어 소비자가 기기를 알기 전 attr 이벤트가 선착하는 순서 역전을 회피. 회귀 가드 = `commission_prime_state.test.js` 3건(소스 스캔, 선례 `commission_init_timeout.test.js`) — 프라이밍 호출 지점 3곳(reMirror·stateChanged·**Commission**)을 문맥별로 고정하고, 뮤테이션 검증으로 각 호출 제거 시 해당 건만 RED 됨을 확인(초판은 함수 **선언부**를 호출로 오집계해 회귀를 놓쳤음 → 선언 제외로 정정). 라이브 E2E = `down -v` 콜드 스택 → home-seed 재시드 → **재시작 없이** 15노드 전건 백필(node-1 122·node-2 106 필드)·`attr:index` 15·전건 `availability=online` | ✅ |

## D31 — 메신저 토큰 프로비저닝·Supervisor 관리형(managed) 클래스 🚧

> **설계 확정(2026-07-14) · 구현 ⬜.** 목표 2개: ① 운영자가 봇 토큰을 admin 웹에서 등록하고 **토큰이 있을 때만 Supervisor 가 messenger 컨테이너를 기동**(provision-게이트) ② 세대원↔봇 바인딩 동적 처리 — **②는 기존 설계로 이미 완결**(웹 self-assert §2.3 + 기동 시 HGETALL 소급 인식, 무변경). 봇 **생성** 자체는 Telegram/Discord 가 프로그래매틱 API 를 제공하지 않아(BotFather 수동) 동적화 범위 밖(전제 사실).
>
> **결정 = Supervisor 에 제3 클래스 `managed`(관리형 1st-party 서비스) 신설.** messenger 는 확장이 될 수 없다 — relay 는 쓰기 전용 데이터 평면인데 messenger 는 Redis SUBSCRIBE/XREADGROUP/HGETALL + `AgentService.Chat` 직접 호출이 필요하고, 후자는 D20 §4 불변식("확장은 LLM 직접 접근 없음")과 충돌. 확장 라이프사이클 기계(Provision/Enable/Disable/Remove·상태머신·supervisor.db·reconcile·`sys:extensions`·admin UI)는 그대로 재사용하고 격리 프로파일만 분리: **빌트인 엔트리 한정(코드 상수 — AddCatalogEntry·외부 카탈로그와 절대 불결합, 임의 이미지 core-net 차단 불변식)·core-net 합류·ext 예약 env 미주입(run-spec 고정 env)·`sys:services` 미등록(순수 클라이언트)·health 자가 SET**. 인가 = provision/enable/disable resident·Remove critical(D20 §4 그대로). 기각 대안: compose 상주+토큰 핫로드(비밀 on-Redis — off-Redis 불변식 위반), messenger 확장 강등(relay 구독/chat 프록시 = 신뢰 모델 재설계). **정본 = `extension-lifecycle.md §11`(클래스 스펙) · `integration-messengers.md §7`(messenger 의미론 — 토큰 회전·후발 기동·critical Stream `$` 소급 없음 수용).**

| # | 트랙 | 내용 | 상태 |
|---|---|---|---|
| 1 | Supervisor `managed` 클래스 | 빌트인 엔트리 2종(`messenger-telegram/discord`) 상수 + class 분기(네트워크=core-net·예약 env 미주입·sys:services 스킵) + 로컬 이미지 pull-대체 검증 | ⬜ |
| 2 | compose 이관 | messenger 서비스·profiles·`*_BOT_TOKEN` env 제거, 이미지 build 는 빌드 스텝(kma `extbuild` 동형)으로 잔존, 전체 종료 teardown 래퍼에 managed 포함 | ⬜ |
| 3 | admin 웹 "메신저 연동" | 기존 확장 관리 표면 재사용(env_schema 구동 토큰 입력·validated→enable·회전=disable→provision→enable) — `frontend.md §11-5` 델타 | ⬜ |
| 4 | 바인딩(②) | **무변경** — §2.3 self-assert + 기동 시 역색인 소급 재구성으로 이미 성립 | ✅ |

---

## D32 — 확장 전용 UI 웹 표현 (Extension Declarative UI) 🚧

> **설계 확정(2026-07-16, 트랙 1~3) · 구현·라이브 E2E ✅(트랙 4·5, 2026-07-17).** 확장 서비스가 서비스 전용 화면(날씨 대시보드·입차 현황 등)을 frontend web 에 표현한다. 현행 갭: 확장 데이터(`state:ext:{name}:{slot}` Hash)는 Agent 프롬프트로만 소비되고 웹 노출 API 가 없어, 사용자는 chat 질의로만 접근 가능.
>
> **결정 = 선언적 UI(풀 `ui_schema`)**: 확장은 manifest 에 `ui_schema`(위젯 타입·slot 데이터 바인딩)를 **선언만** 하고, 렌더 코드는 전부 1st-party `@omnihub/ui` 렌더러가 소유 — env_schema→config 폼·manifest→enable 표시·format_template→프롬프트 렌더와 동형("확장은 데이터+스키마만 선언, 실행 코드는 1st-party" 철학의 UI 연장). **기각 = 확장 공급 UI 코드**(iframe·remote bundle·module federation): 수동 entry JSON 경로(미검증 이미지 허용, `frontend.md §11-5 ①`)와 결합 시 SPA origin 세션 토큰·critical 승격 탈취 표면이 되고, "Gateway=유일 웹 엣지·확장=ext-net 격리(브라우저가 이름조차 못 댐)" 불변식(`extension-lifecycle.md §7.3`·auth.md §4)을 위반. sandbox iframe 완화도 자산 전달·버저닝·CSP 복잡도가 단일세대 규모에 과도.
>
> **불변식: read-only 표시 한정** — 확장 UI 에서 확장 툴 직접 실행 금지. enable=무승격 인가의 전제("확장이 자기 툴로 결과적 행위를 직접 일으키지 못함", `extension-lifecycle.md §4`)를 보존한다. 액션은 기존 chat→Agent 툴 경로로 유도(chat-centric IA 정합). 이 불변식을 깨는 UI 액션 도입 시 enable 인가 재검토 필수.

| # | 트랙 | 내용 | 상태 |
|---|---|---|---|
| 1 | 표면 위치 | **✅ 사용자 라우트 + 홈 위젯(2026-07-16)**: 전용 풀페이지 라우트 `/ext/{name}`(resident) 신설 + `ui_schema` 가 선언하면 홈 2-pane 에 glance 위젯 카드 노출. 상단 내비에 enabled 확장 진입점(disabled/removed 확장은 미노출·라우트 폴백). admin 상세(§11-5)는 운영 표면으로 불변 | ✅ |
| 2 | `ui_schema` 규격 | **✅ 골격 확정(2026-07-16)**: manifest 최상위 `ui` 블록 = `title{en,ko}`·`icon`(1st-party 아이콘 키, 미존재=제네릭 폴백)·`home_widget`(선택, 위젯 1개 — 홈 glance 카드)·`page[]`(풀페이지 위젯 세로 스택). **위젯 4종 = `text`(format_template 동형 템플릿)·`stat`(수치 카드, fields+unit)·`list`(배열 필드)·`chart`(슬롯 내 배열 데이터 한정 — 확장 슬롯은 whole-snapshot REPLACE Hash 라 서버 시계열 이력 없음, 이력 차트는 이력 저장 인프라와 함께 forward-spec)**. 바인딩 = `context_contributions[].slot` 참조만(자유 URL·임의 데이터소스 없음 — `state:ext` 격리 내). 검증 2단 = Supervisor `catalogFromStruct` 구조·slot 존재 검증(느슨) + 렌더러 unknown 위젯 타입 텍스트 폴백(graceful — 렌더러가 카탈로그보다 뒤처져도 안 깨짐). 상세 규격 정본 = `extension-contract.md`(manifest)·`frontend.md`(렌더러) 이관 예정 | ✅ |
| 3 | 데이터 경로 | **✅ 확정(2026-07-16)**: `GET /api/extensions/{name}/ui`(resident) 신설 — 응답 `{ui, slots:{<slot>:{…}}}` = manifest ui 블록 + 슬롯별 `HGETALL` 1-hop 단일 fetch(페이지·홈 위젯 공용). **`GetConfig` 미사용**(env 자격증명 노출 회피 — 최소권한). 라이브 갱신 = Gateway `event:ext:*` PSUBSCRIBE → WS `ext_state_changed {name}` **signal-only** → 열린 화면 refetch(`rules_updated`→`automation_rules_changed` 동형; 확장 top-level `events[]` "구독만·무파싱 상태 갱신 신호" 의미 정합) | ✅ |
| 4 | 렌더러·구현 | **✅ 구현 2026-07-17 (라이브 E2E 이연)**: Supervisor `validateExtUI`(구조·slot 존재 검증 + **seed↔게이트 정합 회귀 테스트 신설**(`seed_validate_test.go` — smoke.json manifest.name 드리프트 발견·정정)) · Gateway `extUI` 핸들러+`startExtStateChangedConsumer`(PSUBSCRIBE `event:ext:*`) · `@omnihub/ui` `extUI.tsx`(위젯 4종+unknown text 폴백·`formatExtTemplate`)+`wsRouter onExtState` · web `ExtUIContext`(발견=목록 running 필터→확장별 `/ui` 프로브, 라이브=extensions_changed 재발견+ext_state_changed 단건 refetch, 단일 소스)+`/ext/:name` 라우트+`ExtGlanceRow` 홈 스트립+Shell 동적 내비 · KMA seed `ui` 블록. 검증=supervisor·gateway go test 전건, ui vitest 23, web·wallpad·mobile tsc+build 전건 통과 | ✅ |
| 5 | 라이브 E2E | **✅ 실키 풀스택 완주(2026-07-17)**: 재시드(구 ui-없는 kma 엔트리 critical Remove→ui 포함 재적재 — AddCatalogEntry insert-only 주의) → 신형 게이트 ui 수용 → `sys:services` ui 등록 → `/api/extensions/kma/ui` 실황 실데이터(`slots.current` 기온 등) + 404(미선언/미실행)·무인증 거부·mom(resident) 200 계약 전건 → **Playwright `e2e/user/ext-ui.spec.ts`**(내비 '날씨'·홈 glance·`/ext/kma` 렌더 + **redis 이벤트 주입→WS `ext_state_changed`→무리로드 refetch** — 센티널 -88.8°C, relay 대역 직주입·kma→relay 는 D20 기실증) 2/2 + **기존 시드-스택 스위트 회귀 22/22**(web-admin·web-user·wallpad) | ✅ |

