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

  "context_contributions": {
    "inline": "weather"
  },

  "logging": {
    "enabled": true,
    "retention_days": 30
  }
}
```

### 3.1 필드 설명

| 필드 | 필수 | 설명 |
|---|---|---|
| `name` | ✅ | 서비스 고유 식별자. 화이트리스트 검증 대상 (R16) |
| `version` | ✅ | 서비스 버전 |
| `sockets.grpc` | 조건부 | gRPC 서버를 노출하는 경우에만. `/var/run/omnihub/{name}-grpc.sock` |
| `tools[]` | 조건부 | Agent에 등록할 LangGraph Tool 목록. 없으면 빈 배열 |
| `events[]` | 조건부 | 발행하는 Redis 이벤트 토픽 목록. 없으면 빈 배열 |
| `context_contributions` | 조건부 | HomeContext `extensions` 필드에 기여하는 방식 |
| `logging.enabled` | ✅ | `extension_log` 기록 여부 |
| `logging.retention_days` | 조건부 | 로그 보존 일수 |

### 3.2 gRPC 없는 서비스 (이벤트 발행 전용)

Scheduler처럼 gRPC 서버를 갖지 않고 Redis 이벤트만 발행하는 서비스는 `sockets` 블록을 생략한다.

```json
{
  "name": "scheduler",
  "version": "1.0.0",
  "tools": [],
  "events": ["omnihub:event:scheduler:trigger_fired"],
  "context_contributions": {},
  "logging": { "enabled": false }
}
```

---

## 4. 서비스별 Manifest 예시

### Weather Service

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

Agent는 `omnihub:event:weather:current_updated`를 SUBSCRIBE하여 수신한 `WeatherCurrentEvent`를 `HomeContext.extensions["weather"]`에 반영한다.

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
  "context_contributions": {},
  "logging": { "enabled": false }
}
```

### Scheduler Service

```json
{
  "name": "scheduler",
  "version": "1.0.0",
  "tools": [],
  "events": ["omnihub:event:scheduler:trigger_fired"],
  "context_contributions": {},
  "logging": { "enabled": false }
}
```

---

## 5. Agent의 Manifest 처리 로직

### 5.1 수신 시 처리

```python
async def handle_manifest(service_name: str):
    manifest_json = await redis.hget("omnihub:services", service_name)
    manifest = json.loads(manifest_json)

    # 화이트리스트 검증 (R16)
    ALLOWED_SERVICES = {"gateway", "matter", "weather", "scheduler", "ext-tools"}
    if manifest["name"] not in ALLOWED_SERVICES:
        logger.warning("Unauthorized service manifest: %s", manifest["name"])
        return

    # gRPC Client 생성 (sockets.grpc가 있는 경우)
    if grpc_sock := manifest.get("sockets", {}).get("grpc"):
        create_grpc_client(manifest["name"], grpc_sock)

    # LangGraph Tool 동적 등록
    for tool_def in manifest.get("tools", []):
        register_tool(tool_def, grpc_client=grpc_clients[manifest["name"]])

    # Redis 이벤트 구독
    for topic in manifest.get("events", []):
        await redis_subscriber.subscribe(topic)
```

### 5.2 서비스 크래시 복구

```
서비스 크래시 감지 (gRPC UNAVAILABLE 또는 이벤트 타임아웃)
  → extensions[service_name] 제거
  → Tool 등록 해제
  → 서비스 재시작 → manifest 재등록
  → Agent: manifest 수신 → gRPC Client 재생성 + Tool 재등록
```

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

- **서비스명 화이트리스트 (R16):** manifest 등록 시 사전 인가된 서비스명만 허용한다.
- **소켓 경로 규칙:** gRPC 소켓은 반드시 `/var/run/omnihub/{name}-grpc.sock` 형식을 따른다.
- **이벤트 토픽 규칙:** `omnihub:event:{service}:{event_type}` 형식을 따르며, `ipc-contracts.md`의 events.proto에 정의된 토픽만 사용한다.
- **단일 책임:** 서비스의 역할이 비대해지면 분리를 검토한다.
