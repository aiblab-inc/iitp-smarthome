---
title: "OmniHub 시스템 설계서"
subtitle: "스마트홈 LLM Agent 플랫폼 — 2026 과제 중간보고 산출물 ①"
version: "0.1 (초안)"
---

# OmniHub 시스템 설계서

| 항목 | 내용 |
|---|---|
| 문서 구분 | 중간보고 제출 산출물 ① 시스템 설계서 |
| 대상 범위 | OmniHub 전체 — **구현·검증이 완료된 범위만** 기술 (§1.3 참조) |
| 독자 | 중간보고 심사위원 |
| 연계 문서 | ② 인터페이스·데이터 설계서 · ③ AI Agent 설계서 · ④ 보안 설계서 · ⑤ 시험 결과서 · ⑥ 구현 현황 보고서 |
| 원천 | 저장소 `DESIGN.md` 및 `design/` 하위 상세 설계 (본 문서는 심사용 요약·재구성본) |

---

## 1. 개요

### 1.1 목적

OmniHub는 아파트 한 세대의 가족이 **자연어로 집을 제어하고 자동화**하도록 하는 스마트홈 LLM Agent 시스템이다. 사용자는 "거실 조명 켜줘", "누수가 감지되면 급수 밸브를 잠가줘"와 같이 말하고, 시스템은 이를 해석해 Matter 표준 기기를 제어하거나 자동화 규칙으로 등록한다.

### 1.2 설계 전제

| 전제 | 내용 | 설계에 미친 영향 |
|---|---|---|
| 단일 세대 | 한 세대의 가족(대표거주자 + 세대원)만 대상. 다세대·클라우드 멀티테넌시 없음 | 권한 모델 단순화(거주자/고위험 2단계), 세대 데이터는 단일 DB |
| 온프레미스 | 단일 어플라이언스(미니 PC)에서 전 서비스 구동 | 클라우드 의존 배제, 컨테이너 단일 스택(docker-compose) |
| 로컬 추론 | LLM을 세대 내 호스트에서 추론 | 대화·재실·센서 데이터가 세대 밖으로 나가지 않음 |
| 표준 기기 | Matter 표준 기기 직접 제어 | 제조사 클라우드 비의존, 23종 클러스터 지원 |

### 1.3 문서 범위

- **포함:** 구현되어 동작이 확인된 기능. 코어 서비스 7종(Gateway, Agent, Matter Hub, Scheduler, Supervisor, relay, ext-tools), 메신저 어댑터, 확장 서비스 체계와 KMA 레퍼런스 확장, 웹·월패드 프론트엔드, 인증·보안 구조.
- **제외:** 설계는 되었으나 구현이 끝나지 않은 항목은 본 문서에서 기술하지 않고, 구현 현황 보고서(⑥)의 "잔여 과제"에서 다룬다. 해당 항목은 다음과 같다.
  - 모바일 앱(Capacitor) 클라이언트
  - 평면도의 후속 항목(작도 템플릿 2경로, 기기 아이콘 세트, 템플릿 자산)
  - 메신저 봇 토큰 동적 프로비저닝(Supervisor `managed` 클래스)
- 용어
  - **HomeContext**: Agent가 추론에 쓰는 세대 상태 스냅샷(기기·공간·재실·확장 상태)
  - **Fast-Path**: 정규식 기반의 무(無)LLM 즉시 처리 경로
  - **확장(Extension)**: 외부 도메인(예: 기상)을 Agent에 연결하는 교체 가능한 컨테이너 어댑터

---

## 2. 시스템 구성

### 2.1 설계 원칙

1. **하이브리드 통신** — 동기 RPC는 gRPC, 비동기 이벤트와 공유 캐시는 Redis로 분리한다. 응답이 필요한 호출(제어·대화)과 방송성 데이터(기기 상태 변경)의 성격이 달라 한 가지 수단으로 통일하지 않는다.
2. **단일 정본 + 파생 캐시** — 각 데이터는 한 서비스(SQLite/DuckDB)가 정본을 소유하고, Redis는 재구축 가능한 캐시·전송 계층으로만 쓴다. Redis는 의도적으로 비영속이다.
3. **교체 가능한 경계** — LLM 서빙은 OpenAI 호환 HTTP, 확장은 manifest 계약, 기기 어댑터는 Matter 표준으로 경계를 둔다.
4. **무LLM 우선** — 정형 명령은 LLM을 거치지 않고 처리하고, 해석이 필요한 발화만 LLM 경로로 보낸다.
5. **격리는 네트워크로** — 서비스 간 신뢰 경계는 컨테이너 네트워크 멤버십으로 강제한다.

### 2.2 전체 구성도

```mermaid
graph LR
  subgraph CL["클라이언트"]
    WEB["웹 · 월패드"]
    TG["Telegram / Discord"]
  end
  subgraph AUTHN["auth-net"]
    TYK["Tyk<br/>JWT 검증 · 헤더 주입"]
  end
  subgraph CORE["core-net (제어망)"]
    GW["Gateway"]
    AG["Agent<br/>LangGraph"]
    MAT["Matter Hub"]
    SCH["Scheduler"]
    EXT["ext-tools"]
    MSG["Messenger"]
    SUP["Supervisor"]
    RDS[("Redis")]
    DB[("SQLite / DuckDB")]
  end
  subgraph EXTN["ext-net (확장망)"]
    RLY["relay"]
    KMA["확장 (KMA 등)"]
  end
  LLM["LM Studio<br/>qwen3.5 9B"]
  DEV["Matter 기기"]

  WEB -->|HTTPS / WSS| TYK --> GW
  TG -->|S2S| MSG
  GW <-->|gRPC| AG
  MSG -->|gRPC| AG
  AG -->|gRPC| MAT
  AG -->|gRPC| EXT
  AG -->|HTTP| LLM
  MAT --> DEV
  GW -->|gRPC| SUP
  SUP -->|제어| KMA
  KMA -->|gRPC| RLY
  RLY -->|쓰기 중계| RDS
  MAT -.->|이벤트| RDS
  SCH -.->|이벤트| RDS
  RDS -.->|구독| AG
  RDS -.->|구독| GW
  AG --- DB
```

*그림 1. OmniHub 전체 구성도*

실선은 gRPC·HTTP 동기 호출, 점선은 Redis 이벤트를 나타낸다. 외부 요청은 Tyk를 거쳐 Gateway로만 진입하며, 확장은 relay를 통해서만 Redis에 쓴다.

### 2.3 서비스 구성

| 서비스 | 언어 | 책임 | gRPC 주소 |
|---|---|---|---|
| Tyk API Gateway | (제품) | 외부 진입점. JWT 서명 검증, 위조 `X-User-*` 헤더 제거, 신뢰 헤더 주입 | — |
| **Gateway** | Go | WebSocket/REST 서버, 요청 gRPC 프록시, 공간·기기 등록·세대 설정(SQLite 소유), 재실 판정, 확장 UI 데이터 제공 | `gateway:50051` |
| **Agent** | Python (LangGraph) | LLM 추론, 대화 상태, 자동화 판단 엔진, HomeContext, Fast-Path | `agent:50052` |
| **Matter Hub** | Node.js (matter.js 0.17.x) | Matter 기기 커미셔닝·제어·속성 구독, 가용상태 정규화 | `matter:50053` |
| **ext-tools** | Python | 외부 도구 어댑터 호스트(자격 증명 격리, SSRF 방어, 어댑터별 레이트리밋). 현재 등록된 도구는 Kakao 장소 검색 1종 | `ext-tools:50054` |
| **relay** | Go | 확장의 Redis 쓰기를 토큰 검증 후 중계(확장은 Redis 직접 접근 불가) | `relay:50055` |
| **Scheduler** | Go | 10초 주기 틱으로 시간 트리거 발화 (gRPC 서버 없음) | — |
| **Supervisor** | Go | 확장 컨테이너 생명주기 제어, 전 스택 컨테이너 read-only 관찰 | gRPC |
| **Messenger** | Python | Telegram·Discord 어댑터 (인바운드 대화, 아웃바운드 알림) | — |
| 확장(KMA) | Python | 기상청 API 폴링, 날씨 상태를 Agent에 공급 | `{name}:{port}` |

- 구현 언어를 Go / Python / Node.js로 나눈 이유: 제어 평면(gateway, scheduler, supervisor, relay)은 고동시성·컨테이너 SDK가 중요해 Go, LLM·데이터 분석은 생태계가 풍부한 Python, Matter 프로토콜은 참조 구현이 있는 Node.js(matter.js)를 사용한다.
- 모노레포 구성: `services/`(코어 서비스), `extensions/`(확장), `packages/`(proto, 공유 라이브러리, 공유 UI), `frontend/`(web, wallpad), `tools/`(시드·시뮬레이터·벤치 하네스).

### 2.4 통신 방식

| 구분 | 수단 | 용도 | 특징 |
|---|---|---|---|
| 동기 RPC | gRPC (TCP, `service-name:port`) | 대화(Chat), 기기 제어, 도구 호출, 확장 관리 | 대화는 Server Streaming으로 응답을 연결 내에서 실시간 전달 |
| 비동기 이벤트 | Redis Pub/Sub | 기기 속성 변경, 트리거 발화, 규칙 갱신, 확장 상태 갱신 신호 | 방송형·유실 허용 |
| 중요 알림 | Redis Stream | critical 알림 | 소비자 재시작에 대해 무손실 |
| 공유 상태 | Redis Hash | 기기 속성·공간·프로필 미러, 확장 상태 | 정본은 DB, 재구축 가능 |

세부 규격(채널·키·메시지)은 ② 인터페이스·데이터 설계서에서 다룬다.

---

## 3. 핵심 기능과 동작 흐름

### 3.1 자연어 기기 제어

1. 사용자가 웹·월패드에서 발화한다(WebSocket, JWT 인증).
2. Tyk가 JWT를 검증하고 신뢰 헤더를 주입해 Gateway로 전달한다.
3. Gateway가 Agent의 `Chat` RPC(Server Streaming)를 호출한다.
4. Agent는 **Fast-Path 파서**로 먼저 판정한다.
   - 정형 명령("불 꺼줘")은 LLM 없이 즉시 Matter Hub에 제어를 요청한다.
   - 모호·복합·예약 의도 발화는 LLM 그래프(`chat_graph`)로 넘긴다.
5. LLM 경로에서는 `control_device` 도구로 Matter Hub에 제어를 요청한다. 다중 기기는 한 번의 호출(`targets[]`)로 묶는다.
6. Matter Hub가 기기를 제어하고 속성 변경을 Redis에 발행·캐시한다.
7. Gateway가 변경 이벤트를 구독해 WebSocket으로 클라이언트에 푸시하고, 화면이 동기화된다.
8. Agent의 응답 문장이 스트리밍으로 전달된다.

```mermaid
sequenceDiagram
  actor U as 사용자
  participant T as Tyk
  participant G as Gateway
  participant A as Agent
  participant M as Matter Hub
  participant R as Redis
  U->>T: 발화 (WSS, JWT)
  T->>G: 신뢰 헤더 주입 후 전달
  G->>A: Chat RPC (Server Streaming)
  alt 정형 명령 (Fast-Path)
    A->>M: 제어 요청 (무LLM)
  else 모호 / 복합 발화
    A->>A: LLM 추론 (chat_graph)
    A->>M: control_device
  end
  M->>R: 속성 변경 발행 + 캐시 갱신
  R-->>G: 변경 이벤트
  G-->>U: 기기 상태 푸시 (WebSocket)
  A-->>G: 응답 문장 스트리밍
  G-->>U: 응답 전달
```

*그림 2. 자연어 기기 제어 시퀀스*

- 클라이언트는 낙관적 UI로 즉시 반영하고, 2초 안에 실제 상태 확인이 없으면 롤백한다.
- 제어 값은 호출자가 자연 단위(°C, %)로 전달하고 라우터가 Matter 단위로 변환·범위 검증한다.

### 3.2 자동화 규칙

세 경로(대화 중 등록, 사용자 직접 등록, 능동 제안)를 하나의 규칙 모델로 관리한다. 정본은 Agent SQLite다.

| 구분 | 종류 |
|---|---|
| 트리거 | `cron`(반복 크론), `datetime`(특정 시각), `rrule`(반복 규칙), `event`(기기·홈·확장 속성 조건), `absence`(기기 무활동) |
| 액션 클래스 | `control`(LLM이 자연어 지시를 재해석해 제어), `direct_control`(검증된 명령 시퀀스를 무LLM으로 즉시 실행), `notify`(템플릿 알림) |

- 시간형 트리거는 Scheduler가 10초 틱으로 발화하고, 이벤트형은 Agent가 Redis 이벤트를 실시간으로 평가한다.
- **200ms Debounce**(반응형 이벤트 과발화 억제)와 **60초 Cooldown**(모든 트리거 공통)을 적용한다.
- Scheduler는 재기동 시 과거 시점을 소급 발화하지 않는다(무소급 타이머 + 자가 치유).

### 3.3 LLM 그래프 분기

| 진입점 | 그래프 | 상태 | 응답 |
|---|---|---|---|
| 사람 발화 | `chat_graph` | 세션별 체크포인트(SQLite) 유지 | 스트리밍 |
| 무인 이벤트(규칙 발화) | `automation_graph` | 무상태 | 단발 |
| 시간 배치 | `analysis_graph` | 무상태, 읽기 전용 | 제안 생성 |

자세한 구조는 ③ AI Agent 설계서에서 다룬다.

### 3.4 기기 관리 (Matter)

- 커미셔닝: 60초 타임아웃, 실패 시 이벤트 발행. Multi-Admin(OpenCommissioningWindow)으로 타 플랫폼과 기기 공유가 가능하다.
- 지원 클러스터 23종: 조명·디밍·색상, 스위치, 온습도·재실·조도·공기질 센서, 전력 계측, 냉난방, 팬, 도어락(게스트 임시 PIN), 급수 밸브, 블라인드, 세탁·건조 가전 등.
- **가용상태 정규화**: 노드·브리지·저전력(ICD) 신호를 `online` / `offline` / `sleeping` 3-상태로 통일해 Agent는 받은 값을 그대로 쓴다.
- 신규 기기 타입은 재배포 없이 런타임에 인식한다(동적 카탈로그).

### 3.5 센서 이력 조회

기기 상태 변화는 Agent의 DuckDB에 시계열로 적재(365일)되고, 11종 메트릭으로 정규화된다. LLM은 `query_sensor_history` 단일 도구로 집계 요약만 받아 토큰 소비를 줄인다("지난주 안방 평균 온도").

### 3.6 확장 서비스

- 확장은 독립 OCI 컨테이너이며, 거주자가 설치·활성화·비활성화하고 제거는 고위험(critical) 권한이 필요하다.
- Supervisor가 컨테이너 런타임을 제어하고, 확장의 상태·이벤트 발행은 relay가 토큰 검증 후 Redis에 중계한다. 확장은 Redis와 LLM에 직접 접근하지 않는다.
- **레퍼런스 확장 KMA(기상청)**: 기상 API 폴링 → relay → Redis → `HomeContext.extensions["kma"]` → LLM 추론(절전 제안·날씨 응답)까지 전 구간을 실측 검증했다.
- **확장 전용 UI**: 확장은 manifest에 선언적 UI(위젯 4종: text·stat·list·chart)만 기술하고, 렌더링은 1st-party 렌더러가 전담한다. 확장 UI는 표시 전용이며 확장 도구를 직접 실행하지 못한다.

### 3.7 메신저

- 인바운드: Telegram/Discord 메시지 → 신원 확인 → Agent `Chat` 호출 → 응답 회신.
- 아웃바운드: 자동화·Agent 알림을 Redis에 발행 → Messenger 구독 → 발송. 일반 알림은 Pub/Sub, critical 알림은 Stream으로 보장한다.
- 메신저 경로는 거주자(`resident`) 권한으로 고정되며 고위험 동작은 구조적으로 제외된다.

---

## 4. 데이터 설계 개요

| 저장소 | 소유 서비스 | 내용 | 보존 |
|---|---|---|---|
| `gateway.db` (SQLite) | Gateway | 공간, 기기 등록(라벨·공간), 세대 정보(주소·좌표·타임존), 초기 설정 상태, 재실 기기, 평면도와 기기 핀 좌표 | 영구 |
| `agent.db` (SQLite) | Agent | 자동화 규칙, 실행 이력(6개월), 제안(30일), 대화 체크포인트(1년) | 항목별 |
| `agent.duckdb` | Agent | 기기 상태 시계열(1년), 확장 로그(6개월), 센서 뷰 | 파생·재생성 |
| `matter.db` | Matter Hub | 패브릭·노드 스토리지 | 영구 |
| Redis `omnihub-redis` | — | 실시간 기기 속성, 공간·프로필 미러, 이벤트 | **비영속(캐시)** |

- 사용자·가족 정보는 인증 플랫폼(aib-auth)이 정본이고 OmniHub는 로컬 `users` 테이블을 두지 않는다(Redis 미러만 참조). 데이터 중복과 동기화 오류를 원천 차단하기 위한 결정이다.
- Redis 유실은 DB 정본으로부터 재구축된다. 정본이 없는 critical 알림 Stream은 Redis 생존 범위에서만 무손실이 보장됨을 명시적으로 수용했다.
- DB 스키마와 Redis 키 상세는 ② 인터페이스·데이터 설계서에서 다룬다.

---

## 5. LLM 인프라

| 항목 | 내용 |
|---|---|
| 서빙 | 호스트의 LM Studio(OpenAI 호환 HTTP, `:1234`) |
| 기본 모델 | qwen3.5 9B (MLX), `LLM_MODEL` 환경 변수로 교체 |
| 프롬프트 | 정적부 영어(`LLM_PROMPT_LANG=en`) 고정 |
| 추론 모드 | thinking 오프(`LLM_REASONING_EFFORT=none`) |
| 경계 | Agent 내부 드라이버만 LLM과 통신. 타 서비스는 gRPC로 Agent만 호출 |

- 모델은 5종을 실측 비교해 선정했고, 서빙 백엔드(Ollama → LM Studio)·모델·추론 모드를 교체할 때 애플리케이션 코드 변경이 없었다(환경 변수·파라미터 수준).
- 선정 근거·벤치 결과는 ⑤ 시험 결과서에서 다룬다.
- 의존 서비스 생존에 따라 LLM 도구를 동적으로 제한한다(Matter 정지 시 `control_device` 제외, Scheduler 정지 시 예약 경고).

---

## 6. 보안 구조 요약

상세는 ④ 보안 설계서에서 다룬다.

- **경계 인증**: 모든 외부 요청은 Tyk를 거친다. Tyk가 RS256 JWT 서명을 검증하고, 외부에서 들어온 `X-User-*`·`X-Request-Id` 헤더를 제거한 뒤 신뢰 헤더를 주입한다.
- **인가**: JWT scope 2단계 — `omnihub:resident`(거주자 기본)와 `omnihub:critical`(고위험 승격). 확장 제거 등 고위험 동작은 승격이 필요하다.
- **인증 플랫폼**: 자체 JWT 발급 없이 aib-auth와 연동한다(로그인 식별자 username, refresh token은 httpOnly 쿠키).
- **네트워크 격리**: `auth-net` / `core-net` / `ext-net` 세 네트워크를 분리한다. 제어망 Redis와 대부분의 코어 gRPC는 `core-net` 전용이라 인증망·확장에서 도달할 수 없다. 확장의 도구를 호출하는 Agent만 `ext-net`에도 속한다.
- **이중 Redis**: 인증용과 제어용을 물리적으로 분리해 인증망 침해가 제어망으로 번지지 않게 한다.
- **확장 격리**: 확장은 별도 네트워크에서 relay를 통해서만 쓰기가 가능하고, LLM에 직접 접근할 수 없다.

---

## 7. 신뢰성·운영 설계

| 항목 | 설계 |
|---|---|
| 프로세스 관리 | docker-compose 단일 스택, `restart: unless-stopped` (상시 서비스 14종) |
| 기동 순서 | `depends_on` + healthcheck (Redis healthy 후 종속 서비스 기동) |
| Redis 장애 | startup 의존·runtime 저하 동작을 서비스별로 정의(재연결 자가 치유, 소유 키 멱등 재미러, 구독 루프 지속) |
| 상태 복구 | Agent 재기동 시 Redis·DB에서 HomeContext 자가 치유, 기기 상태 능동 스캔 |
| 생존 신호 | 각 서비스 5초 주기 heartbeat(TTL 15초). Gateway가 `/api/health/services`로 집계 |
| crash-loop 가시성 | Supervisor가 전 컨테이너 재시작 횟수를 read-only로 관찰, 연속 증가 시 `container.crash_loop` 로그 이벤트 발행 |
| 로깅 | 3개 언어 공유 로거, JSON 구조화(`ts`, `level`, `service`, `trace`, `msg`), 요청·상관 ID 전파 |
| 백업 | 핵심 SQLite 일 1회 무중단 백업, 7일 보존 |
| 타임아웃·에러 | gRPC 네이티브 타임아웃, 클라이언트 재시도 정책, Tool 호출 실패 피드백과 무한 루프 차단 |

### 7.1 배포 구성

- **개발**: `docker-compose.yml` 단일 파일. 시뮬레이터(matter-sim)가 가상 Matter 기기 15대를 제공한다.
- **운영(설계 확정, override 파일 작성은 배포 트랙)**: 실 Matter 기기는 LAN 멀티캐스트(mDNS)로 접근해야 하므로 운영에서는 Matter Hub만 호스트 네트워크로 구동하도록 설계했다. 이에 따른 격리 완화(Redis loopback 발행, 호스트 방화벽 필요)는 설계에서 명시적으로 수용했다. 실기기 커미셔닝은 별도 경로(안드로이드 on-network)로 검증했다.
- 권장 사양(목표): 6코어급 CPU, GPU 또는 NPU, RAM 32GB, NVMe 1TB. 현재 실측 환경은 Apple Silicon 호스트 + MLX 서빙이며 목표 사양 환경에서의 실측은 별도 일정이다(⑥ 참조).

---

## 8. 클라이언트

| 클라이언트 | 구성 | 특징 |
|---|---|---|
| 웹(관리자/사용자) | React SPA, 역할·scope 기반 라우팅 | 대화 중심 홈(대화 + 공간별 기기 2-pane, 그리드와 평면도 전환), `/admin/*` 관리 화면(공간·평면도 편집 포함), 확장 전용 화면, 대화 이력, 초기 설정 마법사 |
| 월패드 | React, 싱글 캔버스 와이드 그리드 | 거치형 단말. 공간 평면도 위의 기기 핀 직접 제어(평면도가 없으면 그리드), 기기 제어는 네트워크 게이트 + 기기 토큰(무인증), 대화는 세대원 선택 + PIN, 온스크린 키패드(키보드 비의존) |
| 공유 UI | `@omnihub/ui` | 두 클라이언트가 소비하는 공통 컴포넌트·WS 라우터·확장 UI 렌더러 |

- 화면 구성도는 부록 A에 수록한다(실동작 캡처).
- 실시간 갱신은 WebSocket으로 기기 상태 변경을 0.1초 내 반영한다.

---

## 9. 설계 품질 보증

- 설계 항목(D1~D32)은 확정 후 코드와 대조해 정합성을 감사했다(코드-설계 정렬 백로그, 서비스별 임무 수행성 점검, 외부 의존 실현 가능성 검증).
- 라이브 E2E 검증에서 발견된 갭(콜드스타트 후발 접속, 재미러 완전성 등)은 설계에 환류했다.
- 브라우저 E2E는 Playwright 하네스로 자동화되어 있다. 결과는 ⑤ 시험 결과서에서 다룬다.

---

## 부록 A. 화면 구성

가동 중인 스택에서 캡처한 실동작 화면이다. 기기 15대는 시뮬레이터(matter-sim)로 구동했다.

![웹 홈 — 대화와 공간별 기기 2-pane](../presentation/screenshots/web-01-home.png)

![기기 상세 — 기기가 가진 능력만 노출](../presentation/screenshots/web-02-device-detail.png)

![자연어 제어 — 응답 문장, 액션 카드, 기기 카드 동시 갱신](../presentation/screenshots/web-03-chat-control.png)

![자동화 — 대화로 등록한 규칙](../presentation/screenshots/web-04-automation.png)

![월패드 — 공간 탭과 기기 그리드](../presentation/screenshots/wp-02-grid.png)

![월패드 — 온스크린 PIN 키패드](../presentation/screenshots/wp-04-pinpad.png)

## 부록 B. 서비스 포트·네트워크 요약

| 네트워크 | 구성원 |
|---|---|
| `auth-net` | Tyk, auth-server, auth-redis, web, **gateway(듀얼홈)** |
| `core-net` | gateway(듀얼홈), agent, matter(개발 환경), scheduler, ext-tools, supervisor, messenger, omnihub-redis, **relay(듀얼홈)** |
| `ext-net` | 확장 컨테이너, relay(듀얼홈), agent(듀얼홈), 인터넷 NAT |

듀얼홈 서비스(gateway, relay, agent)가 두 네트워크 사이의 유일한 통로다.
