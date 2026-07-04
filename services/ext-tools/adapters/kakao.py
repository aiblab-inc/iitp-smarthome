"""KakaoLocalAdapter — 카카오 로컬 키워드 장소검색 (svc-ext-tools §9).

ext-tools 첫 구현 레퍼런스 HttpAdapter. 한국 로컬 장소(약국·병원·마트 등)를 LLM 에
pull형 도구(search_local_places)로 제공한다. 자격증명 KAKAO_REST_API_KEY 는 env 만(§6).

좌표("근처"): 세대 주소를 1회 지오코딩한 (x,y) 를 HomeLocation holder 에서 읽는다.
holder 는 household_updated 구독으로 재지오코딩되므로 매 호출 최신값 참조(§9.7).
"""
import httpx
from pydantic import BaseModel, Field

from adapters.base import BaseAdapter
from errors import ToolError, AUTH_FAILED, RATE_LIMITED, upstream_http

KEYWORD_URL = "https://dapi.kakao.com/v2/local/search/keyword.json"
ADDRESS_URL = "https://dapi.kakao.com/v2/local/search/address.json"

# 친화명 → 카카오 category_group_code (§9.3)
CATEGORY = {"약국": "PM9", "병원": "HP8", "마트": "MT1", "편의점": "CS2",
            "카페": "CE7", "음식점": "FD6", "주유소": "OL7", "은행": "BK9"}

MANIFEST_TOOL = {
    "name": "search_local_places",
    "description": ("세대 주소 주변의 장소(약국·병원·마트·식당·카페 등)를 검색한다. "
                    "장소명·주소·전화·거리·지도링크를 반환. ※영업시간은 제공하지 않음 — 지도링크 참고."),
    # 확장형 정본(extension-contract §3.1, P10 2026-07-05) — description 은 Agent 가 LLM 도구
    # 스키마로 그대로 투사, required=false 는 Optional 선언(구 평면형은 타입 문자열에 밀수한
    # "(선택: …)" 설명이 Agent 에서 전량 유실 + 선택 인자가 필수로 오선언되던 결함).
    "input_schema": {
        "query": {"type": "string", "description": "검색어 — 장소명 또는 업종 키워드", "required": True},
        "category": {"type": "string", "required": False,
                     "description": "카테고리 필터. 약국|병원|마트|편의점|카페|음식점|주유소|은행 중 하나"},
        "radius_m": {"type": "integer", "required": False,
                     "description": "검색 반경(미터). 기본 2000, 최대 20000"},
    },
}


class KakaoSearchArgs(BaseModel):
    query: str = Field(min_length=1, max_length=80)
    category: str | None = None
    radius_m: int | None = Field(default=None, ge=1, le=20000)


class HomeLocation:
    """세대 좌표 holder — household_updated 재지오코딩이 .xy 를 갱신(§9.7). None=전국 검색."""

    def __init__(self, xy: tuple[float, float] | None = None):
        self.xy = xy


class KakaoLocalAdapter(BaseAdapter):
    method = "search_local_places"
    manifest_tool = MANIFEST_TOOL
    ArgsModel = KakaoSearchArgs
    idempotent = True          # GET — 멱등
    preferred_timeout = 8.0    # §9.6 선호값 (§7 데드라인 전파로 잔여 예산에 clamp)
    max_retries = 1

    def __init__(self, api_key: str, home: HomeLocation):
        self._key = api_key
        self._home = home

    async def _do(self, parsed: KakaoSearchArgs, http_timeout: float) -> dict:
        q = {"query": parsed.query, "size": 5, "sort": "accuracy"}
        if self._home.xy:
            q |= {"x": self._home.xy[0], "y": self._home.xy[1],
                  "radius": parsed.radius_m or 2000, "sort": "distance"}
        if parsed.category and (code := CATEGORY.get(parsed.category)):
            q["category_group_code"] = code

        async with httpx.AsyncClient(timeout=http_timeout) as client:
            r = await client.get(KEYWORD_URL, params=q,
                                  headers={"Authorization": f"KakaoAK {self._key}"})
        if r.status_code == 401:
            raise ToolError(AUTH_FAILED)
        if r.status_code == 429:
            raise ToolError(RATE_LIMITED)
        if r.status_code != 200:
            raise ToolError(upstream_http(r.status_code))

        body = r.json()
        places = [{
            "name": d.get("place_name", ""),
            "category": d.get("category_group_name") or d.get("category_name", ""),
            "phone": d.get("phone", ""),
            "address": d.get("road_address_name") or d.get("address_name", ""),
            "distance_m": int(float(d["distance"])) if d.get("distance") else None,
            "map_url": d.get("place_url", ""),
        } for d in body.get("documents", [])]
        return {"places": places, "total": body.get("meta", {}).get("total_count", 0)}


async def geocode_address(api_key: str, address: str, timeout: float = 8.0) -> tuple[float, float] | None:
    """세대 주소 → (x=경도, y=위도). 카카오 주소검색 API 1회 (§9.7). 실패 시 None(전국 검색 degrade)."""
    if not address:
        return None
    async with httpx.AsyncClient(timeout=timeout) as client:
        r = await client.get(ADDRESS_URL, params={"query": address, "size": 1},
                             headers={"Authorization": f"KakaoAK {api_key}"})
    if r.status_code != 200:
        return None
    docs = r.json().get("documents", [])
    if not docs:
        return None
    d = docs[0]
    try:
        return (float(d["x"]), float(d["y"]))
    except (KeyError, ValueError, TypeError):
        return None
