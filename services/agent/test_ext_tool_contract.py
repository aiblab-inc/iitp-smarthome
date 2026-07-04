"""ext-tools 통일 에러 계약 단위 검증 (svc-ext-tools.md §5.1·§5.2, D23-5 E2).

순수 헬퍼(_ext_retriable / _build_ext_tool_message)만 검증 — Redis·gRPC 불요.
실행: ../../.venv/bin/python3 test_ext_tool_contract.py
"""
import json

import core


def test_retriable_table():
    """§5.1 닫힌 taxonomy → retriable 도출."""
    cases = {
        "invalid_args": True,
        "timeout": True,
        "delivery_uncertain": False,
        "rate_limited": True,
        "auth_failed": False,
        "blocked_url": False,
        "unknown_method": False,
        "unavailable": False,
        "upstream_http_503": True,   # 5xx 재시도
        "upstream_http_500": True,
        "upstream_http_404": False,  # 4xx 비재시도
        "upstream_error": True,      # 일시적 연결 오류
        "something_unknown": False,  # 미지 코드 보수적 비재시도
        "": False,
    }
    for code, expected in cases.items():
        got = core._ext_retriable(code)
        assert got == expected, f"_ext_retriable({code!r})={got}, expected {expected}"


def test_success_result_cap():
    """§5.2 성공 결과 4000자 하드 캡 + 절단 마커."""
    small = core._build_ext_tool_message(True, {"a": 1}, "")
    assert small == '{"a": 1}', small

    # P11 — 절단 시에도 유효 JSON 유지(깨진 파편 전달 금지): truncated 래퍼로 감싼다.
    big = core._build_ext_tool_message(True, {"x": "A" * 5000}, "")
    parsed = json.loads(big)  # 유효 JSON 이어야 함(구 포맷 " … [결과 절단]" 은 파싱 불가)
    assert parsed["truncated"] is True and parsed["partial"], parsed
    assert len(big) <= 4000 + 100, f"캡 초과: len={len(big)}"


def test_failure_contract_assembly():
    """§5.1 실패 ToolMessage {ok,error_code,message,retriable} 조립."""
    # detail 있으면 message=detail
    f1 = json.loads(core._build_ext_tool_message(False, {"detail": "필드 x 누락"}, "invalid_args"))
    assert f1 == {"ok": False, "error_code": "invalid_args", "message": "필드 x 누락", "retriable": True}, f1

    # detail 없으면 코드별 기본 문구
    f2 = json.loads(core._build_ext_tool_message(False, {}, "auth_failed"))
    assert f2["error_code"] == "auth_failed"
    assert f2["retriable"] is False
    assert f2["message"] == "외부 서비스 인증에 실패했습니다."

    # 빈 error_code → upstream_error 폴백
    f3 = json.loads(core._build_ext_tool_message(False, {}, ""))
    assert f3["error_code"] == "upstream_error"
    assert f3["retriable"] is True


def test_struct_result_nested_list_serializable():
    """CallTool 결과(protobuf Struct, 중첩 ListValue)는 직렬화 가능한 네이티브 dict 로 변환돼야 한다.

    버그: 호출부가 dict(resp.result) 얕은 변환만 해 중첩 리스트가 protobuf ListValue 로 남고,
    _build_ext_tool_message 의 json.dumps 가 'Object of type ListValue is not JSON serializable'
    로 실패 → Kakao search_local_places 약국 목록이 LLM 에 전달되지 못했다(라이브 E2E 2026-06-23).
    _struct_to_pydict 는 Struct/ListValue 를 재귀적으로 네이티브로 변환해 이를 해소한다.
    """
    from google.protobuf.struct_pb2 import Struct

    s = Struct()
    s.update({
        "places": [
            {"name": "행복약국", "distance": "120"},
            {"name": "건강약국", "distance": "240"},
        ],
        "count": 2,
    })
    # 성공 경로 직렬화: 중첩 리스트가 살아남아 JSON 으로 나와야 한다.
    msg = core._build_ext_tool_message(True, core._struct_to_pydict(s), "")
    d = json.loads(msg)
    assert d["places"][0]["name"] == "행복약국", d
    assert d["places"][1]["name"] == "건강약국", d
    assert d["count"] in (2, 2.0), d


def test_make_ext_tool_extended_input_schema():
    """P10 — input_schema 확장형 정본(extension-contract §3.1):
    description 이 LLM 도구 스키마로 투사되고, required=false 는 Optional 필드로 선언된다.
    (구 평면형은 설명=인자명 + 전 인자 필수 오선언 — 방어 수용만 확인)"""
    spec = {
        "name": "demo_tool",
        "description": "데모 도구",
        "input_schema": {
            "query": {"type": "string", "description": "검색어 설명", "required": True},
            "radius_m": {"type": "integer", "description": "반경(m). 기본 2000", "required": False},
            "legacy": "string",  # 평면형 방어 수용(정본 아님)
        },
    }
    t = core.make_ext_tool("svc", spec, "/tmp/x.sock")
    f = t.args_schema.model_fields
    assert f["query"].description == "검색어 설명" and f["query"].is_required(), f["query"]
    assert f["radius_m"].description == "반경(m). 기본 2000" and not f["radius_m"].is_required(), f["radius_m"]
    assert f["legacy"].description == "legacy" and f["legacy"].is_required(), f["legacy"]


if __name__ == "__main__":
    test_retriable_table()
    print("OK: _ext_retriable 표 통과")
    test_success_result_cap()
    print("OK: 성공 4000자 캡 + 마커")
    test_failure_contract_assembly()
    print("OK: 실패 계약 조립 통과")
    test_struct_result_nested_list_serializable()
    print("OK: Struct 중첩 ListValue 직렬화")
    test_make_ext_tool_extended_input_schema()
    print("OK: 확장형 input_schema — description 투사·Optional 선언")
    print("=== ext-tool 에러 계약 단위검증 전체 통과 ===")
