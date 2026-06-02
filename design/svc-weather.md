# Weather 서비스 설계

> 최종 업데이트: 2026-05-26  
> 기술 스택: Python · httpx · asyncio · pytz · redis.asyncio  
> 참조 구현: `~/Documents/omnihome/omnihub/src/workers/weather/` (Node.js/TypeScript)  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [extension-contract.md](extension-contract.md)  
> 데이터 출처: 기상청 공공데이터포털 단기예보조회서비스 (초단기실황 + 초단기예보)

---

## 1. 역할과 존재 이유

기상청 KMA API를 주기적으로 폴링하여 현재 날씨 및 단기 예보를 Redis에 발행한다.  
Agent `HomeContext.extensions["weather"]`에 날씨 정보를 공급하여 LLM이 실시간 날씨 상황을 인지하게 한다.

gRPC 서버를 갖지 않는다 — Redis 이벤트 발행 전용 서비스다.

---

## 2. 통신 구성

| 방향 | 방식 | 내용 |
|---|---|---|
| 발행 | Redis PUBLISH | `omnihub:event:weather:current_updated` |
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
격자 CSV 파일(`packages/shared-py/data/kma_grid.csv`)에서 주소 문자열로 셀을 탐색한다.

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

**CSV 경로:** `packages/shared-py/data/kma_grid.csv`  
**원본:** 기상청 격자 위경도 CSV (`기상청41_단기예보 조회서비스_오픈API활용가이드_격자_위경도(2510).csv`)

---

## 5. 폴링 스케줄

두 개의 독립 비동기 루프가 동시에 구동된다.

### 5.1 초단기실황 루프 (매 시 10분)

```
HH:10:00 KST 에 getUltraSrtNcst(base_time=HH00) 호출
→ WeatherCurrentEvent 발행
→ 다음 (HH+1):10:00 까지 대기
```

### 5.2 초단기예보 루프 (매 30분: HH:15, HH:45)

```
HH:15:00 KST → getUltraSrtFcst(base_time=HH00) 호출
HH:45:00 KST → getUltraSrtFcst(base_time=HH30) 호출
→ WeatherCurrentEvent.forecast 갱신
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

## 6. Redis 캐시 미러링 및 이벤트 발행 (Data Provider Specification)

Weather 서비스는 `extension-contract`를 준수하는 범용 확장 서비스이므로, 주기적으로 데이터를 수집할 때 **(1) 캐시 갱신을 최우선 수행**하고, **(2) 이벤트를 비동기 PUBLISH**하여 상태 변화를 알립니다.

### 1. Redis 실시간 상태 캐시 갱신 (최우선 최신 정합 보장)
- **저장 Key**: `omnihub:weather:state` (Redis String JSON 타입)
- **JSON 스키마 구조**:
  ```json
  {
    "condition": "맑음",
    "temp": 18.5,
    "feelsLikeC": 16.0,
    "humidityPct": 82,
    "precipitationMm": 0,
    "wind_mps": 3.2
  }
  ```

### 2. 비동기 이벤트 발행 및 파이썬 로직 스펙
```python
async def publish_event(redis_client, current: WeatherCurrent, forecast: WeatherForecast):
    # 1. 캐시 갱신용 데이터 딕셔너리 생성 (습도, 강수량, 체감온도 포함)
    state_data = {
        "condition": current.condition,
        "temp": current.temperature_c,
        "feelsLikeC": current.feels_like_c,
        "humidityPct": current.humidity_pct,
        "precipitationMm": current.precipitation_mm,
        "wind_mps": current.wind_mps
    }
    
    # 2. Redis 실시간 상태 캐시 갱신
    await redis_client.set("omnihub:weather:state", json.dumps(state_data))
    
    # 3. 비동기 갱신 알림 이벤트 PUBLISH
    event = WeatherCurrentEvent(
        ts=current.observed_at,
        temp=current.temperature_c,
        condition=current.condition,
        wind_mps=current.wind_mps,
        forecast=[
            WeatherForecast(
                time=item.valid_at[11:16],
                temp=item.temperature_c,
                condition=item.condition,
            )
            for item in (forecast.items if forecast else [])
        ],
    )
    await redis_client.publish(
        "omnihub:event:weather:current_updated",
        event.SerializeToString()
    )
```

**WeatherCurrentEvent 미포함 필드** (KMA API에서 수집하나 proto 외부):
- `feelsLikeC`: 체감온도 (바람 기반 Wind Chill / 열지수 Heat Index 계산)
- `humidityPct`: 습도 (%)
- `precipitationMm`: 1시간 강수량

필요 시 proto 확장 검토. 현재 LLM 시스템 프롬프트에는 temp/condition/wind/forecast만 주입한다.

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
                logger.warning("%s 시도 %d/%d 실패: %s. %d초 후 재시도",
                               label, attempt, MAX_ATTEMPTS, e, RETRY_WAIT_S)
                await asyncio.sleep(RETRY_WAIT_S)
            else:
                logger.error("%s %d회 모두 실패", label, MAX_ATTEMPTS)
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
# services/weather/config.yaml
kma:
  api_key: "${KMA_API_KEY}"         # 환경변수 주입
  base_url: "https://apis.data.go.kr/1360000/VilageFcstInfoService_2.0"
  address: "서울특별시 강남구 삼성동"  # 기상청 격자 탐색 기준 주소
  grid_csv: "../../packages/shared-py/data/kma_grid.csv"

scheduler:
  timezone: "Asia/Seoul"
```

---

## 9. Service Manifest 등록

```json
{
  "name": "weather",
  "version": "1.0.0",
  "tools": [],
  "events": ["omnihub:event:weather:current_updated"],
  "context_contributions": {
    "inline": "weather"
  },
  "logging": {
    "enabled": true,
    "retention_days": 30
  }
}
```

---

## 10. Cold Start 절차

```
Weather 서비스 기동
  1. config.yaml 로드 + KMA_API_KEY 환경변수 주입
  2. kma_grid.csv 로드 → 격자 인덱스 구축
  3. address → (nx, ny) 변환 (실패 시 즉시 종료)
  4. Redis 연결 수립 (지수 백오프, 최대 30초)
  5. Redis HSET omnihub:services "weather" [manifest_json]
  6. Redis PUBLISH omnihub:event:service:manifest "weather"
  7. 캐시 초기화 (현재 시각 기준 즉시 폴링)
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
- 5회 모두 실패 시 HomeContext `extensions["weather"]`가 마지막 성공값을 유지하므로 LLM은 이전 데이터를 계속 사용.

---

## 12. systemd 구성

```ini
[Unit]
Description=OmniHub Weather Service
After=network-online.target omnihub-redis.service
Requires=omnihub-redis.service

[Service]
Type=simple
User=omnihub
Group=omnihub
WorkingDirectory=/opt/omnihub/services/weather
ExecStart=uv run python -m weather
Restart=on-failure
RestartSec=10
```
