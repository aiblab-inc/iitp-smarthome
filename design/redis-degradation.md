# Redis SPOF Degradation — 의도된 저하 동작 (P3b)

> **성격:** Redis(제어망 pub/sub·state 캐시·presence·health·알림)가 전체 8개 백엔드 서비스의 단일 의존점(SPOF)이라는 사실과, **Redis 장애 시 시스템이 어디까지·어떻게 degrade되도록 설계됐는가**를 명문화한다. architect 구조분석(P3b)의 산출. Redis 키 계약 정본 = `design/redis-keys.md`, 리스크 레지스터 = `design/risks.md`. 단일 세대 가전이라 Redis HA 클러스터는 도입하지 않으며(과잉), **degradation 동작을 의도로 고정**하는 것이 본 문서의 목적.

## 요지

Redis는 이 시스템의 **제어망(control plane)** 이다. 8개 서비스 전부가 Redis에 의존하며(미사용 서비스 없음), 전체 다운 시 서비스 간 상태 동기·이벤트 팬아웃·알림이 광범위하게 중단된다. 그러나 degradation은 **두 계층**으로 명확히 분리 설계돼 있고, **어떤 서비스도 운영 중 Redis 다운으로 크래시하지 않는다**(부팅 시점만 예외).

**한 줄 요약:** Redis 미기동 상태에서는 gateway·scheduler·messenger가 **부팅 실패**(전면 정지)하지만, 이미 떠 있는 상태에서 Redis가 죽으면 **어떤 서비스도 크래시하지 않고**(heartbeat 상호 오판만 발생) 실시간 동기·이벤트·normal 알림만 저하되며, **critical 알림과 소유 상태는 재연결 시 durable Stream 재청구·소유키 재미러로 완전 복구**된다.

## 1. Startup 의존성 계층

| 계층 | 서비스 | 기동 시 동작 | 근거 |
|---|---|---|---|
| **A. Hard (Redis 없으면 부팅 불가)** | gateway | `InitRedis()` 30초 지수백오프 Ping 후 실패 시 `os.Exit(1)` | `redis.go:104-116`·`main.go:111-114` |
| | scheduler | `rdb.Ping` 실패 시 `log.Error(service.fatal)` + `os.Exit(1)` | `main.go:124-126` |
| | messenger | startup `run()`이 `index.rebuild` 등 Redis 명령을 직접 await → 사실상 의존 | `runtime.py:41` |
| **B. Lazy (Redis 없어도 기동)** | agent·matter·supervisor·relay·ext-tools | Ping/exit 없이 client 지연 생성, 재시도 루프·offline 큐·best-effort로 다운 흡수 | agent `main.py:1416-1426`·matter `index.js:154-161`·supervisor `main.go:53-56`·relay `main.go:51-61`·ext-tools `main.py:138-147` |

> 계층 A는 "엣지·시간 자동화·알림 라우팅은 Redis 없이 의미가 없다"는 판단(부팅 실패가 조용한 오작동보다 낫다). 계층 B는 "코어 로직은 로컬 상태로 부분 동작 가능"이라 기동을 막지 않는다.

## 2. Runtime Degradation — 서비스별 동작

Redis가 **운영 중** 죽었을 때. 분류: **(a)** nil/graceful skip · **(b)** 재시도·자동재연결 · **(c)** 에러 로그 후 계속 · **(d)** 크래시 · **(e)** 무한 블록.

| 서비스 | 구독 루프 | 쓰기/발행 | 사용자 영향(다운 중) | 근거 |
|---|---|---|---|---|
| gateway | **(b)** go-redis `Channel()` 자동재연결 | **(c)** HSet/Publish 실패 log-and-continue; critical XRead **(b)** 1s 재시도 | 실시간 WS 이벤트(상태·커미셔닝·평면도·룰) 팬아웃 중단, presence·normal 토스트 유실, 미러 쓰기 실패. **프로세스 생존** | `main.go:266·313`(Subscribe)·`notify_toast.go:121-131`·`db.go:307·358·557` |
| agent | **(b)** `while True`+except+`sleep(5)` 재구독 | **(c)** self-heal 읽기 블록별 try/except | 실시간 이벤트 미수신 → 자동화 트리거·상태 동기 중단. 마지막 in-memory HomeContext 유지 | `main.py:1163-1169`·`core.py:441-559` |
| matter | ioredis 자동재연결 + **offline 큐**(버퍼링) | **(b)+(c)** `.catch(warn)` | blip 시 쓰기 버퍼→재연결 flush(단기 유실 최소). 장기 다운 시 attr 미러/이벤트 유실 | `index.js:172·215-227` |
| messenger | **(b)** except+`aclose()`+`sleep(2)` 재구독 | critical consumer **(b)** NOGROUP self-heal + PEL 재청구 | 알림 전송·라우팅 조회 중단. **critical=durable(재전달), normal=유실** | `runtime.py:66-90`·`notify.py:247-289` |
| supervisor | — | **(c)** publisher best-effort(Warn만) | 확장 라이프사이클·manifest 미러 미반영 → gateway/agent가 확장 상태 stale. **로컬 DB 기반 reconcile은 계속** | `redispub.go:41-68·118-139` |
| relay | — | **(c)** PublishState/EmitEvent 에러를 호출자에 반환 | 확장 상태 발행·이벤트 emit 실패. 서명키 미로드 시 확장 gRPC **fail-closed**(거부). 코어 무영향 | `writer.go:44-75`·`verify.go:54-70` |
| scheduler | **(b)** `pubsub.Channel()` 자동재연결 | **(c)** trigger publish 실패 log만; tz HGet 실패 **(a)** fallback | 시간/RRULE 자동화 트리거 유실(예약 미실행), 룰 변경 미반영 | `main.go:244-260·442·212-217` |
| ext-tools | **(b)** `while True`+except 재구독 | **(c)** heartbeat except→warn | manifest 미등록 → agent가 이 확장 도구 인지 못함. 주소 재지오코딩 미수신. gRPC 도구 부분 동작 | `main.py:157-174·217-249·290-296` |

## 3. 의도된 Degradation 불변식 (변경 금지 규약)

1. **재연결 자가치유는 전 서비스 표준 불변식.** Go = `redis.Options.OnConnect`→`fireReconnect()`→소유키 재미러; Python = pubsub `register_connect_callback(on_reconnect)`→self-heal/manifest 재미러; Node = `redis.on('ready')`(첫 ready skip)→재미러. **초기 연결 미발화, 재연결에만 발화**가 공통 규약 — Redis 비영속 재시작 시 각 서비스가 자기 소유 키를 재구축한다. (gateway `redis.go:26-39`·agent `main.py:805-873`·matter `index.js:202-235`·supervisor `main.go:92-95`·relay `verify.go:81-84`·scheduler `main.go:191-206`)

2. **소유권 기반 재미러 + 멱등 센티넬.** 각 키는 단일 writer 소유(gateway=spaces/reg, matter=attr, supervisor=extensions/services, scheduler·ext-tools=자기 manifest). 재미러는 `HExists`/`'ready'-once` 등 센티넬로 멱등 — 정상 재연결·풀 성장 시 no-op, 전체 유실 시에만 재HSET→PUBLISH. **순서 = HSET 먼저·PUBLISH 나중**(DM4, 소비자 self-heal 유도).

3. **구독 루프는 절대 죽지 않는다(b가 불변식).** go-redis `Channel()` 자동재연결, Python `while True`+try/except+sleep(2~5s) 재구독. pubsub 전용 연결은 `socket_timeout=None`으로 idle 재연결 폭주를 명시적으로 회피(redis-py 8.0 5s 기본값 이슈 대응, agent `main.py:832-841`). **어느 구독 루프도 예외로 종료하지 않는다.**

4. **health heartbeat는 Redis 의존이며 fail-open.** 모든 서비스가 `sys:health:{svc}`를 5s SET EX15로 쓰고, **쓰기 실패는 Warn 후 계속**(크래시 금지). 따라서 Redis 다운 시 heartbeat TTL 만료로 서비스들이 서로 "죽었다"고 **오판**하지만 실제 프로세스는 생존 — **liveness 모델 자체가 Redis 종속**(관측 가능한 degrade이지 실제 정지 아님). 운영 시 "서비스 down" 알람이 실은 "Redis down"일 수 있음에 유의.

5. **durability 계층 분리 = 알림 유실 경계.** critical 알림 = durable Stream(XADD/XREADGROUP/consumer-group ack·NOGROUP self-heal) → Redis 복구 후 PEL 재청구로 **재전달(유실 없음)**. normal 알림·일반 pub/sub 이벤트 = ephemeral → 다운 중 **유실**. 이것이 "무엇이 버티고 무엇이 유실되나"의 핵심 경계.

6. **확장(extension) 격리 불변식.** 확장은 Redis 직접 접근 금지(D20) — relay(state 쓰기)·supervisor(라이프사이클)가 대행. Redis 다운은 확장 데이터 경로를 끊지만, 확장 프로세스 관리(reconcile)는 supervisor 로컬 DB 기반이라 생존.

## 4. 운영 함의·후속

- **알람 해석:** 다수 서비스가 동시에 heartbeat 만료로 "down"으로 보이면 **1차 의심 = Redis 자체**(개별 서비스 크래시 아님, 불변식 4). 개별 프로세스는 `docker ps`·직접 `/health` probe(Tyk 미경유)로 생존 확인.
- **복구:** Redis 재기동만으로 전 서비스가 재연결 콜백으로 소유키·manifest·구독을 자가 복구(불변식 1·2). 수동 개입 불요. critical 알림 미전달분은 PEL에서 재청구(불변식 5).
- **비도입(의도):** HA 클러스터·Sentinel·복제는 단일 세대 가전 규모에 과잉이라 미도입. 대신 위 불변식으로 "짧은 Redis 재시작을 무손실·무크래시로 흡수"하는 것이 채택된 가용성 전략.
- **잔여 관측성 갭(P2a 트랙):** heartbeat liveness 외에 실패율·지연·큐 적체 수치는 아직 없음 — 경량 메트릭(Redis 게이지)은 별도 설계 사이클(P2a).
