"""KMA Extension Service — 기상청 날씨 정보를 Redis에 발행한다."""
from __future__ import annotations

import asyncio
import json
import os
import re
import sys
from dataclasses import dataclass
from datetime import datetime, timedelta
from pathlib import Path
from typing import Optional

import httpx
import pytz
import redis.asyncio as aioredis
import yaml
from omnihub_shared.logger import configure, get_logger

# ───────────────────────── 상수 ─────────────────────────

KST = pytz.timezone("Asia/Seoul")
MAX_ATTEMPTS = 5
RETRY_WAIT_S = 300
REDIS_CONNECT_BASE_S = 2
REDIS_CONNECT_MAX_S = 30
REDIS_OUTER_RETRY_MAX_S = 60

PTY_MAP = {0: "맑음", 1: "비", 2: "비/눈", 3: "눈", 5: "빗방울", 6: "빗방울/눈날림", 7: "눈날림"}
SKY_MAP = {1: "맑음", 3: "구름많음", 4: "흐림"}

MANIFEST = {
    "name": "kma",
    "version": "1.0.0",
    "tools": [],
    "events": [
        "omnihub:event:kma:current_updated",
        "omnihub:event:kma:forecast_updated",
    ],
    "context_contributions": [
        {
            "section_title": "현재 야외 기상 실황",
            "redis_cache_key": "omnihub:kma:current",
            "format_template": (
                "기온: {temp}°C (체감: {feelsLikeC}°C), 습도: {humidityPct}%, "
                "강수량: {precipitationMm}mm, 풍속: {wind_mps}m/s, 강수형태: {pty_condition}"
            ),
            "events": ["omnihub:event:kma:current_updated"],
            "analyze_log": {
                "event_type": "current_updated",
                "fields": [
                    {"name": "temp",          "label": "기온",    "unit": "°C",  "metrics": ["avg", "trend"]},
                    {"name": "humidityPct",   "label": "습도",    "unit": "%",   "metrics": ["avg"]},
                    {"name": "pty_condition", "label": "강수형태",               "metrics": ["latest"]},
                    {"name": "wind_mps",      "label": "풍속",    "unit": "m/s", "metrics": ["latest"]},
                ],
            },
        },
        {
            "section_title": "야외 기상 단기 예보",
            "redis_cache_key": "omnihub:kma:forecast",
            "format_template": "1시간 후: {forecast_1h} {temp_1h}°C, 3시간 후: {forecast_3h} {temp_3h}°C, 6시간 후: {forecast_6h} {temp_6h}°C",
            "events": ["omnihub:event:kma:forecast_updated"],
            "analyze_log": {
                "event_type": "forecast_updated",
                "fields": [
                    {"name": "forecast_1h",      "label": "1h 날씨",               "metrics": ["latest"]},
                    {"name": "temp_1h",          "label": "1h 기온",  "unit": "°C", "metrics": ["latest"]},
                    {"name": "humidity_1h",      "label": "1h 습도",  "unit": "%",  "metrics": ["latest"]},
                    {"name": "wind_1h",          "label": "1h 풍속",  "unit": "m/s","metrics": ["latest"]},
                    {"name": "precipitation_1h", "label": "1h 강수량","unit": "mm", "metrics": ["latest"], "optional": True},
                    {"name": "lgt_1h",           "label": "1h 낙뢰",               "metrics": ["latest"], "optional": True},
                    {"name": "sno_1h",           "label": "1h 적설",  "unit": "cm", "metrics": ["latest"], "optional": True},
                    {"name": "forecast_3h",      "label": "3h 날씨",               "metrics": ["latest"]},
                    {"name": "temp_3h",          "label": "3h 기온",  "unit": "°C", "metrics": ["latest"]},
                    {"name": "humidity_3h",      "label": "3h 습도",  "unit": "%",  "metrics": ["latest"]},
                    {"name": "wind_3h",          "label": "3h 풍속",  "unit": "m/s","metrics": ["latest"]},
                    {"name": "precipitation_3h", "label": "3h 강수량","unit": "mm", "metrics": ["latest"], "optional": True},
                    {"name": "lgt_3h",           "label": "3h 낙뢰",               "metrics": ["latest"], "optional": True},
                    {"name": "sno_3h",           "label": "3h 적설",  "unit": "cm", "metrics": ["latest"], "optional": True},
                    {"name": "forecast_6h",      "label": "6h 날씨",               "metrics": ["latest"]},
                    {"name": "temp_6h",          "label": "6h 기온",  "unit": "°C", "metrics": ["latest"]},
                    {"name": "humidity_6h",      "label": "6h 습도",  "unit": "%",  "metrics": ["latest"]},
                    {"name": "wind_6h",          "label": "6h 풍속",  "unit": "m/s","metrics": ["latest"]},
                    {"name": "precipitation_6h", "label": "6h 강수량","unit": "mm", "metrics": ["latest"], "optional": True},
                    {"name": "lgt_6h",           "label": "6h 낙뢰",               "metrics": ["latest"], "optional": True},
                    {"name": "sno_6h",           "label": "6h 적설",  "unit": "cm", "metrics": ["latest"], "optional": True},
                ],
            },
        },
    ],
}

# ───────────────────────── 데이터 모델 ─────────────────────────


@dataclass
class GridCell:
    nx: int
    ny: int
    lat: float
    lon: float


@dataclass
class WeatherCurrent:
    temperature_c: float
    feels_like_c: float
    humidity_pct: float
    precipitation_mm: float
    wind_mps: float
    pty: int


@dataclass
class WeatherForecast:
    condition_1h: str
    condition_3h: str
    condition_6h: str
    temp_1h: float
    temp_3h: float
    temp_6h: float
    humidity_1h: float
    humidity_3h: float
    humidity_6h: float
    precipitation_1h: float
    precipitation_3h: float
    precipitation_6h: float
    wind_1h: float
    wind_3h: float
    wind_6h: float
    lgt_1h: int
    lgt_3h: int
    lgt_6h: int
    sno_1h: float
    sno_3h: float
    sno_6h: float


class RetryableError(Exception):
    pass


# ───────────────────────── 유틸 ─────────────────────────


def to_condition(sky: int, pty: int) -> str:
    if pty != 0:
        return PTY_MAP.get(pty, "비")
    return SKY_MAP.get(sky, "맑음")


def feels_like(temp_c: float, wind_mps: float, humidity_pct: float) -> float:
    """체감온도: 10°C 이하 풍속냉각, 25°C 이상 열지수, 그 외 기온 그대로."""
    if temp_c <= 10.0:
        v_kmh = wind_mps * 3.6
        if v_kmh < 4.8:
            return round(temp_c * 10) / 10
        v016 = v_kmh ** 0.16
        return round((13.12 + 0.6215 * temp_c - 11.37 * v016 + 0.3965 * v016 * temp_c) * 10) / 10
    if temp_c >= 25.0:
        t, h = temp_c, humidity_pct
        hi = (
            -8.78469475556 + 1.61139411 * t + 2.3385248 * h
            - 0.14611605 * t * h - 0.012308094 * t ** 2 - 0.016424828 * h ** 2
            + 0.002211732 * t ** 2 * h + 0.00072546 * t * h ** 2
            - 0.000003582 * t ** 2 * h ** 2
        )
        return round(hi * 10) / 10
    return round(temp_c * 10) / 10


def parse_float(val: str, default: float = 0.0) -> float:
    try:
        return float(val)
    except (ValueError, TypeError):
        return default


# ───────────────────────── 격자 좌표 ─────────────────────────
# CSV 컬럼 레이아웃: [0]순번 [1]? [2]1단계 [3]2단계 [4]3단계 [5]nx [6]ny ... [13]lon [14]lat


def load_grid(csv_path: str) -> dict[str, GridCell]:
    index: dict[str, GridCell] = {}
    with open(csv_path, encoding="utf-8-sig") as f:
        lines = f.read().split("\n")
    for line in lines[1:]:
        row = line.split(",")
        if len(row) < 15:
            continue
        try:
            nx, ny = int(row[5]), int(row[6])
            lon, lat = float(row[13]), float(row[14])
        except (ValueError, IndexError):
            continue
        cell = GridCell(nx=nx, ny=ny, lat=lat, lon=lon)
        # 1단계, 1+2단계, 1+2+3단계 순으로 인덱싱
        for end in range(3, 6):
            key = " ".join(s.strip() for s in row[2:end] if s.strip())
            if key and key not in index:
                index[key] = cell
    return index


def lookup_grid(address: str, index: dict[str, GridCell]) -> GridCell:
    parts = address.strip().split()

    # 1. 원본 정확 일치 → 접두 단축
    for i in range(len(parts), 0, -1):
        key = " ".join(parts[:i])
        if key in index:
            return index[key]

    # 2. 인접 토큰 병합("성남시 수정구" → "성남시수정구") 후 재탐색
    for i in range(len(parts) - 1):
        merged = parts[:i] + [parts[i] + parts[i + 1]] + parts[i + 2:]
        for j in range(len(merged), 0, -1):
            key = " ".join(merged[:j])
            if key in index:
                return index[key]

    raise ValueError(f"격자 좌표를 찾을 수 없는 주소: {address!r}")


# ───────────────────────── 설정 ─────────────────────────


def load_config(config_path: str) -> dict:
    with open(config_path) as f:
        raw = f.read()

    def replace_env(m: re.Match) -> str:
        var = m.group(1)
        val = os.environ.get(var)
        if val is None:
            raise EnvironmentError(f"환경변수 {var!r} 미설정")
        return val

    raw = re.sub(r"\$\{([^}]+)\}", replace_env, raw)
    return yaml.safe_load(raw)


# ───────────────────────── KMA API ─────────────────────────


class KmaProvider:
    def __init__(self, api_key: str, base_url: str, cell: GridCell) -> None:
        self._api_key = api_key
        self._base_url = base_url.rstrip("/")
        self._cell = cell

    async def fetch_current(self, base_time: str) -> WeatherCurrent:
        base_date = datetime.now(tz=KST).strftime("%Y%m%d")
        items = await self._call_api("getUltraSrtNcst", base_date, base_time)
        cat = {it["category"]: str(it["obsrValue"]) for it in items}

        temp = parse_float(cat.get("T1H", "0"))
        wind = parse_float(cat.get("WSD", "0"))
        humidity = parse_float(cat.get("REH", "0"))
        pty = int(parse_float(cat.get("PTY", "0")))

        return WeatherCurrent(
            temperature_c=temp,
            feels_like_c=feels_like(temp, wind, humidity),
            humidity_pct=humidity,
            precipitation_mm=parse_float(cat.get("RN1", "0")),
            wind_mps=wind,
            pty=pty,
        )

    async def fetch_forecast(self, base_time: str) -> WeatherForecast:
        base_date = datetime.now(tz=KST).strftime("%Y%m%d")
        items = await self._call_api("getUltraSrtFcst", base_date, base_time)

        slots: dict[str, dict[str, str]] = {}
        for it in items:
            key = f"{it['fcstDate']}_{it['fcstTime']}"
            slots.setdefault(key, {})[it["category"]] = str(it["fcstValue"])

        base_dt = datetime.strptime(f"{base_date}{base_time}", "%Y%m%d%H%M")

        def slot_at(offset_h: int) -> dict[str, str]:
            target = base_dt + timedelta(hours=offset_h)
            return slots.get(target.strftime("%Y%m%d_%H%M"), {})

        def condition_at(offset_h: int) -> str:
            cat = slot_at(offset_h)
            return to_condition(int(cat.get("SKY", "1")), int(cat.get("PTY", "0")))

        def temp_at(offset_h: int) -> float:
            return parse_float(slot_at(offset_h).get("T1H", "0"))

        def humidity_at(offset_h: int) -> float:
            return parse_float(slot_at(offset_h).get("REH", "0"))

        def precip_at(offset_h: int) -> float:
            return parse_float(slot_at(offset_h).get("RN1", "0"))

        def wind_at(offset_h: int) -> float:
            return parse_float(slot_at(offset_h).get("WSD", "0"))

        def lgt_at(offset_h: int) -> int:
            return int(parse_float(slot_at(offset_h).get("LGT", "0")))

        def sno_at(offset_h: int) -> float:
            return parse_float(slot_at(offset_h).get("SNO", "0"))

        return WeatherForecast(
            condition_1h=condition_at(1),    condition_3h=condition_at(3),    condition_6h=condition_at(6),
            temp_1h=temp_at(1),              temp_3h=temp_at(3),              temp_6h=temp_at(6),
            humidity_1h=humidity_at(1),      humidity_3h=humidity_at(3),      humidity_6h=humidity_at(6),
            precipitation_1h=precip_at(1),   precipitation_3h=precip_at(3),   precipitation_6h=precip_at(6),
            wind_1h=wind_at(1),              wind_3h=wind_at(3),              wind_6h=wind_at(6),
            lgt_1h=lgt_at(1),               lgt_3h=lgt_at(3),               lgt_6h=lgt_at(6),
            sno_1h=sno_at(1),               sno_3h=sno_at(3),               sno_6h=sno_at(6),
        )

    async def _call_api(self, endpoint: str, base_date: str, base_time: str) -> list[dict]:
        params = {
            "serviceKey": self._api_key,
            "pageNo": 1,
            "numOfRows": 1000,
            "dataType": "JSON",
            "base_date": base_date,
            "base_time": base_time,
            "nx": self._cell.nx,
            "ny": self._cell.ny,
        }
        try:
            async with httpx.AsyncClient(timeout=10.0) as client:
                resp = await client.get(f"{self._base_url}/{endpoint}", params=params)
            if resp.status_code != 200:
                raise RetryableError(f"HTTP {resp.status_code}")
            data = resp.json()
        except RetryableError:
            raise
        except Exception as e:
            raise RetryableError(f"HTTP/파싱 오류: {e}") from e

        header = data.get("response", {}).get("header", {})
        code = str(header.get("resultCode", ""))
        if code not in ("0", "00"):
            raise RetryableError(f"KMA resultCode={code}: {header.get('resultMsg')}")

        try:
            return data["response"]["body"]["items"]["item"]
        except (KeyError, TypeError) as e:
            raise RetryableError(f"응답 구조 파싱 실패: {e}") from e


# ───────────────────────── Redis 발행 ─────────────────────────


async def register_manifest(redis: aioredis.Redis, log) -> None:
    await redis.hset("omnihub:services", "kma", json.dumps(MANIFEST, ensure_ascii=False))
    await redis.publish("omnihub:event:service:manifest", "kma")
    log.info("Manifest 등록 완료")


async def publish_current(redis: aioredis.Redis, current: WeatherCurrent, log) -> None:
    state = {
        "temp": current.temperature_c,
        "feelsLikeC": current.feels_like_c,
        "humidityPct": round(current.humidity_pct),
        "precipitationMm": current.precipitation_mm,
        "wind_mps": current.wind_mps,
        "pty_condition": PTY_MAP.get(current.pty, "맑음"),
    }
    await redis.set("omnihub:kma:current", json.dumps(state, ensure_ascii=False))
    try:
        await asyncio.wait_for(
            redis.publish("omnihub:event:kma:current_updated", ""), timeout=2.0
        )
    except asyncio.TimeoutError:
        log.warning("current PUBLISH 타임아웃, 이벤트 유실")
    log.info("Current weather published", temp=current.temperature_c)


async def publish_forecast(redis: aioredis.Redis, forecast: WeatherForecast, log) -> None:
    state = {
        "forecast_1h": forecast.condition_1h,
        "forecast_3h": forecast.condition_3h,
        "forecast_6h": forecast.condition_6h,
        "temp_1h": forecast.temp_1h,
        "temp_3h": forecast.temp_3h,
        "temp_6h": forecast.temp_6h,
        "humidity_1h": forecast.humidity_1h,
        "humidity_3h": forecast.humidity_3h,
        "humidity_6h": forecast.humidity_6h,
        "precipitation_1h": forecast.precipitation_1h,
        "precipitation_3h": forecast.precipitation_3h,
        "precipitation_6h": forecast.precipitation_6h,
        "wind_1h": forecast.wind_1h,
        "wind_3h": forecast.wind_3h,
        "wind_6h": forecast.wind_6h,
        "lgt_1h": forecast.lgt_1h,
        "lgt_3h": forecast.lgt_3h,
        "lgt_6h": forecast.lgt_6h,
        "sno_1h": forecast.sno_1h,
        "sno_3h": forecast.sno_3h,
        "sno_6h": forecast.sno_6h,
    }
    await redis.set("omnihub:kma:forecast", json.dumps(state, ensure_ascii=False))
    try:
        await asyncio.wait_for(
            redis.publish("omnihub:event:kma:forecast_updated", ""), timeout=2.0
        )
    except asyncio.TimeoutError:
        log.warning("forecast PUBLISH 타임아웃, 이벤트 유실")
    log.info("Forecast published", forecast_1h=forecast.condition_1h)


# ───────────────────────── 재시도 ─────────────────────────


async def fetch_with_retry(fn, label: str, log) -> Optional[object]:
    for attempt in range(1, MAX_ATTEMPTS + 1):
        try:
            return await fn()
        except RetryableError as e:
            if attempt < MAX_ATTEMPTS:
                log.warning(
                    "fetch 실패, 재시도",
                    label=label, attempt=attempt, max=MAX_ATTEMPTS,
                    err=str(e), wait_s=RETRY_WAIT_S,
                )
                await asyncio.sleep(RETRY_WAIT_S)
            else:
                log.error("fetch 최대 시도 초과", label=label)
    return None


# ───────────────────────── Cold Start ─────────────────────────


async def initialize_cache(provider: KmaProvider, redis: aioredis.Redis, log) -> None:
    kst = datetime.now(tz=KST)
    h, m = kst.hour, kst.minute

    obs_hour = (h - 1) % 24 if m < 10 else h
    obs_base_time = f"{obs_hour:02d}00"

    if m < 15:
        fcst_base_time = f"{(h - 1) % 24:02d}30"
    elif m < 45:
        fcst_base_time = f"{h:02d}00"
    else:
        fcst_base_time = f"{h:02d}30"

    log.info("캐시 초기화", obs_base_time=obs_base_time, fcst_base_time=fcst_base_time)

    current, forecast = await asyncio.gather(
        fetch_with_retry(lambda: provider.fetch_current(obs_base_time), "current-init", log),
        fetch_with_retry(lambda: provider.fetch_forecast(fcst_base_time), "forecast-init", log),
    )
    if current:
        await publish_current(redis, current, log)
    if forecast:
        await publish_forecast(redis, forecast, log)


# ───────────────────────── 폴링 루프 ─────────────────────────


async def loop_current(provider: KmaProvider, redis: aioredis.Redis, log) -> None:
    """매 시 HH:10에 초단기실황 폴링 (base_time=HH:00)."""
    while True:
        now_kst = datetime.now(tz=KST)
        if now_kst.minute < 10:
            next_fire = now_kst.replace(minute=10, second=0, microsecond=0)
        else:
            next_fire = (now_kst + timedelta(hours=1)).replace(minute=10, second=0, microsecond=0)
        base_time = f"{next_fire.hour:02d}00"

        await asyncio.sleep((next_fire - now_kst).total_seconds())

        result = await fetch_with_retry(
            lambda bt=base_time: provider.fetch_current(bt), "current", log
        )
        if result:
            await publish_current(redis, result, log)


async def loop_forecast(provider: KmaProvider, redis: aioredis.Redis, log) -> None:
    """HH:15 (base_time=HH:00) / HH:45 (base_time=HH:30) 에 초단기예보 폴링."""
    while True:
        now_kst = datetime.now(tz=KST)
        h, m = now_kst.hour, now_kst.minute

        if m < 15:
            next_fire = now_kst.replace(minute=15, second=0, microsecond=0)
            base_time = f"{h:02d}00"
        elif m < 45:
            next_fire = now_kst.replace(minute=45, second=0, microsecond=0)
            base_time = f"{h:02d}30"
        else:
            next_fire = (now_kst + timedelta(hours=1)).replace(minute=15, second=0, microsecond=0)
            base_time = f"{next_fire.hour:02d}00"

        await asyncio.sleep((next_fire - now_kst).total_seconds())

        result = await fetch_with_retry(
            lambda bt=base_time: provider.fetch_forecast(bt), "forecast", log
        )
        if result:
            await publish_forecast(redis, result, log)


# ───────────────────────── Redis 연결 ─────────────────────────


async def connect_redis(url: str, log) -> aioredis.Redis:
    delay = REDIS_CONNECT_BASE_S
    while True:
        try:
            client = aioredis.from_url(url, decode_responses=True)
            await client.ping()
            log.info("Redis 연결 성공", url=url)
            return client
        except Exception as e:
            log.warning("Redis 연결 실패, 재시도", err=str(e), wait_s=delay)
            await asyncio.sleep(delay)
            delay = min(delay * 2, REDIS_CONNECT_MAX_S)


# ───────────────────────── Entry Point ─────────────────────────


async def main() -> None:
    configure()
    log = get_logger("kma")

    config_path = Path(__file__).parent / "config.yaml"
    try:
        cfg = load_config(str(config_path))
    except Exception as e:
        log.error("설정 로드 실패", err=str(e))
        sys.exit(1)

    kma_cfg = cfg["kma"]
    grid_csv = (Path(__file__).parent / kma_cfg["grid_csv"]).resolve()

    try:
        grid_index = load_grid(str(grid_csv))
    except FileNotFoundError:
        log.error("격자 CSV 파일 없음", path=str(grid_csv))
        sys.exit(1)

    address = kma_cfg["address"]
    try:
        cell = lookup_grid(address, grid_index)
    except ValueError as e:
        log.error("격자 좌표 탐색 실패", err=str(e))
        sys.exit(1)

    log.info("격자 좌표 확인", address=address, nx=cell.nx, ny=cell.ny)

    provider = KmaProvider(
        api_key=kma_cfg["api_key"],
        base_url=kma_cfg["base_url"],
        cell=cell,
    )

    redis_url = os.environ.get("REDIS_URL", "redis://localhost:6379")
    outer_delay = REDIS_CONNECT_BASE_S

    while True:
        try:
            redis = await connect_redis(redis_url, log)
            outer_delay = REDIS_CONNECT_BASE_S
            await register_manifest(redis, log)
            await initialize_cache(provider, redis, log)
            log.info("폴링 루프 시작")
            await asyncio.gather(
                loop_current(provider, redis, log),
                loop_forecast(provider, redis, log),
            )
        except Exception as e:
            log.warning("서비스 루프 오류, 재시작 대기", err=str(e), wait_s=outer_delay)
            await asyncio.sleep(outer_delay)
            outer_delay = min(outer_delay * 2, REDIS_OUTER_RETRY_MAX_S)


if __name__ == "__main__":
    asyncio.run(main())
