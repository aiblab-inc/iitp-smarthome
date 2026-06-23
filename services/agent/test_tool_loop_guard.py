"""tool-loop 가드 단위 검증.

동일 (도구, 인자) 반복 호출을 차단해 폭주 루프를 끊는다(라이브 E2E 2026-06-23:
gemma4:26b 가 약국 질의에 control_device(off) 를 5회까지 반복해 캡 도달·물리 오작동).
순수 헬퍼(_tool_sig / _prior_tool_sigs)만 검증 — Redis·gRPC·LLM 불요.
실행: ../../.venv/bin/python3 test_tool_loop_guard.py
"""
from langchain_core.messages import AIMessage, ToolMessage, HumanMessage

import core


def test_tool_sig_is_order_invariant_and_distinguishing():
    a = core._tool_sig("control_device", {"action": "off", "targets": [{"node_id": "node-1", "ep": 1}]})
    b = core._tool_sig("control_device", {"targets": [{"node_id": "node-1", "ep": 1}], "action": "off"})
    assert a == b, "키 순서가 달라도 같은 시그니처여야 한다"

    c = core._tool_sig("control_device", {"action": "on", "targets": [{"node_id": "node-1", "ep": 1}]})
    assert a != c, "인자(action)가 다르면 다른 시그니처여야 한다"

    d = core._tool_sig("search_local_places", {"action": "off", "targets": [{"node_id": "node-1", "ep": 1}]})
    assert a != d, "도구명이 다르면 다른 시그니처여야 한다"


def test_prior_tool_sigs_maps_signature_to_result():
    """메시지 이력에서 (AIMessage.tool_calls ↔ ToolMessage.tool_call_id) 를 짝지어
    이전 실행 시그니처 → 결과 문자열 맵을 만든다."""
    msgs = [
        HumanMessage(content="집 근처 약국 알려줘"),
        AIMessage(content="", tool_calls=[
            {"name": "search_local_places", "args": {"query": "약국", "category": "pharmacy"}, "id": "call_1"},
        ]),
        ToolMessage(content='{"places":[{"name":"강남으뜸약국"}]}', tool_call_id="call_1", name="search_local_places"),
        AIMessage(content="", tool_calls=[
            {"name": "control_device", "args": {"action": "off", "targets": [{"node_id": "node-1", "ep": 1}]}, "id": "call_2"},
        ]),
        ToolMessage(content="ok", tool_call_id="call_2", name="control_device"),
    ]
    sigs = core._prior_tool_sigs(msgs)

    s_search = core._tool_sig("search_local_places", {"query": "약국", "category": "pharmacy"})
    s_ctrl = core._tool_sig("control_device", {"action": "off", "targets": [{"node_id": "node-1", "ep": 1}]})
    assert s_search in sigs and "강남으뜸약국" in sigs[s_search]
    assert s_ctrl in sigs and sigs[s_ctrl] == "ok"

    # 호출되지 않은 시그니처는 없어야 한다
    assert core._tool_sig("control_device", {"action": "on", "targets": []}) not in sigs


def test_chatstate_messages_accumulates_via_reducer():
    """ChatState.messages 는 add_messages 리듀서로 누적돼야 한다.

    리듀서가 없으면 LangGraph 가 매 노드 반환마다 messages 를 덮어써(LastValue),
    멀티라운드 도구 대화에서 라운드마다 맥락(원 질문·이전 도구 결과)이 소실된다.
    그 결과 LLM 이 맥락 없는 도구 결과만 받아 엉뚱하게 응답하고, tool-loop 가드(이전
    라운드 시그니처 대조)도 무력화된다(라이브 E2E 2026-06-23: 약국 결과 맥락 소실).
    """
    from typing import get_type_hints

    for state_cls in (core.ChatState, core.AutomationState):
        hints = get_type_hints(state_cls, include_extras=True)
        meta = getattr(hints["messages"], "__metadata__", ())
        assert meta, f"{state_cls.__name__}.messages 에 리듀서(add_messages)가 없다 — 덮어쓰기로 맥락 소실"


if __name__ == "__main__":
    test_tool_sig_is_order_invariant_and_distinguishing()
    print("OK: _tool_sig 순서무관·구분")
    test_prior_tool_sigs_maps_signature_to_result()
    print("OK: _prior_tool_sigs 시그니처→결과 맵")
    test_chatstate_messages_accumulates_via_reducer()
    print("OK: ChatState/AutomationState messages add_messages 리듀서")
    print("=== tool-loop 가드 헬퍼 단위검증 전체 통과 ===")
