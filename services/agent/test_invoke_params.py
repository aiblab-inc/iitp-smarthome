"""_build_invoke_params · _build_write_value · ACTION_CL/WRITE_ATTR 단위 검증 (회귀 가드).

라이브 E2E 2026-06-23 (C 기기 능력 테스트): "안방등 밝기 50%" → agent 가
control_device(moveToLevel, value=127) 호출했으나 fail=1. 근본 = matter.js
moveToLevel/moveToColorTemperature 는 transitionTime·optionsMask·optionsOverride
가 **필수**인데 _build_invoke_params 가 level/colorTemperatureMireds 만 채워
ValidationMandatoryFieldMissingError. REST full-args 는 ok:true + currentLevel 갱신
실증 → 명령 자체는 정상, 인자 누락이 버그.

인코딩 정본 = matter.js 0.17.x 클러스터 시그니처. 값 변환(°C→centi/deci, %→100ths,
mode 문자열→enum) 이 어긋나면 sim/실기기가 조용히 오작동하므로 여기서 고정한다.

실행: ../../.venv/bin/python3 test_invoke_params.py
"""
import core
from control_cl import ACTION_CL, WRITE_ATTR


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
    # on/off/lockDoor/open 등 무인자 명령 — 빈 Struct(필드 0)
    assert len(dict(core._build_invoke_params("on", None))) == 0
    assert len(dict(core._build_invoke_params("lockDoor", None))) == 0


def test_movetohue_includes_direction_and_mandatory_fields():
    # matter.js MoveToHueRequest: hue + direction(필수) + transitionTime·optionsMask·optionsOverride
    d = dict(core._build_invoke_params("moveToHue", 120))
    assert d.get("hue") == 120, d
    assert d.get("direction") == 0, d            # Shortest(최단경로)
    assert d.get("transitionTime") == 0 and d.get("optionsMask") == 0 and d.get("optionsOverride") == 0, d


def test_movetosaturation_includes_mandatory_fields():
    d = dict(core._build_invoke_params("moveToSaturation", 200))
    assert d.get("saturation") == 200, d
    assert d.get("transitionTime") == 0 and d.get("optionsMask") == 0 and d.get("optionsOverride") == 0, d


def test_goto_lift_percentage_scales_percent_to_100ths():
    # value=닫힘 % → Matter liftPercent100ths (×100)
    assert dict(core._build_invoke_params("goToLiftPercentage", 50)).get("liftPercent100thsValue") == 5000
    assert dict(core._build_invoke_params("goToLiftPercentage", 0)).get("liftPercent100thsValue") == 0
    assert dict(core._build_invoke_params("goToLiftPercentage", 100)).get("liftPercent100thsValue") == 10000


def test_setpoint_raise_lower_mode_both_and_deci_amount():
    # value=증감 °C(부호) → amount=0.1°C 스텝(×10), mode=Both(2)
    for v, exp in [(1, 10), (-2, -20), (0.5, 5), (-0.3, -3)]:
        d = dict(core._build_invoke_params("setpointRaiseLower", v))
        assert d.get("mode") == 2, d
        assert d.get("amount") == exp, (v, d)


# ── _build_write_value (속성쓰기 값 인코딩) ────────────────────────────────────────

def test_setpoint_celsius_to_centidegree():
    # °C → centi-°C (0.01 단위, ×100). 반올림 포함.
    assert core._build_write_value("setCoolingSetpoint", 26) == 2600
    assert core._build_write_value("setHeatingSetpoint", 22.5) == 2250
    assert core._build_write_value("setHeatingSetpoint", 20) == 2000


def test_thermostat_mode_string_and_int():
    assert core._build_write_value("setThermostatMode", "cool") == 3     # SystemMode.Cool
    assert core._build_write_value("setThermostatMode", "HEAT") == 4     # 대소문자 무관
    assert core._build_write_value("setThermostatMode", 1) == 1          # enum 코드 직접 전달


def test_fan_mode_string_and_percent():
    assert core._build_write_value("setFanMode", "high") == 3            # FanMode.High
    assert core._build_write_value("setFanMode", "auto") == 5
    assert core._build_write_value("setFanPercent", 70) == 70


def test_invalid_mode_raises_valueerror():
    # 미지원 문자열(예 한글) → ValueError (control_device 가 per-target 실패로 보고)
    for a, bad in [("setThermostatMode", "냉방"), ("setFanMode", "터보")]:
        try:
            core._build_write_value(a, bad)
        except ValueError:
            continue
        raise AssertionError(f"{a}({bad!r}) 는 ValueError 를 내야 함")


# ── ACTION_CL / WRITE_ATTR 구조 가드 ──────────────────────────────────────────────

def test_action_tables_key_spaces_disjoint():
    # 같은 action 이 invoke·write 양쪽에 있으면 control_device 해소가 모호해짐
    overlap = set(ACTION_CL) & set(WRITE_ATTR)
    assert not overlap, f"ACTION_CL ∩ WRITE_ATTR 충돌: {overlap}"


def test_windowcovering_stop_bugfix_and_operationalstate_stop():
    # 회귀 가드: WindowCovering 정지는 stopMotion (구 'stop' 은 matter.js 미존재 메서드였음).
    assert ACTION_CL.get("stopMotion") == 258, "WindowCovering 정지 = stopMotion(258)"
    assert "stop" not in {k: v for k, v in ACTION_CL.items() if v == 258}, "'stop' 은 258 이 아니어야 함"
    # 'stop' 은 실제 stop() 메서드를 가진 OperationalState(96) 전용
    assert ACTION_CL.get("stop") == 96, "'stop' = OperationalState(96)"


def test_doorlock_uses_matterjs_method_names():
    # 회귀 가드: DoorLock 은 lockDoor/unlockDoor. 구 'lock'/'unlock' 은 matter.js 에 없는
    # 메서드라 `Command 'unlock' not found on cluster 257` 로 **항상** 실패했다(실측 2026-08-21).
    # stop→stopMotion 과 동일한 부류의 버그였고, LLM 경로·fast-path 양쪽이 같은 키를 쓴다.
    assert ACTION_CL.get("lockDoor") == 257, "DoorLock 잠금 = lockDoor(257)"
    assert ACTION_CL.get("unlockDoor") == 257, "DoorLock 해제 = unlockDoor(257)"
    assert "lock" not in ACTION_CL and "unlock" not in ACTION_CL, "구 lock/unlock 키는 남아 있으면 안 됨"


def test_action_vocabulary_is_single_sourced():
    """ACTION_CL(라우터) · 도구 설명(LLM 어휘) · fast_path 설정(바이패스)이 같은 어휘를 써야 한다.

    셋 중 하나만 어긋나면 그 경로만 조용히 죽는다 — 도어락이 정확히 그랬다. 어휘 생산자가
    ACTION_CL 에 없는 action 을 방출하면 즉시 실패시킨다.
    """
    import json as _json
    import os
    import re
    here = os.path.dirname(os.path.abspath(__file__))
    known = set(ACTION_CL) | set(WRITE_ATTR)

    # (a) fast_path 설정 — 방출 action 전건이 ACTION_CL 에 있어야 한다(fast-path 는 write 미지원).
    with open(os.path.join(here, "fast_path_config.json"), encoding="utf-8") as f:
        cfg = _json.load(f)
    emitted = {a for verbs in cfg["action_verb_maps"].values() for a in verbs}
    unknown = emitted - set(ACTION_CL)
    assert not unknown, f"fast_path_config 가 미지의 action 방출: {sorted(unknown)}"

    # (b) 도구 설명(LLM 에게 주는 어휘) — 인용된 action 이름이 전부 해소돼야 한다.
    doc = core.AgentCore.__dict__.get("control_device")
    src = open(os.path.join(here, "core", "agent_core.py"), encoding="utf-8").read()
    action_line = re.search(r"- action: command to execute —(.*?)- value:", src, re.S)
    assert action_line, "도구 설명의 action 목록을 찾지 못함 — 스캔 앵커 유실"
    quoted = set(re.findall(r"'([A-Za-z][A-Za-z0-9]*)'", action_line.group(1)))
    unknown_doc = quoted - known
    assert not unknown_doc, f"도구 설명이 미지의 action 을 광고: {sorted(unknown_doc)}"


def test_setpoint_raise_lower_is_invoke_not_write():
    # SetpointRaiseLower 는 command(InvokeCommand) — ACTION_CL 소속, WRITE_ATTR 아님
    assert ACTION_CL.get("setpointRaiseLower") == 513
    assert "setpointRaiseLower" not in WRITE_ATTR


def test_write_attr_targets_expected_clusters():
    assert WRITE_ATTR["setCoolingSetpoint"] == (513, "occupiedCoolingSetpoint")
    assert WRITE_ATTR["setHeatingSetpoint"] == (513, "occupiedHeatingSetpoint")
    assert WRITE_ATTR["setThermostatMode"] == (513, "systemMode")
    assert WRITE_ATTR["setFanMode"] == (514, "fanMode")
    assert WRITE_ATTR["setFanPercent"] == (514, "percentSetting")


if __name__ == "__main__":
    tests = [
        (test_movetolevel_includes_mandatory_matter_fields, "moveToLevel 필수 인자(transitionTime·optionsMask·optionsOverride)"),
        (test_movetocolortemperature_includes_mandatory_matter_fields, "moveToColorTemperature 필수 인자"),
        (test_argless_command_is_empty_struct, "무인자 명령 빈 Struct"),
        (test_movetohue_includes_direction_and_mandatory_fields, "moveToHue direction+필수 인자"),
        (test_movetosaturation_includes_mandatory_fields, "moveToSaturation 필수 인자"),
        (test_goto_lift_percentage_scales_percent_to_100ths, "goToLiftPercentage %→100ths(×100)"),
        (test_setpoint_raise_lower_mode_both_and_deci_amount, "setpointRaiseLower mode=Both·amount=0.1°C(×10)"),
        (test_setpoint_celsius_to_centidegree, "setpoint °C→centi(×100)"),
        (test_thermostat_mode_string_and_int, "setThermostatMode 문자열·int enum"),
        (test_fan_mode_string_and_percent, "setFanMode 문자열 enum·setFanPercent"),
        (test_invalid_mode_raises_valueerror, "미지원 mode 값 → ValueError"),
        (test_action_tables_key_spaces_disjoint, "ACTION_CL ∩ WRITE_ATTR = ∅"),
        (test_windowcovering_stop_bugfix_and_operationalstate_stop, "stop→stopMotion 버그픽스 · stop=OperationalState(96)"),
        (test_doorlock_uses_matterjs_method_names, "lock/unlock→lockDoor/unlockDoor 버그픽스"),
        (test_action_vocabulary_is_single_sourced, "action 어휘 단일 출처(ACTION_CL ⊇ fast_path·도구설명)"),
        (test_setpoint_raise_lower_is_invoke_not_write, "setpointRaiseLower = invoke(ACTION_CL) not write"),
        (test_write_attr_targets_expected_clusters, "WRITE_ATTR 클러스터·attribute 매핑"),
    ]
    for fn, desc in tests:
        fn()
        print(f"OK: {desc}")
    print(f"=== 단위검증 전체 통과 ({len(tests)}건) ===")
