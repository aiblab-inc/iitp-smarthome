# Agent 서비스 설계

> 최종 업데이트: 2026-05-26  
> 기술 스택: Python · LangGraph · gRPC Server/Client · Redis Client · SQLite · DuckDB  
> 관련 문서: [db-schema.md](db-schema.md), [ipc-contracts.md](ipc-contracts.md), [extension-contract.md](extension-contract.md)

---

## 역할

LLM 추론 엔진이자 홈 자동화 판단 주체다.

| 기능 | 설명 |
|---|---|
| gRPC Server | `AgentService` — Gateway/Scheduler의 요청 수신 |
| gRPC Client | Matter/ExtTools 호출 (Tool 실행) |
| Redis Subscriber | 기기 이벤트·프로필 갱신·확장 서비스 이벤트 수신 |
| Redis Publisher | 알림 이벤트·규칙 갱신 이벤트 발행 |
| HomeContext 관리 | 2단계 캐시 유지 + self-heal |
| AutomationEngine | 규칙 기반 자동화 판단 (60초 cooldown, 200ms debounce) |
| DuckDB 기록 | 기기 상태 로그, 확장 서비스 로그 |

---

## HomeContext — 2단계 인메모리 캐시

Agent가 매 LLM 요청 시 시스템 프롬프트에 주입하는 집의 상태 스냅샷이다.

```python
class HomeContext:
    def __init__(self, redis_client):
        self.redis = redis_client
        self.spaces: list[dict] = []
        # key: (node_id, ep) tuple → value: {label, space_id, online, clusters}
        self.devices: dict[tuple, dict] = {}
        self.unassigned_devices: list[dict] = []
        self.extensions: dict[str, Any] = {}

    async def self_heal(self):
        """기동 시 또는 유실 발생 시 Redis 캐시 전체를 조회하여 원자적으로 강제 일치"""
        spaces_raw = await self.redis.hgetall("omnihub:spaces")
        device_regs_raw = await self.redis.hgetall("omnihub:device_regs")
        unassigned_raw = await self.redis.hgetall("omnihub:unassigned_devices")
        # device state는 패턴 스캔으로 획득 후 devices 2단계 원자적 적재
        # unassigned_raw → self.unassigned_devices 원자적 교체
```

**이점:** Redis 메모리 정합성을 기준으로 원자적 자가 치유가 가능하다. Agent 재시작 후 1초 이내 최신 상태 복구 (R08).

**GIL 원자성 (R03):** Redis Pub/Sub 이벤트 수신 시 메모리 캐시 갱신 경로에 `await`를 두지 않아 GIL 수준에서 원자적 갱신을 보장한다.

---

## HomeContext 갱신 흐름

### 1. Home Profile 동기화 (기동 시)

```
Agent 기동
  → Option A: GatewayService.GetHomeProfile gRPC 동기 호출
  → Option B: HGETALL omnihub:spaces + omnihub:device_regs (Redis self-heal)
  → spaces, devices 2단계 원자적 적재

이후 실시간 갱신:
  Redis SUBSCRIBE omnihub:event:gateway:profile_updated
  → HomeProfileResponse 역직렬화 → HomeContext.spaces, devices 갱신
  → device_registrations_cache DuckDB upsert (sensor_view JOIN 정합)
```

### 2. 기기 상태 동기화

```
Redis SUBSCRIBE omnihub:event:matter:attribute_changed
  → AttributeChangedEvent { node_id, ep, cl, attribute, value }
  → HomeContext.devices[(node_id, ep)].clusters[cl][attribute] 갱신 (GIL 원자적)
  → device_state_log DuckDB 적재 (ts, node_id, endpoint_id, cluster_id, attribute, value)
  → AutomationEngine.evaluate() 트리거 (200ms debounce 적용)

Redis SUBSCRIBE omnihub:event:matter:catalog
  → CatalogEvent → HomeContext.unassigned_devices 추가

Redis SUBSCRIBE omnihub:event:matter:node_removed
  → NodeRemovedEvent → HomeContext.devices 또는 unassigned_devices에서 제거
```

### 3. 확장 서비스 데이터 동기화

```
Redis SUBSCRIBE omnihub:event:weather:current_updated
  → WeatherCurrentEvent → HomeContext.extensions["weather"] 갱신

Redis SUBSCRIBE omnihub:event:service:manifest
  → 서비스명 수신 → handle_manifest() 처리
  → 크래시/재시작 시 extensions[service_name] 제거 후 복구
```

### 4. DuckDB device_registrations_cache 미러링

```
Agent 기동 시:
  HGETALL omnihub:device_regs → 파싱
  → DuckDB device_registrations_cache REPLACE ALL
  → ep(Gateway) → endpoint_id(캐시) rename 적용

profile_updated 수신 시:
  device_registrations_cache upsert
```

---

## LangGraph 그래프 설계

### 그래프 분리 규칙

| 그래프 | 진입점 | Checkpointer | 스트리밍 | temperature |
|---|---|---|---|---|
| `chat_graph` | AgentService.Chat (gRPC Streaming) | `SqliteSaver` (세션 유지) | gRPC Server Stream (`yield`) | 0.1 |
| `automation_graph` | AutomationEngine 내부 | 없음 (Stateless) | 없음 (단발성) | 0.0 |

### Tool Call 에러 피드백 및 무한 루프 차단 (R12, D4)

- `ToolNode(handle_tool_error=True)`: Tool 예외를 LLM이 `ToolMessage`로 수신하여 보완 추론 유도
- `tool_call_count` 카운터: 누적 3회 이상 시 추론 강제 종료 후 사용자에게 에러 메시지 반환

```python
class ChatState(TypedDict):
    messages: Annotated[list, add_messages]
    tool_call_count: int   # 3 이상이면 강제 종료

class AutomationState(TypedDict):
    rule_id: str
    trigger: dict
    home: dict             # HomeContext 스냅샷
    tool_call_count: int
```

---

## Tool 설계

### `control_device` 단일 추상화 (D5)

LLM에게는 단일 추상화된 `control_device(node_id, ep, action, value)` 도구 하나만 제공한다.

```
LLM: control_device(node_id="node-0001", ep=1, action="turn_off")
                          │
                          ▼ [Agent 내부 라우터]
          HomeContext (Redis 캐시) 조회 + 지원 메타데이터 검증 (min/max/enum)
                          │
           ├─ 검증 실패 → Reject (gRPC 호출 없이 ToolMessage로 에러 반환)
           └─ 검증 성공 → MatterService.InvokeCommand gRPC 호출
```

### `query_sensor_history` Tool

DuckDB `sensor_view`를 쿼리하여 공간별 센서 이력을 반환한다.

```python
def query_sensor_history(space_id: str, metric: str, hours: int = 24) -> list[dict]:
    # SELECT * FROM sensor_view WHERE space_id=? AND metric=? AND ts > now - interval
```

### 확장 서비스 Tool (동적 등록)

Extension manifest의 `tools[]`를 읽어 LangGraph Tool로 동적 등록한다.

```python
def make_tool(tool_def: dict, service_name: str) -> BaseTool:
    def _run(**kwargs):
        return grpc_clients[service_name].CallTool(
            method=tool_def["name"], args=kwargs
        )
    return StructuredTool.from_function(_run, name=tool_def["name"],
                                        description=tool_def["description"])
```

---

## AutomationEngine

### 트리거 분류

| 트리거 | 처리 위치 | 이유 |
|---|---|---|
| `attribute_changed`, `weather` (반응형) | Agent 내부 AutomationEngine | 이미 수신 중인 Redis 이벤트를 직접 활용 |
| `cron`, `datetime` (시간 기반) | Scheduler Service (외부) | 타이머 루프와 rrule 계산을 Agent 루프 밖으로 격리 |

### Cooldown & Debounce

- **60초 고정 Cooldown (R06):** 동일 규칙의 재발화를 60초 동안 차단. 센서 이벤트 및 scheduler 타이머 발화 전체에 통합 적용. 인메모리 딕셔너리로 검사 주기 통제.
- **200ms Debounce (R20):** Redis SUBSCRIBE 입구 레벨에서 동일 기기/속성에 대해 200ms 최소 간격 필터 적용. Matter 속성 폭주 시 AutomationEngine CPU 병목 방지.

```python
class AutomationEngine:
    _cooldown_map: dict[str, float] = {}  # rule_id → last_fired_ts

    async def evaluate(self, event: AttributeChangedEvent):
        rules = await self._match_rules(event)
        for rule in rules:
            if self._is_cooldown(rule.id):
                continue
            self._update_cooldown(rule.id)
            asyncio.create_task(self._run_automation(rule))

    def _is_cooldown(self, rule_id: str) -> bool:
        last = self._cooldown_map.get(rule_id, 0)
        return (time.time() - last) < 60
```

### automation_graph 실행

```python
AutomationState = {
    "rule_id": rule.id,
    "trigger": {"type": "attribute_changed", "event": event},
    "home": home_context.snapshot(),
    "tool_call_count": 0
}
# automation_graph.invoke(state, config={"temperature": 0.0})
```

`automation_graph`는 stateless이며 `SqliteSaver` checkpointer를 사용하지 않는다. 매 발화 시 독립적으로 실행된다.

---

## Startup Cleanup — 데이터 보존 정책

Agent 기동 시 self_heal 직후 다음 세 가지 정리를 수행한다.

```python
async def startup_cleanup(agent_db, duck_db):
    now = datetime.utcnow()

    # 1. sessions: 30일 미활동 세션 제거 (LangGraph 체크포인트 포함)
    agent_db.execute(
        "DELETE FROM sessions WHERE updated_at < ?",
        [(now - timedelta(days=30)).isoformat()]
    )

    # 2. device_state_log: 90일 초과 레코드 제거
    duck_db.execute(
        "DELETE FROM device_state_log WHERE ts < now() - INTERVAL '90 days'"
    )

    # 3. extension_log: 서비스별 retention_days 적용
    for service_name, manifest in current_manifests.items():
        days = manifest.get("logging", {}).get("retention_days", 30)
        duck_db.execute(
            "DELETE FROM extension_log WHERE service = ? AND ts < now() - INTERVAL ? DAY",
            [service_name, days]
        )
```

**실행 시점:** `self_heal()` 완료 직후, gRPC 서버 바인딩 전.
**실패 처리:** 정리 실패 시 경고 로그 후 기동 계속 (서비스 시작 차단 금지).

---

## gRPC Server — AgentService

소켓 경로: `/var/run/omnihub/agent-grpc.sock`

| RPC | 설명 |
|---|---|
| `Chat` | 채팅 요청 수신 + `chat_graph` 실행 + Server Streaming 토큰 릴레이 |
| `GetScheduledRules` | Scheduler 기동 시 cron/datetime 규칙 반환 |

**Chat 타임아웃:** 60초 (Server Streaming 전체 deadline. D8).

---

## LLM 시스템 프롬프트 구성 전략

매 요청 시 HomeContext 전체를 시스템 프롬프트에 직렬화하여 삽입한다. LLM은 Tool 왕복 없이 즉시 집안 상황을 파악한다.

```
=== 현재 날씨 (extensions.weather) ===
구름많음, 18.5°C, 바람 3.2m/s
예보: 15:00 구름많음 19.0°C / 18:00 흐림 17.5°C

=== 장치 현황 (devices) ===
• 거실등 [거실] (온라인)
  상태: cl=6 {onOff: true}, cl=8 {currentLevel: 128}
  명령: cl=6 [on, off, toggle], cl=8 [moveToLevel]
  ID: node=node-0001 ep=1

=== 미할당 장치 (unassigned_devices) ===
• (참고: assign_device Tool로 방과 이름을 지정해야 합니다.)
```

**토큰 절약 필터링:** Root Node(endpoint 0) — 제어/센서 클러스터가 없는 기기 — 는 프롬프트에서 영구 제외한다.

---

## LLM 인프라 (D10)

- **백엔드:** Ollama / vLLM / SGLang RadixAttention 중 구성 선택
- **격리 경계:** 외부 LLM 엔진(HTTP/TCP)과의 통신은 `AgentService` 내부에서만 로컬 루프백(`127.0.0.1`)으로 제한. 타 서비스는 `agent-grpc.sock`을 통해서만 접근.

---

## systemd 구성 (D12 기준)

```ini
[Unit]
Description=OmniHub Agent Service
After=network.target omnihub-redis.service
Requires=omnihub-redis.service

[Service]
Type=simple
User=omnihub
Group=omnihub
RuntimeDirectory=omnihub
RuntimeDirectoryPreserve=yes
WorkingDirectory=/opt/omnihub/services/agent
ExecStart=uv run python -m agent
Restart=on-failure
RestartSec=5
```
