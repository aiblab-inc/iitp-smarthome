# 갓모듈 분해 구현 플랜 — gateway·agent 순수 코드이동

> **For agentic workers:** REQUIRED SUB-SKILL: `superpowers:subagent-driven-development`(권장) 또는 `superpowers:executing-plans`로 태스크 단위 구현. 스텝은 체크박스(`- [ ]`)로 추적.

**Goal:** gateway `main.go`(2,724줄)를 8개 도메인 파일로, agent `main.py`의 DB 접근 함수군을 기존 `db.py`로 순수 이동해 두 갓모듈을 분해한다.

**Architecture:** 로직·시그니처·인터페이스를 한 줄도 바꾸지 않는 순수 코드이동. gateway는 Go 동일 패키지라 메서드 정의만 파일 간 이동(구조체·라우팅 와이어링 불변), agent는 standalone `def`를 파일 간 이동. **동작 증명 = 기존 테스트가 로직 수정 없이 통과.**

**Tech Stack:** Go 1.x(gateway, 동일 `package main`), Python 3.11+(agent, stdlib sqlite3·duckdb). 검증 = `go build/vet/test`·`py_compile`·flat `test_*.py`.

## Global Constraints

- **순수 코드이동** — 함수/메서드/클래스 본문·시그니처·인터페이스 불변. 파일 위치만 변경. (정본 = `design/god-module-decomposition.md`)
- **동작 증명 = 기존 테스트 무변경 통과** — gateway 24개 `_test.go`, agent 13개 `test_*.py`가 로직 수정 없이 통과. 허용 변경 = (a) import 경로 갱신, (b) 테스트 하네스 **파일 목록** 갱신뿐.
- **import 표면 보존** — 소비자 import 불변. Go 동일 패키지 자동, Python은 호출부 `db.<fn>` 갱신만.
- **공유 logger 필수**(`log.Printf`/`print()` 금지), 버전 핀 `0.0.0-dev`, venv `.venv/bin/python3`.
- **서비스별 1커밋** — 순수 이동이라 파일그룹 세분 커밋은 리뷰 이득 적음. gateway 1커밋, agent 1커밋. 각 커밋은 빌드·테스트 그린 상태로만.
- **Greenfield** — 하위 호환 불요.

---

## Task 1: gateway `main.go` → 8개 도메인 파일 분할

**Files:**
- Create: `services/gateway/ws_hub.go`
- Create: `services/gateway/auth.go`
- Create: `services/gateway/handlers_device.go`
- Create: `services/gateway/handlers_space.go`
- Create: `services/gateway/handlers_member.go`
- Create: `services/gateway/handlers_automation.go`
- Create: `services/gateway/handlers_setup.go`
- Create: `services/gateway/httputil.go`
- Modify: `services/gateway/main.go` (심볼 절취 — `init()`·`main()`·`GatewayServer` 구조체만 잔류)
- Test: 변경 없음 — 기존 `services/gateway/*_test.go` 24개가 무변경 통과해야 함

**Interfaces:**
- Consumes: 없음(첫 태스크).
- Produces: 파일 재배치만. 모든 심볼은 동일 `package main`에 잔류하므로 **외부 시그니처·호출 그래프 불변**. 다른 태스크가 의존하는 새 인터페이스 없음.

**이동 매핑(정본 — 이 목록대로 심볼을 옮긴다):**

| 파일 | 이동 심볼 |
|---|---|
| `ws_hub.go` | `SafeWebSocket`(타입) + `NewSafeWebSocket`·`WriteMessage`·`writePump`·`shutdown`·`Close`·`RemoteAddr` + `closeWS`·`registerWSClient`·`unregisterWSClient`·`pushToUser`·`activeUserIDs`·`broadcastToAll`·`marshalDeviceState`·`broadcastDeviceState`·`sendDeviceState`·`parseRedisValue` + `handleWebSocket`·`handleSync`·`sendWSError` + 타입 `WSRequest`·`WSResponse`·`wsDeviceRef`·`wsSuggestion`·`DeviceStateMsg`·`CommissioningResultMsg`·`wsFrame` |
| `auth.go` | `authenticate`·`authorize`·`resolveWSToken`·`parseTykHeaderList`·`parseScopeHeader`·`looksLikeJWT`·`containsString` + 타입 `UserSession`·`wsSession` |
| `handlers_device.go` | `handleDevices`·`handleCommission`·`handleControl`·`handleGuestAccess`·`matterErrToHTTP` |
| `handlers_space.go` | `handleSpaces`·`handleFloorplan`·`handlePlacement`·`handlePlacements`·`publishFloorplanChanged`·`publishDeviceRegistryChanged` + 타입 `FloorplanChangedMsg` |
| `handlers_member.go` | `handleWallpadMembers`·`handleWallpadChatAuth`·`handleMemberProfiles`·`purgeMemberMirror`·`writeProfileError`·`commissionEvent` |
| `handlers_automation.go` | `handleChatSessions`·`handleChatHistory`·`handleAutomationRules`·`handleAutomationSuggestions`·`automationErrToHTTP` |
| `handlers_setup.go` | `handleSetupStatus`·`handleHealthServices`·`coreHealthSummary` |
| `httputil.go` | `jsonResponse`·`withCORS`·`computeETag` + 타입 `responseCache`(+ `get`·`set`·`invalidate`)·`responseWriter`(+ `WriteHeader`·`Hijack`) |

> **잔류(main.go):** `init()`·`main()`(라우트 등록·의존 와이어링)·`GatewayServer` 구조체 정의. (`http.HandleFunc(...)` 라우트 등록은 전부 main() 안에 있으므로 손대지 않는다 — 핸들러 메서드만 파일 이동.)

- [ ] **Step 1: 기준선 그린 확인**

Run: `cd services/gateway && go build ./... && go vet ./... && go test ./... && gofmt -l .`
Expected: 빌드·vet·test 통과, `gofmt -l .` 출력 없음(이미 포맷됨). 이 기준선이 이후 diff의 비교점이다.

- [ ] **Step 2: 새 파일 8개를 패키지 헤더만 두고 생성**

각 신규 파일 첫 줄은 `package main` 만. import는 Step 3에서 심볼을 옮긴 뒤 `goimports`(있으면) 또는 `go build` 에러를 보고 채운다. 예:

```go
package main
```

- [ ] **Step 3: 심볼을 한 파일씩 절취→붙여넣기 (파일당 build 즉시 확인)**

위 매핑 표 순서대로 한 파일씩:
1. `main.go`에서 해당 심볼(함수/메서드/타입) 정의 전체를 잘라낸다(주석·docstring 포함).
2. 대상 파일에 붙여넣는다.
3. import를 해소한다 — `goimports -w services/gateway/<파일>.go services/gateway/main.go`(있으면), 없으면 `go build ./...` 에러 메시지가 지목하는 미사용/누락 import를 손으로 정리.
4. `cd services/gateway && go build ./...` 로 즉시 초록 확인 후 다음 파일로.

> 한 번에 한 파일씩 build를 돌리면 이동 누락(중복 정의·미정의)을 즉시 잡는다. 8파일 모두 옮기면 main.go에는 `init`·`main`·`GatewayServer`만 남는다.

- [ ] **Step 4: 전체 검증 — 빌드·vet·test·포맷 그린**

Run: `cd services/gateway && gofmt -w . && go build ./... && go vet ./... && go test ./...`
Expected: 전부 통과(24개 test 파일 무변경 PASS). 실패 시 = 이동 중 로직/시그니처 훼손 → 해당 심볼 원상 비교 후 수정.

- [ ] **Step 5: 순수 이동 증명 — 심볼 보존 대조**

Run:
```bash
cd services/gateway
git stash   # 변경 잠시 치우고 기준선 심볼 수집
grep -hE '^func |^type ' *.go | sort > /tmp/gw_before.txt
git stash pop
grep -hE '^func |^type ' *.go | sort > /tmp/gw_after.txt
diff /tmp/gw_before.txt /tmp/gw_after.txt
```
Expected: `diff` 출력 없음 — 함수/타입 선언 집합이 before/after 완전 동일(위치만 이동, 추가·삭제·시그니처 변경 0).

- [ ] **Step 6: 커밋**

```bash
git add services/gateway/*.go
git commit -m "refactor(gateway): main.go 도메인 파일 8분할 (순수 코드이동)

2724줄 단일 main.go를 ws_hub·auth·handlers_{device,space,member,automation,setup}·httputil 로 분할.
GatewayServer 구조체·라우팅 와이어링 불변, 메서드 정의만 이동(동일 package main).
검증: go build·vet·test(24 파일 무변경 PASS)·gofmt 그린, func/type 선언 집합 before==after.

Co-Authored-By: Claude Fable 5 <noreply@anthropic.com>"
```

---

## Task 2: agent `main.py` DB 접근 함수군 → `db.py`

**Files:**
- Modify: `services/agent/db.py` (이동 함수 수신)
- Modify: `services/agent/main.py` (함수 절취 + 호출부 `db.<fn>` 갱신 + import)
- Modify: `services/agent/test_no_blocking_io_in_async.py:17` (`FILES` 목록에 `"db.py"` 추가)
- Test: 변경 없음(로직) — 기존 13개 `test_*.py`가 무변경 통과해야 함

**Interfaces:**
- Consumes: 없음(Task 1과 독립 — 다른 서비스).
- Produces: `db.py` 모듈이 아래 함수를 추가 노출. 이름·시그니처는 main.py 원본과 **동일**(순수 이동):
  - `_db_scheduled_rules()`·`_db_list_rules()`·`_db_get_rule(rule_id)`·`_db_toggle_rule(enabled, now, rule_id, updated_by=None)`·`_db_update_rule(sets, params, rule_id)`·`_db_delete_rule(rule_id)`·`_rule_row_to_msg(row)`
  - `_db_pending_suggestions(now_iso)`·`_db_approve_suggestion(sug_id, rule_id, now)`·`_db_reject_suggestion(sug_id)`·`_db_insert_suggestions(rows)`
  - `_db_record_dead_letter(dl_id, stream_id, target_user_id, message, severity, ...)`
  - `_sync_upsert_thread_registry(thread_id, last_active_at)`·`_sync_load_pending_suggestions(now_iso)`·`_sync_load_analysis_inputs(now)`·`_insert_extension_log(svc_name, event_type, data_str)`·`_cleanup_sqlite(now)`·`_cleanup_duckdb(now)`

> **주의:** 이 함수들은 sqlite/duckdb 커넥션을 `db.py`의 헬퍼(`connect_sqlite` 등)로 여는지, 아니면 자체 `sqlite3.connect`를 쓰는지 이동 전 확인. 자체 connect면 그대로 옮기고(순수 이동), db.py 기존 헬퍼와 시그니처 충돌 없는지만 확인.

- [ ] **Step 1: 기준선 그린 확인**

Run:
```bash
cd services/agent
../../.venv/bin/python3 -m py_compile main.py db.py
for t in test_*.py; do ../../.venv/bin/python3 "$t" && echo "PASS $t" || echo "FAIL $t"; done
```
Expected: py_compile 무출력(성공), 13개 `test_*.py` 전부 `PASS`. 이 기준선을 기록.

- [ ] **Step 2: 함수 절취 → db.py 이동**

`main.py`에서 위 Interfaces의 함수 정의 전체(주석 포함)를 잘라 `db.py` 하단에 붙여넣는다. 각 함수가 참조하는 모듈 수준 import(예 `duckdb`·`sqlite3`·`datetime`)가 db.py에 이미 있는지 확인하고 없으면 db.py import 블록에 추가. main.py에서 이제 안 쓰는 import는 제거.

- [ ] **Step 3: main.py 호출부를 `db.<fn>` 로 갱신**

`main.py`에서 위 함수들을 호출하던 지점을 `db.` 접두(또는 `from db import <fn>` 후 그대로)로 갱신한다. `asyncio.to_thread(_db_get_rule, ...)` 형태는 `asyncio.to_thread(db._db_get_rule, ...)` 로. 누락 방지:

Run: `cd services/agent && grep -nE '\b_db_|_sync_load_analysis_inputs|_sync_upsert_thread_registry|_sync_load_pending_suggestions|_insert_extension_log|_cleanup_sqlite|_cleanup_duckdb|_rule_row_to_msg' main.py`
Expected: 남은 참조가 전부 `db.` 접두거나 정의가 아닌 호출임을 육안 확인(정의는 0건 — 전부 db.py로 이동됨).

- [ ] **Step 4: ratchet FILES에 db.py 추가**

`services/agent/test_no_blocking_io_in_async.py:17` 를 수정:

```python
FILES = ["core.py", "main.py", "db.py"]
```

(옮긴 함수가 async 경계에 blocking I/O를 들이지 않는지 db.py까지 스캔 커버. 글롭 전환은 core/ 패키지 사이클로 이연.)

- [ ] **Step 5: 검증 — py_compile·전체 테스트·기동**

Run:
```bash
cd services/agent
../../.venv/bin/python3 -m py_compile main.py db.py
for t in test_*.py; do ../../.venv/bin/python3 "$t" && echo "PASS $t" || echo "FAIL $t"; done
```
Expected: py_compile 성공, 13개 전부 `PASS`(특히 `test_no_blocking_io_in_async.py`=db.py 추가 후에도 위반 0, `test_background_task_tracking.py`=`_spawn` main.py 잔류라 무변경 PASS).

컨테이너 기동 스모크(사용 가능하면):
Run: `docker compose up -d agent && docker compose logs --since 30s agent | grep -iE 'started|listen|error'`
Expected: 정상 기동 로그, import/AttributeError 없음. (컨테이너 환경 불가 시 `../../.venv/bin/python3 -c "import main, db"` 로 import 스모크 대체 — Expected: 무예외.)

- [ ] **Step 6: 순수 이동 증명 — 함수 집합 대조**

Run:
```bash
cd services/agent
git stash
grep -hE '^def |^class ' main.py db.py | sort > /tmp/ag_before.txt
git stash pop
grep -hE '^def |^class ' main.py db.py | sort > /tmp/ag_after.txt
diff /tmp/ag_before.txt /tmp/ag_after.txt
```
Expected: `diff` 출력 없음 — main.py+db.py 합집합의 def/class 선언이 before/after 동일(위치만 main.py→db.py 이동, 추가·삭제 0).

- [ ] **Step 7: 커밋**

```bash
git add services/agent/main.py services/agent/db.py services/agent/test_no_blocking_io_in_async.py
git commit -m "refactor(agent): main.py DB 접근 함수군 db.py 통합 (순수 코드이동)

_db_*·_sync_*·_cleanup_*·_insert_extension_log 등 DB 접근 standalone 함수를 db.py 로 이동,
main.py 호출부 db.<fn> 갱신. main.py 는 gRPC 서비서·serve 엔트리 중심으로 축소.
ratchet FILES 에 db.py 추가(async blocking 가드 커버 유지).
검증: py_compile·13 test 무변경 PASS·import 스모크 그린, def/class 집합 before==after.

Co-Authored-By: Claude Fable 5 <noreply@anthropic.com>"
```

---

## Self-Review (스펙 대조)

- **스펙 커버리지:** 설계문서 Part 1(gateway 8분할)=Task 1, Part 2(agent db.py 통합)=Task 2, 테스트 하네스 추종(ratchet FILES+db.py)=Task 2 Step 4. 이연 트랙(core/ 패키지·P2·P3)은 본 플랜 범위 밖으로 명시 — 갭 없음.
- **플레이스홀더:** 없음. 이동 심볼은 정본 표로 열거, 검증은 실행 명령+기대출력으로 구체화. 순수 이동이라 "새 구현 코드 블록"은 부재가 정상(신규 로직 0).
- **타입/이름 일관성:** Task 2 Interfaces의 함수 시그니처는 `services/agent/main.py` 원본 grep 결과와 일치(`_db_toggle_rule(enabled, now, rule_id, updated_by=None)` 등). gateway는 심볼 집합 diff(Step 5)로 이름 보존을 기계 검증.
- **검증 철학:** TDD의 "실패 테스트 작성"은 순수 이동에 부적합 → 대체 불변식 = (a) 기존 테스트 무변경 통과, (b) func/type 선언 집합 before==after diff. 두 태스크 모두 이 이중 게이트를 가짐.
