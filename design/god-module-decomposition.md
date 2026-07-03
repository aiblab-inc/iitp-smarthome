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

## 이연 트랙 — agent `core.py` → `core/` 패키지 (별도 사이클)

`core.py`(2,597)의 4대 클래스(HomeContext·AutomationEngine·AgentCore·AnalysisGraph) + 모듈 헬퍼를 레이어드 패키지로 분리하고 `__init__.py`가 공개 이름을 재-export(import 표면 보존). **순환 import가 핵심 리스크** → `import core` 스모크 테스트 필수, ratchet FILES를 `core/*.py` 글롭으로 전환. 목표 모듈(잠정): `core/grpc_targets.py`·`core/tasks.py`·`core/home_context.py`·`core/automation_engine.py`·`core/agent_core.py`·`core/analysis.py`·`core/__init__.py`. **이번 사이클 미포함** — 별도 설계 확정 후 착수.

## 다른 구조 개선 항목 (4번 잔여, 별도 사이클)

- **P2** 경량 메트릭(핵심 카운터 Redis 게이지)·필수 env fail-fast 단일 게이트.
- **P3** ratchet 글롭 전환(위 이연 트랙에 흡수)·Redis SPOF degradation 동작 문서화.
