"""matter_io (leaf) — Matter 명령/속성쓰기 값 인코딩 + SafeFormatter(3소비 공용).
core.py 순수 분해(로직 불변). leaf: 다른 core 서브모듈을 import하지 않는다."""
import string
from typing import Any
from google.protobuf.struct_pb2 import Struct


class SafeFormatter(string.Formatter):
    def get_value(self, key, args, kwargs):
        if isinstance(key, str):
            return kwargs.get(key, f"{{N/A: {key} 누락}}")
        return string.Formatter.get_value(self, key, args, kwargs)

_safe_formatter = SafeFormatter()

def _build_invoke_params(action: str, value: Any) -> "Struct":
    """action+value → Matter 명령 인자 Struct. 무인자 명령(on/off/lock 등)은 빈 Struct.
    param 이름은 matter.js 클러스터 명령 시그니처 정본(level·colorTemperatureMireds)."""
    p = Struct()
    if value is None:
        return p
    # matter.js moveToLevel/moveToColorTemperature 는 transitionTime·optionsMask·
    # optionsOverride 가 필수(누락 시 ValidationMandatoryFieldMissingError). 기본값으로
    # 채운다 — transitionTime=0(즉시), optionsMask=0·optionsOverride=0(옵션 비트 미설정).
    _MATTER_CMD_DEFAULTS = {"transitionTime": 0, "optionsMask": 0, "optionsOverride": 0}
    if action == "moveToLevel":
        p.update({"level": int(value), **_MATTER_CMD_DEFAULTS})
    elif action == "moveToColorTemperature":
        p.update({"colorTemperatureMireds": int(value), **_MATTER_CMD_DEFAULTS})
    elif action == "moveToHue":
        # direction=0(Shortest 최단경로). hue 0~254.
        p.update({"hue": int(value), "direction": 0, **_MATTER_CMD_DEFAULTS})
    elif action == "moveToSaturation":
        p.update({"saturation": int(value), **_MATTER_CMD_DEFAULTS})
    elif action == "goToLiftPercentage":
        # value=닫힘 정도 %(0=완전 열림, 100=완전 닫힘) → Matter liftPercent100ths(0~10000).
        p.update({"liftPercent100thsValue": int(value) * 100})
    elif action == "setpointRaiseLower":
        # value=증감 °C(부호, 예 +1/-2) → Matter amount=0.1°C 스텝(×10). mode=Both(2): 존재하는 setpoint 전부.
        p.update({"mode": 2, "amount": int(round(float(value) * 10))})
    return p


# ── 속성쓰기 값 인코딩 (WRITE_ATTR 소비, matter.js attribute 원시값) ───────────────
_THERMOSTAT_MODE = {"off": 0, "auto": 1, "cool": 3, "heat": 4}                # SystemMode enum
_FAN_MODE = {"off": 0, "low": 1, "medium": 2, "high": 3, "on": 4, "auto": 5}  # FanMode enum


def _build_write_value(action: str, value: Any):
    """속성쓰기 action+value → matter.js attribute 원시 스칼라.
    setpoint °C→centi-°C(×100, 0.01°C 단위) · mode 문자열→enum 코드. 잘못된 값은 ValueError."""
    if action in ("setCoolingSetpoint", "setHeatingSetpoint"):
        return int(round(float(value) * 100))              # 26 → 2600
    if action in ("setThermostatMode", "setFanMode"):
        table = _THERMOSTAT_MODE if action == "setThermostatMode" else _FAN_MODE
        if isinstance(value, int) and not isinstance(value, bool):
            return value                                    # enum 코드 직접 전달 허용
        code = table.get(str(value).strip().lower())
        if code is None:
            raise ValueError(f"'{action}' 지원 값: {', '.join(table)} (받음: {value!r})")
        return code
    if action == "setFanPercent":
        return int(value)
    return value


def _set_write_value(req, value) -> None:
    """WriteAttributeRequest oneof 를 값 타입으로 설정(AttributeChangedEvent 파서의 역).
    AutomationEngine(자동화 실행)·control_device(LLM 제어) 공용 단일 출처."""
    if isinstance(value, bool):
        req.bool_val = value
    elif isinstance(value, int):
        req.int32_val = value
    elif isinstance(value, float):
        req.double_val = value
    else:
        req.string_val = str(value)
