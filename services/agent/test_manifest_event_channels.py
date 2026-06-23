"""manifest events[] → 구독 채널 도출 단위 검증 (회귀 가드).

라이브 E2E 2026-06-23: Scheduler 가 발행하는 omnihub:event:automation:trigger_fired 를
Agent 가 구독하지 못해(NUMSUB=0) 시간 트리거 자동화가 동작 안 함. 근본 = 9803abf 가
manifest events 소비자를 {type} 객체 → omnihub:event:ext:{name}:{type} '도출 전용'으로
바꿔, 코어 서비스(matter device:*, scheduler automation:*)가 manifest 에 적는 '완성형
전체 채널 문자열'을 표현 못 함(redis-keys.md: 코어=omnihub:event:{domain}:{detail} /
확장=omnihub:event:ext:{name}:{type}).

derive_manifest_event_channels 는 두 형식을 모두 처리해야 한다:
  - str            → 코어 완성형 채널, verbatim 구독
  - {"type": "x"}  → 확장 토큰, omnihub:event:ext:{name}:{type} 도출

실행: ../../.venv/bin/python3 test_manifest_event_channels.py
"""
import main


def test_core_flat_string_events_subscribed_verbatim():
    # scheduler — 단일 완성형 채널
    assert main.derive_manifest_event_channels(
        "scheduler", ["omnihub:event:automation:trigger_fired"]
    ) == ["omnihub:event:automation:trigger_fired"]

    # matter — 다중 완성형 채널(device: 네임스페이스, ext 아님) verbatim
    evs = ["omnihub:event:device:attribute_changed", "omnihub:event:device:node_removed"]
    assert main.derive_manifest_event_channels("matter", evs) == evs


def test_extension_type_object_events_derived_to_ext_channel():
    assert main.derive_manifest_event_channels(
        "kma", [{"type": "current_updated"}, {"type": "forecast_updated"}]
    ) == ["omnihub:event:ext:kma:current_updated", "omnihub:event:ext:kma:forecast_updated"]


def test_dedup_and_skip_malformed():
    out = main.derive_manifest_event_channels("kma", [
        {"type": "current_updated"},
        {"type": "current_updated"},   # 중복 → 1회만
        {"no_type": "x"},              # type 없는 객체 → 스킵
        None,                          # 비정상 → 스킵
        "",                            # 빈 문자열 → 스킵
    ])
    assert out == ["omnihub:event:ext:kma:current_updated"]


def test_non_event_string_rejected():
    # 코어 완성형은 omnihub:event: 접두여야 — 상태키/오타 문자열을 채널로 구독 방지(방어)
    assert main.derive_manifest_event_channels(
        "rogue", ["omnihub:state:device:attr:node-1:1", "not-a-channel"]
    ) == []


if __name__ == "__main__":
    test_core_flat_string_events_subscribed_verbatim()
    print("OK: 코어 완성형 문자열 verbatim 구독")
    test_extension_type_object_events_derived_to_ext_channel()
    print("OK: 확장 {type} → ext:{name}:{type} 도출")
    test_dedup_and_skip_malformed()
    print("OK: 중복 제거·비정상 스킵")
    test_non_event_string_rejected()
    print("OK: 비-event 문자열 거부(방어)")
    print("=== manifest 이벤트 채널 도출 단위검증 전체 통과 ===")
