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
import string

class SafeFormatter(string.Formatter):
    """포맷 템플릿에 정의된 키가 딕셔너리에 없을 경우 KeyError 대신 에러 대체 문자열을 출력하여 크래시 방지"""
    def get_value(self, key, args, kwargs):
        if isinstance(key, str):
            return kwargs.get(key, f"{{N/A: {key} 누락}}")
        return string.Formatter.get_value(self, key, args, kwargs)

safe_formatter = SafeFormatter()

class HomeContext:
    def __init__(self, redis_client):
        self.redis = redis_client
        self.spaces: list[dict] = []
        # key: (node_id, ep) tuple → value: {label, space_id, online, clusters}
        self.devices: dict[tuple, dict] = {}
        self.unassigned_devices: list[dict] = []
        # key: user_id string → value: {birthdate, dependency_level, preferred_temp_min, ...} (aib-auth 동적 프로필 미러)
        self.member_profiles: dict[str, dict] = {}
        # key: service_name string → value: {"manifest": {...}, "cached_state": {...}}
        self.extensions: dict[str, dict] = {}

    def build_dynamic_extension_context(self) -> str:
        """등록된 확장 서비스의 기여 설정을 읽어 100% 인메모리로 기상/환경 맥락을 안전하게 동적 조립"""
        context_lines = []
        for name, ext_info in self.extensions.items():
            manifest = ext_info.get("manifest", {})
            contrib = manifest.get("context_contributions")
            if not contrib:
                continue
                
            state_dict = ext_info.get("cached_state", {})
            template = contrib["format_template"]
            rendered_text = safe_formatter.format(template, **state_dict)
            
            # 1,000자 초과 방어 가드레일 (Prompt Overflow 차단)
            if len(rendered_text) > 1000:
                rendered_text = rendered_text[:1000] + "\n... [글자 수 초과로 보안 차단 Truncated]"
                
            context_lines.append(f"\n=== {contrib['section_title']} ===")
            context_lines.append(rendered_text)
            
        return "\n".join(context_lines)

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
  → HomeProfileResponse 역직렬화 및 Redis Hash `omnihub:profiles` 동기 재스캔(self_heal)
  → HomeContext.spaces, devices, member_profiles 갱신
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

### 3. 범용 확장 서비스 데이터 동기화 (Agnostic Extension Sync - 확정)

모든 확장 서비스(Weather, Indoor-Air 등)는 `extension-contract`에 따른 동급 참여자로서, Agent 코드의 개별 변경 없이 아래의 범용 비동기 파이프라인을 타며 실시간 동기화됩니다.

```
Redis SUBSCRIBE omnihub:event:service:manifest
  → 신규 서비스 기동 감지 및 handle_manifest() 처리
  → manifest 상의 events[] 채널 목록을 동적으로 SUBSCRIBE 등록

실시간 확장 상태 이벤트 수신 시:
  Redis SUBSCRIBE omnihub:event:{service_name}:{event_type}
  → 특정 이벤트 수신 시 즉시 manifest에 선언된 `redis_cache_key`를 타겟팅
  → Redis GET/HGETALL [redis_cache_key] 실행 (최신 캐시 로딩)
  → 읽어온 JSON 상태 데이터를 HomeContext.extensions[service_name]["cached_state"]에 GIL 원자적으로 적재 갱신
  → 크래시/연결 끊김 감지 시 extensions[service_name] 목록 자동 격리 및 복구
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
- `tool_call_count` 카운터: 누적 **2회 이상** 시 추론 강제 종료 후 사용자에게 에러 메시지 반환 (Fail-Fast 정책으로 토큰 비용을 최소화하고 사용자 지연을 단축)

```python
class ChatState(TypedDict):
    messages: Annotated[list, add_messages]
    tool_call_count: int   # 2 이상이면 강제 종료

class AutomationState(TypedDict):
    rule_id: str
    trigger: dict
    home: dict             # HomeContext 스냅샷
    tool_call_count: int
```

### LangGraph 조건부 라우팅 및 폭주 차단 상세 설계 (Fail-Safe)
LLM이 잘못된 인자로 도구를 호출해 오류를 겪을 때, 최초 1회의 보완 추론(Self-Correction) 기회만 부여하고 연속 실패 시 즉각 강제 종료 노드로 우회합니다.

*   **조건부 라우터 함수 (`should_continue`)**:
    ```python
    def should_continue(state: ChatState):
        messages = state["messages"]
        last_message = messages[-1]
        
        # LLM의 Tool Call 의사가 없는 경우 정상 종료
        if not last_message.tool_calls:
            return "__end__"
            
        # Tool Call 시도 횟수가 누적 2회 이상에 도달한 경우 폭주 차단 노드로 강제 전환
        if state.get("tool_call_count", 0) >= 2:
            return "handle_limit_exceeded"
            
        # 정상 제어 범위 내인 경우 Tool Node 실행으로 분기
        return "tools"
    ```

*   **카운팅 및 에러 핸들러 노드**:
    - `tools` 노드 진입 전 또는 실행 직후 `tool_call_count` 상태 변수를 1씩 누적 증가시킵니다.
    - `handle_limit_exceeded` 노드에서는 추가적인 LLM 추론을 중단하고 즉시 정중한 사용자 실패 안내문("죄송합니다. 현재 스마트홈 기기 제어 도구와의 연동 재시도 횟수가 초과되어 제어 요청을 완수할 수 없습니다.")을 생성하여 대화를 즉각 종결(`__end__`)합니다.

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

매 요청 시 HomeContext 전체를 **시맨틱 필터링 및 자연어 역매핑 번역**을 적용하여 시스템 프롬프트에 직렬화해 삽입합니다. LLM은 무겁고 복잡한 Tool 왕복 없이도 즉시 집안 상황을 가독성 높은 자연어로 정확하게 파악합니다.

### 1. 시맨틱 필터링 (Prompt Token Saver)
- **화이트리스트 클러스터만 노출**: 사용자가 음성/채팅으로 실제 제어해야 하는 클러스터(`cl: 6 (OnOff)`, `cl: 8 (LevelControl)`, `cl: 257 (DoorLock)` 등)와 환경 맥락 판단에 필요한 센싱 클러스터(`cl: 1026 (Temp)`, `cl: 1029 (Humid)`, `cl: 1024 (Occupancy)` 등)만 선별하여 시스템 프롬프트에 동적 노출합니다.
- **관리성 클러스터 원천 차단**: 배터리 상태(`cl: 91 - PowerSource`)나 기본 기기 메타데이터(`cl: 40 - BasicInformation`, `cl: 62 - OperationalCredentials` 등)는 토큰 낭비와 환각 방지를 위해 프롬프트 생성 시 전면 필터링하여 감춥니다. (단, 배터리가 10% 이하 등 긴급 방전 위기 시에만 자동화 룰 엔진을 통해 예외적으로 경고 주입)

### 2. 자연어 치환 역매핑 (Semantic Translation)
- 원시 숫자 클러스터 ID(예: cl=6, cl=8)를 사람이 읽기 쉬운 명칭과 제어 가능 액션 세트로 완전 치환 번역하여 LLM에게 제공합니다.

### 3. 시스템 프롬프트 직렬화 템플릿 예시

```
=== 현재 날씨 (extensions.weather) ===
구름많음, 18.5°C, 바람 3.2m/s
예보: 15:00 구름많음 19.0°C / 18:00 흐림 17.5°C

=== 장치 현황 (devices) ===
• 거실등 [거실] (온라인)
  - 지원 기능: OnOff (전원 스위치 제어 - turn_on/turn_off), LevelControl (밝기 디밍 제어 - set_level: 0~254)
  - 현재 상태: 전원 켜짐 (onOff: true), 밝기 수준 128 (currentLevel: 128)
  - 기기 식별자: node=node-0001 ep=1

• 안방 온습도 센서 [안방] (온라인)
  - 지원 기능: TemperatureMeasurement (실내 온도 감지), RelativeHumidityMeasurement (실내 습도 감지)
  - 현재 상태: 온도 22.5°C (measuredValue: 2250), 습도 45% (measuredValue: 4500)
  - [필터링 안내]: 배터리 정보(PowerSource)는 토큰 절약을 위해 상시 필터링 제외됨
  - 기기 식별자: node=node-0002 ep=1

• 안방 도어락 [안방] (오프라인 - 작동 불가 상태)
  - 지원 기능: DoorLock (문 열림/잠금 제어 - lock/unlock)
  - 현재 상태: 오프라인 (기기 전원 단절 또는 통신 불가)
  - [주의]: 이 기기는 오프라인 상태이므로 제어 도구(control_device)를 실행할 수 없습니다.
  - 기기 식별자: node=node-0003 ep=1

=== 미할당 장치 (unassigned_devices) ===
• (참고: assign_device Tool을 사용하여 발견된 신규 매터 기기를 적절한 방과 이름으로 할당해야 합니다.)
```

**토큰 절약 필터링:** Root Node(endpoint 0) — 제어/센서 클러스터가 전혀 없는 기기 — 는 시스템 프롬프트 주입 대상에서 영구 필터링하여 비용을 최소화합니다.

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
