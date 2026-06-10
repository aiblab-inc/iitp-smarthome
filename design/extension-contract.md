# 서비스 Manifest & 확장 계약 명세

> 최종 업데이트: 2026-05-26  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [svc-agent.md](svc-agent.md)

---

## 1. 역할과 목적

확장 서비스(Weather, Scheduler, External Tools 등)가 Agent와 동적으로 연동되는 방식을 정의한다.

모든 확장 서비스는 **동급 참여자**다. Matter, Weather 등을 특별 취급하지 않고 동일한 Manifest 패턴으로 동작한다.

**목적:**
- 서비스 추가/제거 시 Agent 재시작 없이 Tool 동적 등록/해제
- 서비스 기동 순서에 독립적인 디스커버리 (Redis HGETALL Self-Healing)
- Agent가 알 수 없는 서비스를 자동으로 인식하고 연동

---

## 2. Manifest 등록 절차

서비스 기동 시 다음 순서로 실행한다.

```
서비스 기동
  ① Redis HSET omnihub:services [service_name] [manifest_json]
  ② Redis PUBLISH omnihub:event:service:manifest [service_name]
```

Agent는 `omnihub:event:service:manifest`를 SUBSCRIBE하여 manifest를 수신하면 즉시 gRPC Client 생성 및 Tool 동적 등록을 처리한다.

**Self-Healing:** Agent 기동 시 `HGETALL omnihub:services`로 전체 manifest를 동기식으로 획득하여 서비스 기동 순서와 무관하게 완전 복구한다.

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
    "omnihub:event:service-name:event_type"
  ],

  "context_contributions": [
    {
      "section_title": "프롬프트에 노출될 시맨틱 섹션명 (예: 실내 공기질 정보)",
      "redis_cache_key": "실시간 상태 정보가 캐싱되는 Redis Key (예: omnihub:air:state)",
      "format_template": "자연어 프롬프트 렌더링 템플릿 (예: 기온: {temp}°C, 미세먼지: {pm25}ug)",
      "events": ["omnihub:event:service-name:event_type"]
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
| `events[]` | 조건부 | **Agent 가 구독·소비할** Redis 이벤트 토픽 목록(Agent 가 manifest 의 events[] 전부를 구독). 서비스가 발행하더라도 Agent 가 아닌 다른 소비자(예: Gateway) 전용 이벤트는 포함하지 않는다. 발행 이벤트 전체 카탈로그는 `ipc-contracts.md §8.1` 참조. 없으면 빈 배열 |
| `context_contributions` | 조건부 | **[동적 컨텍스트 기여 규격]** LLM 시스템 프롬프트(HomeContext)에 기여하는 명세. **배열(Array)**로 복수 섹션 지원. 기여 없으면 빈 배열 `[]` |
| `context_contributions[].section_title` | ✅ | LLM 프롬프트에 그려질 시맨틱 구분 섹션 명칭 |
| `context_contributions[].redis_cache_key` | ✅ | 실시간 상태 JSON 데이터가 캐싱되어 있는 Redis String Key |
| `context_contributions[].format_template` | ✅ | Agent 프롬프트 빌더가 JSON 속성을 자연어로 치환할 때 사용하는 문자열 포맷 템플릿 |
| `context_contributions[].events` | ✅ | 이 항목의 캐시를 갱신하는 Redis 이벤트 채널 목록. Agent는 이 목록으로 어느 `redis_cache_key`를 갱신할지 결정한다 |
| `context_contributions[].analyze_log` | 선택 | **[분석 로그 기여 규격]** Agent가 이 기여 항목의 상태 데이터를 DuckDB `extension_log` 테이블에 기록할 때 사용하는 메타데이터. 생략 시 해당 항목은 로깅되지 않는다 |
| `context_contributions[].analyze_log.event_type` | ✅ (analyze_log 내) | DuckDB `extension_log` 테이블에 기록되는 이벤트 타입 식별자 문자열 |
| `context_contributions[].analyze_log.fields[]` | ✅ (analyze_log 내) | 기록할 필드 목록. 각 항목은 `name`(캐시 JSON 키), `label`(한국어 표시명), `unit`(단위 문자열, 선택), `metrics`(집계 방식 목록: `"avg"`, `"trend"`, `"latest"` 중 하나 이상) 로 구성 |

#### analyze_log 스키마 예시 (extensions/kma/main.py MANIFEST 참조)

```json
{
  "section_title": "현재 야외 기상 실황",
  "redis_cache_key": "omnihub:kma:current",
  "format_template": "기온: {temp}°C ...",
  "events": ["omnihub:event:kma:current_updated"],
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
  "events": ["omnihub:event:scheduler:trigger_fired"],
  "context_contributions": []
}
```

> **엣지·허브는 manifest 미등록 (확정):** `omnihub:services`는 **Agent가 발견·소비하는 백엔드 서비스**(matter·scheduler·확장)만 등록한다. **Gateway(엣지)** 와 **Agent(허브)** 는 등록하지 않는다 — Gateway는 manifest의 *리더*(health 집계 `GET /api/health/services`)이자 외부 경계이고, Agent는 manifest *소비자* 본체이기 때문이다. 따라서 Gateway가 발행하는 `omnihub:event:gateway:profile_updated`는 manifest events[]가 아니라 Agent의 고정 구독 채널(`core_channels`)로 유지하는 것이 정본이다. (이는 "모든 서비스 동급" 원칙 — 확장/백엔드를 특별취급하지 않는다 — 과 충돌하지 않는다. 그 대상은 백엔드·확장이지 엣지·허브가 아니다.)

### 3.3 공통 확장 도구 gRPC 프로토콜 (Common Tool Protocol - 확정)
- 도구(`tools[]`)를 노출하여 gRPC 서버를 가동하는 모든 확장 서비스는 개별 `.proto` 인터페이스를 독립적으로 작성하지 않고 배제합니다.
- 오직 범용 인터페이스 규격인 **`packages/proto/ext-tools.proto`**에 선언된 `ExtToolsService` 서비스 및 `CallTool` RPC를 **자신의 gRPC 소켓(운영 기본 UDS, 개발환경 TCP 옵션)에 그대로 상속 구현하여 제공**해야 합니다. 확장 서비스가 bind한 실제 target을 `sockets.grpc`에 광고하며, Agent는 절대경로=UDS / `host:port`=TCP 규약으로 해석한다.
- **이점**: Agent는 확장 서비스의 종류와 관계없이 동일한 범용 `ExtToolsServiceClient` Stub 단 하나만을 인메모리에 생성하여 모든 동적 외부 도구 실행 및 파라미터 전달을 완수하므로, 에이전트 내부의 통신 Stub 복잡성이 극단적으로 단순화 및 격리됩니다.

---

## 4. 서비스별 Manifest 예시

### 4.1 KMA Service (기상청 실외 기상)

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
  "events": ["omnihub:event:indoor_air:quality_changed"],
  "context_contributions": [
    {
      "section_title": "실내 종합 공기질 상태 (Indoor Air Quality)",
      "redis_cache_key": "omnihub:air_quality:state",
      "format_template": "미세먼지(PM2.5): {pm25}ug/m3 (등급: {pm25_grade}), CO2 농도: {co2}ppm, 환기 필요 여부: {ventilation_required}",
      "events": ["omnihub:event:indoor_air:quality_changed"]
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
      "name": "call_webhook",
      "description": "지정된 URL로 HTTP POST 요청을 보냅니다.",
      "input_schema": { "url": "string", "payload": "object" }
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
  "events": ["omnihub:event:scheduler:trigger_fired"],
  "context_contributions": []
}
```

---

## 5. Agent의 Manifest 처리 로직

### 5.1 수신 시 처리

```python
async def handle_manifest(service_name: str):
    manifest_json = await redis.hget("omnihub:services", service_name)
    manifest = json.loads(manifest_json)

    # [공통 확장 도구 프로토콜 적용]
    # sockets.grpc가 있는 모든 확장 서비스는 별도 커스텀 stub 없이 ext-tools.proto의 ExtToolsServiceClient Stub을 일괄 생성 바인딩합니다.
    if grpc_sock := manifest.get("sockets", {}).get("grpc"):
        create_grpc_client(manifest["name"], grpc_sock)  # ExtToolsServiceClient 적용

    # LangGraph Tool 동적 등록
    for tool_def in manifest.get("tools", []):
        # 모든 동적 툴은 공통 CallTool(method=tool_name, args=...) RPC를 런타임 호출하도록 바인딩
        register_tool(tool_def, grpc_client=grpc_clients[manifest["name"]])

    # Redis 이벤트 구독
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

확장 서비스는 graceful 종료(SIGTERM/SIGINT) 시 **자신의 manifest 엔트리를 HDEL 하고 `omnihub:event:service:down`(payload=서비스명)을 발행해야 한다** (필수 규약, 참조 구현: `extensions/kma`).

```
graceful 종료(SIGTERM/SIGINT)
  → 확장: HDEL omnihub:services [service_name]            (durable)
        + PUBLISH omnihub:event:service:down [service_name] (live notify)
  → Agent: down 수신 → unregister_ext_tools(도구 해제)
                     + extensions[service_name] 제거(HomeContext 컨텍스트 정리)
                     + Fast-Path hot-compile

재시작
  → 확장: manifest 재등록(HSET + PUBLISH service:manifest)
  → Agent: manifest 수신 → Tool 재등록 (gRPC 채널은 호출 시점 생성이라 새 주소로 자동 복구)
```

- **크래시 일관성**: `HDEL`(영속) + `PUBLISH`(통지)를 함께 수행한다. Agent 가 다운 중이어도 HDEL 이 남아 startup self-heal(`HGETALL omnihub:services`)에서 자연히 누락 처리된다.
- **한계 — 하드 크래시**: SIGKILL/OOM 등으로 down 이벤트를 발행하지 못하면 자동 감지되지 않으며 stale manifest/tool 이 잔존한다. 능동 헬스체크/하트비트(TTL)는 **미구현(후속 과제)**.
- **한계 — 재기동 레이스**: 구 인스턴스가 완전히 종료되기 전 신 인스턴스가 manifest 를 재발행하는 **동시 재기동**에서는, 늦게 도착한 down 이 살아있는 서비스를 일시 해제할 수 있다(다음 manifest 재발행 시 복구). 순차 재시작(`dev.sh restart`, systemd 기본)에서는 발생하지 않는다.

---

## 6. 서비스 기동 순서 의존성

서비스 기동 순서에 의존하지 않는다. 단, 아래 선결 조건을 충족해야 한다.

```
omnihub-redis.service (제어망)
  └─ 모든 OmniHub 서비스의 Requires 의존성
```

Agent가 먼저 기동되어 `HGETALL omnihub:services`로 기존 manifest를 복구하거나, 서비스가 먼저 기동되어 manifest를 등록하고 대기하는 양방향 모두 정상 동작한다.

---

## 7. 아키텍처 제약

- **소켓/주소 규칙:** 운영 기본은 UDS로 `/var/run/omnihub/{name}-grpc.sock` 형식을 따른다. 개발환경에서는 루프백 TCP(`host:port`)도 허용하며, 확장 서비스는 bind한 실제 target을 `sockets.grpc`에 광고한다 (절대경로=UDS / `host:port`=TCP).
- **이벤트 토픽 규칙:** `omnihub:event:{service}:{event_type}` 형식을 따르며, `ipc-contracts.md`의 events.proto에 정의된 토픽만 사용한다.
- **단일 책임:** 서비스의 역할이 비대해지면 분리를 검토한다.
- **기동 및 Manifest 등록 엄격 시점 규칙**: 확장 서비스는 기동 시 gRPC 소켓 바인딩 및 Listening 상태가 **100% 완료된 직후**에 `HSET` 및 `PUBLISH`를 원자적으로 수행해야 합니다. (불완전 바인딩 상태에서의 Agent 연결 오류 차단)
- **Gateway 데이터 격리 1홉 규칙**: Gateway는 확장 서비스 데이터를 획득하기 위해 Agent를 우회하거나 의존할 수 없으며, 외부 REST API 및 WebSocket 브로드캐스트용 모든 데이터는 Redis UDS 공유 캐시로부터 **다이렉트 1홉(Direct HGETALL)**으로 획득하여 성능 격리와 장애 전파 차단을 달성해야 합니다.

