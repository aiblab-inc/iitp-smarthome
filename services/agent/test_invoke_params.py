"""_build_invoke_params 단위 검증 (회귀 가드).

라이브 E2E 2026-06-23 (C 기기 능력 테스트): "안방등 밝기 50%" → agent 가
control_device(moveToLevel, value=127) 호출했으나 fail=1. 근본 = matter.js
moveToLevel/moveToColorTemperature 는 transitionTime·optionsMask·optionsOverride
가 **필수**인데 _build_invoke_params 가 level/colorTemperatureMireds 만 채워
ValidationMandatoryFieldMissingError. REST full-args 는 ok:true + currentLevel 갱신
실증 → 명령 자체는 정상, 인자 누락이 버그.

실행: ../../.venv/bin/python3 test_invoke_params.py
"""
import core


def test_movetolevel_includes_mandatory_matter_fields():
    d = dict(core._build_invoke_params("moveToLevel", 127))
    assert d.get("level") == 127, d
    # matter.js moveToLevel 필수 인자 — 누락 시 ValidationMandatoryFieldMissingError
    assert d.get("transitionTime") == 0, d
    assert d.get("optionsMask") == 0, d
    assert d.get("optionsOverride") == 0, d


def test_movetocolortemperature_includes_mandatory_matter_fields():
    d = dict(core._build_invoke_params("moveToColorTemperature", 350))
    assert d.get("colorTemperatureMireds") == 350, d
    assert d.get("transitionTime") == 0, d
    assert d.get("optionsMask") == 0, d
    assert d.get("optionsOverride") == 0, d


def test_argless_command_is_empty_struct():
    # on/off/lock/open 등 무인자 명령 — 빈 Struct(필드 0)
    assert len(dict(core._build_invoke_params("on", None))) == 0
    assert len(dict(core._build_invoke_params("lock", None))) == 0


if __name__ == "__main__":
    test_movetolevel_includes_mandatory_matter_fields()
    print("OK: moveToLevel 필수 인자(transitionTime·optionsMask·optionsOverride)")
    test_movetocolortemperature_includes_mandatory_matter_fields()
    print("OK: moveToColorTemperature 필수 인자")
    test_argless_command_is_empty_struct()
    print("OK: 무인자 명령 빈 Struct")
    print("=== _build_invoke_params 단위검증 전체 통과 ===")
