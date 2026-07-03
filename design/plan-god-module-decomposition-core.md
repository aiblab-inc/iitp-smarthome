# agent core.py → core/ 패키지 분해 구현 플랜 (순수 코드이동)

> **For agentic workers:** REQUIRED SUB-SKILL: `superpowers:subagent-driven-development`(권장) 또는 `superpowers:executing-plans`. 스텝은 체크박스(`- [ ]`).

**Goal:** agent `services/agent/core.py`(2,597줄)를 `core/` 레이어드 패키지(7모듈)로 순수 이동 분해하고, `core/__init__.py`가 공개 표면을 재-export해 소비자(main.py·fast_path.py·control_cl.py·테스트 13종) import를 무변경 보존한다.

**Architecture:** 로직·시그니처 불변, 파일 위치만 변경. 의존 그래프 실측 결과 **순환 import 위험 없음**(어떤 클래스도 다른 클래스를 인스턴스화 안 함 — 교차결합은 타입힌트·main.py 콜백·전역 싱글턴·덕타이핑뿐, 전부 import-time 아님). 계층: leaf(grpc_targets·tasks·matter_io) → home_context → {automation_engine, agent_core}, analysis 독립.

**Tech Stack:** Python 3.11+, langgraph, grpcio, sqlite3/duckdb. venv `.venv/bin/python3`. 테스트 = flat `test_*.py`(`cd services/agent && ../../.venv/bin/python3 test_X.py`).

## Global Constraints

- **순수 코드이동** — 함수/메서드/클래스 본문·시그니처 불변. 위치만 변경. (정본 = `design/god-module-decomposition.md` Part 3)
- **동작 증명 = 기존 테스트 무변경 통과** — 13개 `test_*.py`가 로직 수정 없이 통과. 허용 변경 = (a) 신규 모듈의 import 추가, (b) ratchet FILES 목록 갱신뿐.
- **import 표면 보존** — 소비자는 `import core` / `from core import X`를 그대로 쓴다. `core/__init__.py`가 전 공개 심볼 재-export.
- **`import core` 스모크 필수** — 순환 import는 파이썬이 import 시점에 던진다. 매 검증에 `python -c "import core"` 포함.
- 공유 logger(structlog) 유지. Greenfield.

## File Structure

- Create: `services/agent/core/__init__.py`(재-export)·`grpc_targets.py`·`tasks.py`·`matter_io.py`·`home_context.py`·`automation_engine.py`·`agent_core.py`·`analysis.py`
- Delete: `services/agent/core.py`
- Modify: `services/agent/test_no_blocking_io_in_async.py`(FILES 글롭 전환)
- 소비자(main.py·fast_path.py·control_cl.py·테스트) **무수정**(재-export가 표면 보존).

> **원자성:** `core.py`와 `core/`는 이름 충돌로 공존 불가 → 분해는 한 커밋에 원자적으로 수행(모듈 생성 + core.py 삭제 + 검증). 단계는 아래 순서(leaf→mid→top→__init__→삭제→검증)로 진행하되 커밋은 마지막 1회.

---

## Task 1: core.py → core/ 패키지 (원자적 순수 이동)

**Files:** 위 File Structure 전체.

**Interfaces (Produces — `core/__init__.py` 재-export 공개 표면, 이 목록이 소비자 계약):**
- 클래스: `HomeContext`·`AutomationEngine`·`AgentCore`·`AnalysisGraph`
- TypedDict: `ChatState`·`AutomationState`
- 전역 싱글턴: `set_global_agent_core`·`_get_global_agent_core`
- grpc 헬퍼: `get_runtime_dir`·`resolve_grpc_target`·`grpc_bind_target`·`is_uds_target`·`uds_path`·`health_key`
- 상수: `SQLITE_DB_PATH`·`DUCKDB_PATH`·`LOCAL_TZ`·`HEALTH_TTL`·`HEALTH_INTERVAL`·`_TIME_TRIGGER_TYPES`·`_AUDIENCES_PREFIX`·`CLUSTER_NAMES`
- 검증기: `_validate_trigger_events`·`_validate_direct_commands`·`_insert_automation_rule`·`_validate_rrule_str`
- matter_io: `_build_invoke_params`·`_build_write_value`·`_set_write_value`
- ext-tool: `make_ext_tool`·`_build_ext_tool_message`·`_ext_retriable`·`_struct_to_pydict`·`_tool_sig`·`_prior_tool_sigs`
- tasks: `_spawn`·`_background_tasks`

> 위 목록 = (main.py `from core import` 전량) ∪ (테스트가 `import core; core.X`로 접근하는 모듈 심볼). **main.py의 `core.home`·`core.llm`·`core.chat_graph`·`core.register_ext_tools` 등은 로컬 AgentCore 인스턴스 속성이지 모듈 심볼이 아니므로 재-export 대상 아님**(혼동 주의).

**모듈→심볼 배치(정본):**

| 모듈 | 심볼 |
|---|---|
| `grpc_targets.py` | get_runtime_dir·resolve_grpc_target·grpc_bind_target·is_uds_target·uds_path·health_key + SQLITE_DB_PATH·DUCKDB_PATH·LOCAL_TZ·HEALTH_TTL·HEALTH_INTERVAL |
| `tasks.py` | `_spawn`·`_background_tasks` |
| `matter_io.py` | `_build_invoke_params`·`_build_write_value`·`_set_write_value`·`SafeFormatter`·`_safe_formatter` |
| `home_context.py` | HomeContext + `_mirror_regs_to_duckdb`·`_insert_state_log`·`_render_device_lines`·`_device_type_label`·`device_type_names`·`_load_device_canon`·`_DEVICE_CANON`·`CLUSTER_NAMES`(+ 관련 sensor 상수) |
| `automation_engine.py` | AutomationEngine + `_row_to_rule`·`_RULE_COLS` |
| `agent_core.py` | AgentCore + `ChatState`·`AutomationState` + 검증기 5종 + 전역 싱글턴 3심볼 + ext-tool 4종·`_tool_sig`·`_prior_tool_sigs`·`_sync_redis_publish` + `_TIME_TRIGGER_TYPES`·`_AUDIENCES_PREFIX` + `_query_analyze_log`(데드코드, 방치) |
| `analysis.py` | AnalysisGraph |

> 계층 규칙: home_context는 leaf(grpc_targets·tasks·matter_io)만 import. automation_engine·agent_core는 home_context + leaf import. **어떤 모듈도 agent_core를 import하지 않는다**(automation_engine의 AgentCore 역참조는 런타임 전역 싱글턴 경유라 import 불요). analysis는 무의존. `from control_cl import ACTION_CL, WRITE_ATTR`는 필요한 모듈(agent_core)에 유지.

- [ ] **Step 1: 기준선 그린 기록**

Run: `cd services/agent && ../../.venv/bin/python3 -m py_compile core.py main.py && for t in test_*.py; do ../../.venv/bin/python3 "$t" >/dev/null 2>&1 && echo "PASS $t" || echo "FAIL $t"; done`
Expected: py_compile 성공, 13개 `PASS`. 이 목록을 기록(최종 대조 기준).

- [ ] **Step 2: leaf 모듈 3개 생성 (grpc_targets·tasks·matter_io)**

`core/` 디렉터리 생성. 위 배치표대로 각 leaf 모듈에 심볼을 **본문 그대로** 이동하고, 각 모듈 상단에 그 심볼이 쓰는 import만(예 grpc_targets=os·filepath·grpc; matter_io=structpb·string 등) 추가. leaf는 다른 core 모듈을 import하지 않는다.

Run: `cd services/agent && ../../.venv/bin/python3 -m py_compile core/grpc_targets.py core/tasks.py core/matter_io.py`
Expected: 성공.

- [ ] **Step 3: home_context.py 생성**

HomeContext + 전용 헬퍼(배치표)를 이동. 상단에 `from core.grpc_targets import ...`·`from core.tasks import _spawn`·`from core.matter_io import ...`(HomeContext가 실제 쓰는 것만) + 외부 import(duckdb·sqlite3·grpc·logger 등).

Run: `cd services/agent && ../../.venv/bin/python3 -m py_compile core/home_context.py`
Expected: 성공.

- [ ] **Step 4: automation_engine.py·agent_core.py·analysis.py 생성**

각각 배치표대로 이동. import:
- automation_engine: `from core.home_context import HomeContext`·`from core.tasks import _spawn`·`from core.matter_io import _set_write_value`·`from core.grpc_targets import ...` + 외부.
- agent_core: `from core.home_context import HomeContext`·`from core.matter_io import _build_invoke_params, _build_write_value`·`from core.grpc_targets import ...`·`from control_cl import ACTION_CL, WRITE_ATTR` + 외부(langgraph·langchain·grpc·redis 등). 검증기·전역싱글턴·ext-tool 헬퍼 포함.
- analysis: AnalysisGraph + 외부 import만(무 core 의존).

Run: `cd services/agent && ../../.venv/bin/python3 -m py_compile core/automation_engine.py core/agent_core.py core/analysis.py`
Expected: 성공(개별 py_compile은 순환을 못 잡음 — Step 6 스모크가 잡는다).

- [ ] **Step 5: core/__init__.py 재-export**

Interfaces의 공개 표면 전량을 각 심볼이 안착한 서브모듈에서 import해 재-export:

```python
"""core 패키지 공개 표면 — core.py 단일모듈과 import 호환(순수 분해).
소비자(main.py·fast_path·control_cl·test_*)는 `import core` / `from core import X` 무변경."""
from core.grpc_targets import (
    get_runtime_dir, resolve_grpc_target, grpc_bind_target, is_uds_target, uds_path, health_key,
    SQLITE_DB_PATH, DUCKDB_PATH, LOCAL_TZ, HEALTH_TTL, HEALTH_INTERVAL,
)
from core.tasks import _spawn, _background_tasks
from core.matter_io import _build_invoke_params, _build_write_value, _set_write_value
from core.home_context import HomeContext, CLUSTER_NAMES
from core.automation_engine import AutomationEngine
from core.agent_core import (
    AgentCore, ChatState, AutomationState,
    set_global_agent_core, _get_global_agent_core,
    _validate_trigger_events, _validate_direct_commands, _insert_automation_rule, _validate_rrule_str,
    make_ext_tool, _build_ext_tool_message, _ext_retriable, _struct_to_pydict, _tool_sig, _prior_tool_sigs,
    _TIME_TRIGGER_TYPES, _AUDIENCES_PREFIX,
)
from core.analysis import AnalysisGraph
```

(실제 심볼이 다른 모듈에 안착했으면 import 경로를 그에 맞게. 목표 = 위 Interfaces 전량이 `core.X`로 접근 가능.)

- [ ] **Step 6: core.py 삭제 + import 스모크 (순환 검출)**

Run: `cd services/agent && rm core.py && ../../.venv/bin/python3 -c "import core; print('IMPORT_OK', bool(core.AgentCore), bool(core.HomeContext), bool(core._build_invoke_params), bool(core.CLUSTER_NAMES))"`
Expected: `IMPORT_OK True True True True`. `ImportError`(순환)·`AttributeError`(재-export 누락) 시 → 해당 모듈 배치/`__init__` 수정.

- [ ] **Step 7: ratchet FILES 글롭 전환 (P3a 흡수)**

`test_no_blocking_io_in_async.py`의 `FILES = ["core.py", "main.py", "db.py"]`를 core/ 패키지 스캔으로:

```python
import glob
FILES = sorted(glob.glob("core/*.py")) + ["main.py", "db.py"]
```

(core.py 단일파일 → core/ 패키지가 됐으므로 디렉터리 스캔. 향후 이동에도 안 깨짐.)

- [ ] **Step 8: 전체 검증 — 13 테스트 무변경 통과 + 기동**

Run:
```bash
cd services/agent
../../.venv/bin/python3 -m py_compile main.py $(ls core/*.py)
for t in test_*.py; do ../../.venv/bin/python3 "$t" >/dev/null 2>&1 && echo "PASS $t" || echo "FAIL $t"; done
../../.venv/bin/python3 -c "import main" && echo "MAIN_IMPORT_OK"
```
Expected: 13개 전부 `PASS`(Step 1 목록과 동일), `MAIN_IMPORT_OK`. 특히 `test_no_blocking_io_in_async.py`(글롭이 core/*.py 전체 스캔·위반 0)·`test_background_task_tracking.py`(core._spawn 재-export 확인)·`test_invoke_params`·`test_rrule_validation`·`test_cluster_names_sensor_ids`(언더스코어/상수 재-export 확인).

컨테이너 기동 스모크(가능 시): `docker compose up -d agent && docker compose logs --since 30s agent | grep -iE 'started|listen|error'` — Expected: 정상 기동, ImportError/AttributeError 없음.

- [ ] **Step 9: 순수 이동 증명 — 선언 집합 대조**

Run:
```bash
cd services/agent
git stash -u
grep -hE '^def |^class |^[A-Z_]+ = |^    def ' core.py | sed 's/^    //' | sort > /tmp/core_before.txt
git stash pop
grep -hE '^def |^class |^[A-Z_]+ = |^    def ' core/*.py | sed 's/^    //' | sort | uniq > /tmp/core_after.txt
diff /tmp/core_before.txt /tmp/core_after.txt
```
Expected: `diff` 출력이 **__init__.py 재-export로 인한 중복/이동분 외 로직 선언 불일치 0**. (재-export는 `from ... import` 라 `^def`/`^class` 매치 안 됨 → 클래스·함수 선언 집합은 before==after. 상수 재-export는 `from` 문이라 매치 제외.) 불일치가 로직 선언이면 이동 누락·중복 → 수정.

- [ ] **Step 10: 커밋**

```bash
git add services/agent/core services/agent/test_no_blocking_io_in_async.py
git add -u services/agent/core.py   # 삭제 스테이징
git commit -m "refactor(agent): core.py → core/ 패키지 7모듈 분해 (순수 코드이동)

2597줄 단일 core.py 를 grpc_targets·tasks·matter_io(leaf)·home_context·automation_engine·
agent_core·analysis + __init__ 재-export 로 분할. 의존 그래프 실측상 순환 없음(클래스 상호
인스턴스화 0·교차결합은 콜백/전역싱글턴/덕타이핑). 소비자 import 무변경(재-export 표면 보존).
ratchet FILES 를 core/*.py 글롭으로 전환(P3a). 검증: import 스모크·13 test 무변경 PASS·
main import·기동, class/def 선언집합 before==after.

Co-Authored-By: Claude Fable 5 <noreply@anthropic.com>"
```

---

## Self-Review (스펙 대조)

- **스펙 커버리지:** 설계 Part 3 7모듈 레이아웃=Step 2~5, __init__ 재-export 표면=Interfaces·Step 5, ratchet 글롭(P3a)=Step 7, 순환 검출=Step 6 스모크. 갭 없음.
- **플레이스홀더:** 없음. 모듈→심볼 배치는 정본 표, 재-export는 실측 심볼 목록, 검증은 실행 명령+기대출력.
- **타입/이름 일관성:** 재-export 목록 = main.py `from core import`(실측) ∪ 테스트 `core.X`(실측). 인스턴스 속성(`core.home` 등) 오분류 배제 명시.
- **원자성 주의:** core.py↔core/ 공존 불가라 한 커밋. Step 순서(leaf→top→__init__→삭제→검증)로 순환·누락을 단계 검출하되 커밋은 Step 10 1회.
- **검증 철학:** TDD "실패 테스트"는 순수 이동에 부적합 → 이중 게이트(기존 13 test 무변경 통과 + import 스모크 + 선언집합 diff).
