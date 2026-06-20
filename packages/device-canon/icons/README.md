# device-canon / icons

Matter device_type용 **공유 아이콘 세트** (frontend.md §13-5·§13-6③). 평면도 핀·기기 그리드 카드 공용, 3종 클라이언트 공유.

## 규약
- **공유 키**: 파일명 = `device-types.json`의 `icon` 키. 변종 device_type은 같은 키 재사용(예: 256/257/268/269 → `bulb`). ~25키로 다수 device_type 커버.
- **포맷**: `viewBox="0 0 24 24"`, `fill="none"`, `stroke="currentColor"`, `stroke-width="2"`, round cap/join. **테마 재색칠**(앱이 색 주입) — 자체 색 없음.
- **폴백 2-tier**(§5 graceful degrade): device_type icon → **role 아이콘**(`target`/`controller`/`sensor`) → `generic`.
- **자체 제작** 라인 아이콘(외부 아이콘셋 복제 아님).

## 키 목록
조명/제어: `bulb` `switch` `plug` · 개폐: `lock` `blind` `curtain` · 냉난방/환기: `thermostat` `ac` `fan` `air` `heater` ·
센서: `motion` `contact` `thermometer` `humidity` `light-sensor` `leak` `smoke` `co2` ·
AV: `speaker` `tv` · 보안: `camera` `doorbell` ·
주방/가전: `washer` `dryer` `dishwasher` `fridge` `oven` `cooktop` `microwave` `hood` `vacuum` ·
에너지/수도: `evse` `meter` `valve` `pump` `bolt` ·
role 폴백: `target` `controller` `sensor` `generic`

## 소비
`device-types.json`의 `icon` 키로 조회(미지정 device_type=role 폴백). 정본 = §13-6③.
