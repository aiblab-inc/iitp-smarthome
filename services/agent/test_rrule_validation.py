"""rrule DTSTART 계약 회귀 가드 — 등록 시점에 타임존 앵커를 강제한다.

scheduler(rrule-go)는 임베드 DTSTART;TZID 를 존중해 현지 시각으로 발화하지만, DTSTART 가
없거나 타임존(TZID/UTC 'Z')이 없으면 UTC 로 해석돼 "매일 08:00"이 17:00 KST 로 어긋난다.
agent·scheduler 양쪽 파싱은 통과하므로(조용한 오발화) agent 가 등록 시점에 거부해야 한다.
_validate_rrule_str 가 그 계약 게이트다(정본 포맷 = svc-scheduler.md §59).

실행(컨테이너 또는 venv): ../../.venv/bin/python3 test_rrule_validation.py
"""
import core

# (입력, 통과해야 하는가) — 통과=None 반환, 거부=메시지 문자열
CASES = [
    # 정본 포맷(DTSTART;TZID + RRULE) — 통과
    ("DTSTART;TZID=Asia/Seoul:20261224T090000\nRRULE:FREQ=DAILY;COUNT=3", True),
    # UTC 'Z' 명시 — 통과(타임존 불명확하지 않음)
    ("DTSTART:20261224T000000Z\nRRULE:FREQ=WEEKLY;BYDAY=MO,WE,FR", True),
    # VALUE 파라미터 + TZID 혼재 — 통과
    ("DTSTART;VALUE=DATE-TIME;TZID=Asia/Seoul:20261224T090000\nRRULE:FREQ=DAILY", True),
    # DTSTART 누락(RRULE-only) — 거부(UTC 발화 위험, audit가 지목한 그 경로)
    ("RRULE:FREQ=DAILY;BYHOUR=8;BYMINUTE=0", False),
    # floating DTSTART(TZID·Z 없음) — 거부
    ("DTSTART:20261224T090000\nRRULE:FREQ=DAILY", False),
    # RRULE 행 누락 — 거부
    ("DTSTART;TZID=Asia/Seoul:20261224T090000", False),
    # 소문자 변형(비정본) — 거부. 관대히 통과시키면 scheduler StrToRRule 에서 조용히 탈락(silent never-fire).
    ("dtstart;tzid=Asia/Seoul:20261224T090000\nrrule:FREQ=DAILY", False),
    ("DTSTART;TZID=Asia/Seoul:20261224T090000\nrrule:FREQ=DAILY", False),
    # 리터럴 '\n'(백슬래시+n — LLM JSON 이중 이스케이프 잔재) — 거부. scheduler StrToRRule 이
    # "wrong format" 으로 조용히 스킵(등록됐는데 영구 미발화, 라이브 실측 2026-07-05).
    # 정규화는 _validate_trigger_events 경계에서 수행(아래 케이스) — 검증기 단독은 실개행만 통과.
    ("DTSTART;TZID=Asia/Seoul:20261224T090000\\nRRULE:FREQ=DAILY;COUNT=3", False),
    # 빈 문자열 / None — 거부
    ("", False),
    (None, False),
]


def main():
    fails = []
    for rr, should_pass in CASES:
        err = core._validate_rrule_str(rr)
        passed = err is None
        if passed != should_pass:
            fails.append((rr, should_pass, err))

    # 전체 트리거 검증 경로도 확인: DTSTART 없는 rrule 트리거는 _validate_trigger_events 가 거부.
    bad_trigger = [{"type": "rrule", "rrule": "RRULE:FREQ=DAILY"}]
    if core._validate_trigger_events(None, bad_trigger) is None:
        fails.append((bad_trigger, "거부", "통과됨(_validate_trigger_events 미연동)"))

    # 정본 rrule 트리거는 통과(다른 검증에 안 걸림).
    good_trigger = [{"type": "rrule", "rrule": "DTSTART;TZID=Asia/Seoul:20261224T090000\nRRULE:FREQ=DAILY"}]
    if core._validate_trigger_events(None, good_trigger) is not None:
        fails.append((good_trigger, "통과", core._validate_trigger_events(None, good_trigger)))

    # 등록 경계 정규화 — 리터럴 '\n' 은 _validate_trigger_events 가 실개행으로 교정 후 통과시키고,
    # 교정 결과가 트리거에 반영(in-place)되어 scheduler 정본 포맷으로 저장된다.
    esc_trigger = [{"type": "rrule", "rrule": "DTSTART;TZID=Asia/Seoul:20261224T090000\\nRRULE:FREQ=DAILY;COUNT=3"}]
    esc_err = core._validate_trigger_events(None, esc_trigger)
    if esc_err is not None:
        fails.append((esc_trigger, "통과(정규화)", esc_err))
    elif "\n" not in esc_trigger[0]["rrule"] or "\\n" in esc_trigger[0]["rrule"]:
        fails.append((esc_trigger, "실개행 교정", esc_trigger[0]["rrule"]))

    if fails:
        for rr, expected, got in fails:
            print(f"  FAIL: {rr!r} — 기대={expected}, 결과={got!r}")
        raise SystemExit(f"rrule 검증 가드 {len(fails)}건 실패")
    print(f"OK — rrule DTSTART 계약 가드 {len(CASES)}+3 케이스 통과")


if __name__ == "__main__":
    main()
