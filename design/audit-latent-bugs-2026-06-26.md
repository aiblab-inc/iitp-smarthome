# 잠재 버그 전수 감사 — 8개 백엔드 서비스 (2026-06-26)

> **성격:** 병렬 코드리뷰 에이전트(언어별)의 **고신뢰 정적 발견**. **아직 1차 소스로 재검증·수정하지 않음** — 수정 전 상위 항목부터 재현/검증 권장. frontend는 우선순위상 제외. agent의 async-blocking·event= 로깅 2건은 이미 수정됨(재보고 제외).

## 종합 (severity × 서비스)

| 서비스 | CRIT | HIGH/Imp | MED | LOW | 총 |
|---|---|---|---|---|---|
| agent | 1 | 4 | 2 | — | 7 |
| gateway | — | 2 | 5 | 2 | 9 |
| matter | — | 2 | 4 | — | 6 |
| scheduler | 1 | 3 | — | 1 | 5(+1) |
| supervisor | — | 2 | 1 | 1 | 4 |
| relay | — | 2 | — | 2 | 4 |
| ext-tools | — | 2 | 1 | 1 | 4 |
| messenger | 1 | 2 | 1 | — | 4 |

---

## 🔴 최우선 — CRITICAL / 보안 — **1차 소스 검증 완료(2026-06-26)**

| # | 서비스 | 검증 결과 | 정정 |
|---|---|---|---|
| C1 | **agent** | ⚠️ **방향·영향 오류** — 리뷰어가 거꾸로 봄 | matter.js 정본: CO2=`0x40d`=1037·PM2.5=`0x42a`=1066·PM10=`0x42d`=1069. **`db.py` sensor_view(1037/1066/1069)가 정답** → 쿼리는 정상(빈 결과 아님). **진짜 버그 = `core.py:107,112,113` CLUSTER_NAMES의 1067/681/682**. 영향 = `core.py:2337` `if cl_id in CLUSTER_NAMES` 필터에 걸려 **공기질 센서가 LLM 프롬프트에서 누락**(쿼리 무관). 수정 = CLUSTER_NAMES ID를 1037/1066/1069로. 심각도 = Important(쿼리는 정상이므로 Critical 아님) |
| C2 | **scheduler** | ✅ **메커니즘 확정**(latent) | `main.go:370` 창=`[at,at+grace]`, 틱=10초(`:187`). grace=0이면 `now==at` 10초틱 정밀도 → 사실상 미발화. floor/기본값 **없음**(`rebuildRulesMap:316` 미적용·검증은 `at` 존재만). LIVE 조건 = grace 누락(LLM/API omitempty). 설계doc은 grace 설정을 예시하나 코드 미강제. 수정 = 등록시 floor≥1 + warn |
| C3 | **messenger** | ✅ **확정** | `discord_bot/main.py:87` client_task에 done_callback 없음, try 본문은 `await stop.wait()`만(`:101`) → `client.start()` 예외 시 stop 미set → 영구 hang. 리뷰어 정확. 수정 = `client_task.add_done_callback(→stop.set())` |
| S1 | **matter** | ✅ **핵심 확정**; ⚠️ "영구 무제한 PIN"은 불확실 | `index.js:1002-1037` DoorLock 6호출 전부 bare await(Promise.race 타임아웃 없음 — InvokeCommand와 불일치 확인). hang 시 **고아 슬롯+콜백 무한대기+레지스트리 미기록→sweep 미회수** 확정. 단 userType=`YearDayScheduleUser`라 스케줄 미설정 시 **거부될 수도**(잠금 구현 의존) → "무제한 PIN" 단정 불가. 수정 = 각 호출 Promise.race + 실패시 clearUser 롤백 |

## 🟠 HIGH / Important

**agent**
- ✅ **수정 완료(e936ea6, 2026-07-04)** bare `asyncio.create_task` (core.py:576,583,874) GC 취약 — core.py 자체 `_spawn` 헬퍼(main 순환 회피) 적용 + `test_background_task_tracking.py` main·core 양 모듈 커버 확장
- ✅ **수정 완료(e936ea6)** `_insert_state_log`(core.py:312)·`_duckdb_last_event_ts`(908) **try/finally 누락 → DuckDB 연결 누수** — finally close(+connect 실패 시 None 가드). `_sync_load_analysis_inputs`(main.py:127)는 선행 수정 확인(finally 기보유)
- ✅ **수정 완료(e936ea6)** `UpdateAutomationRule`(main.py:671) trigger_events JSON 파싱 abort 후 `return` 추가 — 단 grpc.aio `abort`는 always-raise라 실질 benign(도달 불가), 793행 패턴 일관성 목적
- self_heal devices 전면 교체 중 이벤트 덮어쓰기(MED)·✅ **`split(":")` 수정 완료(e936ea6)**(core.py:408 reg 폴백 `rsplit(":",1)` — attr-index 447행은 기수정, 잔여분 정합)

**gateway**
- ✅ **수정 완료(c98ed77)** `auth_s2s.go:54` GET의 async `mirrorToRedis`가 stale(60s 캐시) 프로파일로 PUT fresh 미러 덮어씀 → in-proc `updated_at` 가드 + `InvalidateUser`
- ✅ **수정 완료(c98ed77)** `db.go:218,234` `GetHomeProfileSnapshot` `rows.Err()` 미확인 → 부분 DB 읽기가 성공으로 전파 → 두 루프 Err() 확인 추가

**matter**
- ✅ **수정 완료(fb9c1e8)** `index.js:913,978` `Commission`/`OpenCommissioningWindow` `node.events.initialized` **타임아웃 누락 → 무한 hang**·콜백 미호출·누수 → InvokeCommand(828)/WriteAttribute(870) canonical 과 byte-identical 하게 `Promise.race([..., timeout(COMMAND_TIMEOUT_MS, 'initialized')])` 적용. 정적 가드 `commission_init_timeout.test.js`(bare await 금지, 수정 전 실패·후 통과)

**scheduler** — 1차 소스 검증 결과 **3건 중 1건만 실버그**(2건 false positive, 라이브러리 의미론 오해)
- ✅ **수정 완료(e405c25)** cron `sched.Next()` zero-value 미가드 → 불가능 표현(2/30) 1회 garbage 발화 후 정지(rrule은 `!occ.IsZero()` 가드, cron 누락) → `decideCron` 헬퍼 추출 + IsZero 가드(rrule 동형). 회귀 가드 `TestDecideCronImpossibleSpecNoFire`(수정 전 occ=0001-01-01 garbage 로 실패·후 통과)
- ❌ **false positive(미수정)** ~~rrule 세대 타임존 무시 UTC 계산~~ — **틀린 발견**. probe 실측: `StrToRRule("DTSTART;TZID=Asia/Seoul:…\nRRULE:…")` 은 임베드 TZID 를 **존중** → DTSTART loc=Asia/Seoul, 08:00 KST 정상 발화. 정본 포맷(svc-scheduler.md:59·agent core.py:1845)이 DTSTART;TZID 강제 → scheduler 무버그. UTC 는 DTSTART 없는 RRULE-only 일 때만(계약 위반). **잔여(agent 소관)**: scheduler 는 rrule 파싱만 검증(303)·DTSTART 존재 미검증 → agent 가 DTSTART 누락분을 내면 UTC 발화. **✅ 수정 완료(agent d575d32)**: `_validate_rrule_str` 신설(DTSTART 타임존앵커 TZID/Z + RRULE: 행 대소문자구분 강제) → create/update 4경로 게이트 + 프롬프트 강화(DTSTART;TZID 의무·tz 출처 household_tz 정정). 회귀 `test_rrule_validation.py`(수정 전 통과로 실패·후 거부). 본문 완전 파싱은 scheduler StrToRRule 최종 게이트(기존 저장분은 재저장 시 검증 — Greenfield 무이행)
- ❌ **false positive(미수정)** ~~pubsub goroutine 채널 close 시 영구 종료~~ — **틀린 발견**. go-redis `Channel()` 소스(pubsub.go:730) 실측: 메시지 채널은 `Receive` 가 `pool.ErrClosed`(클라이언트/pubsub 종료) 반환 시에만 close, 그 외 모든 에러는 `continue` 로 **내부 자동 재연결·재구독**. 평시 단절에 귀머거리 안 됨 → `if !ok { return }` 은 종료 경로와 일치, 무버그(재구독 루프 추가는 teardown 중 재구독 위험)

**supervisor**
- ✅ **수정 완료(e367565)** `runtime_docker.go` ensureImage reconcile 루프가 **이미지 풀 중 무기한 블록**(루트 ctx 데드라인 없음·단일 goroutine) → 전 확장 수렴·crash-loop 관찰 정지 → pull 호출에만 `context.WithTimeout(OMNIHUB_PULL_TIMEOUT, 기본 5분)`, 로컬 fallback ImageList 는 부모 ctx 유지
- ✅ **수정 완료(e367565)** `manager.go:500/585` `Remove` vs `reconcileOne` **TOCTOU → 고아 컨테이너**(삭제된 확장이 관리불가 UnlessStopped로 부활) → coarse `lifeMu` 단일 뮤텍스로 두 본문 상호배제 + reconcileOne ErrNotFound benign. 회귀 가드 `TestRemoveReconcileNoOrphan`(수정 전 실패·후 통과, -race)
- ✅ **수정 완료(a895f9e, 추가발견)** `main.go:115/125` gRPC `Serve` 조기 종료 시 `<-sigCh` 영구 블로킹 → **조용한 서비스 불가**(relay 와 동일 패턴 — audit 원본이 relay 만 플래그). relay 04af1aa 와 동형(serveErrCh + select + os.Exit(1)). 전 core main.go 점검 결과 silent-down 영향 = **relay·supervisor 2개뿐, 둘 다 수정 완료**(gateway·scheduler 면역)

**relay**
- ✅ **수정 완료(04af1aa)** `verify.go` `maybeReload` **TOCTOU**(RLock→Unlock→call 간극) → 디바운스 무력화 = 위조 kid 폭주 Redis 읽기 증폭(유일 pre-auth 방어 우회) → check+슬롯선점(lastReload 갱신)을 동일 배타락 안 원자화. 회귀 가드 `TestMaybeReloadDebounceAtomic`(50 동시호출 → 수정 전 50 GET 실패·후 1 GET)
- ✅ **수정 완료(04af1aa)** `main.go` gRPC `Serve` 조기 종료 시 `<-sigCh` 영구 블로킹 → **조용한 서비스 불가**(heartbeat 정상 보고) → buffered serveErrCh + select, 비정상 종료 시 os.Exit(1). ⚠️ **동일 패턴 supervisor main.go 잔존**(audit 미플래그분 — 아래 추가발견). gateway(goroutine 내 os.Exit)·scheduler(gRPC 서버 없음)는 면역

**ext-tools**
- ✅ **수정 완료(e936ea6, 2026-07-04)** `kakao.py:79` `d["place_name"]` 직접 접근 → `.get("place_name","")` 방어(주변 필드 관례 정합)
- ✅ **수정 완료(e936ea6)** `main.py:238` 지오코딩 일시 실패 시 `home.xy=None` 덮어씀 → 성공 시에만 갱신(실패/비주소=기존 값 유지, stale-vs-degrade 트레이드오프 주석 명시)

**messenger**
- `notify.py:263` XAUTOCLAIM `not claimed` 조기 break → min_idle 필터로 PEL 재청구 ~5초 지연
- `runtime.py:68` pubsub 재연결마다 `aclose()` 누락 → **연결 누수**(장기 운영 Redis 풀 고갈)

## 🟡 MEDIUM / LOW — **1차 소스 재검증 완료(2026-06-26, 병렬 4-에이전트)**

> 검증 결과: 19건 중 **REAL & 수정 가치 9건**(전부 low/low-med), **FALSE/benign 무수정 8건**, **NEEDS-JUDGMENT 2건**. HIGH 트랙과 동일하게 false-positive 비율 높음(라이브러리·코드 의미론 오해).
>
> **✅ REAL 9건 전부 수정·머지 완료(2026-06-26)**: gateway 4(`49d8349`) · matter 2(`b3373a6`) · supervisor 1(`7456c28`) · messenger 2(`fc816ac`).
> **✅ NEEDS-JUDGMENT 2건도 수정**: matter 브리지 직렬화(`46a0929`) · ext-tools int(float)(`f05d8b2`). FALSE/benign 8건만 미수정(설계상 무해·확인됨).
> **➕ 부수 수정**: gateway `-race` 테스트 레이스(mirrorToRedis GlobalRedis 캡처, `2432870`).

**gateway**
- ✅REAL(low) `UpdateSpaceTx` RowsAffected 미확인 → 없는 space PUT→200 silent no-op. 수정 = RowsAffected==0 → 404
- ❌FALSE `DeleteSpaceTx`/`DeleteDeviceTx` 부분 커밋 — 핵심 DELETE는 에러체크·롤백됨. swallow되는 건 reset UPDATE(`space_id=''`)뿐이고 dangling string은 마이그8에 무해 문서화(db.go:142-152)
- ⚠️NEEDS-JUDGMENT WS `control` `context.Background()` 10s 지속 — **메커니즘 오귀속**: 원인은 inline-sync 호출이지 ctx 아님(chat은 goroutine이라 connCtx 작동). connCtx 교체는 no-op, 진짜 수정은 architectural(과함). accept-as-is 권장
- ✅REAL(low) `writePresence` HGet→HSet 비원자 → 동일 유저 동시 heartbeat 시 중복 presence_updated(희소). 수정 = per-user mutex
- ✅REAL(low) `parseRedisValue` 문자열→`null`(sync 스냅샷이 live 경로와 불일치, string attr). 수정 = `return raw`(trivial)
- ✅REAL(low-med) `handlePresenceDeviceRegister` 월패드 가드 부재 → 월패드 서비스토큰이 user_id="" 행 기록. 타 핸들러는 가드(main.go:1013/1021). 수정 = `if IsWallpad || ID==""` → 403

**matter**
- ✅REAL(low) sweep `setInterval` 핸들 미저장 → 종료 시 미정리(healthTimer는 저장·정리, 비대칭). 수정 = 핸들 저장 + clearInterval(trivial)
- ✅수정 완료(`46a0929`, NEEDS-JUDGMENT) 동시 stateChanged 가용성 불일치 — **브리지(멀티엔드포인트) 노드 한정**(단일노드 무관). nodeId 별 promise 체인 직렬화(serialize.js `makeKeyedSerializer`, 단위 4종)
- ❌FALSE `WriteAttribute` oneof — oneof getter **읽기**라 falsy값(false/0/"") 정상 전달, undefined 세터 분기 없음(잘못된 기술). 선택적 robustness 가드만
- ✅REAL(low-med) 동시 Commission 리스너 이중등록 → 동일 기기 중복 Commission 시 double-publish. `setupNodeSubscription` 멱등 가드 없음. 수정 = subscribed-node Set 가드

**supervisor**
- ✅REAL(low-med) 종료 시 reconcile goroutine join 부재 → `store.Close()`가 in-flight `SetState`(무ctx) 레이스(sqlite use-after-close). WAL 크래시세이프·멱등이라 무손상이나 noisy. 수정 = WaitGroup join
- ❌benign(무수정) `Enable()` SetDesired+SetState 비원자 — reconcileOne이 `Desired`만 보고 분기, State는 관측치 → 다음 tick 수렴(자가치유 **확인됨**)

**relay**
- ❌FALSE(이 호출처) `TxPipelined` per-cmd 에러 폐기 — go-redis가 `cmds[0].Err()`만 반환하는 메커니즘은 **사실**이나, DEL-then-HSET-동일키라 swallow될 후속 에러가 도달 불가. (범용 재사용 시 주의)
- ❌benign(무수정) 재연결 이중 goroutine — nested `go`→`go` 1홉 잉여, Reload는 mu·멱등이라 무해

**scheduler**
- ❌benign(무수정) `os.Exit(0)`가 defer rdb.Close 우회 — 중요 정리(HDel·DEL health)는 exit 전 명시 수행, OS가 소켓 회수, go-redis 버퍼 없음

**ext-tools**
- ❌FALSE ssrf `safe_client` TOCTOU — **주장 거꾸로**: 검증된 IP를 연결에 고정(re-resolve 없음)해 rebinding 차단(ssrf.py:48-60). dead code(호출자 0)지만 의도된 미래 인프라(docstring). 무수정
- ✅수정 완료(`f05d8b2`, NEEDS-JUDGMENT) `int(d["distance"])` — Kakao는 정수 미터 문자열 반환("1200") → 현재 미발화나 계약 드리프트 대비 `int(float(...))` 방어 파싱

**messenger**
- ✅REAL(low) `notify.py` XAUTOCLAIM `not claimed` 조기 break → 혼합 idle/대형 PEL에서 ~5s 재배달 지연(자가치유). 수정 = `not claimed` 분리절 제거, cursor만으로 종료
- ✅REAL(low-med) `runtime.py` pubsub 재연결마다 `aclose()` 누락 → 재연결당 연결 1개 누수(장기 풀 고갈). 수정 = retry 전 finally에서 aclose

## 면역 (검토 제외 근거)
- **Go 서비스 전반**: goroutine-per-RPC라 "단일 이벤트 루프 블로킹" 버그 클래스엔 구조적 면역(단 위 Go 발견은 동시성/에러처리 등 *다른* 클래스).
- **async-blocking I/O 클래스**: ext-tools·messenger·matter 전수 검토 결과 없음(별도 감사). agent만 해당했고 수정 완료.

## 권장 다음 단계
1. 🔴 C1~C3·S1 **1차 소스 재검증** 후 수정(검증 없이 수정 금지 — CLAUDE.md).
2. 서비스별 HIGH는 담당 트랙에서 일괄.
3. agent HIGH 중 `_insert_state_log` try/finally·`UpdateAutomationRule` return은 직전 async 작업과 동일 패턴 — 빠른 후속 가능.
