# -*- coding: utf-8 -*-
"""control action → Matter cluster ID 단일 정본 (D25 §25.5-c).

core(LLM control 라우터·apply_optimistic_state)와 fast_path(Bypass 게이트/결과)가
공통 소비하는 유일 출처. 무거운 의존성이 없어 fast_path 단위 테스트 격리를 깨지 않는다.

cluster ID는 Matter 표준 — WindowCovering = 0x0102 = **258**(device_type 514·0x0202 공간과 무관, §25.1).
LLM 은 cl 을 모르고 action(Matter 명령)만 전달 → 라우터가 cl 해소 + 기기 cl 실재 검증.
"""

ACTION_CL: dict[str, int] = {
    "on": 6, "off": 6, "toggle": 6,                         # OnOff
    "moveToLevel": 8,                                       # LevelControl
    "moveToColorTemperature": 768,                          # ColorControl
    "lock": 257, "unlock": 257,                             # DoorLock
    "open": 129, "close": 129,                              # Valve
    "upOrOpen": 258, "downOrClose": 258, "stop": 258,       # WindowCovering
}
