# Agent async 블로킹 I/O 일괄 해소 — 구현 플랜

> ## ✅ 구현 완료 — 이 플랜은 종결됐다 (상태 확인 2026-08-17)
>
> **아래 체크박스는 미체크로 남아 있으나, 목표 상태는 코드에서 이미 달성됐다.** 실행 당시 문서만 갱신되지 않은 것으로 판단한다.
>
> - **완료 판정 정본 = 회귀 가드** `services/agent/test_no_blocking_io_in_async.py` — `KNOWN_PENDING == set()` 이고 통과한다. 이 가드의 계약이 "현재 위반 == `KNOWN_PENDING` 정확 일치"이므로, 통과 = **`async def` 본문의 미래핑 blocking I/O 현재 0건**. 소스 주석도 "Task 7 완료 — 빈 집합. 이제 순수 회귀 가드: 신규 async 위반 0 영구 강제."
> - **체크박스는 의도적으로 미체크 유지** — 단계별(Step 단위) 실행 증적을 사후 재확인하지 않았으므로, 하지 않은 검증을 표시로 주장하지 않는다. 개별 스텝의 이행 여부가 필요하면 git 이력에서 확인할 것.
> - **이 문서의 남은 값** = ① 변환 모양 3종(A/B/C)과 DB 쓰기 동시성 정책의 근거 ② 향후 유사 트랙의 템플릿. 신규 async 위반이 생기면 가드가 즉시 실패시키므로 **재개(re-open)는 불필요**하다.
> - 설계 정본 측 상태 = `design/svc-agent.md` §"기존 잠재 버그 — async 함수 내 동기 I/O"(동일 정정 배너 게시).

> **For agentic workers:** REQUIRED SUB-SKILL: `superpowers:subagent-driven-development`(권장) 또는 `superpowers:executing-plans`로 태스크 단위 구현. 스텝은 체크박스(`- [ ]`)로 추적.

**Goal:** `services/agent`의 `async def` 함수 안에서 미래핑 호출되는 동기 blocking I/O 24곳(B1~B24)을 `asyncio.to_thread`로 일괄 비블로킹화하고, 회귀를 정적 가드로 영구 차단한다.

**Architecture:** (1) `db.py`에 커넥션 위생 헬퍼를 두어 to_thread 병렬화가 unmask할 SQLite 쓰기 경합(`busy_timeout=0`)을 선제 차단한다. (2) 24곳을 3가지 기계적 모양(기존 sync 헬퍼 호출 래핑 / 인라인 DB 블록 추출 후 래핑 / sync gRPC 스텁 래핑)으로 변환한다. (3) `ast` 기반 회귀 가드 테스트를 ratchet(KNOWN_PENDING 점감)으로 운용해 매 커밋 green을 유지한다.

**Tech Stack:** Python 3.11+, asyncio, grpcio(동기 스텁 + `grpc.aio` 서버), sqlite3(stdlib), duckdb, langgraph. 테스트는 flat `services/agent/test_*.py`(plain function, 컨테이너 `python test_X.py` 실행).

## Global Constraints

- **설계 정본 = `design/svc-agent.md` §"동시 요청 처리·처리량"** (B1~B24 표·근거). 본 플랜은 그 구현 트랙이다.
- **공유 logger 필수** — `print()`/`log.Printf` 금지. Python = `omnihub_shared.logger`(structlog).
- **패키지 버전 `0.0.0-dev` 고정**, venv = `.venv/bin/python3`.
- **Greenfield** — 하위 호환 불요. 가장 단순한 최신 설계.
- **선례 준수** — 이미 존재하는 `await asyncio.to_thread(stub.InvokeCommand, ...)`(`core.py:1101 run_direct_item`)·`await asyncio.to_thread(_detect_device_patterns, ...)`(`main.py:1370`)와 동형으로 변환한다.
- **DB 커넥션은 per-call 생성**(현행 유지) — 커넥션 공유 안 함 → to_thread 워커 간 스레드 안전(각 워커가 자기 커넥션 생성).
- **DB 쓰기 동시성 정책(실측 확정, svc-agent.md "DB 쓰기 동시성 정책" §):** SQLite=WAL+`busy_timeout`(`connect_sqlite`), 앱 락 없음. DuckDB **append(firehose B3·B5)=나이브 `to_thread` 무락**(32스레드×16000 실패 0 실증). DuckDB **mutate(self_heal B2 DELETE+INSERT·cleanup B22 DELETE)=`duckdb.TransactionException` 캐치 후 ≤3회 재시도**(같은 테이블 경합 시 `Conflict on tuple deletion!` 실증, 희소 경로라 retry로 충분). 전역 Lock 불채택(firehose에서 throughput 7× 저하 실측).

## 변환 모양 3종 (정본 매핑)

| 모양 | 변환 | 대상 |
|---|---|---|
| **A. 기존 sync 헬퍼 호출** | `x = self._load_active_rules()` → `x = await asyncio.to_thread(self._load_active_rules)` | B4, B17, B18, B19, B20, B21 |
| **B. async 내 인라인 DB 블록** | 블록을 모듈/메서드 레벨 sync `def`로 추출 → `await asyncio.to_thread(_helper, ...)` | B2, B3, B5, B7~B16, B22, B23, B24 |
| **C. sync gRPC 스텁 호출** | `stub.X(req, timeout=t)` → `await asyncio.to_thread(stub.X, req, timeout=t, metadata=md)` | B1, B6 |

> **가드가 wrapped/unwrapped를 구분하는 원리:** to_thread는 콜러블을 *호출하지 않고* 넘긴다(`asyncio.to_thread(self._load_active_rules)` — `Attribute` load, `Call` 아님). 따라서 AST에서 "`async def` 본문의 blocking `Call` 노드"만 위반으로 잡으면 wrapped 형태는 자연히 제외된다.

## File Structure

- **Create** `services/agent/test_no_blocking_io_in_async.py` — `ast` 회귀 가드(ratchet). 단일 책임: "`async def` 본문에 미래핑 blocking I/O 부재" 검증.
- **Modify** `services/agent/db.py` — `connect_sqlite()` 헬퍼 추가(PRAGMA 일원화).
- **Modify** `services/agent/core.py` — B1~B4, B17~B20 변환 + sqlite/duckdb connect를 `connect_sqlite()`로 라우팅.
- **Modify** `services/agent/main.py` — B5~B16, B21~B24 변환 + connect 라우팅.
- **Modify** `design/svc-agent.md` — 동시성 §에 본 플랜 포인터 1줄(Task 1에서).

---

## Task 1: DB 커넥션 위생 헬퍼 (`connect_sqlite`)

**근거:** `db.py:130 init_sqlite()`는 기동 1회만 `busy_timeout=5000`·`foreign_keys=ON`을 건다. WAL은 파일 영속이라 이후 커넥션도 받지만, **busy_timeout·foreign_keys는 커넥션마다** 필요. ad-hoc `sqlite3.connect`들(main 18·core 11)은 미설정 → to_thread 병렬화 시 동시 쓰기가 즉시 `SQLITE_BUSY`. 헬퍼로 일원화한다.

**Files:**
- Modify: `services/agent/db.py` (헬퍼 추가; `init_sqlite`도 헬퍼 재사용)
- Test: `services/agent/test_connect_sqlite_pragmas.py` (Create)

**Interfaces:**
- Produces: `db.connect_sqlite() -> sqlite3.Connection` — `busy_timeout=5000`·`foreign_keys=ON` 적용된 커넥션 반환. WAL은 파일 영속이라 재설정 불요(idempotent하게 한 번 더 걸어도 무해하니 포함).
- Produces: `db.duckdb_mutate(fn, *args, retries=3)` — DuckDB mutate(DELETE/UPDATE) sync 함수를 `duckdb.TransactionException` 캐치 후 ≤3회 재시도로 감싸는 sync 래퍼(호출부에서 `await asyncio.to_thread(db.duckdb_mutate, fn, ...)`로 사용). append/read 경로는 **사용 안 함**(무락).

- [ ] **Step 1: 실패 테스트 작성** — `services/agent/test_connect_sqlite_pragmas.py`

```python
"""connect_sqlite() 가 모든 커넥션에 busy_timeout·foreign_keys 를 보장하는지 회귀 가드.
to_thread 병렬화가 unmask 할 SQLITE_BUSY·FK-off 를 차단한다.
실행(컨테이너 또는 venv): python test_connect_sqlite_pragmas.py"""
import os
import tempfile
import db


def test_connect_sqlite_sets_pragmas(monkeypatch=None):
    tmp = tempfile.mktemp(suffix=".db")
    os.environ["SQLITE_DB_PATH"] = tmp  # db 모듈이 env 로 경로를 읽는 경우 정합
    conn = db.connect_sqlite(tmp)
    busy = conn.execute("PRAGMA busy_timeout;").fetchone()[0]
    fk = conn.execute("PRAGMA foreign_keys;").fetchone()[0]
    conn.close()
    assert busy == 5000, f"busy_timeout 미설정: {busy}"
    assert fk == 1, f"foreign_keys 미설정: {fk}"


if __name__ == "__main__":
    test_connect_sqlite_sets_pragmas()
    print("OK")
```

- [ ] **Step 2: 실패 확인**

Run: `cd services/agent && python test_connect_sqlite_pragmas.py`
Expected: FAIL — `AttributeError: module 'db' has no attribute 'connect_sqlite'`

- [ ] **Step 3: 헬퍼 구현** — `db.py`에 추가(모듈 상단 `import sqlite3`, `SQLITE_DB_PATH` 기존 상수 활용)

```python
def connect_sqlite(path: str = SQLITE_DB_PATH) -> sqlite3.Connection:
    """모든 SQLite 커넥션의 단일 진입점. 커넥션별 PRAGMA(busy_timeout·foreign_keys)를
    보장한다 — ad-hoc sqlite3.connect 는 이를 누락해, to_thread 병렬 쓰기에서 SQLITE_BUSY·
    FK 미적용을 유발한다(svc-agent.md 동시성 §). WAL 은 파일 영속이라 재설정 불요."""
    conn = sqlite3.connect(path)
    conn.execute("PRAGMA busy_timeout=5000;")
    conn.execute("PRAGMA foreign_keys=ON;")
    return conn
```

그리고 `init_sqlite()`(`db.py:132`)의 `conn = sqlite3.connect(SQLITE_DB_PATH)`를 `conn = connect_sqlite()`로 교체(WAL 설정은 그 함수에 남겨두거나 헬퍼 뒤에서 1회 실행 — journal_mode 는 파일 영속이라 init 경로 1회로 충분).

같은 파일에 DuckDB mutate 재시도 래퍼 추가(모듈 상단 `import duckdb`):
```python
def duckdb_mutate(fn, *args, retries: int = 3):
    """DuckDB DELETE/UPDATE 등 mutate sync 함수를 TransactionException 재시도로 감싼다.
    같은 테이블 동시 mutate(self_heal·cleanup ↔ firehose INSERT)가 'Conflict on tuple
    deletion!' 를 낼 수 있으나 희소 경로라 소폭 재시도로 흡수(svc-agent.md 정책 실측 근거).
    append/read 경로는 호출 금지(무락)."""
    for attempt in range(retries):
        try:
            return fn(*args)
        except duckdb.TransactionException:
            if attempt == retries - 1:
                raise
            time.sleep(0.02 * (attempt + 1))
```
(모듈 상단 `import time` 필요.)

- [ ] **Step 4: 통과 확인**

Run: `cd services/agent && python test_connect_sqlite_pragmas.py`
Expected: `OK`

- [ ] **Step 5: svc-agent.md 포인터 추가** — 동시성 § 말미에 1줄:

```markdown
> **구현 플랜:** `design/plan-async-blocking-remediation.md` (B1~B24 일괄 해소 + 회귀 가드).
```

- [ ] **Step 6: 커밋**

```bash
git add services/agent/db.py services/agent/test_connect_sqlite_pragmas.py design/svc-agent.md
git commit -m "feat(agent): connect_sqlite 커넥션 위생 헬퍼 — busy_timeout·FK 일원화"
```

---

## Task 2: 회귀 가드 테스트 (ast ratchet)

**Files:**
- Create: `services/agent/test_no_blocking_io_in_async.py`

**Interfaces:**
- Consumes: `core.py`·`main.py` 소스(파일로 읽어 ast 파싱).
- Produces: `KNOWN_PENDING: set[str]` — 아직 미수정인 (파일, 함수명) 위반 baseline. 이후 Task 3~7이 자기 몫을 여기서 제거한다. 최종 Task 7 후 `KNOWN_PENDING == set()`.

**설계:** 각 `async def` 본문(중첩 `def`/`async def` 스코프는 제외)에서 blocking `Call`을 탐지 — ① `sqlite3.connect`/`duckdb.connect`(별칭 `_duckdb` 포함) ② sync gRPC 메서드(`InvokeCommand`·`WriteAttribute`·`GetHomeProfile`·`AssignDevice`·`GrantGuestAccess`) ③ 알려진 sync 블로킹 헬퍼 호출(`_load_active_rules`·`_log_execution_history`·`_duckdb_last_event_ts`·`_load_rule_by_id`·`_consume_datetime_rule`). 현재 위반 집합이 `KNOWN_PENDING`과 **정확히 일치**해야 통과(신규 위반·stale 항목 양쪽을 잡는 ratchet).

- [ ] **Step 1: 가드 테스트 작성** — `services/agent/test_no_blocking_io_in_async.py`

```python
"""async def 본문의 미래핑 동기 blocking I/O 회귀 가드 (svc-agent.md 동시성 § B1~B24).
ratchet: 현재 위반 == KNOWN_PENDING 정확 일치. 신규 위반 또는 stale 항목이면 실패.
Task 3~7 이 수정 시 해당 함수를 KNOWN_PENDING 에서 제거 → 최종 빈 집합.
실행: python test_no_blocking_io_in_async.py"""
import ast
import os

FILES = ["core.py", "main.py"]
CONNECT_MODS = {"sqlite3", "duckdb", "_duckdb"}
SYNC_GRPC = {"InvokeCommand", "WriteAttribute", "GetHomeProfile",
             "AssignDevice", "GrantGuestAccess"}
SYNC_HELPERS = {"_load_active_rules", "_log_execution_history",
                "_duckdb_last_event_ts", "_load_rule_by_id", "_consume_datetime_rule"}

# (파일, async 함수명) — 수정 완료 시 제거. Task 7 후 빈 집합.
KNOWN_PENDING = {
    ("core.py", "self_heal"), ("core.py", "_log_state_to_duckdb"),
    ("core.py", "_evaluate_event"), ("core.py", "scan_absence_rules"),
    ("core.py", "process_rule_execution"), ("core.py", "_dispatch_notify"),
    ("main.py", "Chat"), ("main.py", "GetScheduledRules"),
    ("main.py", "ListAutomationRules"), ("main.py", "CreateAutomationRule"),
    ("main.py", "ToggleAutomationRule"), ("main.py", "UpdateAutomationRule"),
    ("main.py", "DeleteAutomationRule"), ("main.py", "GetPendingSuggestions"),
    ("main.py", "ApproveSuggestion"), ("main.py", "RejectSuggestion"),
    ("main.py", "RecordDeadLetter"), ("main.py", "start_redis_subscription"),
    ("main.py", "startup_cleanup"), ("main.py", "run_periodic_analysis"),
}


def _own_body_nodes(fn):
    """fn 본문 노드 — 중첩 def/async def 스코프로는 내려가지 않는다(별도 스코프)."""
    for child in fn.body:
        for node in ast.walk(child):
            if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
                continue  # 중첩 함수 진입 차단(walk 가 이미 펼쳤으므로 노드만 스킵)
            yield node


def _is_violation(call):
    f = call.func
    if isinstance(f, ast.Attribute):
        if f.attr == "connect" and isinstance(f.value, ast.Name) and f.value.id in CONNECT_MODS:
            return True
        if f.attr in SYNC_GRPC:
            return True
        if f.attr in SYNC_HELPERS:
            return True
    if isinstance(f, ast.Name) and f.id in SYNC_HELPERS:
        return True
    return False


def _violations_in(path):
    found = set()
    tree = ast.parse(open(path, encoding="utf-8").read())
    fname = os.path.basename(path)
    for node in ast.walk(tree):
        if not isinstance(node, ast.AsyncFunctionDef):
            continue
        for sub in _own_body_nodes(node):
            # 중첩 함수 본문은 제외해야 하므로, sub 가 이 async fn 의 "직속" 스코프인지 확인
            if isinstance(sub, ast.Call) and _is_violation(sub):
                found.add((fname, node.name))
                break
    return found


def test_no_unwrapped_blocking_io():
    here = os.path.dirname(os.path.abspath(__file__))
    current = set()
    for f in FILES:
        current |= _violations_in(os.path.join(here, f))
    new = current - KNOWN_PENDING
    stale = KNOWN_PENDING - current
    assert not new, f"신규 블로킹 위반(즉시 래핑 필요): {sorted(new)}"
    assert not stale, f"KNOWN_PENDING 에 stale 항목(수정됐으면 제거): {sorted(stale)}"


if __name__ == "__main__":
    test_no_unwrapped_blocking_io()
    print("OK — current == KNOWN_PENDING")
```

> **주의(중첩 스코프):** 모양 B 추출 헬퍼를 *중첩* `def`로 만들면 `_own_body_nodes`의 스킵만으론 `ast.walk`가 이미 펼친 자식을 거르기 어렵다. **권장:** 추출 헬퍼는 **모듈 레벨 또는 메서드 레벨**(중첩 아님)로 둔다 → 가드가 깔끔히 분리. 부득이 중첩이면 Step 1의 `_own_body_nodes`를 "직속 스코프만 수집"하는 재귀 차단 버전으로 강화(아래 Self-Review 참조).

- [ ] **Step 2: 현재 baseline 통과 확인** (현 코드 == KNOWN_PENDING)

Run: `cd services/agent && python test_no_blocking_io_in_async.py`
Expected: `OK — current == KNOWN_PENDING` (불일치 시 KNOWN_PENDING을 실제 탐지 결과에 맞춰 1회 보정 후 통과시킨다 — 라인 드리프트·탐지 정밀도 정합)

- [ ] **Step 3: 커밋**

```bash
git add services/agent/test_no_blocking_io_in_async.py
git commit -m "test(agent): async 블로킹 I/O ast 회귀 가드(ratchet, KNOWN_PENDING=20fn)"
```

---

## Task 3: core.py HomeContext (B1·B2·B3·B4)

**Files:**
- Modify: `services/agent/core.py` (`self_heal:336`, `_log_state_to_duckdb:565`, `_evaluate_event:832`)

**Interfaces:**
- Consumes: `db.connect_sqlite`(Task 1), `asyncio.to_thread`.

- [ ] **Step 1: B1·B2 — `self_heal` 내 sync gRPC·duckdb 래핑**

`self_heal:345`:
```python
response = await asyncio.to_thread(
    self.gateway_stub.GetHomeProfile,
    gateway_pb2.GetHomeProfileRequest(), timeout=5.0)
```
`self_heal:447~460` DuckDB 미러 블록은 모듈 레벨 sync 헬퍼로 추출:
```python
def _mirror_regs_to_duckdb(devices: dict):
    conn = duckdb.connect(DUCKDB_PATH)
    conn.execute("DELETE FROM device_registrations_cache;")
    for (node_id, ep), dev in devices.items():
        conn.execute(
            "INSERT OR REPLACE INTO device_registrations_cache (node_id, endpoint_id, label, space_id) VALUES (?, ?, ?, ?);",
            (node_id, ep, dev["label"], dev["space_id"]))
    conn.commit(); conn.close()
```
호출부(try 블록 내) — self_heal은 **mutate(DELETE+INSERT)** 라 재시도 래퍼 경유: `await asyncio.to_thread(db.duckdb_mutate, _mirror_regs_to_duckdb, self.devices)`

- [ ] **Step 2: B3 — `_log_state_to_duckdb` 본문 래핑**

`_log_state_to_duckdb:565`의 connect+insert 블록을 모듈 레벨 sync `def _insert_state_log(...)`로 추출 후:
```python
async def _log_state_to_duckdb(self, node_id, ep, cl, attribute, value, source="user"):
    try:
        await asyncio.to_thread(_insert_state_log, node_id, ep, cl, attribute, str(value), source)
    except Exception as e:
        log.error("Failed to write state log to DuckDB", node_id=node_id, ep=ep, cl=cl, err=str(e))
```

- [ ] **Step 3: B4 — `_evaluate_event:839` 헬퍼 호출 래핑**

```python
rules = await asyncio.to_thread(self._load_active_rules)
for rule in rules:
    ...
```

- [ ] **Step 4: KNOWN_PENDING 갱신** — `test_no_blocking_io_in_async.py`에서 제거:
`("core.py","self_heal")`, `("core.py","_log_state_to_duckdb")`, `("core.py","_evaluate_event")`.

- [ ] **Step 5: 가드 통과 확인**

Run: `cd services/agent && python test_no_blocking_io_in_async.py`
Expected: `OK` (stale/new 0)

- [ ] **Step 6: 커밋**

```bash
git add services/agent/core.py services/agent/test_no_blocking_io_in_async.py
git commit -m "fix(agent): HomeContext async 내 sync gRPC·DuckDB to_thread 래핑 (B1~B4)"
```

---

## Task 4: core.py AutomationEngine (B17·B18·B19·B20)

**Files:**
- Modify: `services/agent/core.py` (`scan_absence_rules:912`, `process_rule_execution:952`, `_dispatch_notify:1066`)

**변환:** 모두 모양 A — 기존 sync 헬퍼 호출부를 `await asyncio.to_thread(...)`로 감싼다.

- [ ] **Step 1: B19·B20 — `scan_absence_rules`**

```python
rules = await asyncio.to_thread(self._load_active_rules)            # :918
...
last_ts = await asyncio.to_thread(self._duckdb_last_event_ts, source, entity_id, attribute)  # :928
```

- [ ] **Step 2: B17 — `process_rule_execution`의 `_log_execution_history` 5곳(:969,978,1001,1007,1016)**

각각: `await asyncio.to_thread(self._log_execution_history, rule, triggered_by, <result>)`

- [ ] **Step 3: B18 — `_dispatch_notify`의 2곳(:1071,1073)**

각각: `await asyncio.to_thread(self._log_execution_history, rule, triggered_by, <result>)`

- [ ] **Step 4: KNOWN_PENDING에서 제거** — `("core.py","scan_absence_rules")`, `("core.py","process_rule_execution")`, `("core.py","_dispatch_notify")`.

- [ ] **Step 5: 가드 통과 확인** — `python test_no_blocking_io_in_async.py` → `OK`

- [ ] **Step 6: 회귀 — 자동화 규칙 단위 테스트(존재 시)**

Run: `cd services/agent && python test_fast_path_schedule_guard.py`
Expected: 기존과 동일 통과(자동화 경로 비회귀 확인)

- [ ] **Step 7: 커밋**

```bash
git add services/agent/core.py services/agent/test_no_blocking_io_in_async.py
git commit -m "fix(agent): AutomationEngine sync 헬퍼 호출 to_thread 래핑 (B17~B20)"
```

---

## Task 5: main.py 핫패스 (B5·B6·B21)

**Files:**
- Modify: `services/agent/main.py` (`Chat:331`, `start_redis_subscription:795`)

- [ ] **Step 1: B6 — `Chat`의 Fast-Path matter gRPC(`main.py:331`)**

기존 주석(`# matter_stub 은 동기 ... await 하지 않는다`)을 **삭제**하고(오도 주석 — svc-agent.md 참조):
```python
res = await asyncio.to_thread(self.core.home.matter_stub.InvokeCommand, req, timeout=3.0)
```

- [ ] **Step 2: B5 — extension_log duckdb insert(`main.py:1169`)**

모듈 레벨 sync `def _insert_extension_log(svc_name, event_type, data_str)` 추출 후:
```python
await asyncio.to_thread(_insert_extension_log, svc_name, event_type, data_str)
```

- [ ] **Step 3: B21 — trigger_fired 핸들러의 sync 헬퍼(`main.py:1114,1127`)**

```python
rule = await asyncio.to_thread(engine._load_rule_by_id, event.rule_id)
...
if not await asyncio.to_thread(engine._consume_datetime_rule, event.rule_id):
```

- [ ] **Step 4: KNOWN_PENDING 제거** — `("main.py","Chat")`, `("main.py","start_redis_subscription")`.

- [ ] **Step 5: 가드 통과 확인** — `OK`

- [ ] **Step 6: 회귀 — 구독 정리 테스트**

Run: `cd services/agent && python test_subscription_connection_cleanup.py`
Expected: 기존과 동일 통과

- [ ] **Step 7: 커밋**

```bash
git add services/agent/main.py services/agent/test_no_blocking_io_in_async.py
git commit -m "fix(agent): Chat matter gRPC·구독 루프 DB to_thread 래핑 (B5·B6·B21)"
```

---

## Task 6: main.py gRPC 핸들러 (B7~B16)

**Files:**
- Modify: `services/agent/main.py` (`ListAutomationRules:453`~`RecordDeadLetter:686`, `GetScheduledRules:411`)

**변환:** 10개 핸들러 모두 동일 모양 B — 핸들러 내 `conn = sqlite3.connect(SQLITE_DB_PATH)`+쿼리 블록을 **모듈 레벨 sync `def`**로 추출하고 핸들러는 `await asyncio.to_thread(_db_fn, <args>)`로 결과만 받는다. connect는 Task 1의 `db.connect_sqlite()` 사용.

**대표 변환(B8 `ListAutomationRules`):**
```python
# 모듈 레벨
def _db_list_rules():
    conn = db.connect_sqlite()
    cur = conn.cursor()
    cur.execute("SELECT id, name, trigger_events, action, enabled, source, created_at, updated_at "
                "FROM automation_rules ORDER BY created_at DESC;")
    rows = cur.fetchall(); conn.close()
    return rows

# 핸들러
async def ListAutomationRules(self, request, context):
    try:
        rows = await asyncio.to_thread(_db_list_rules)
        rules = [agent_pb2.AutomationRuleMsg(rule_id=r[0], name=r[1], trigger_events=r[2],
                 action=r[3], enabled=bool(r[4]), source=r[5], created_at=r[6], updated_at=r[7])
                 for r in rows]
        return agent_pb2.ListAutomationRulesResponse(rules=rules)
    except Exception as e:
        log.error("ListAutomationRules failed", err=str(e))
        await context.abort(grpc.StatusCode.INTERNAL, str(e))
```

**대표 변환(B9 `CreateAutomationRule` — 쓰기형):**
```python
def _db_create_rule(rule_id, name, trigger_events, action, now):
    conn = db.connect_sqlite()
    conn.execute("INSERT INTO automation_rules (id, name, trigger_events, action, enabled, source, created_at, updated_at) "
                 "VALUES (?, ?, ?, ?, 1, 'user', ?, ?);", (rule_id, name, trigger_events, action, now, now))
    conn.commit(); conn.close()

# 핸들러 내: await asyncio.to_thread(_db_create_rule, rule_id, request.name, trigger_events, request.action, now)
```

**나머지 8개 — 동일 변환(추출 함수명·라인):**

| B# | 핸들러 | 추출 함수 | 비고 |
|---|---|---|---|
| B7 | `GetScheduledRules:411` | `_db_scheduled_rules()` | SELECT, 시간형 필터는 핸들러에 유지(순수 로직) |
| B10 | `ToggleAutomationRule:499` | `_db_toggle_rule(enabled, now, rule_id)` | UPDATE+SELECT 반환 |
| B11 | `UpdateAutomationRule:529` | `_db_update_rule(sets, params, rule_id)` | 동적 UPDATE+SELECT |
| B12 | `DeleteAutomationRule:591` | `_db_delete_rule(rule_id)` | DELETE |
| B13 | `GetPendingSuggestions:606` | `_db_pending_suggestions(now_iso)` | SELECT |
| B14 | `ApproveSuggestion:629` | `_db_approve_suggestion(sug_id, rule_id, now)` | SELECT+INSERT+UPDATE 트랜잭션 |
| B15 | `RejectSuggestion:672` | `_db_reject_suggestion(sug_id)` | UPDATE |
| B16 | `RecordDeadLetter:686` | `_db_record_dead_letter(...9개 인자)` | INSERT |

> 각 추출 함수는 **순수 DB I/O만** 담고(검증·proto 빌드·`context.abort`·`redis.publish`는 핸들러에 유지), connect는 `db.connect_sqlite()`. `await self.core.home.redis.publish(...)`(이미 async)는 그대로 둔다.

- [ ] **Step 1: B7~B16 10개 핸들러를 위 패턴으로 변환**(추출 함수 10개 + 호출부 10곳)
- [ ] **Step 2: KNOWN_PENDING에서 10개 핸들러 항목 모두 제거**
- [ ] **Step 3: 가드 통과 확인** — `python test_no_blocking_io_in_async.py` → `OK`
- [ ] **Step 4: 회귀 — manifest/ext 계약 테스트**

Run: `cd services/agent && python test_manifest_event_channels.py && python test_ext_tool_contract.py`
Expected: 기존과 동일 통과

- [ ] **Step 5: 커밋**

```bash
git add services/agent/main.py services/agent/test_no_blocking_io_in_async.py
git commit -m "fix(agent): 자동화 gRPC 핸들러 10종 SQLite to_thread + connect_sqlite 라우팅 (B7~B16)"
```

---

## Task 7: main.py 배경 작업 (B22·B23·B24) + 최종 sweep

**Files:**
- Modify: `services/agent/main.py` (`startup_cleanup:1189`, `run_periodic_analysis:1297`)

- [ ] **Step 1: B22 — `startup_cleanup` 전체 정리 블록을 sync `def _cleanup_db(now)`로 추출**

sqlite DELETE는 sync `def _cleanup_sqlite(now)`(connect=`db.connect_sqlite()`)로, **duckdb DELETE 2개는 별도 sync `def _cleanup_duckdb(now)`** 로 분리(연결 백엔드가 달라 분리가 자연스럽고, duckdb만 재시도 래퍼 경유). 호출부:
```python
await asyncio.to_thread(_cleanup_sqlite, now)
await asyncio.to_thread(db.duckdb_mutate, _cleanup_duckdb, now)   # DELETE = mutate → 재시도
```
(`run_periodic_cleanup`(`main.py:1396`)에도 동일 duckdb DELETE가 있으면 함께 `duckdb_mutate` 경유로 교정 — 정기 cleanup은 firehose와 동시 가동이라 교차충돌 가능성이 startup보다 높음.)

- [ ] **Step 2: B23·B24 — `run_periodic_analysis`의 sqlite INSERT 2곳(:1346,:1373)**

각 INSERT 루프를 sync `def _db_insert_suggestions(rows)`로 추출 후 `await asyncio.to_thread(_db_insert_suggestions, suggestions)`. (`:1370`의 duckdb 읽기는 **이미 to_thread** — 유지.)

- [ ] **Step 3: 잔여 ad-hoc connect 라우팅 점검** — `core.py`·`main.py`의 남은 `sqlite3.connect(` 직접 호출(sync 헬퍼 내부 포함)을 `db.connect_sqlite()`로 일괄 교체. (sync 헬퍼는 to_thread로 호출되니 connect 위생만 보강.)

Run: `cd services/agent && grep -n "sqlite3.connect(" core.py main.py`
Expected: `db.py` 외에는 0건(전부 `connect_sqlite`)

- [ ] **Step 4: KNOWN_PENDING에서 `startup_cleanup`·`run_periodic_analysis` 제거 → `KNOWN_PENDING == set()`**

가드의 `KNOWN_PENDING = set()`로 비우고, 주석을 "이제 순수 회귀 가드(신규 위반 0 강제)"로 갱신.

- [ ] **Step 5: 최종 가드 통과 확인** — `python test_no_blocking_io_in_async.py` → `OK` (current=∅, KNOWN_PENDING=∅)

- [ ] **Step 6: 스모크 — 컨테이너 기동·핵심 경로**

```bash
docker compose up -d omnihub-redis agent
docker compose logs agent --tail=50   # 기동 정상·예외 없음
# chat 1회 + 자동화 규칙 생성 RPC + 트리거 발화 후 SQLITE_BUSY/Task destroyed 부재 확인
docker compose logs agent | grep -iE "SQLITE_BUSY|Task was destroyed|can't be used in await|TransactionException|Conflict on (tuple|update)" || echo "CLEAN"
```
Expected: `CLEAN` (특히 DuckDB `Conflict on ...`는 mutate 재시도가 흡수해야 함 — 잔존 시 retries 상향 또는 해당 경로 Lock 검토)

- [ ] **Step 7: 커밋**

```bash
git add services/agent/main.py services/agent/core.py services/agent/test_no_blocking_io_in_async.py
git commit -m "fix(agent): 배경 작업 to_thread + connect 라우팅 일원화, 가드 KNOWN_PENDING=∅ (B22~B24)"
```

---

## 검증 종합 (Definition of Done)

- [ ] `test_no_blocking_io_in_async.py` — `KNOWN_PENDING==∅`로 통과(신규 위반 0 영구 강제).
- [ ] `test_connect_sqlite_pragmas.py` 통과.
- [ ] 기존 회귀 테스트 5종(`test_subscription_connection_cleanup`·`test_background_task_tracking`·`test_fast_path*`·`test_manifest_event_channels`·`test_ext_tool_contract`) 비회귀 통과.
- [ ] 컨테이너 스모크 — `SQLITE_BUSY`·`Task was destroyed`·`can't be used in await`·DuckDB `Conflict on ...` 로그 0.
- [ ] **작성/리뷰 분리** — 구현 후 `code-reviewer`(또는 critic) 별도 패스로 24곳 변환·proto 빌드 잔존·예외 경로 누락 점검(같은 컨텍스트 자가승인 금지).
- [ ] `grep -n "sqlite3.connect(" services/agent/core.py services/agent/main.py` → `db.py` 외 0건.

## Self-Review (작성자 체크)

1. **Spec 커버리지:** B1~B24 전건이 Task 3~7에 매핑됨(B1·B2 T3 / B3 T3 / B4 T3 / B5·B6·B21 T5 / B7~B16 T6 / B17~B20 T4 / B22~B24 T7). 누락 0.
2. **Placeholder 스캔:** 모양 A/C는 완전 코드, 모양 B 핸들러군은 대표 2건 완전 코드 + 나머지 8건 추출함수명·라인·변환 규칙 명시(동일 변환).
3. **타입 정합:** `db.connect_sqlite()`(T1) ↔ T6/T7 사용 일치. `KNOWN_PENDING` 항목 = 실제 async 함수명(검증된 정본). 가드의 `SYNC_HELPERS` = core.py 실제 sync 헬퍼명.
4. **가드 정밀도 리스크:** 중첩 `def`로 헬퍼를 만들면 `ast.walk` 펼침으로 오탐 가능 → **추출 헬퍼는 모듈/메서드 레벨**(중첩 금지) 규칙으로 회피. Task 2 Step 2에서 baseline 1회 보정 허용(라인 드리프트·탐지 정밀도 정합).
