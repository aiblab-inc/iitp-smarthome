"""CLUSTER_NAMES 센서 클러스터 ID가 Matter 정본(matter.js)과 일치하는지 회귀 가드.

2026-06-26 수정: core.py CLUSTER_NAMES 센서 5개 오류 정정 —
  1024 조도/1030 재실 라벨 뒤바뀜(스펙: 0x400=1024 Illuminance, 0x406=1030 Occupancy),
  CO2/PM2.5/PM10 ID 오류(1067/681/682 → 0x40d/0x42a/0x42d = 1037/1066/1069).
db.py sensor_view 는 처음부터 정답이었고, 틀린 ID 때문에 LLM 프롬프트에서 공기질 센서
누락 + 조도/재실 오라벨이 발생했다.

실행(컨테이너 또는 venv): ../../.venv/bin/python3 test_cluster_names_sensor_ids.py
"""
import core

# (cluster_id, 라벨에 반드시 포함될 토큰) — Matter 정본 ID
EXPECTED = [
    (1024, "Illuminance"),  # 0x400
    (1030, "Occupancy"),    # 0x406
    (1026, "Temperature"),  # 0x402
    (1029, "RelativeHumidity"),  # 0x405
    (1037, "CarbonDioxide"),     # 0x40d
    (1066, "Pm25"),         # 0x42a
    (1069, "Pm10"),         # 0x42d
    # 2026-07-05 정본 드리프트 정정(svc-matter.md M1 표 = ID 정본) — 91 AirQuality 오라벨
    # (구 PowerSource)·47/69/92/59 누락이 남아 있었다(2026-06-26 은 센서 5종만 정정).
    (91, "AirQuality"),     # 0x5b
    (47, "PowerSource"),    # 0x2f
    (69, "BooleanState"),   # 0x45
    (92, "SmokeCoAlarm"),   # 0x5c
    (59, "Switch"),         # 0x3b
]
# 과거 오ID — 잔존하면 회귀 (1280 IasZone=Zigbee 잔재, 64636=무근거 AirQuality ID)
STALE_WRONG_IDS = (1067, 681, 682, 1280, 64636)


def test_sensor_cluster_ids_match_matter_spec():
    cn = core.CLUSTER_NAMES
    for cid, token in EXPECTED:
        assert cid in cn, f"cluster {cid}({token}) 누락"
        assert token in cn[cid], f"cluster {cid} 라벨 불일치: {cn[cid]!r} (기대 토큰 {token!r})"
    for wrong in STALE_WRONG_IDS:
        assert wrong not in cn, f"과거 오ID {wrong} 잔존 — 재드리프트"


if __name__ == "__main__":
    test_sensor_cluster_ids_match_matter_spec()
    print("OK")
