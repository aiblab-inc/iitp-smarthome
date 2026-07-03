# 갓모듈 분해 — gateway·agent 순수 코드이동 설계

> **성격:** 유지보수성 구조 개선(D26 백엔드 안정화 후속, 2026-07-04). architect 분석(gateway `main.go` 2,724줄·agent `core.py` 2,597 + `main.py` 1,921줄 = 유지보수 임계)의 구현 트랙. **순수 코드이동** — 동작·인터페이스 불변, 기존 테스트 무변경 통과가 곧 분해 증명. `design/plan-async-blocking-remediation.md` 선례와 동형(구현 플랜 문서).

## 배경·목표

MSA는 서비스 단위로 잘 쪼개졌으나 서비스 **내부**는 초기 파일에 계속 축적됐다. messenger(`core/` 서브패키지)·supervisor(책임별 파일)는 이미 분해 규범을 보유한 반면, gateway `main.go`와 agent `core.py`/`main.py`만 초기 관성으로 비대해졌다.

**Goal:** 두 갓모듈을 책임별 파일/모듈로 분해해 리뷰·머지 충돌·인지 부하를 낮춘다. **로직은 한 줄도 바꾸지 않는다.**

## 전역 제약 (Global Constraints)

- **순수 코드이동** — 함수/메서드/클래스 본문·시그니처·인터페이스 불변. 파일 위치만 변경.
- **동작 증명 = 기존 테스트 무변경 통과** — gateway 24개 `_test.go`, agent 13개 `test_*.py`가 **로직 수정 없이** 통과. 허용되는 변경은 (a) import 경로 갱신, (b) 테스트 하네스의 **파일 목록** 갱신뿐.
- **import 표면 보존** — 소비자(호출부) import 불변. Go는 동일 패키지라 자동, Python은 패키지 `__init__` 재-export로.
- **Greenfield** — 하위 호환 불요, 가장 단순한 이동.
- **공유 logger·버전 핀·venv** 규격 유지(CLAUDE.md).
- **서비스별 독립 실행·커밋** — gateway 먼저(저위험), agent 다음.

## 이번 사이클 범위 (2026-07-04 확정)

1. **gateway** `main.go` → 8개 도메인 파일 분할.
2. **agent** `main.py` DB 접근 함수군 → 기존 `db.py`로 통합.
3. **이연** — agent `core.py` → `core/` 패키지 전환(4클래스 분리)은 **별도 설계·구현 사이클**. 순환 import 리스크가 높아 단계 분리(사용자 결정, 2026-07-04).

---

## Part 1 — gateway `main.go` 분해 (2,724 → ~450줄)

`GatewayServer` 구조체는 그대로 두고 **메서드 정의만** 도메인 파일로 이동한다(Go 동일 패키지 = 자동 인식). 이미 분리된 파일들(`db.go`·`auth_s2s.go`·`redis.go`·`presence.go`·`household.go`·`extensions.go`·`notify_toast.go`·`system.go`·`grpc_server.go`·`config.go`·`geocode.go`·`placement_centroid.go`·`remirror.go`·`wallpad_bootstrap.go`)과 동일 컨벤션으로 신규 8개.

| 신규 파일 | 이동 대상(함수·타입) |
|---|---|
| `ws_hub.go` | SafeWebSocket 전체(NewSafeWebSocket·WriteMessage·writePump·shutdown·Close·RemoteAddr) + 허브(closeWS·registerWSClient·unregisterWSClient·pushToUser·activeUserIDs·broadcastToAll·marshalDeviceState·broadcastDeviceState·sendDeviceState·parseRedisValue) + `handleWebSocket`·`handleSync`·`sendWSError` + 타입(WSRequest·WSResponse·wsDeviceRef·wsSuggestion·DeviceStateMsg·CommissioningResultMsg·wsFrame) |
| `auth.go` | authenticate·authorize·resolveWSToken·parseTykHeaderList·parseScopeHeader·looksLikeJWT·containsString + 타입(UserSession·wsSession) |
| `handlers_device.go` | handleDevices·handleCommission·handleControl·handleGuestAccess·matterErrToHTTP |
| `handlers_space.go` | handleSpaces·handleFloorplan·handlePlacement·handlePlacements·publishFloorplanChanged·publishDeviceRegistryChanged + 타입(FloorplanChangedMsg) |
| `handlers_member.go` | handleWallpadMembers·handleWallpadChatAuth·handleMemberProfiles·purgeMemberMirror·writeProfileError·commissionEvent |
| `handlers_automation.go` | handleChatSessions·handleChatHistory·handleAutomationRules·handleAutomationSuggestions·automationErrToHTTP |
| `handlers_setup.go` | handleSetupStatus·handleHealthServices·coreHealthSummary |
| `httputil.go` | jsonResponse·withCORS·computeETag + 타입(responseCache + get/set/invalidate·responseWriter + WriteHeader/Hijack) |

**`main.go` 잔류** = `init()` + `main()`(라우트 등록·의존 와이어링) + `GatewayServer` 구조체 정의.

**검증:** `go build ./... && go vet ./... && go test ./...` 그린(gofmt 포함). Go 컴파일러가 이동 누락·중복 정의를 즉시 검출하므로 안전망이 강력하다.

---

## Part 2 — agent `main.py` DB 접근 → `db.py` 통합

`main.py`(1,921)에 인라인된 DB 접근 함수군은 전부 standalone `def`라 순수 이동 대상이다. 이미 존재하는 `db.py`(297줄)가 DB 접근 정본 → 그곳으로 통합.

**이동 대상 함수:**
- 규칙: `_db_scheduled_rules`·`_db_list_rules`·`_db_get_rule`·`_db_toggle_rule`·`_db_update_rule`·`_db_delete_rule`·`_rule_row_to_msg`
- 제안: `_db_pending_suggestions`·`_db_approve_suggestion`·`_db_reject_suggestion`·`_db_insert_suggestions`
- 데드레터: `_db_record_dead_letter`
- 동기 로더/정리: `_sync_upsert_thread_registry`·`_sync_load_pending_suggestions`·`_sync_load_analysis_inputs`·`_insert_extension_log`·`_cleanup_sqlite`·`_cleanup_duckdb`

**`main.py` 잔류** = `AgentServiceServicer`(gRPC 서비서 = 진입 표면)·serve/main 엔트리·`_spawn`(main 자체 사본)·`derive_manifest_event_channels`·`_redis_tcp`·`_detect_device_patterns`.

**호출부 갱신:** main.py 안의 호출은 `db.<함수>` 또는 `from db import ...`로. (db.py가 이미 import되는 구조 확인 후 최소 갱신.)

### 테스트 하네스 추종 (필수 — 누락 시 가드 무력화)

- **`test_no_blocking_io_in_async.py`**: `FILES = ["core.py", "main.py"]` → **`FILES = ["core.py", "main.py", "db.py"]`** 로 `db.py` 추가. 옮긴 함수 중 async 경계에 blocking I/O를 들이는 게 없는지 커버. (파일명 하드코딩 → 디렉터리 글롭 전환은 `core/` 패키지 사이클로 이연.)
- **`test_background_task_tracking.py`**: `_spawn`·`_background_tasks`는 main.py 잔류라 **무변경 통과**.

**검증:** `.venv/bin/python3 -m py_compile services/agent/main.py services/agent/db.py` + 13개 `test_*.py` 전건(특히 ratchet·background-task) + 컨테이너 `python main.py` 기동 확인.

---

## 실행 순서·커밋

1. **gateway 분해** → `refactor(gateway): main.go 도메인 파일 분할` (빌드·vet·test·gofmt 그린 상태로 1커밋).
2. **agent db.py 통합** → `refactor(agent): main.py DB 접근 db.py 통합` (py_compile·테스트·기동 그린 상태로 1커밋).

순수 이동이라 파일그룹 세분 커밋은 리뷰 이득이 적어 **서비스당 1커밋**. 리뷰는 "위치 외 변경 없음"을 diff로 확인.

**git blame:** 순수 함수 이동은 git rename이 아니라 이동 커밋에 귀속된다(architect 지적 트레이드오프). 완화 = `git blame -C -C -C <file>`·`git log -C --follow`(복사 탐지)로 원저작 추적. 추가 조치 불요 — 문서화만.

---

## Part 3 — agent `core.py` → `core/` 패키지 (2026-07-04 설계 확정)

`core.py`(2,597)의 4대 클래스 + 모듈 헬퍼를 **레이어드 패키지**로 분리하고 `core/__init__.py`가 공개 이름을 재-export해 import 표면을 보존한다(순수 코드이동). **의존 그래프 실측 결과 순환 import 위험은 구조적으로 없다** — core.py 안에서 어떤 클래스도 다른 클래스를 인스턴스화하지 않고(생성·전역 set·콜백 주입은 전부 main.py 오케스트레이션), 교차 결합은 타입 힌트·main.py 주입 콜백·전역 싱글턴(`_get_global_agent_core`)·덕타이핑 `core` 인자뿐이라 전부 import-time 결합이 아니다.

### 클래스 의존(단방향 DAG, 실측)
`HomeContext`(leaf) ← `AutomationEngine`·`AgentCore`. `AnalysisGraph` 완전 독립. AgentCore↔AutomationEngine 직접 결합 **없음**(main.py 콜백 + 전역 싱글턴 경유).

### 목표 모듈 레이아웃 (7모듈)

| 모듈 | 이동 심볼 | 계층 |
|---|---|---|
| `core/grpc_targets.py` | get_runtime_dir·resolve_grpc_target·grpc_bind_target·is_uds_target·uds_path·health_key + 관련 상수(SQLITE_DB_PATH·DUCKDB_PATH·LOCAL_TZ·HEALTH_TTL·HEALTH_INTERVAL) | leaf |
| `core/tasks.py` | `_spawn`·`_background_tasks` (HomeContext·AutomationEngine 공용) | leaf |
| `core/matter_io.py` | `_build_invoke_params`·`_build_write_value`·`_set_write_value` + `SafeFormatter`/`_safe_formatter` — **AutomationEngine·AgentCore 공유 헬퍼라 반드시 leaf**(agent_core에 두면 automation_engine→agent_core 계층 역전) | leaf |
| `core/home_context.py` | HomeContext + `_mirror_regs_to_duckdb`·`_insert_state_log`·`_render_device_lines`·`_device_type_label`·`device_type_names`·`_load_device_canon`·`_DEVICE_CANON` (전용 소비) | mid |
| `core/automation_engine.py` | AutomationEngine + `_row_to_rule`·`_RULE_COLS` (전용 소비) | top |
| `core/agent_core.py` | AgentCore + `ChatState`·`AutomationState` + 검증기(`_validate_rrule_str`·`_validate_trigger_events`·`_validate_direct_commands`·`_scheduler_gate_note`·`_insert_automation_rule`) + 전역 싱글턴(`_global_agent_core`·`_get_global_agent_core`·`set_global_agent_core`) + ext-tool 헬퍼(make_ext_tool·`_build_ext_tool_message`·`_ext_retriable`·`_struct_to_pydict`)·`_tool_sig`·`_prior_tool_sigs`·`_sync_redis_publish` | top |
| `core/analysis.py` | AnalysisGraph (완전 독립) | 독립 |
| `core/__init__.py` | 공개 재-export (아래) | — |

> 검증기 5종은 `core.home`/`core.is_dep_alive`를 **덕타이핑**(AgentCore·HomeContext를 import하지 않음)하므로 agent_core에 둬도 `agent_core → home_context` 단방향만 남는다. 계층 규칙: leaf(grpc_targets·tasks·matter_io) → home_context → {automation_engine, agent_core}, analysis 독립. **어떤 모듈도 agent_core를 위로 import하지 않아 DAG 유지.**

### 성패 관건 — `__init__.py` 재-export 표면 (테스트 무변경의 조건)
테스트 6종이 `import core; core.X`로 **언더스코어 내부 심볼**에 접근한다(`_build_invoke_params`·`_validate_rrule_str`·`_background_tasks`·`make_ext_tool`·cluster/sensor 상수 등). `__init__.py`는 **main.py `from core import (...)` 목록 + 테스트가 만지는 언더스코어 심볼 전부**를 재-export해야 "기존 테스트 무변경 통과"가 성립한다.

### 제약·주의
- core.py 상단 `from control_cl import ACTION_CL, WRITE_ATTR`(외부 leaf, fast_path와 공유) 보존. core.py는 main/fast_path를 import하지 않는다(순환 방지 — `_spawn`은 main.py가 별도 사본 보유).
- `_query_analyze_log`(1450)는 **소비자 0 데드코드** — 순수 이동 시 방치 무해(agent_core 또는 grpc_targets 아무 leaf에 둬도 무관).
- 검증 = `python -c "import core"` 스모크(순환 즉시 검출) + 13개 `test_*.py` 무변경 통과 + `python main.py` 기동.
- **ratchet FILES 글롭 전환(P3a 흡수)**: `test_no_blocking_io_in_async.py`의 `FILES`를 하드코딩 목록에서 `core/*.py`(+main.py·db.py) 디렉터리 스캔으로 전환 — 향후 이동에도 안 깨짐.

## 다른 구조 개선 항목 (4번 잔여)

- **P2b env fail-fast 단일 게이트** — ✅ 완료(2026-07-04, 커밋 06ecb50, gateway `ValidateRequiredConfig`).
- **P3b Redis SPOF degradation 문서화** — ✅ 완료(2026-07-04, 커밋 81c5064, `design/redis-degradation.md`).
- **P2a 경량 메트릭**(핵심 카운터 Redis 게이지) — 별도 설계 사이클(신규 관측 표면·Redis 키).
- **P3a ratchet 글롭 전환** — 위 Part 3(core/ 패키지) 사이클에 흡수.
