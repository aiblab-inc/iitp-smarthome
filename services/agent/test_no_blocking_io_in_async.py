"""async def 본문의 미래핑 동기 blocking I/O 회귀 가드 (svc-agent.md 동시성 § B1~B24).
ratchet: 현재 위반 == KNOWN_PENDING 정확 일치. 신규 위반 또는 stale 항목이면 실패.
Task 3~7 이 수정 시 해당 함수를 KNOWN_PENDING 에서 제거 → 최종 빈 집합.
실행: python test_no_blocking_io_in_async.py"""
import ast
import os
import pathlib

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
    """fn 본문 노드 — 중첩 def/async def 스코프로는 내려가지 않는다(별도 스코프).

    ast.walk 를 쓰면 중첩 함수를 '스킵' 해도 그 자식이 이미 큐에 올라와 있어
    완전한 배제가 불가능하다. ast.iter_child_nodes 기반 재귀 walker 로 중첩 함수
    경계에서 재귀를 명시 중단한다.

    두 곳에서 가드한다:
      1. fn.body 직속 FunctionDef/AsyncFunctionDef 는 outer loop 에서 skip.
      2. 더 깊이 있는 중첩 함수(루프·if·try 등 안에 정의된)는 _walk 재귀에서 skip.
    """
    def _walk(node):
        yield node
        for child in ast.iter_child_nodes(node):
            # 중첩 함수/비동기 함수는 별도 스코프 — 재귀 진입 차단
            if isinstance(child, (ast.FunctionDef, ast.AsyncFunctionDef)):
                continue
            yield from _walk(child)

    for stmt in fn.body:
        # fn.body 직속 중첩 함수도 별도 스코프 — _walk 에 넘기지 않는다
        if isinstance(stmt, (ast.FunctionDef, ast.AsyncFunctionDef)):
            continue
        yield from _walk(stmt)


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
    tree = ast.parse(pathlib.Path(path).read_text(encoding="utf-8"))
    fname = os.path.basename(path)
    for node in ast.walk(tree):
        if not isinstance(node, ast.AsyncFunctionDef):
            continue
        for sub in _own_body_nodes(node):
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
