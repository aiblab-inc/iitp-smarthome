# D30 M2·M4 — tool-loop 가드 턴 스코프 + tool 호출 예외 안전망 회귀 가드.
#
# M4 실측 결함(2026-07-06): _prior_tool_sigs 가 스레드 전체 이력(체크포인터로 턴·재시작 초월
# 누적)을 근거로 삼아, 복구 후에도 이전 턴의 실패 결과("'on' 미지원")를 재생 — 정당한 반복
# 제어까지 차단. 가드 근거는 마지막 HumanMessage 이후(현재 턴)로 한정한다.
# M2 실측 결함: LLM 의 잘못된 스키마 호출(pydantic ValidationError)이 그래프 밖까지 전파돼
# 채팅 스트림 전체가 죽음 — 전 예외를 해당 호출의 ToolMessage 오류로 변환한다(E6 동형).
#
# 실행: .venv/bin/python3 services/agent/test_tool_guard_turn_scope.py
import inspect
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "core"))

from langchain_core.messages import AIMessage, HumanMessage, ToolMessage

from core.agent_core import AgentCore, _current_turn_messages, _prior_tool_sigs, _tool_sig

ARGS = {"targets": [{"node_id": "node-1", "ep": 1}], "action": "on"}


def _ai_with_call(call_id, name, args):
    return AIMessage(content="", tool_calls=[{"id": call_id, "name": name, "args": args, "type": "tool_call"}])


def _turn(question, call_id, name, args, result):
    """1턴 = Human → AI(tool_calls) → ToolMessage."""
    return [
        HumanMessage(content=question),
        _ai_with_call(call_id, name, args),
        ToolMessage(content=result, tool_call_id=call_id, name=name),
    ]


def test_이전_턴_실패가_현재_턴_가드에서_제외된다():
    # 턴 1: 실패 이력(콜드스타트 시절) / 턴 2: 사용자 재요청(도구 호출 전 시점)
    history = _turn("거실등 켜줘", "c1", "control_device", ARGS, "실패(1): '거실등'('on' 미지원)")
    history += [HumanMessage(content="거실등 켜줘")]

    sigs = _prior_tool_sigs(_current_turn_messages(history))

    assert _tool_sig("control_device", ARGS) not in sigs, "이전 턴 결과가 가드에 재생됨 — 턴 스코프 실패(M4 회귀)"


def test_같은_턴_내_중복은_계속_차단된다():
    # 같은 턴 내 라운드 1 실행 이력 → 라운드 2 동일 호출은 가드 대상이어야 함(원래 의도 보존)
    history = _turn("거실등 켜줘", "c1", "control_device", ARGS, "성공(1): '거실등'")

    sigs = _prior_tool_sigs(_current_turn_messages(history))

    assert sigs.get(_tool_sig("control_device", ARGS)) == "성공(1): '거실등'", (
        "같은 턴 내 직전 라운드 결과가 가드에서 빠짐 — 폭주 차단 상실"
    )


def test_HumanMessage_부재면_전체_반환():
    # automation_graph 경로(무인) — 현행 동작 유지
    msgs = [_ai_with_call("c1", "t", {}), ToolMessage(content="r", tool_call_id="c1", name="t")]
    assert _current_turn_messages(msgs) == msgs
    assert _current_turn_messages([]) == []


def test_스키마_불일치는_ValidationError_로_잡힌다():
    # 실측 재현: control_device 에 top-level action 누락 → pydantic ValidationError.
    # PII 요약(loc/msg 만, 인자 값 미포함)이 _action_node 로깅 계약과 맞는지도 확인.
    from pydantic import ValidationError
    from langchain_core.tools import tool as lc_tool

    @lc_tool
    def control_device(targets: list, action: str) -> str:
        """dummy"""
        return "ok"

    raised = None
    try:
        control_device.invoke({"targets": [{"action": "on", "node_id": "node-7"}]})  # action 누락
    except ValidationError as ve:
        raised = ve
    assert raised is not None, "스키마 불일치가 ValidationError 를 내지 않음 — M2 전제 붕괴"

    issues = "; ".join(
        f"{'.'.join(str(p) for p in e.get('loc', ()))}: {e.get('msg', '')}" for e in raised.errors()
    )
    assert "action" in issues, f"오류 위치(loc)가 요약에 없음: {issues}"
    assert "node-7" not in issues, f"요약에 인자 값이 새어들어감(PII): {issues}"


def test_action_node_소스가_전_예외를_ToolMessage_로_변환():
    # 구조 회귀 가드: bare invoke 로 되돌아가지 않았는지 소스 수준 확인.
    src = inspect.getsource(AgentCore._action_node)
    assert "except ValidationError" in src, "M2 ValidationError 안전망 소실"
    assert "except Exception" in src, "M2 일반 예외 안전망 소실"
    assert "tool.args_invalid" in src and "tool.invoke_failed" in src, "M2 이벤트 태그 소실"
    assert "_current_turn_messages" in src, "M4 턴 스코프 소실 — 전체 이력 가드로 회귀"


if __name__ == "__main__":
    tests = [v for k, v in sorted(globals().items()) if k.startswith("test_") and callable(v)]
    failed = 0
    for t in tests:
        try:
            t()
            print(f"PASS {t.__name__}")
        except AssertionError as e:
            failed += 1
            print(f"FAIL {t.__name__}: {e}")
    print(f"\n{len(tests) - failed}/{len(tests)} passed")
    sys.exit(1 if failed else 0)
