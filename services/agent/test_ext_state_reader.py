"""read_ext_state — 확장 slot 상태 리더 회귀 가드 (self_heal 백필·main 초기로딩 공유).

self_heal 은 매니페스트만 복원하고 cached_states 를 비워 두었기에, 재시작·재-heal 직후 확장
컨텍스트(기상 등)가 다음 push 이벤트 전까지 {N/A} 로 렌더링되던 콜드스타트 갭이 있었다
(D30 on-online 백필과 동형). 수정: self_heal 이 context_contributions[].redis_cache_key 를
read_ext_state 로 즉시 재조회해 cached_states 를 채운다. read_ext_state 는 그 백필과 main 의
초기로딩·state 갱신이 공유하는 단일 리더 — 로직 드리프트 방지.

핵심 불변식(2026-06-23 버그5 회귀 가드): 확장 slot 은 Hash(JSON_PER_FIELD)라 HGETALL +
필드별 json.loads 로 읽어야 한다. redis.get() 단독은 Hash 키에서 WRONGTYPE 으로 적재 실패.

실행(컨테이너): python test_ext_state_reader.py
"""
import asyncio
import json

from core.home_context import read_ext_state


class _FakeRedis:
    """type/hgetall/get 만 흉내내는 최소 async redis (self_heal 백필이 쓰는 3개 메서드)."""
    def __init__(self, ktype, hash_val=None, str_val=None):
        self._ktype = ktype
        self._hash = hash_val or {}
        self._str = str_val

    async def type(self, key):
        return self._ktype

    async def hgetall(self, key):
        return self._hash

    async def get(self, key):
        return self._str


def test_hash_json_per_field_decoded():
    # kma:current 형태 — 필드값은 JSON(문자열은 따옴표 포함), 필드별 json.loads 로 네이티브화
    r = _FakeRedis("hash", hash_val={
        b"temp": b"28.1",
        b"humidityPct": b"70",
        b"pty_condition": b'"\xeb\xa7\x91\xec\x9d\x8c"',  # "맑음"
    })
    state, data_str = asyncio.run(read_ext_state(r, "omnihub:state:ext:kma:current"))
    assert state["temp"] == 28.1
    assert state["humidityPct"] == 70
    assert state["pty_condition"] == "맑음"
    # 두 번째 반환값은 analyze_log 용 JSON 직렬화 문자열
    assert json.loads(data_str)["temp"] == 28.1


def test_hash_non_json_field_falls_back_to_raw():
    # json.loads 실패 필드는 원문 문자열로 보존(방어)
    r = _FakeRedis("hash", hash_val={b"note": b"not-json"})
    state, _ = asyncio.run(read_ext_state(r, "k"))
    assert state["note"] == "not-json"


def test_string_json_get_fallback():
    # 코어 string(JSON) 키 — GET 폴백 경로
    r = _FakeRedis("string", str_val=b'{"a": 1, "b": "x"}')
    state, data_str = asyncio.run(read_ext_state(r, "k"))
    assert state == {"a": 1, "b": "x"}
    assert data_str == '{"a": 1, "b": "x"}'


def test_empty_hash_returns_none():
    # 빈 읽기는 (None, None) → self_heal 백필이 기존 캐시를 덮어쓰지 않도록(비덮어쓰기 계약)
    r = _FakeRedis("hash", hash_val={})
    assert asyncio.run(read_ext_state(r, "k")) == (None, None)


def test_absent_key_returns_none():
    # 미존재 키(type=none) → (None, None)
    r = _FakeRedis("none")
    assert asyncio.run(read_ext_state(r, "k")) == (None, None)


if __name__ == "__main__":
    test_hash_json_per_field_decoded()
    print("OK: Hash JSON-per-field 디코딩(temp/humidity/pty)")
    test_hash_non_json_field_falls_back_to_raw()
    print("OK: 비-JSON 필드 원문 폴백")
    test_string_json_get_fallback()
    print("OK: string(JSON) GET 폴백")
    test_empty_hash_returns_none()
    print("OK: 빈 Hash → (None, None) 비덮어쓰기")
    test_absent_key_returns_none()
    print("OK: 미존재 키 → (None, None)")
    print("=== read_ext_state 리더 회귀 가드 전체 통과 ===")
