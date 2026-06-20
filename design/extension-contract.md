# 서비스 Manifest & 확장 계약 명세

> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [svc-agent.md](svc-agent.md)

---

## 1. 역할과 목적

manifest를 등록하는 서비스(matter·scheduler·ext-tools 등 코어 백엔드 + kma 등 확장)가 Agent와 동적으로 연동되는 방식을 정의한다.

**Agent 소비(읽기) 관점에서 모두 동급 참여자**다. matter, kma 등을 특별 취급하지 않고 동일한 Manifest 패턴으로 소비된다. (등록 *쓰기* 경로는 역할별로 다르다 — 코어=직접 HSET / 확장=Supervisor, §2.)

**목적:**
- 서비스 추가/제거 시 Agent 재시작 없이 Tool 동적 등록/해제
- 서비스 기동 순서에 독립적인 디스커버리 (Redis HGETALL Self-Healing)
- Agent가 알 수 없는 서비스를 자동으로 인식하고 연동

---

## 2. Manifest 등록 절차

등록의 **쓰기 경로는 역할별로 다르다**(확장은 Redis 미접근, D20). **소비(Agent 읽기)는 동일** — "모든 서비스 동급"은 소비 관점에서 유지된다.

**(A) 코어 서비스** (matter·scheduler — `core-net`에서 Redis UDS 직접 접근):
```
서비스 기동
  ① Redis HSET omnihub:sys:services [service_name] [manifest_json]
  ② Redis PUBLISH omnihub:event:sys:service_manifest [service_name]
```

**(B) 확장 서비스** (kma 포함 모든 확장 — Redis 미접근, Supervisor가 단일 writer, `extension-lifecycle.md §5·§7.3`; manifest는 **카탈로그 엔트리에 임베드**되어 `supervisor.db`에 seed되고 enable 시 HSET — `extension-lifecycle.md §8.5`):
```
확장 배포/기동 (확장 공통)
  Supervisor가 manifest+주소(sockets.grpc)를 통째로 HSET omnihub:sys:services {name}
       + PUBLISH omnihub:event:sys:service_manifest {name}
  → 확장 기동 후 relay.heartbeat(+토큰) → relay가 sys:health:{name} SET(liveness)
```

Agent는 `omnihub:event:sys:service_manifest`를 SUBSCRIBE하여 manifest를 수신하면 즉시 gRPC Client 생성 및 Tool 동적 등록, top-level `events[]` 채널 동적 구독을 처리한다(경로 A·B 무관 동일).

**Self-Healing:** Agent 기동 시 `HGETALL omnihub:sys:services`로 전체 manifest를 동기식으로 획득하여 서비스 기동 순서와 무관하게 완전 복구한다.

---

## 3. Manifest 스키마

```json
{
  "name": "service-name",
  "version": "1.0.0",

  "sockets": {
    "grpc": "/var/run/omnihub/{service-name}-grpc.sock"
  },

  "tools": [
    {
      "name": "tool_name",
      "description": "도구 설명 (LLM이 사용 여부를 판단하는 텍스트)",
      "input_schema": {
        "param1": "string",
        "param2": "object"
      }
    }
  ],

  "events": [
    {
      "type": "event_type",
      "payload_schema": {
        "fields": [
          { "name": "field1", "type": "string" },
          { "name": "field2", "type": "enum", "values": ["a", "b"] }
        ]
      },
      "automation": { "trigger_source": "ext:service-name" },
      "notify": {
        "default": true,
        "severity": "normal",
        "audience": "household",
        "dedup_field": "field1",
        "template": "{field1} 상태 {field2}"
      }
    }
  ],

  "context_contributions": [
    {
      "section_title": "프롬프트에 노출될 시맨틱 섹션명 (예: 실내 공기질 정보)",
      "redis_cache_key": "실시간 상태 정보가 캐싱되는 Redis Key (예: omnihub:state:ext:indoor_air:current)",
      "format_template": "자연어 프롬프트 렌더링 템플릿 (예: 기온: {temp}°C, 미세먼지: {pm25}ug)",
      "events": ["omnihub:event:ext:{name}:{event_type}"]
    }
  ]
}
```

### 3.1 필드 설명

| 필드 | 필수 | 설명 |
|---|---|---|
| `name` | ✅ | 서비스 고유 식별자 |
| `version` | ✅ | 서비스 버전 |
| `sockets.grpc` | 조건부 | gRPC 서버를 노출하는 경우에만. 자기서술 target — **절대경로=UDS** (`/var/run/omnihub/{name}-grpc.sock`), **`host:port`=TCP** (개발환경 옵션). Agent는 광고된 값을 그대로 dial한다 |
| `tools[]` | 조건부 | Agent에 등록할 LangGraph Tool 목록. 없으면 빈 배열 |
| `tools[].dispatch` | 선택 | `"sync"`(기본) \| `"async"`. **async**=롱러닝 도구의 범용 디스패치 원시(특정 백엔드 비종속 — 도구 노출 서비스/확장 누구나) — CallTool이 결과 대신 즉시 `{job_id, status:"accepted"}` 반환, 결과는 비동기 통지 채널로 전달. Agent는 fire-and-notify로 처리하고 도구설명에 "완료 시 알림" 노출(D23-5 E4, `svc-ext-tools.md §10`). 드라이버 예: D13 job-proxy(운영 차기). 생략=동기 |
| `events[]` | 조건부 | **Agent 가 구독·소비할** 이벤트 **객체** 목록(Agent 가 manifest 의 events[] 전부를 구독). 각 항목의 채널 = `omnihub:event:ext:{name}:{type}`. 서비스가 발행하더라도 Agent 가 아닌 다른 소비자(예: Gateway) 전용 이벤트는 포함하지 않는다. 발행 이벤트 전체 카탈로그는 `ipc-contracts.md §8.1` 참조. 없으면 빈 배열 |
| `events[].type` | ✅ | 이벤트 타입 식별자(채널 suffix). 채널 = `omnihub:event:ext:{name}:{type}` |
| `events[].payload_schema.fields[]` | 선택 | 이벤트 페이로드 필드 권위 목록. 각 항목 `name`·`type`(`string`/`number`/`enum`)·`values`(enum 시). **자동화 Matcher·notify 템플릿이 참조하는 필드의 유일 권위** — 자동화 룰의 `attribute`는 반드시 이 목록의 `name`에서 온다(D15). 생략 시 이 이벤트는 트리거·알림 대상이 아닌 **순수 구독 토픽** |
| `events[].automation.trigger_source` | 선택 | 이 이벤트를 자동화 트리거 소스로 노출하는 식별자. 확장은 `ext:{name}`. D15 `trigger_events.source`와 매칭(`automation-engine.md §4`). 생략 시 자동화 트리거 비노출 |
| `events[].notify` | 선택 | 기본 거주자 알림 선언. `default`(enable 시 기본 notify 룰 시드 여부 — 시드는 `seed_key='{name}:{event_type}'` 멱등, `db-schema.md §3.1`) · `severity`(`normal \| critical`, 생략 시 `normal` — critical=전 채널 강제·보류 관통) · `audience`(**시맨틱** 대상, 사람·전송수단 식별 아님 — 지원값 **`household \| user:{user_id}`**, 역할 타깃팅은 후속 `extension-lifecycle.md §9`) · `dedup_field`(중복 알림 억제 키, 예 `plate` — payload_schema 필드명) · `dedup_window`(초, 생략 시 60) · `template`(payload 필드 렌더 문자열 — SafeFormatter `{field}` 치환·1,000자 가드). 생략 시 기본 알림 없음. **해석 2단**: audience→user_id 집합은 **Agent**(`profiles`), user_id→전송수단은 **Messenger**(`messenger_routing` 투영, D23-4 N1) — `automation-engine.md §4`·`integration-messengers.md §2.2` |
| `context_contributions` | 조건부 | **[동적 컨텍스트 기여 규격]** LLM 시스템 프롬프트(HomeContext)에 기여하는 명세. **배열(Array)**로 복수 섹션 지원. 기여 없으면 빈 배열 `[]` |
| `context_contributions[].section_title` | ✅ | LLM 프롬프트에 그려질 시맨틱 구분 섹션 명칭 |
| `context_contributions[].redis_cache_key` | 코어 ✅ / 확장 ✗ | 실시간 상태가 캐싱되는 Redis Key(자료형은 키별 디스크립터를 따름 — `redis-keys.md §10`). **코어 서비스**(matter 등)는 자기 키를 직접 명명(필수). **확장(D20)은 선언하지 않는다** — 키를 자유 명명하지 못하고 `slot`만 선언하면 **Supervisor가 manifest 기록 시 `omnihub:state:ext:{name}:{slot}`로 도출해 이 필드를 채운다**(코어 manifest와 동형, `extension-lifecycle.md §7.3`). 키 prefix(`{name}`)는 relay가 쓰기 시 토큰 신원에서 강제하고(격리, `§5`), Supervisor가 같은 `{name}`(자기가 할당·토큰 발급)으로 동일 키를 도출하므로 양측이 일치. 확장 slot은 **Hash(JSON_PER_FIELD)** 로 **relay가 `publish_state`로 기록**(전체 교체=원자적 `MULTI{DEL; HSET}`, `redis-keys.md §9`)하므로 Agent 소비 = `HGETALL` |
| `context_contributions[].slot` | 확장 ✅ / 코어 — | **확장 전용**: relay 상태 슬롯 식별자(`[a-z0-9_]`). `relay.publish_state(slot, state)` → relay가 `omnihub:state:ext:{name}:{slot}` **Hash**(JSON_PER_FIELD)에 whole-snapshot REPLACE(`MULTI{DEL; HSET}`)로 기록. manifest의 `redis_cache_key`는 **Supervisor가 기록 시 같은 slot에서 도출·기입**(위 행). 자료형/codec은 relay 고정 규약(manifest 비선언). 코어 서비스는 불요 |
| `context_contributions[].format_template` | ✅ | Agent 프롬프트 빌더가 JSON 속성을 자연어로 치환할 때 사용하는 문자열 포맷 템플릿 |
| `context_contributions[].events` | ✅ | **라우팅 맵**(구독 원천 아님 — 구독은 top-level `events[]`). 수신한 이벤트 채널이 이 목록에 속하면 해당 `redis_cache_key`를 읽어(자료형별 — `redis-keys.md §10`; 확장 slot=HGETALL) 캐시 갱신. 무파싱 |
| `context_contributions[].analyze_log` | 선택 | **[분석 로그 기여 규격]** Agent가 이 기여 항목의 상태 데이터를 DuckDB `extension_log` 테이블에 기록할 때 사용하는 메타데이터. 생략 시 해당 항목은 로깅되지 않는다 |
| `context_contributions[].analyze_log.event_type` | ✅ (analyze_log 내) | DuckDB `extension_log` 테이블에 기록되는 이벤트 타입 식별자 문자열 |
| `context_contributions[].analyze_log.fields[]` | ✅ (analyze_log 내) | 기록할 필드 목록. 각 항목은 `name`(캐시 JSON 키), `label`(한국어 표시명), `unit`(단위 문자열, 선택), `metrics`(집계 방식 목록: `"avg"`, `"trend"`, `"latest"` 중 하나 이상) 로 구성 |

> **구독·파싱 정책:**
> - **구독 원천 = top-level `events[]`만**. Agent는 manifest top-level `events[]`의 채널(`omnihub:event:ext:{name}:{type}`)만 SUBSCRIBE한다(`services/agent/main.py`). **`context_contributions[].events`는 별도 구독 원천이 아니라**, 이미 수신한 이벤트를 어느 `redis_cache_key`에 매핑할지 정하는 **라우팅 맵**이다.
> - **파싱 여부 = `payload_schema` 유무**(어느 배열에 있느냐가 아님):
>   - top-level `events[]` 항목에 **`payload_schema` 있음** → 자동화 Matcher·notify가 **파싱**한다(트리거/알림. 예: 입/출차 — 휘발성·discrete 도메인 사건).
>   - top-level `events[]` 항목에 **`payload_schema` 없음** → **구독만·무파싱**. 보통 `context_contributions[].events` 라우팅으로 해당 `redis_cache_key`만 읽어(확장 slot=HGETALL) 상태(context)를 갱신한다(예: kma `current_updated`/`forecast_updated`, `svc-kma.md §6`).

#### 확장 events[] 예시 (입차 관제 — 트리거 + 기본 알림)

```json
{
  "type": "vehicle_entered",
  "payload_schema": {
    "fields": [
      { "name": "dir",   "type": "enum", "values": ["in", "out"] },
      { "name": "plate", "type": "string" }
    ]
  },
  "automation": { "trigger_source": "ext:parking" },
  "notify": {
    "default": true,
    "severity": "normal",
    "audience": "household",
    "dedup_field": "plate",
    "template": "차량 {plate} {dir}"
  }
}
```

#### analyze_log 스키마 예시 (extensions/kma/main.py MANIFEST 참조)

```json
{
  "section_title": "현재 야외 기상 실황",
  "slot": "current",
  "format_template": "기온: {temp}°C ...",
  "events": ["omnihub:event:ext:kma:current_updated"],
  "analyze_log": {
    "event_type": "current_updated",
    "fields": [
      { "name": "temp",          "label": "기온",    "unit": "°C",  "metrics": ["avg", "trend"] },
      { "name": "humidityPct",   "label": "습도",    "unit": "%",   "metrics": ["avg"] },
      { "name": "pty_condition", "label": "강수형태",               "metrics": ["latest"] },
      { "name": "wind_mps",      "label": "풍속",    "unit": "m/s", "metrics": ["latest"] }
    ]
  }
}
```

### 3.2 gRPC 없는 서비스 (이벤트 발행 전용)

Scheduler처럼 gRPC 서버를 갖지 않고 Redis 이벤트만 발행하는 서비스는 `sockets` 블록을 생략한다.

```json
{
  "name": "scheduler",
  "version": "1.0.0",
  "tools": [],
  "events": [{ "type": "trigger_fired" }],
  "context_contributions": []
}
```

> **엣지·허브는 manifest 미등록 (확정):** `omnihub:sys:services`는 **Agent가 발견·소비하는 백엔드 서비스**(matter·scheduler·확장)만 등록한다. **Gateway(엣지)** 와 **Agent(허브)** 는 등록하지 않는다 — Gateway는 manifest의 *리더*(health 집계 `GET /api/health/services`)이자 외부 경계이고, Agent는 manifest *소비자* 본체이기 때문이다. 따라서 Gateway가 발행하는 `omnihub:event:home:profile_updated`는 manifest events[]가 아니라 Agent의 고정 구독 채널(`core_channels`)로 유지하는 것이 정본이다. (이는 "모든 서비스 동급" 원칙 — 확장/백엔드를 특별취급하지 않는다 — 과 충돌하지 않는다. 그 대상은 백엔드·확장이지 엣지·허브가 아니다.)

### 3.3 공통 확장 도구 gRPC 프로토콜 (Common Tool Protocol - 확정)
- 도구(`tools[]`)를 노출하여 gRPC 서버를 가동하는 모든 확장 서비스는 개별 `.proto` 인터페이스를 독립적으로 작성하지 않고 배제합니다.
- 오직 범용 인터페이스 규격인 **`packages/proto/ext-tools.proto`**에 선언된 `ExtToolsService` 서비스 및 `CallTool` RPC를 **자신의 gRPC 소켓(운영 기본 UDS, 개발환경 TCP 옵션)에 그대로 상속 구현하여 제공**해야 합니다. 확장 서비스가 bind한 실제 target을 `sockets.grpc`에 광고하며, Agent는 절대경로=UDS / `host:port`=TCP 규약으로 해석한다.
- **이점**: Agent는 확장 서비스의 종류와 관계없이 동일한 범용 `ExtToolsServiceClient` Stub 단 하나만을 인메모리에 생성하여 모든 동적 외부 도구 실행 및 파라미터 전달을 완수하므로, 에이전트 내부의 통신 Stub 복잡성이 극단적으로 단순화 및 격리됩니다.

---

## 4. 서비스별 Manifest 예시

### 4.1 KMA Service (기상청 실외 기상) — 확장(OmniHub 부트스트랩 시 설치), Supervisor 등록

Supervisor가 배포 시 sys:services에 기록하는 capability manifest. **`slot`만 선언**하면 **Supervisor가 기록 시 `redis_cache_key=omnihub:state:ext:kma:{slot}`를 도출해 채운다**(상태 Hash 자체는 relay가 `publish_state`로 기록). top-level `events[]`는 `payload_schema` 없음 → **구독만·무파싱**(상태 갱신 신호). 상세 `svc-kma.md §9`.

```jsonc
{
  "name": "kma",
  "version": "1.0.0",
  "tools": [],
  "events": [
    { "type": "current_updated" },
    { "type": "forecast_updated" }
  ],
  "context_contributions": [
    {
      "section_title": "현재 야외 기상 실황",
      "slot": "current",
      "format_template": "기온: {temp}°C (체감: {feelsLikeC}°C), 습도: {humidityPct}%, 강수량: {precipitationMm}mm, 풍속: {wind_mps}m/s, 강수형태: {pty_condition}",
      "events": ["omnihub:event:ext:kma:current_updated"]
    },
    {
      "section_title": "야외 기상 단기 예보",
      "slot": "forecast",
      "format_template": "1시간 후: {forecast_1h} {temp_1h}°C, 3시간 후: {forecast_3h} {temp_3h}°C, 6시간 후: {forecast_6h} {temp_6h}°C",
      "events": ["omnihub:event:ext:kma:forecast_updated"]
    }
  ]
}
```

### 4.2 Indoor-Air Service (실내 종합 공기질 모니터링 - 확장 시나리오 예시)
새로운 확장 서비스를 추가하더라도 아래의 Manifest 등록만으로 Agent 재컴파일 없이 즉각 LLM 프롬프트에 이식됩니다.

```json
{
  "name": "indoor-air",
  "version": "1.0.0",
  "tools": [
    {
      "name": "activate_air_purifier",
      "description": "실내 공기청정기를 특정 운전 모드로 가동합니다.",
      "input_schema": { "mode": "string" }
    }
  ],
  "events": ["omnihub:event:ext:indoor_air:quality_changed"],
  "context_contributions": [
    {
      "section_title": "실내 종합 공기질 상태 (Indoor Air Quality)",
      "redis_cache_key": "omnihub:state:ext:indoor_air:current",
      "format_template": "미세먼지(PM2.5): {pm25}ug/m3 (등급: {pm25_grade}), CO2 농도: {co2}ppm, 환기 필요 여부: {ventilation_required}",
      "events": ["omnihub:event:ext:indoor_air:quality_changed"]
    }
  ]
}
```

### External Tools Service

```json
{
  "name": "ext-tools",
  "version": "1.0.0",
  "sockets": {
    "grpc": "/var/run/omnihub/ext-tools-grpc.sock"
  },
  "tools": [
    {
      "name": "search_local_places",
      "description": "세대 주변 장소를 검색한다(고정 호스트, svc-ext-tools §9).",
      "input_schema": { "query": "string", "category": "string", "radius_m": "integer" }
    },
    {
      "name": "mcp_brave_search",
      "description": "Brave Search MCP 서버를 통해 웹 검색을 수행합니다.",
      "input_schema": { "query": "string" }
    }
  ],
  "events": [],
  "context_contributions": []
}
```

### Scheduler Service

```json
{
  "name": "scheduler",
  "version": "1.0.0",
  "tools": [],
  "events": [{ "type": "trigger_fired" }],
  "context_contributions": []
}
```

---

## 5. Agent의 Manifest 처리 로직

### 5.1 수신 시 처리

manifest 수신은 그 서비스 capability의 **전체 swap**이다(D23-5 E3) — scheduler `rules_updated`의 "전체 Clear 후 swap"(svc-scheduler §6.2)과 동일 철학. 추가-병합(additive)이 아니라 **그 서비스로 태깅된 기존 tools·구독·캐시를 먼저 비우고 manifest 기준으로 재구성**해 add/remove/change를 균일·멱등 처리한다(부분 갱신 시 stale 도구/구독/캐시 잔존 방지). delta 계산은 단일 세대 규모에 불요.

```python
async def handle_manifest(service_name: str):
    manifest_json = await redis.hget("omnihub:sys:services", service_name)
    manifest = json.loads(manifest_json)

    # [전체 swap] 그 서비스의 기존 capability를 먼저 비운다 (additive 아님, E3)
    unregister_ext_tools(service_name)                 # 그 서비스 도구 전체 해제
    await redis_subscriber.unsubscribe_service(service_name)  # 그 서비스 구독 전체 해제
    reset_cached_states(service_name)                  # context_contributions 캐시 키 초기화

    # [공통 확장 도구 프로토콜 적용]
    # sockets.grpc가 있는 모든 확장 서비스는 별도 커스텀 stub 없이 ext-tools.proto의 ExtToolsServiceClient Stub을 일괄 생성 바인딩합니다.
    if grpc_sock := manifest.get("sockets", {}).get("grpc"):
        create_grpc_client(manifest["name"], grpc_sock)  # ExtToolsServiceClient 적용

    # LangGraph Tool 재등록 (manifest 정본)
    for tool_def in manifest.get("tools", []):
        # 모든 동적 툴은 공통 CallTool(method=tool_name, args=...) RPC를 런타임 호출하도록 바인딩
        register_tool(tool_def, grpc_client=grpc_clients[manifest["name"]])

    # Redis 이벤트 재구독 + cached_states 키 재설정 (manifest 정본)
    for topic in manifest.get("events", []):
        await redis_subscriber.subscribe(topic)

### 5.2 Agent의 Agnostic Context Builder 프롬프트 조립 로직 (Fail-Safe & High Performance)
Agent는 매 LLM 요청 시 Redis UDS 아웃바운드 쿼리 병목을 전면 회피하기 위해, 100% 인메모리 2단계 캐시(`self.extensions`)와 크래시 방지용 `SafeFormatter` 및 1000자 Prompt Overflow 가드레일을 결합하여 완벽한 실시간 동적 조립을 수행합니다.

```python
import string

class SafeFormatter(string.Formatter):
    """포맷 템플릿에 정의된 키가 딕셔너리에 없을 경우 KeyError 대신 에러 대체 문자열을 출력하여 크래시 방지"""
    def get_value(self, key, args, kwargs):
        if isinstance(key, str):
            return kwargs.get(key, f"{{N/A: {key} 누락}}")
        return string.Formatter.get_value(self, key, args, kwargs)

safe_formatter = SafeFormatter()

def build_dynamic_extension_context(self) -> str:
    context_lines = []
    
    # 1. 메모리에 캐시된 모든 액티브 확장 서비스 루프
    # self.extensions[service_name] = {"manifest": {...}, "cached_states": {redis_cache_key: state_dict}}
    for name, ext_info in self.extensions.items():
        manifest = ext_info.get("manifest", {})
        contribs = manifest.get("context_contributions")
        if not contribs or not isinstance(contribs, list):
            continue
        cached_states = ext_info.get("cached_states", {})
        
        for contrib in contribs:
        # 2. Redis 쿼리 없이 인메모리에 실시간 정합된 최신 캐시 스냅샷 독취
            cache_key = contrib.get("redis_cache_key", "")
            state_dict = cached_states.get(cache_key, {})
        
        # 3. SafeFormatter를 활용해 런타임 KeyError 및 크래시 전면 예방
            template = contrib["format_template"]
            rendered_text = safe_formatter.format(template, **state_dict)
        
        # 4. 글자 수 1,000자 초과 방어 가드레일 (Prompt Overflow 공격 차단)
        if len(rendered_text) > 1000:
            rendered_text = rendered_text[:1000] + "\n... [글자 수 초과로 보안 차단 Truncated]"
            
        # 5. 시맨틱 구분선 조립
        context_lines.append(f"\n=== {contrib['section_title']} ===")
        context_lines.append(rendered_text)
        
    return "\n".join(context_lines)
```
```

### 5.2 서비스 다운/재시작 처리

teardown은 3효과로 나뉜다 — **manifest 제거**(durable), **`service:down` 발행**(graceful 즉시 통지), **health 만료**(`omnihub:sys:health:{name}` TTL = liveness 진실). 쓰기 경로는 **역할별**이다(확장은 Redis 미접근, D20):

**(A) 코어 서비스**(matter·scheduler — Redis 직접):
```
graceful 종료(SIGTERM/SIGINT)
  → 코어: HDEL omnihub:sys:services [name] + DEL omnihub:sys:health:[name]   (durable)
        + PUBLISH omnihub:event:sys:service_down [name]                  (live notify)
```

**(B) 확장**(Supervisor 관리): Supervisor가 stop/remove(및 reconcile로 크래시 감지) 시 **`HDEL omnihub:sys:services {name}` + `sys:health:{name}` DEL + `service:down` PUBLISH**. 확장 자신은 아무것도 안 한다(§7.3). 크래시(graceful 불발) 시 **health TTL이 진짜 backstop**.

**소비 측 (Agent)** — 두 경로:
```
service:down 수신 → unregister_ext_tools + extensions[name] 제거 + Fast-Path hot-compile   (graceful 즉시)
health:{name} 부재 → 동일 드롭                                                              (크래시 backstop, TTL bound)
재시작 → manifest 재등록 → Tool 재등록 (gRPC 채널은 호출 시점 생성이라 새 주소로 자동 복구)
```

- **크래시 일관성(graceful)**: manifest HDEL(영속)이 남아 startup self-heal(`HGETALL omnihub:sys:services`, **health 살아있는 엔트리만 활성화**)에서 자연 누락된다.
- **한계 — 하드 크래시**: SIGKILL/OOM으로 `service:down`을 못 내면, **`omnihub:sys:health:{name}` TTL 만료(15s)** 가 backstop이다(확장은 `relay.heartbeat`로 health 유지 — ipc-contracts §8.3). 단, 이 backstop이 작동하려면 **Agent가 확장을 health-gating**(health 부재 시 도구/컨텍스트 드롭)해야 하며, 이는 **구현 완료(D22 — `services/agent/main.py` health 폴링 맵에 확장 합류, manifest ⋈ `sys:health:{name}` JOIN 게이팅)** — 하드 크래시 시 health TTL 만료가 신호가 되어 도구 unregister + context 드롭으로 stale tool이 정리된다. (능동 manifest reap은 health-gating으로 정확성이 보장되므로 위생용 §9.)
- **한계 — 재기동 레이스**: 구 인스턴스가 완전히 종료되기 전 신 인스턴스가 manifest 를 재발행하는 **동시 재기동**에서는, 늦게 도착한 down 이 살아있는 서비스를 일시 해제할 수 있다(다음 manifest 재발행 시 복구). 순차 재시작(`dev.sh restart`, systemd 기본)에서는 발생하지 않는다.

---

## 6. 서비스 기동 순서 의존성

서비스 기동 순서에 의존하지 않는다. 단, 아래 선결 조건을 충족해야 한다.

```
omnihub-redis.service (제어망)
  └─ 모든 OmniHub 서비스의 Requires 의존성
```

Agent가 먼저 기동되어 `HGETALL omnihub:sys:services`로 기존 manifest를 복구하거나, 서비스가 먼저 기동되어 manifest를 등록하고 대기하는 양방향 모두 정상 동작한다.

---

## 7. 아키텍처 제약

- **소켓/주소 규칙:** 운영 기본은 UDS로 `/var/run/omnihub/{name}-grpc.sock` 형식을 따른다. 개발환경에서는 루프백 TCP(`host:port`)도 허용하며, 확장 서비스는 bind한 실제 target을 `sockets.grpc`에 광고한다 (절대경로=UDS / `host:port`=TCP).
- **이벤트 토픽 규칙:** `omnihub:event:ext:{name}:{event_type}` 형식을 따르며, `ipc-contracts.md`의 events.proto에 정의된 토픽만 사용한다.
- **단일 책임:** 서비스의 역할이 비대해지면 분리를 검토한다.
- **기동 및 Manifest 등록 엄격 시점 규칙**: 확장 서비스는 기동 시 gRPC 소켓 바인딩 및 Listening 상태가 **100% 완료된 직후**에 `HSET` 및 `PUBLISH`를 원자적으로 수행해야 합니다. (불완전 바인딩 상태에서의 Agent 연결 오류 차단)
- **Gateway 데이터 격리 1홉 규칙**: Gateway는 확장 서비스 데이터를 획득하기 위해 Agent를 우회하거나 의존할 수 없으며, 외부 REST API 및 WebSocket 브로드캐스트용 모든 데이터는 Redis UDS 공유 캐시로부터 **다이렉트 1홉(Direct HGETALL)**으로 획득하여 성능 격리와 장애 전파 차단을 달성해야 합니다.

