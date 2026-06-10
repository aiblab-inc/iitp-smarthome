# KMA 서비스 설계

> 최종 업데이트: 2026-06-08  
> 기술 스택: Python · httpx · asyncio · pytz · redis.asyncio  
> 참조 구현: `~/Documents/omnihome/omnihub/src/workers/weather/` (Node.js/TypeScript)  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [extension-contract.md](extension-contract.md)  
> 데이터 출처: 기상청 공공데이터포털 단기예보조회서비스 (초단기실황 + 초단기예보)

---

## 1. 역할과 존재 이유

기상청 KMA API를 주기적으로 폴링하여 현재 날씨 및 단기 예보를 Redis에 발행한다.  
Agent `HomeContext.extensions["kma"]`에 날씨 정보를 공급하여 LLM이 실시간 날씨 상황을 인지하게 한다.

gRPC 서버를 갖지 않는다 — Redis 이벤트 발행 전용 서비스다.

---

## 2. 통신 구성

| 방향 | 방식 | 내용 |
|---|---|---|
| 발행 | Redis PUBLISH | `omnihub:event:kma:current_updated` (초단기실황 갱신) |
| 발행 | Redis PUBLISH | `omnihub:event:kma:forecast_updated` (초단기예보 갱신) |
| 등록 | Redis HSET + PUBLISH | `omnihub:services` manifest 등록 |

---

## 3. KMA API 명세

### 3.1 사용 엔드포인트

| 엔드포인트 | 명칭 | 용도 |
|---|---|---|
| `getUltraSrtNcst` | 초단기실황조회 | 현재 기상 관측값 (T+0) |
| `getUltraSrtFcst` | 초단기예보조회 | 단기 예보 (T+30분 단위, 최대 6시간) |

### 3.2 공통 요청 파라미터

```
serviceKey  : 공공데이터포털 발급 API Key (환경변수 KMA_API_KEY)
base_date   : YYYYMMDD (KST 기준)
base_time   : HHMM
nx, ny      : KMA 격자 좌표 (주소 → CSV 변환)
dataType    : "JSON"
numOfRows   : 1000
pageNo      : 1
```

### 3.3 카테고리 코드 매핑

| 카테고리 | 의미 | 단위 |
|---|---|---|
| `T1H` | 기온 | °C |
| `WSD` | 풍속 | m/s |
| `REH` | 습도 | % |
| `PTY` | 강수 형태 | 코드 |
| `SKY` | 하늘 상태 | 코드 (예보 전용) |
| `RN1` | 1시간 강수량 | mm |

### 3.4 상태 조건 문자열 매핑 (한국어)

```python
PTY_MAP = {0: "맑음", 1: "비", 2: "비/눈", 3: "눈", 5: "빗방울", 6: "빗방울/눈날림", 7: "눈날림"}
SKY_MAP = {1: "맑음", 3: "구름많음", 4: "흐림"}

def to_condition(sky: int, pty: int) -> str:
    if pty != 0:
        return PTY_MAP.get(pty, "비")
    return SKY_MAP.get(sky, "맑음")
```

---

## 4. 격자 좌표 변환 (Grid Lookup)

기상청 KMA API는 위경도가 아닌 격자 좌표(nx, ny)를 사용한다.  
격자 CSV 파일(`extensions/kma/data/kma_grid.csv`)에서 주소 문자열로 셀을 탐색한다.

```python
def load_grid(csv_path: str) -> dict[str, GridCell]:
    """
    CSV 컬럼: ..., 1단계(시/도), 2단계(시/군/구), 3단계(읍/면/동), ..., nx, ny, ..., lon, lat
    멀티레벨 인덱스: "서울특별시 강남구 삼성동" / "서울특별시 강남구" / "서울특별시" 순 등록
    """
    ...

def lookup_grid(address: str, index: dict) -> GridCell:
    """
    1. 원본 토큰 정확 일치
    2. 인접 토큰 병합 후 재탐색 ("성남시 수정구" → "성남시수정구")
    3. 접두 단축 (최후 수단)
    탐색 실패 시 ValueError 발생
    """
    ...
```

**CSV 경로:** `extensions/kma/data/kma_grid.csv`  
**원본:** 기상청 격자 위경도 CSV (`기상청41_단기예보 조회서비스_오픈API활용가이드_격자_위경도(2510).csv`)

---

## 5. 폴링 스케줄

두 개의 독립 비동기 루프가 동시에 구동된다.

### 5.1 초단기실황 루프 (매 시 10분)

```
HH:10:00 KST 에 getUltraSrtNcst(base_time=HH00) 호출
→ Redis 상태 갱신 후 이벤트 발행
→ 다음 (HH+1):10:00 까지 대기
```

### 5.2 초단기예보 루프 (매 30분: HH:15, HH:45)

```
HH:15:00 KST → getUltraSrtFcst(base_time=HH00) 호출
HH:45:00 KST → getUltraSrtFcst(base_time=HH30) 호출
→ Redis 상태 갱신 후 이벤트 발행
→ 다음 발화까지 대기
```

### 5.3 Cold Start 초기화

기동 직후 현재 시각 기준 가장 최근 유효 base_time을 계산하여 즉시 폴링.

```python
async def initialize_cache(provider, redis_client):
    now_kst = datetime.now(tz=KST)
    h, m = now_kst.hour, now_kst.minute

    obs_hour = (h - 1) % 24 if m < 10 else h
    obs_base_time = f"{obs_hour:02d}00"

    if m < 15:
        fcst_base_time = f"{(h-1)%24:02d}30"
    elif m < 45:
        fcst_base_time = f"{h:02d}00"
    else:
        fcst_base_time = f"{h:02d}30"

    current, forecast = await asyncio.gather(
        fetch_with_retry(provider.fetch_current, obs_base_time),
        fetch_with_retry(provider.fetch_forecast, fcst_base_time),
    )
    if current:
        await publish_event(redis_client, current, forecast)
```

---

## 6. Redis 캐시 갱신 및 이벤트 발행

Agent는 extension 이벤트를 수신하면 payload를 파싱하지 않고, manifest의 `redis_cache_key`로
Redis를 직접 `GET`하여 `cached_state`를 갱신한다 (`services/agent/main.py` 참조).
따라서 **캐시 갱신을 PUBLISH보다 반드시 먼저** 수행해야 한다.

### 6.1 Redis 캐시 키 구성

두 폴링 루프가 각자 독립된 Redis 키를 소유한다.

| 키 | 소유 루프 | JSON 스키마 |
|---|---|---|
| `omnihub:kma:current` | 초단기실황 루프 | `temp`, `feelsLikeC`, `humidityPct`, `precipitationMm`, `wind_mps`, `pty_condition` |
| `omnihub:kma:forecast` | 초단기예보 루프 | `forecast_1h`, `forecast_3h`, `forecast_6h`, `temp_1h`, `temp_3h`, `temp_6h`, `humidity_1h`, `humidity_3h`, `humidity_6h`, `precipitation_1h`, `precipitation_3h`, `precipitation_6h`, `wind_1h`, `wind_3h`, `wind_6h`, `lgt_1h`, `lgt_3h`, `lgt_6h`, `sno_1h`, `sno_3h`, `sno_6h` |

**초단기실황 스키마:**
```json
{
  "temp": 18.5,
  "feelsLikeC": 16.0,
  "humidityPct": 82,
  "precipitationMm": 0.0,
  "wind_mps": 3.2,
  "pty_condition": "맑음"
}
```

**초단기예보 스키마:**
```json
{
  "forecast_1h": "구름많음",
  "forecast_3h": "흐림",
  "forecast_6h": "비",
  "temp_1h": 18.5,
  "temp_3h": 17.0,
  "temp_6h": 15.5,
  "humidity_1h": 80.0,
  "humidity_3h": 85.0,
  "humidity_6h": 90.0,
  "precipitation_1h": 0.0,
  "precipitation_3h": 0.5,
  "precipitation_6h": 2.0,
  "wind_1h": 2.1,
  "wind_3h": 3.0,
  "wind_6h": 4.5,
  "lgt_1h": 0,
  "lgt_3h": 0,
  "lgt_6h": 1,
  "sno_1h": 0.0,
  "sno_3h": 0.0,
  "sno_6h": 0.0
}
```

### 6.2 발행 로직

각 폴링 루프가 자신의 키만 갱신하고 자신의 이벤트만 발행한다.

```python
from omnihub_shared.logger import get_logger

log = get_logger("kma")

async def publish_current(redis_client, current: WeatherCurrent):
    state = {
        "temp": current.temperature_c,
        "feelsLikeC": current.feels_like_c,
        "humidityPct": current.humidity_pct,
        "precipitationMm": current.precipitation_mm,
        "wind_mps": current.wind_mps,
        "pty_condition": PTY_MAP.get(current.pty, "맑음"),
    }
    await redis_client.set("omnihub:kma:current", json.dumps(state, ensure_ascii=False))
    await redis_client.publish("omnihub:event:kma:current_updated", "")
    log.info("Current weather published", temp=current.temperature_c)

async def publish_forecast(redis_client, forecast: WeatherForecast):
    state = {
        "forecast_1h": forecast.condition_1h,
        "forecast_3h": forecast.condition_3h,
        "forecast_6h": forecast.condition_6h,
    }
    await redis_client.set("omnihub:kma:forecast", json.dumps(state, ensure_ascii=False))
    await redis_client.publish("omnihub:event:kma:forecast_updated", "")
    log.info("Forecast published", forecast_1h=forecast.condition_1h)
```

**참고:** Agent extension 이벤트 핸들러는 payload를 파싱하지 않는다. 수신한 채널이 어느
contribution의 `events`에 속하는지 확인하여 해당 `redis_cache_key`만 GET해 `cached_states`를 갱신한다.

---

## 7. 재시도 정책

```python
MAX_ATTEMPTS = 5
RETRY_WAIT_S = 300   # 5분

async def fetch_with_retry(fn, label: str):
    for attempt in range(1, MAX_ATTEMPTS + 1):
        try:
            return await fn()
        except RetryableError as e:
            if attempt < MAX_ATTEMPTS:
                log.warning("fetch failed, retrying",
                            label=label, attempt=attempt, max=MAX_ATTEMPTS,
                            err=str(e), wait_s=RETRY_WAIT_S)
                await asyncio.sleep(RETRY_WAIT_S)
            else:
                log.error("fetch exhausted all attempts", label=label, max=MAX_ATTEMPTS)
                return None
```

**RetryableError 조건:**
- HTTP 오류 (`resp.status != 200`)
- KMA `resultCode != "00"` 또는 `"0"`
- JSON 파싱 실패
- 응답 구조 파싱 실패 (`response.body.items.item` 경로 없음)

---

## 8. 설정 파일

```yaml
# extensions/kma/config.yaml
kma:
  api_key: "${KMA_API_KEY}"         # 환경변수 주입
  base_url: "https://apis.data.go.kr/1360000/VilageFcstInfoService_2.0"
  address: "서울특별시 강남구 삼성동"  # 기상청 격자 탐색 기준 주소
  grid_csv: "data/kma_grid.csv"

scheduler:
  timezone: "Asia/Seoul"
```

---

> 🔴 **보안 미시정**: `extensions/kma/config.yaml` 에 실제 API 키가 평문 커밋됨 — D9 자격증명 격리 원칙 위반. 환경변수(`${KMA_API_KEY}`)로 치환 및 키 폐기/재발급 필요.

## 9. Service Manifest 등록

Agent `HomeContext`는 `context_contributions.redis_cache_key`로 상태를 조회하고,
`format_template`으로 LLM 시스템 프롬프트를 조립한다 (`services/agent/core.py` 참조).

```json
{
  "name": "kma",
  "version": "1.0.0",
  "tools": [],
  "events": [
    "omnihub:event:kma:current_updated",
    "omnihub:event:kma:forecast_updated"
  ],
  "context_contributions": [
    {
      "section_title": "현재 야외 기상 실황",
      "redis_cache_key": "omnihub:kma:current",
      "format_template": "기온: {temp}°C (체감: {feelsLikeC}°C), 습도: {humidityPct}%, 강수량: {precipitationMm}mm, 풍속: {wind_mps}m/s, 강수형태: {pty_condition}",
      "events": ["omnihub:event:kma:current_updated"]
    },
    {
      "section_title": "야외 기상 단기 예보",
      "redis_cache_key": "omnihub:kma:forecast",
      "format_template": "1시간 후: {forecast_1h} {temp_1h}°C, 3시간 후: {forecast_3h} {temp_3h}°C, 6시간 후: {forecast_6h} {temp_6h}°C",
      "events": ["omnihub:event:kma:forecast_updated"]
    }
  ]
}
```

---

## 10. Cold Start 절차

```
KMA 서비스 기동
  1. config.yaml 로드 + KMA_API_KEY 환경변수 주입
  2. kma_grid.csv 로드 → 격자 인덱스 구축
  3. address → (nx, ny) 변환 (실패 시 즉시 종료)
  4. Redis 연결 수립 (지수 백오프, 최대 30초)
  5. Redis HSET omnihub:services "kma" [manifest_json]
  6. Redis PUBLISH omnihub:event:service:manifest "kma"
  7. 캐시 초기화 (현재 시각 기준 즉시 폴링):
       - 초단기실황 → Redis SET omnihub:kma:current → PUBLISH omnihub:event:kma:current_updated
       - 초단기예보 → Redis SET omnihub:kma:forecast → PUBLISH omnihub:event:kma:forecast_updated
  8. 초단기실황 루프 + 초단기예보 루프 병렬 시작

Redis 연결 유실 시:
  지수 백오프 재연결. 재연결 성공 시 manifest 재등록 후 루프 재개.

address 변환 실패 시:
  기동 즉시 종료 + 오류 로그 (잘못된 주소 설정)
```

---

## 11. 에러 처리

| 경로 | 타임아웃 | 초과 시 동작 |
|---|---|---|
| KMA API HTTP 호출 | 10초 (httpx timeout) | RetryableError → 재시도 5회 |
| Redis PUBLISH | 2초 | 경고 로그 후 계속 (이벤트 유실 허용) |

**허용 가능한 데이터 유실:**
- 단일 폴링 실패 시 해당 주기 데이터 유실 허용 (다음 주기에 자동 복구).
- 5회 모두 실패 시 `HomeContext.extensions["kma"]["cached_states"]`의 해당 키가 마지막 성공값을 유지하므로 LLM은 이전 데이터를 계속 사용.

---

## 12. 소스 위치

**소스 위치:** `extensions/kma/`

```
extensions/
└── kma/
    ├── main.py
    ├── config.yaml
    ├── pyproject.toml
    └── data/
        └── kma_grid.csv   ← 기상청 격자 위경도 CSV (별도 배치 필요)
```

> 프로세스 기동/종료 = 서비스 활성화/비활성화.  
> 기동 시 manifest를 Redis에 등록하고, 종료 시 Agent는 다음 self-heal 주기에 자연 소멸한다.  
> 배포 구성(systemd, docker-compose 등)은 D12 배포 설계 문서에서 다룬다.
