# 로깅 설계 (Logging) — 교차 서비스 분석·정책

> 정본 관계: 전역 규약(필드·레벨·`event`/`src`)은 `CLAUDE.md` 로깅 규격이 정본. 본 문서는 그 **교차 서비스 적용·분석·`LOG_LEVEL` env 설계**의 정본. matter 서비스 상세 3분류는 `svc-matter.md` "로그 레벨·이벤트 태그 정책".
>
> 작성 근거: 2026-06-25 5개 서비스(gateway·agent·matter·scheduler·supervisor) 로깅 병렬 분석(레벨 config·핫패스 빈도·3분류·`event` 태그).

## 1. 레벨 정책 + `LOG_LEVEL` env

- 레벨 = `debug`/`info`/`warn`/`error` — **NOTICE 미도입**(3-언어 enum 단순성). 운영 중요도는 `event` 필드로 표현(중요도 ⊥ 심각도, `CLAUDE.md`).
- **`LOG_LEVEL` env (floor 제어)**: 3개 공유 로거 전부 `LOG_LEVEL` 환경변수로 출력 floor를 제어한다. 미설정·미인식 값은 **`info` 기본**.
  - 허용값(대소문자 무시): `debug` · `info` · `warn`(별칭 `warning`) · `error`.
  - 언어별 매핑: Go slog `Debug(-4)/Info(0)/Warn(4)/Error(8)` · Python `logging DEBUG(10)/INFO(20)/WARNING(30)/ERROR(40)` · pino `debug/info/warn/error`.
  - 정본 코드: `packages/shared-go/logger`(`levelFromEnv`) · `packages/shared-py/omnihub_shared/logger.py`(`_level_from_env`) · `packages/shared-js/logger.js`(`levelFromEnv`).
- **선결성**: 이 env가 없으면 floor=info 하드코딩이라 `log.Debug(...)`가 **통째로 드롭**(출력 불가). 따라서 `LOG_LEVEL`은 **모든 "debug 강등" 작업의 선결 조건**이며 공유 로거 1회 수정으로 전 서비스 공통 해결된다(2026-06-25 분석 결론).
- **matter.js 라이브러리는 별도 노브**: matter.js 자체 로그 floor는 `MATTER_LOG_LEVEL`(=matter.js `log.level`)로 제어한다(`svc-matter.md`). 본 `LOG_LEVEL`은 **omnihub 코드 로그(pino)만** 제어 — 둘은 분리.

## 2. `event` 필드 + 통합 taxonomy

`event:"<도메인>.<동사>"` = 상태변경 마일스톤 태그(레벨 불변, `error`에도 병용). 운영 서사·감사·알람은 `event`로 질의(`msg` 산문 매칭 금지). 5개 서비스에서 **공통 코어 vocabulary가 수렴**한다:

| 도메인 | 동사(예) | 발생 서비스 |
|---|---|---|
| **`service.*`** (코어 공통) | `startup_failed`(err)·`shutdown`·`remirror`·`registered`·`liveness_changed`·`ready` | 전 서비스 |
| **`device.*`** (코어 공통) | `commissioned`·`commission_failed`(err)·`removed`·`assigned`·`event`·`availability_changed`·`mirrored` | matter·gateway·agent |
| `member.*`/`profile.*`/`space.*` | `purged`·`mirrored`·`published` | gateway |
| `presence.*`/`home.*` | `changed`·`expired` | gateway·agent |
| `automation.*` | `rule_matched`·`trigger_fired`·`executed`·`execution_failed`(err)·`suggested`·`skipped`·`rule_created` | agent |
| `chat.*` | `request`·`fast_path_hit`·`fast_path_reject`·`tool_loop_guard` | agent |
| `tool.*`/`notify.*` | `control_executed`·`authz_denied`·`dispatched` | agent |
| `extension.*`/`container.*` | `provisioned`·`removed`·`started`·`reconcile_failed`(err)·`crash_loop`(err, reconcile tick 관찰자) | supervisor |
| `trigger.*`/`schedule.*` | `fired`·`publish_failed`(err)·`timezone_reloaded` | scheduler |
| `guest.*` | `granted`·`revoked`·`grant_failed`(err) | gateway·matter |

→ `service.*`·`device.*`는 **코어 공유**(로깅 규격에 박을 후보), 나머지는 서비스 전용 확장.

## 3. `src` 필드 + 외부 라이브러리 브리지

외부 라이브러리(matter.js 등) 로그를 공유 로거로 브리지할 때 `src:"<lib>"` + `facility`(라이브러리 서브시스템) 태그를 단다. 상세 = `svc-matter.md`(matter.js → pino 브리지, 레벨 매핑 `NOTICE→info`, `MATTER_LOG_LEVEL` floor).

## 4. 서비스별 분석 요약 (2026-06-25)

**레벨 config — 5개 서비스·3개 공유 로거 전부 동일**: floor=`info` 하드코딩, `LOG_LEVEL` env 전무였음 → §1로 해소. 모든 서비스 `debug` 호출 사실상 0(agent 1건).

| 서비스 | 언어 | 실 firehose | debug 강등 후보 | event 마일스톤 |
|---|---|---|---|---|
| **gateway** | Go | 🔴 `REST API Request Processed`(요청마다)·`WebSocket message received`(WS msg마다) | 8 ✅ | 19 ✅ |
| **agent** | Python | 🔴 `Extension cached_states updated`(확장 push마다) + 페이로드 verbosity 2 | 3 ✅ | 39 ✅ |
| **matter** | Node | 🔴 `matter_event published`(이벤트마다)·per-RPC·`GetNodeState`폴링 | 14 ✅ | 13 ✅ |
| **scheduler** | Go | ✅ 없음(tick 루프 본문 무로그) | 0 ✅ | 7 ✅ |
| **supervisor** | Go | ✅ 없음(reconcile change-gated) | 0 ✅ | 13 ✅ |

→ **실 firehose는 gateway·agent·matter에 집중**, Go 주기 루프(scheduler tick·supervisor reconcile)는 이미 firehose-free.

**계층 규칙(locality)**: per-서비스 **상세 3분류·event 사전**은 각 서비스 설계 문서에 둔다(본 표는 교차 비교 요약). 본 문서는 교차 정책·비교·`LOG_LEVEL`만. 상세 정본:
- gateway → `svc-gateway.md` "로그 레벨·이벤트 태그 정책"
- agent → `svc-agent.md` "로그 레벨·이벤트 태그 정책"
- scheduler → `svc-scheduler.md` §11
- supervisor → `extension-lifecycle.md` §10
- matter → `svc-matter.md` "로그 레벨·이벤트 태그 정책"(+ matter.js→pino 브리지)

### 이미 침묵한 핫패스 (모범 패턴 — 변경 불요)
최고빈도 경로는 5개 서비스 모두 의도적으로 무로그다: gateway `writePump`/브로드캐스트/`attribute_changed` 구독 · agent LLM 토큰 스트리밍·`attribute_changed`·match-gated 룰평가·edge-trigger liveness · matter `publishAttributeChange`(device_state) · scheduler tick 본문 · supervisor change-gated 발행(`lastSnap`/`lastReg`). → 신규 로그 추가 시 이 패턴(전이/매칭/변화 게이트)을 따른다.

## 5. 발견된 이슈 (분석 부수 산출)

1. ✅ **PII 본문 로깅 제거 (2026-06-25 구현)**: gateway `WebSocket message received`는 메시지 본문 대신 `msg_len`만 기록(`main.go` WS read loop), agent `Chat requested`는 발화 본문 대신 `msg_len`(scopes=비-PII 보존), `Agent invoking tool`은 args 값 대신 `arg_keys`(키 목록)만. 빌드·gateway 전체 테스트·py_compile·tool-loop-guard 테스트 통과. (잔여: 이 줄들의 debug 강등은 별도 — 아래 §6-4.)
2. ✅ **agent 서비스명 통일 (2026-06-25 구현)**: 바운드명(`agent-core`·`agent.fast_path`) → `agent`. **추가 발견·해소**: 확장 로그 ~16곳이 `service=<확장명>` kwarg로 바운드 `service:"agent"`를 덮어쓰던 충돌을 `ext=<확장명>`로 리네임(`service` 항상 `agent`). 정본 `svc-agent.md`.

## 6. 적용 시퀀스

1. ✅ **선결 — 공유 로거 `LOG_LEVEL` env**(3패키지, §1): debug 강등의 전제. 전 서비스 공통 1회.
2. ✅ **보안 — gateway WS 본문·agent 페이로드 축소**(PII, §5-1): 완료(2026-06-25).
3. ✅ **agent 서비스명 통일**(§5-2): 완료(2026-06-25).
4. ✅ **event 태그 + debug 강등 적용 — 5개 서비스 완료(2026-06-25)**: matter(debug 14·event 13)·gateway(debug 8·event 19)·agent(debug 3·event 39)·scheduler(event 7)·supervisor(event 13). scheduler·supervisor는 firehose 없어 event 태그만.
5. ✅ **matter.js→pino 브리지 완료(2026-06-25)**: matter.js 라이브러리 로그를 공유 pino 로 흡수(`index.js` `Logger.destinations.default` override) — `src:"matter.js"`+facility 태그, `NOTICE→info` 매핑, `MATTER_LOG_LEVEL` floor(기본 info, compose env). 단일 JSON 스트림 완성. 정본 `svc-matter.md`.
6. ✅ supervisor `container.crash_loop` **event**(로그 라인) 구현 완료(2026-06-25). pull-only(`GetContainerStatus`)엔 emit 감지순간이 없다는 이전 분석대로, **Supervisor reconcile tick**(10s 주기)에 **주기 관찰자**(`crashLoopDetector`, `crashloop.go`)를 얹어 해소했다: 매 타이머 틱 `ListAll` 로 전 스택 RestartCount 를 read-only 관찰 → 컨테이너별 **델타** 추적(절대 누적값 아님 — 부팅 전 분 무시) → **연속 K틱(env `SUPERVISOR_CRASHLOOP_TICKS`, 기본 3) 매 틱 증가** 시 `error`+`event:"container.crash_loop"` 를 **edge-trigger 1회** 발화(안정 틱에 재무장 — 코드베이스 전이-게이트 규범, 로드마다 재발화하던 pull-emit 노이즈 회피). recreate(카운트 역행)·소멸 컨테이너는 자동 리셋·정리. 한계: backoff-cap 초저속 루프는 연속틱 미트립 → `/admin/system` pull 누적 카운트가 커버(이중화). **D12 §3 read-only pull 가시성**(`GetContainerStatus` RPC + `GET /api/admin/system/containers`, admin:*, `state=="restarting"` 배지)도 2026-06-25 구현 완료 — `DESIGN D12 §3`·`ipc-contracts §8.3` 참조.
