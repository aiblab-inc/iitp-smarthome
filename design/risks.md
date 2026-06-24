# 개발 위험 요소 및 주의사항

> 기준 아키텍처: Redis(TCP) + gRPC(TCP `service-name:port`) — 전면 컨테이너화, 격리=네트워크 세그멘테이션 (v3.0)

---

## 우선순위 범례

| 기호 | 의미 |
|---|---|
| 🔴 즉시 | 코드 작성 전 반드시 확정. 나중에 수정 시 대규모 변경 필요 |
| 🟠 초기 스프린트 | 첫 통합 테스트 전 해결 |
| 🟡 구현 중 | 해당 기능 구현 시 함께 처리 |
| 🟢 장기 | 초기 버전 이후 개선 |

---

## 항목 목록

| # | 항목 | 우선순위 | 상태 |
|---|---|---|---|
| R01 | passcode 해싱 방식 미확정 | 🔴 즉시 | ✅ 해결 |
| R02 | `control_device` 입력값 범위 검증 부재 | 🔴 즉시 | ✅ 해결 |
| R03 | HomeContext 동시 접근 — asyncio 전용 선언 필요 | 🔴 즉시 | ✅ 해결 |
| R04 | JWT 시크릿 관리 방식 미확정 | 🟠 초기 스프린트 | ⛔ OBSOLETE (superseded by D9) |
| R05 | systemd unit 설계 미확정 (`/var/run` 재부팅 소멸) | 🟠 초기 스프린트 | ✅ 해결 |
| R06 | AutomationEngine cooldown 미정 | 🟠 초기 스프린트 | ✅ 해결 |
| R07 | 자동화 규칙 자연어 저장의 비결정성 | 🟠 초기 스프린트 | ✅ 해결 |
| R08 | Agent 재시작 후 기기 상태 공백 | 🟡 구현 중 | ✅ 해결 |
| R09 | matter.db 손상 복구 — 백업 전략 미정 | 🟡 구현 중 | ✅ 해결 |
| R10 | Scheduler timezone 미명시 | 🟡 구현 중 | ✅ 해결 |
| R11 | Gateway req_id 맵 메모리 누수 | 🟡 구현 중 | ✅ 해결 |
| R12 | LLM Tool call 실패율 — 소형 모델 검증 미정 | 🟡 구현 중 | ✅ 해결 |
| R13 | OTP 유효 시간 및 단회 사용 보장 미정 | 🟡 구현 중 | ✅ 해결 |
| R14 | DB 스키마 마이그레이션 전략 미정 | 🟡 구현 중 | ✅ 해결 |
| R15 | datetime 단발성 트리거 유실 수용 여부 미결 | 🟡 구현 중 | ✅ 해결 |
| R16 | manifest 등록 인증 없음 | 🟢 장기 | ✅ 해결 |
| R17 | 모니터링 / 구조화 로그 미정 | 🟢 장기 | ✅ 해결 |
| R18 | matter.js 버전 고정 — 표준 업그레이드 대응 | 🟢 장기 | ✅ 해결 |
| R19 | DuckDB `sensor_view` 캐스팅 에러 및 데이터 정합성 위험 | 🔴 즉시 | ✅ 해결 |
| R20 | Event Storm 완화용 Debounce 정책의 구체성 누락 | 🟠 초기 스프린트 | ✅ 해결 |
| R21 | Gateway `req_id` 맵 메모리 누수 방지용 Single-Worker 제약 | 🔴 즉시 | ✅ 해결 |
| R22 | LangGraph `SqliteSaver` 체크포인트 스키마 관리 방안 부재 | 🟠 초기 스프린트 | ✅ 해결 |
| R23 | 소켓 바인딩 미세 오차 및 Slow Joiner 타이밍 예외 | 🟠 초기 스프린트 | ✅ 해결 |
| R24 | gRPC 커넥션 유실·재기동 시 Broken Pipe 위험 (TCP) | 🟠 초기 스프린트 | ✅ 해결 |
| R25 | Redis 공유 메모리 SPOF 및 프로세스 생명주기 의존성 | 🟠 초기 스프린트 | ✅ 해결 |
| R26 | ICD(배터리 슬리핑) 기기 — matter.js check-in 미구현으로 신뢰 제어 불가 | 🟡 구현 중 | ⛔ 미지원으로 정리(upstream 대기) |

---

## R01 — passcode 해싱 방식 미확정 🔴

**결정:** bcrypt (`passlib[bcrypt]`, rounds=12) 해싱. `$2b$12$...` 형식의 솔트 포함 해시 문자열로 저장.

---

## R02 — `control_device` 입력값 범위 검증 부재 🔴

**결정:** Matter gRPC 호출 직전, `HomeContext` Redis 캐시 데이터와 메타데이터(min, max, enum)를 기반으로 런타임 검증. 위반 시 gRPC 호출 없이 즉시 Reject 피드백을 LLM에 반환.

---

## R03 — HomeContext 동시 접근 — asyncio 전용 선언 필요 🔴

**결정:** Redis 통신은 `asyncio` 기반 비동기 드라이버 전용 사용. Redis Pub/Sub 이벤트 수신 시 메모리 캐시 갱신 경로에 `await`를 두지 않아 GIL 수준에서 원자적 갱신 보장.

---

## ~~R04 — JWT 시크릿 관리 방식 미확정~~ 🟠 ⛔ OBSOLETE

~~**결정 내용**: HS256 알고리즘과 대칭키 방식을 채택하고, 키는 환경변수 `JWT_SECRET`을 통해 관리.~~

**OBSOLETE** — superseded by D9 ([auth.md](auth.md) §1, §2 참조).

OmniHub는 JWT를 자체 발급하지 않는다. JWT 서명·검증은 `auth-core` RS256 JWKS 키페어에 위임되며(auth.md §1), OmniHub 자체 JWT 발급이 전면 배제(auth.md §2)되어 HS256 대칭키(`JWT_SECRET`) 방식이 무효화된다.

---

## R05 — systemd unit 설계 미확정 (`/var/run` 재부팅 소멸) 🟠

**결정(2026-06-24 compose 모델 재정합, D12):** 런타임/소켓 디렉터리는 **컨테이너 내부 경로 + named volume·tmpfs**로 둔다 — 호스트 `/var/run` 재부팅 소멸 문제 자체가 소멸(디렉터리가 컨테이너 생명주기에 종속). 코어 간 통신은 compose 네트워크 TCP. 구 systemd `RuntimeDirectory`/`RuntimeDirectoryPreserve` 결정은 폐기.

---

## R06 — AutomationEngine cooldown 미정 🟠

**결정:** 센서 이벤트 및 scheduler 타이머 발화 전체를 아우르는 **60초 고정 Cooldown** 정책. 인메모리 딕셔너리로 검사 주기 통제.

---

## R07 — 자동화 규칙 자연어 저장의 비결정성 🟠

**결정:** 자연어 규칙 저장 기조 유지. `automation_graph` 실행 temperature를 `0.0`으로 완전 고정하여 동일 조건 하에서 결정론적 Tool call 수행.

---

## R08 — Agent 재시작 후 기기 상태 공백 🟡

**결정:** 재시작 워밍업 시 Redis Shared Cache의 `HGETALL`로 1초 이내 기기 최신 속성 상태를 자가 치유(Self-Healing) 복구.

---

## R09 — matter.db 손상 복구 — 백업 전략 미정 🟡

**결정:** 매일 03:00에 `matter.db`, `gateway.db`, `agent.db` 3가지 핵심 파일을 `sqlite3 .backup` 방식으로 무중단 백업, 7일치 이력 보존. 스케줄=호스트 cron 또는 백업 사이드카(구 `systemd.timer`는 compose 모델로 전환, D12).

---

## R10 — Scheduler timezone 미명시 🟡

**결정:** Scheduler `config.yaml`의 `scheduler.timezone`에 타임존(기본값 `Asia/Seoul`) 강제 정의. 모든 naive datetime 파싱의 기준 시간대로 통일하여 서버 localtime 의존성 제거.

---

## R11 — Gateway req_id 맵 메모리 누수 🟡

**결정:** gRPC Server Streaming 방식 도입으로 스트림 연결 수명 주기와 함께 토큰 수명이 소멸. 인메모리 req_id 맵 및 누수 현상이 구조적으로 전면 제거됨.

---

## R12 — LLM Tool call 실패율 — 소형 모델 검증 미정 🟡

**결정:** `tool_call_count` 변수를 State에 영구 적재. 누적 3회 이상 시 루프 강제 차단. 소형 모델 폭주 방어.

---

## R13 — OTP 유효 시간 및 단회 사용 보장 미정 🟡

**결정:** `auth-core` OTT 엔진 사용. `verifyOneTimeToken` S2S API 호출 시 검증 직후 즉시 소멸 (Single-use). 유효 시간은 auth-core 설정값.

---

## R14 — DB 스키마 마이그레이션 전략 미정 🟡

**결정:** Alembic 오버헤드 배제. `schema_migrations` 버전 제어 테이블과 기동 시 실행되는 `apply_migrations(conn)` 멱등성 스크립트로 Gateway/Agent 각자 관리.

**경계 (durable→마이그레이션 / 휘발·파생→재생성, D23-2 G7 확정):**
- **마이그레이션 보존(durable 사용자 데이터)**: Gateway SQLite 전체(households·spaces·devices·members·presence_devices) + Agent SQLite `automation_rules`(사용자 생성 규칙 — seed_key 無=유저작성). 릴리스 후 스키마 변경은 순번 마이그레이션으로만.
- **재생성(휘발·파생)**: Agent SQLite `checkpoints`(LangGraph — R22 Auto-Truncate) · Agent DuckDB(`device_state_log` 7일 롤링 · `sensor_view` 파생 뷰) → DROP&CREATE. 마이그레이션 머신 부재는 정상.

**dev/prod 위상:** "Greenfield=하위호환 미고려"는 **개발 중 구舊 설계 미지원**을 뜻할 뿐, 배포된 세대의 durable 데이터 파기를 허가하지 않는다. **릴리스前 dev·D22는 DROP&CREATE 허용**(prod 데이터 0) → 그 결과 스키마가 곧 **마이그레이션 v1 baseline**으로 동결. 이후 durable 테이블은 마이그레이션.

---

## R15 — datetime 단발성 트리거 유실 수용 여부 미결 🟡

**결정:** Scheduler 기동 시 `at < now` 과거 데이터 필터링으로 소급 발화 차단. 크래시 다운 시 유실 처리는 명시적 시스템 사양(Graceful ignore)으로 수용.

---

## R16 — manifest 등록 인증 없음 🟢

**결정(갱신 2026-06-11, D20 확장 생명주기 반영):** 등급별 이원 인가. (기존 하드코딩 5개 목록 `gateway,matter,weather,scheduler,ext-tools`은 폐기 — 코어/확장 혼재 + 동적 확장 불가)

- **코어 서비스** (`gateway`·`matter`·`scheduler`·`ext-tools`): **정적 인가**. `omnihub:sys:services` 직접 등록 허용(고정 인프라·배포 신뢰). 단 `gateway`(엣지)·`agent`(허브)는 미등록 — extension-contract §3.2.
- **확장 서비스** (`kma` 및 3rd-party 도메인 확장): **Supervisor + relay 이중 인가**. 확장 컨테이너는 Redis 직접 접근이 없고(D5), `sys:services` 등록은 Supervisor 단독 writer(확장 공통). relay는 데이터 평면(publish_state·emit_event·heartbeat)에서 신원 토큰을 검증하여 **프로비저닝+enabled 카탈로그 항목에 해당하는 키만** 쓰도록 인가한다.

→ 확장은 `omnihub:sys:services`에 **직접 쓰지 못하고**(Supervisor 단독), 데이터 평면도 relay 인가로 제한되므로 "인증 없음" 리스크가 구조적으로 제거되고, 동시에 동적 확장 등록이 가능해진다. 상세 `design/extension-lifecycle.md` §5·§9, `DESIGN.md` D20.

---

## R17 — 모니터링 / 구조화 로그 미정 🟢

**결정:** Python 마이크로서비스 공통으로 `structlog` 구조화 로깅 채택. stdout → **컨테이너 로그(Docker 로깅 드라이버 `json-file`/`journald`가 수집, D12 compose 모델)**에 JSON 포맷 적재. 핵심 메트릭(`llm_call`, `tool_call` 등) 트래킹.

> **로그 sink·관측 정본 (2026-06-18 — `ipc-contracts.md §8.5·§8.6`):** 3개 언어 공유 logger(Go slog / Python structlog / Node pino) 모두 **stdout JSON** 출력 — 영속은 런타임 위임(컨테이너 로그 드라이버/journald가 서비스별 파일 누적, 앱은 파일 직접 미작성). **상주 로그집계·관측 스택(Loki/ELK/OTel) 미도입.** 레이턴시 분석은 **계측(상시 `duration_ms`/`hop` 로그 필드) + 분석(dev/test 임시: DuckDB `read_json_auto` 로그파일 질의 / 또는 ephemeral Loki+Grafana debug profile)**으로 처리. 정본 = `ipc-contracts §8.6`.

---

## R18 — matter.js 버전 고정 — 표준 업그레이드 대응 🟢

**결정:** `@matter/*` 버전은 caret 범위로 패치 자동 흡수(0.17.x 라인). 마이너/패치 호환성 확보, 메이저 전환은 별도 검토. **범위 정본은 svc-matter DM1**(여기서 정확 패치를 표기하지 않아 패치 릴리스 시 무수정).

---

## R19 — DuckDB `sensor_view` 캐스팅 에러 및 데이터 정합성 위험 🔴

**결정:**
- `device_state_log` 적재 전 Python 적재 모듈단에서 raw numeric 수치를 float 형변환하여 타입 충돌 원천 차단.
- `sensor_view`에 `TRY_CAST` 오류 세이프 파싱 함수 바인딩. 타입 충돌 발생 시 전체 뷰 쿼리 실패 방지.

---

## R20 — Event Storm 완화용 Debounce 정책의 구체성 누락 🟠

**결정:** Matter 서비스로부터 실시간 속성이 폭주 시, Agent Redis SUBSCRIBE 입구 레벨에서 동일 기기/속성에 대해 **200ms 최소 디바운스 디스패치** 필터 적용. `AutomationEngine` CPU 병목 방지.

---

## R21 — Gateway `req_id` 맵 메모리 누수 방지용 Single-Worker 제약 🔴

**결정:** Uvicorn 구동 스펙에 `--workers 1` 제약 강제 명시. 멀티 프로세스 구동 시 인메모리 상태 파편화 원천 차단.

---

## R22 — LangGraph `SqliteSaver` 체크포인트 스키마 관리 방안 부재 🟠

**결정:** `migrations.py` 기동 단계에서 체크포인터 스키마 충돌 감지 시 해당 세션 세그먼트만 안전하게 소멸시키는 Auto-Truncate 루틴 포함.

---

## R23 — 소켓 바인딩 미세 오차 및 Slow Joiner 타이밍 예외 🟠

**결정:** 통신 레이어의 근본적 개편(Redis & gRPC 하이브리드 아키텍처)으로 P2P 소켓 바인딩 미세 오차 및 Slow Joiner로 인한 manifest 등록 유실 타이밍 예외 시나리오가 구조적으로 전면 제거됨.

---

## R24 — gRPC 커넥션 유실·재기동 시 Broken Pipe 위험 (TCP) 🟠

**문제:** 마이크로서비스(컨테이너) 재기동 시 TCP 커넥션이 끊겨 기존 gRPC Client 측에서 Broken Pipe·`UNAVAILABLE` 오류 발생(컨테이너 재시작·재스케줄로 대상 주소가 일시 소실).

**결정:** gRPC Client 초기화 시 재연결 백오프 및 자동 복구 정책(gRPC retry policy `serviceConfig`)을 채널 매개변수로 명시 주입. 대상 재기동 시 Stub 레벨에서 투명하게 자가 복구(service-name DNS 재해석 포함).

---

## R25 — Redis 공유 메모리 SPOF 및 프로세스 생명주기 의존성 🟠

**문제:**
1. Redis 데몬 중단 시 전 통신망 마비.
2. 인증망 침해 시 동일 Redis 인스턴스를 통한 제어망 침투 위험.

**결정:**
1. **이중 Redis 격리:** 인증망 Redis(`auth-redis:6379`, auth 네트워크)와 제어망 Redis(`omnihub-redis:6379`, `core-net`)를 **별도 인스턴스 + 별도 네트워크**로 분리 — 인증망은 `core-net`에 라우트가 없어 제어망 Redis 도달 불가(격리=네트워크 세그멘테이션, UDS 폐기 — `auth.md §4`).
2. **기동 의존성 밀착 (2026-06-24 compose 재정합, D12):** 모든 코어 서비스 compose 정의에 `depends_on: {omnihub-redis: {condition: service_healthy}}` — Redis healthcheck 통과 전 종속 서비스 기동 보류(구 systemd `Requires=`/`After=` 대체).
3. **유실 후 복구 (D23-6 X2):** 제어망 Redis는 의도적 비영속(X1)이라 재시작=전 키 유실 — 각 서비스의 **Redis reconnect 핸들러**가 정본(SQLite/DuckDB/aib-auth)에서 재미러(소유자 `HSET→PUBLISH` / 소비자 `SUBSCRIBE→HGETALL`)하여 자가 복구한다. 정본 없는 critical 알림 Stream의 무손실 범위는 N5·X1 한정. 상세 `redis-keys.md §11.6`.

---

## R26 — ICD(배터리 슬리핑) 기기 신뢰 제어 — matter.js check-in 미구현 🟡

**문제:**
1. 실제 LIT-ICD(배터리 도어록 등)는 대부분 idle(unreachable)이며, 깬 순간을 알리는 Matter 표준 신호는 **Check-In 메시지(0x50)**다.
2. **matter.js(현 0.17.3)는 check-in을 client·server 양측 모두 미구현**(`MATTER_COMPATIBILITY.md:16`; CHANGELOG상 ICD는 MDNS 광고 수준만, 기능 미구현). `RegisterClient` 자동 등록도 없음.
3. OmniHub M3 pending 큐의 재전달 트리거(wake)는 matter.js `PairedNode.stateChanged → Connected`(재연결)에 묶여 있는데, 이는 실제 ICD의 wake와 동기화될 근거가 없다 — `Connected`는 blind mDNS 재시도(15s→…→1h)나 살아있는 구독 리포트에만 의존. SIT-ICD(idle ≤15s)는 우연히 동작할 수 있으나 **LIT-ICD는 큐 명령이 대개 TTL 5분 만료**된다.

**결정 (2026-06-18 — 미지원으로 정리):**
1. **전제**: OmniHub는 **matter.js가 ICD를 지원하는 상태에서 운영**한다 — check-in을 **자체 포크 구현하지 않는다**(SDK 일관성·유지부채 회피, "matter.js 지원 의존" 원칙).
2. **현재 = 공식 미지원**: ICD 신뢰 제어는 미지원으로 명문화. 부분 지원(SIT만 되고 LIT는 조용히 실패)은 배제 — 깊게 자는 LIT-ICD는 **graceful 실패**(`EXPIRED` → `queued_result`)로 통지(무성 손실 아님).
3. **구조 유지(forward-compat)**: M3 기계(`isIcdNode` 판별·`sleeping`·`queued:true`·pending 큐·wake 콜백)는 **제거하지 않고 유지** → matter.js upstream이 check-in을 구현하면 **수정 없이 신뢰 동작**한다. `isIcdNode`는 matter.js 네이티브 `node.deviceInformation.isIntermittentlyConnected`(root serverList 기준) 플래그로 정렬 완료(탐지 정확 — 구 `getDevices()` 순회는 app endpoint만 봐 root 클러스터를 못 보던 버그).
4. **검증 한계**: matter-sim(matter.js 기반)은 server 측 check-in도 미구현이라 **진짜 ICD wake를 발신 못 함** — sim의 offline/online 토글 테스트는 큐/flush 배관만 검증할 뿐 실 ICD wake 가정을 증명하지 못한다(거짓 확신 주의).
5. **추적**: upstream matter.js의 ICD/check-in 구현 여부. 구현 시 R26 재개(미지원 해제 + 라이브 검증).

정본: `svc-matter.md` DM5.1 경계 박스·DM2.1 sleeping·`queued` 필드.
