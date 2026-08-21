# -*- coding: utf-8 -*-
"""control action → Matter cluster ID 단일 정본 (D25 §25.5-c).

core(LLM control 라우터)와 fast_path(Bypass 게이트/결과)가
공통 소비하는 유일 출처. 무거운 의존성이 없어 fast_path 단위 테스트 격리를 깨지 않는다.

cluster ID는 Matter 표준 — WindowCovering = 0x0102 = **258**(device_type 514·0x0202 공간과 무관, §25.1).
LLM 은 cl 을 모르고 action(Matter 명령)만 전달 → 라우터가 cl 해소 + 기기 cl 실재 검증.
"""

ACTION_CL: dict[str, int] = {
    "on": 6, "off": 6, "toggle": 6,                         # OnOff
    "moveToLevel": 8,                                       # LevelControl
    "setpointRaiseLower": 513,                              # Thermostat (상대 온도 증감 command)
    "moveToHue": 768, "moveToSaturation": 768,             # ColorControl (색상 hue·채도)
    "moveToColorTemperature": 768,                          # ColorControl (색온도)
    "lockDoor": 257, "unlockDoor": 257,                     # DoorLock
    "open": 129, "close": 129,                              # Valve
    "upOrOpen": 258, "downOrClose": 258,                    # WindowCovering (전개/전폐)
    "stopMotion": 258, "goToLiftPercentage": 258,           # WindowCovering (정지·위치지정)
    "pause": 96, "resume": 96, "start": 96, "stop": 96,     # OperationalState (가전 운전)
}
# ⚠️ action 키 = matter.js ClusterClient 메서드명(InvokeCommand command 필드로 그대로 전달).
#    WindowCovering 정지 명령은 stopMotion (구 'stop' 은 matter.js 미존재 메서드 — 항상 실패했음).
#    DoorLock 은 lockDoor/unlockDoor (구 'lock'/'unlock' 도 같은 부류의 미존재 메서드였다 —
#    `Command 'unlock' not found on cluster 257` 실측 2026-08-21. LLM 경로·fast-path 양쪽에서
#    도어락 제어가 늘 실패했다. 새 action 추가 시 matter.js 클러스터 메서드명을 반드시 대조할 것).
#    OperationalState(96) 는 실제 stop() 메서드 보유 → 'stop' 은 96 전용.

# ── 속성쓰기(WriteAttribute) action → (cl, attribute명) ──────────────────────────
# InvokeCommand 가 아닌 attribute write 로 제어하는 클러스터(Thermostat setpoint·FanControl 등).
# ACTION_CL 과 키 공간 분리 — control_device 가 먼저 ACTION_CL(invoke), 없으면 WRITE_ATTR(write)로 해소.
# 값 인코딩은 core._build_write_value (setpoint °C→centi-°C, mode 문자열→enum 코드).
WRITE_ATTR: dict[str, tuple[int, str]] = {
    "setCoolingSetpoint": (513, "occupiedCoolingSetpoint"),  # Thermostat 냉방 목표(°C)
    "setHeatingSetpoint": (513, "occupiedHeatingSetpoint"),  # Thermostat 난방 목표(°C)
    "setThermostatMode":  (513, "systemMode"),               # off/auto/cool/heat
    "setFanMode":         (514, "fanMode"),                  # off/low/medium/high/on/auto
    "setFanPercent":      (514, "percentSetting"),           # 0~100
}
