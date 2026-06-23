# KMA 서비스 설계

> 기술 스택: Python · httpx · asyncio · pytz · gRPC(relay 클라이언트 — Redis 직접 미사용, D20)  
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

> **kma는 확장(OmniHub 부트스트랩 시 설치)이다 — Redis 직접 접근 없음, 모든 쓰기는 `relay` 경유**(D20, `extension-lifecycle.md §5`). 아래 채널은 relay가 토큰 신원에서 도출한다.

> **순서 규약**: 각 루프는 `publish_state`(상태 기록) → `emit_event`(갱신 신호) **순서로 호출**한다. write-before-publish 불변식 = 이 호출 순서(Agent가 이벤트 수신 후 키를 HGETALL하므로 키가 먼저 있어야 함). relay는 두 호출을 분리 처리하며 자동 발행하지 않는다(`extension-lifecycle.md §5`).

| 방향 | 방식 | 내용 |
|---|---|---|
| 상태 | `relay.publish_state("current", …)` | relay가 `omnihub:state:ext:kma:current` 기록 |
| 발행 | `relay.emit_event("current_updated", {})` | relay가 `omnihub:event:ext:kma:current_updated` PUBLISH (무파싱 갱신 신호) |
| 상태 | `relay.publish_state("forecast", …)` | relay가 `omnihub:state:ext:kma:forecast` 기록 |
| 발행 | `relay.emit_event("forecast_updated", {})` | relay가 `omnihub:event:ext:kma:forecast_updated` PUBLISH |
| 등록 | Supervisor가 배포 시 기록 | `HSET omnihub:sys:services kma <manifest>` + manifest PUBLISH (확장 자신은 register 호출 안 함) |
| liveness | `relay.heartbeat()` | relay가 `omnihub:sys:health:kma` SET(EX 15s) 갱신 |
| 종료 | Supervisor (graceful/크래시) | `HDEL sys:services kma` + health DEL + `service:down` PUBLISH. 크래시 시 health TTL이 backstop |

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

**체감온도 `feelsLikeC` 산출** (`feels_like()`, main.py:98-115): 기온 구간별로 다른 공식을 적용한다 — 10°C 이하는 풍속냉각(wind chill), 25°C 이상은 열지수(heat index), 그 사이 구간은 기온 그대로. 결과는 `current` 슬롯의 `feelsLikeC` 필드로 발행된다.

```python
def feels_like(temp_c: float, wind_mps: float, humidity_pct: float) -> float:
    if temp_c <= 10.0:   # 풍속냉각 (풍속 4.8km/h 미만이면 기온 그대로)
        ...
    if temp_c >= 25.0:   # 열지수 (기온·습도)
        ...
    return round(temp_c * 10) / 10   # 중간 구간: 기온 그대로
```

---

## 4. 격자 좌표 변환 (Grid Lookup)

기상청 KMA API는 위경도가 아닌 격자 좌표(nx, ny)를 사용한다.  
격자 CSV 파일(`extensions/kma/data/kma_grid.csv`)에서 주소 문자열로 셀을 탐색한다.

```python
def load_grid(csv_path: str) -> dict[str, GridCell]:
    """
    CSV 컬럼: ..., 1단계(시/도), 2단계(시/군/구), 3단계(읍/면/동), ..., nx, ny, ..., lon, lat
    멀티레벨 인덱스(예시): "경기도 성남시 수정구 시흥동" / "경기도 성남시 수정구" / "경기도" 순 등록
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
async def initialize_cache(provider, relay):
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
        await publish_event(relay, current, forecast)  # publish_current/forecast → relay.publish_state
```

---

## 6. 상태 갱신 및 이벤트 발행 (relay 경유)

확장은 Redis에 직접 쓰지 않는다. 각 루프는 `relay.publish_state(slot, state)`(상태 키 기록) **→** `relay.emit_event(type, {})`(갱신 신호 PUBLISH)를 **이 순서로** 호출한다. write-before-publish 불변식 = 호출 순서(Agent가 이벤트 수신 후 키를 HGETALL). relay는 두 호출을 분리 처리하며 자동 발행하지 않는다. 이 이벤트는 무파싱 상태 갱신 신호다(top-level `events[]`에 `payload_schema` 없음, `extension-contract.md §3`).

소비 측은 무변경: Agent는 이벤트 수신 시 payload를 파싱하지 않고 manifest의 `redis_cache_key`(Supervisor가 기록 시 `slot`에서 도출·기입, `state:ext:kma:{slot}` Hash)로 `HGETALL`하여 `cached_state`를 갱신한다 (`services/agent/main.py`).

### 6.1 상태 키 구성 (relay 도출)

두 폴링 루프가 각자 독립 슬롯을 소유한다. 키는 **확장이 명명하지 않고 relay가 `omnihub:state:ext:kma:{slot}`로 도출**한다.

| slot | 도출 키 | 소유 루프 | JSON 스키마 |
|---|---|---|---|
| `current` | `omnihub:state:ext:kma:current` | 초단기실황 루프 | `temp`, `feelsLikeC`, `humidityPct`, `precipitationMm`, `wind_mps`, `pty_condition` |
| `forecast` | `omnihub:state:ext:kma:forecast` | 초단기예보 루프 | `forecast_1h`, `forecast_3h`, `forecast_6h`, `temp_1h`, `temp_3h`, `temp_6h`, `humidity_1h`, `humidity_3h`, `humidity_6h`, `precipitation_1h`, `precipitation_3h`, `precipitation_6h`, `wind_1h`, `wind_3h`, `wind_6h`, `lgt_1h`, `lgt_3h`, `lgt_6h`, `sno_1h`, `sno_3h`, `sno_6h` |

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

# relay = 확장의 유일 Redis 라이터. 키 권위는 relay(토큰 신원).
# publish_state(기록) → emit_event(발행) 순서가 write-before-publish 불변식이다.
async def publish_current(relay, current: WeatherCurrent):
    state = {
        "temp": current.temperature_c,
        "feelsLikeC": current.feels_like_c,
        "humidityPct": round(current.humidity_pct),   # 정수화(main.py:350)
        "precipitationMm": current.precipitation_mm,
        "wind_mps": current.wind_mps,
        "pty_condition": PTY_MAP.get(current.pty, "맑음"),
    }
    await relay.publish_state("current", state)     # → omnihub:state:ext:kma:current 기록
    await relay.emit_event("current_updated", {})   # → PUBLISH omnihub:event:ext:kma:current_updated
    log.info("Current weather published", temp=current.temperature_c)

async def publish_forecast(relay, forecast: WeatherForecast):
    # §6.1 forecast 스키마 전체(21필드 = condition·temp·humidity·precipitation·wind·lgt·sno × 1h/3h/6h)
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
    await relay.publish_state("forecast", state)    # → omnihub:state:ext:kma:forecast 기록
    await relay.emit_event("forecast_updated", {})  # → PUBLISH omnihub:event:ext:kma:forecast_updated
    log.info("Forecast published", forecast_1h=forecast.condition_1h)
```

**참고:** Agent extension 이벤트 핸들러는 payload를 파싱하지 않는다. 수신한 채널이 어느
contribution의 `events`에 속하는지 확인하여 해당 `redis_cache_key`(Hash)만 HGETALL해 `cached_states`를 갱신한다.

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
  base_url: "https://apis.data.go.kr/1360000/VilageFcstInfoService_2.0"
  address: "경기도 성남시 수정구 시흥동"  # 기상청 격자 탐색 기준 주소 (→ D2/§1001: household.address Redis 소비 + event:home:household_updated 구독으로 이관 예정)
  grid_csv: "data/kma_grid.csv"

scheduler:
  timezone: "Asia/Seoul"   # config.yaml에 잔존하나 코드 미사용(dead config) — 타임존 정본=household.timezone, KMA 코드는 KST 하드코딩(main.py:26)
```

> **참고:** `api_key`는 config.yaml에 두지 않는다 — 환경변수 `KMA_API_KEY`로만 주입한다(D20·비밀 주입, main.py:525-526).

---

> ✅ **보안 시정 완료**: 과거 `extensions/kma/config.yaml` 에 평문 커밋됐던 KMA API 키(git 히스토리 `f371399` 잔존)는 **폐기·재발급(회전) 완료** — 노출 키는 무효화됨. 현재 키는 환경변수(`${KMA_API_KEY}`)로만 주입하며 미커밋(D9 자격증명 격리 준수). 회전 전 키는 더 이상 유효하지 않으므로 히스토리 잔존분은 비활성.

## 9. Service Manifest 등록

Supervisor가 배포 시 `sys:services`에 기록하는 manifest. **`slot`만 선언**하면 **Supervisor가 기록 시 `redis_cache_key=omnihub:state:ext:kma:{slot}`를 도출해 채운다**(상태 Hash는 relay가 `publish_state`로 기록). top-level `events[]`는 **`payload_schema` 없음 = 구독만·무파싱**(상태 갱신 신호, 트리거/알림 아님). Agent `HomeContext`는 그 `redis_cache_key`로 상태를 `HGETALL` 조회하고 `format_template`으로 프롬프트를 조립한다 (`extension-contract.md §3`).

```jsonc
// Supervisor가 배포 시 sys:services에 기록하는 capability manifest
{
  "name": "kma",                     // Supervisor가 entry.name에서 주입(확장 manifest는 name/version 선언 금지 — §8.5 게이트)
  "tools": [],
  "events": [
    { "type": "current_updated" },   // payload_schema 없음 → 구독만·무파싱. 채널 omnihub:event:ext:kma:current_updated 도출
    { "type": "forecast_updated" }
  ],
  "context_contributions": [
    {
      "section_title": "현재 야외 기상 실황",
      "slot": "current",             // Supervisor가 redis_cache_key=omnihub:state:ext:kma:current 도출·기입
      "format_template": "기온: {temp}°C (체감: {feelsLikeC}°C), 습도: {humidityPct}%, 강수량: {precipitationMm}mm, 풍속: {wind_mps}m/s, 강수형태: {pty_condition}",
      "events": ["current_updated"], // 타입 참조(라우팅 맵) — full 채널 아님
      "analyze_log": {               // Agent가 DuckDB extension_log에 기록(extension-contract.md §120-122). 생략 시 미기록
        "event_type": "current_updated",
        "fields": [
          { "name": "temp", "label": "기온", "unit": "°C", "metrics": ["avg", "trend"] },
          { "name": "humidityPct", "label": "습도", "unit": "%", "metrics": ["avg"] },
          { "name": "pty_condition", "label": "강수형태", "metrics": ["latest"] },
          { "name": "wind_mps", "label": "풍속", "unit": "m/s", "metrics": ["latest"] }
        ]
      }
    },
    {
      "section_title": "야외 기상 단기 예보",
      "slot": "forecast",            // → omnihub:state:ext:kma:forecast
      "format_template": "1시간 후: {forecast_1h} {temp_1h}°C, 3시간 후: {forecast_3h} {temp_3h}°C, 6시간 후: {forecast_6h} {temp_6h}°C",
      "events": ["forecast_updated"]
    }
  ]
}
```

---

## 10. Cold Start 절차

```
[배포 시 — 확장 기동 전] Supervisor가 sys:services kma 레코드(manifest+주소) HSET + service:manifest PUBLISH

KMA 서비스 기동
  1. config.yaml 로드 + KMA_API_KEY 환경변수 주입
  2. kma_grid.csv 로드 → 격자 인덱스 구축
  3. address → (nx, ny) 변환 (실패 시 즉시 종료)
  4. env 부트스트랩 수신: 신원 토큰 · relay gRPC 엔드포인트 (Redis 직접 연결 없음)
  5. relay.heartbeat() 첫 호출 → relay가 omnihub:sys:health:kma SET(liveness 시작)
  6. 캐시 초기화 (현재 시각 기준 즉시 폴링; 각 루프 publish_state → emit_event 순서):
       - 초단기실황 → relay.publish_state("current", …) → relay.emit_event("current_updated", {})
       - 초단기예보 → relay.publish_state("forecast", …) → relay.emit_event("forecast_updated", {})
  7. relay.heartbeat() 5초 주기 루프 시작 (relay가 omnihub:sys:health:kma 대행)
  8. 초단기실황 루프 + 초단기예보 루프 병렬 시작

relay 연결 유실 시:
  지수 백오프 재연결. 재연결 성공 시 heartbeat 루프 재개. (모든 호출에 신원 토큰 첨부)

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

> 프로세스 기동/종료 = 서비스 활성화/비활성화. (확장 — OmniHub 부트스트랩 시 설치, Supervisor 관리)  
> Supervisor가 배포 시 `sys:services`에 manifest 사전 등록. 기동 후 `relay.heartbeat`로 liveness 유지. graceful·크래시 종료는 Supervisor가 HDEL+`service:down` 처리 — 누락돼도 `omnihub:sys:health:kma` TTL 만료가 backstop(`extension-contract.md §5.2`).  
> 배포 구성(systemd, docker-compose 등)은 D12 배포 설계 문서에서 다룬다.
