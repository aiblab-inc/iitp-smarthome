"""Fast-Path bypass 가 예약·조건·규칙 의도 발화를 가로채지 않는지 검증 (회귀 가드).

라이브 E2E 2026-06-23 (automation 생성 테스트): "매일 아침 7시에 거실등 켜는 규칙
등록해줘" 가 fast-path 정규식("거실등"+"켜")에 매칭돼 LLM 도달 전에 즉시 제어됐다
('7시'의 7 을 level value 로 오추출까지). 두 모델(gemma4·qwen3.6) 모두 동일 증상·
도구로그 0 → 모델 한계가 아니라 fast-path 가로채기가 근본. 예약/조건/규칙 의도
표현이 있으면 fast-path 는 bypass 하지 않고 None 을 반환해 LLM(create_*_rule)로
폴백해야 한다.

실행: ../../.venv/bin/python3 test_fast_path_schedule_guard.py
"""
from fast_path import FastPathParser


class MockHome:
    def __init__(self):
        self.spaces = [{"id": "space_living", "name": "거실"}]
        self.devices = {
            ("node_0001", 1): {"label": "거실등", "space_id": "space_living",
                               "online": True, "clusters": {6: {"onOff": "false"}}},
        }


def _parser():
    p = FastPathParser(home_context=MockHome())
    p.hot_compile()
    return p


def test_immediate_control_still_bypasses():
    p = _parser()
    assert p.parse("거실등 켜줘") is not None, "즉시 제어는 여전히 bypass 되어야"
    assert p.parse("지금 거실등 꺼줘") is not None


def test_schedule_intent_falls_through_to_llm():
    p = _parser()
    for u in ["매일 아침 7시에 거실등 켜줘",
              "평일 저녁 6시마다 거실등 켜줘",
              "30분 후에 거실등 꺼줘"]:
        assert p.parse(u) is None, f"예약 표현인데 bypass 됨: {u!r}"


def test_condition_intent_falls_through():
    p = _parser()
    for u in ["현관문 열리면 거실등 켜줘",
              "아무도 없으면 거실등 꺼줘"]:
        assert p.parse(u) is None, f"조건 표현인데 bypass 됨: {u!r}"


def test_rule_intent_falls_through():
    p = _parser()
    for u in ["거실등 켜는 자동화 규칙 등록해줘",
              "거실등 켜기 예약해줘"]:
        assert p.parse(u) is None, f"규칙 의도인데 bypass 됨: {u!r}"


if __name__ == "__main__":
    test_immediate_control_still_bypasses(); print("OK: 즉시 제어 bypass 유지")
    test_schedule_intent_falls_through_to_llm(); print("OK: 예약 표현 → LLM 폴백")
    test_condition_intent_falls_through(); print("OK: 조건 표현 → LLM 폴백")
    test_rule_intent_falls_through(); print("OK: 규칙 의도 → LLM 폴백")
    print("=== fast-path 예약/조건/규칙 가드 전체 통과 ===")
