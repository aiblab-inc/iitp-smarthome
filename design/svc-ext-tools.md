# External Tools 서비스 설계

> 최종 업데이트: 2026-05-26  
> 기술 스택: Python · grpcio · httpx · asyncio  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [extension-contract.md](extension-contract.md), [auth.md](auth.md)

> ⚠️ **구현 현황: 서비스 미구현**  
> `packages/proto/ext-tools.proto` proto 계약과 `services/agent/core.py`의 Agent 클라이언트 스텁(`make_ext_tool`)만 존재한다.  
> 서버(`services/external-tools/`) 자체가 존재하지 않으므로 어댑터 레지스트리, webhook 실행, MCP 통합, SSRF 방어, 레이트리밋 등 아래 설계 내용은 전부 미구현 상태다.

---

## 1. 역할과 존재 이유

Agent(LangGraph)가 외부 API를 직접 호출하면 두 가지 문제가 발생한다.

| 문제 | 내용 |
|---|---|
| 자격증명 노출 | Agent 프로세스가 API Key, OAuth 토큰을 직접 보유해야 함 |
| 이벤트 루프 차단 | 외부 HTTP 지연이 LLM 추론 루프를 직접 차단 |

`external-tools` 서비스가 이 두 가지를 격리한다.

```
Agent (LangGraph)
  │  Tool Call: method="call_webhook", args={url, payload}
  │  gRPC → ext-tools-grpc.sock
  ▼
External Tools Service
  │  API Key 보유, 외부 HTTP 직접 실행
  │  어댑터별 타임아웃 관리
  ▼
외부 API (Webhook URL, Brave Search, MCP 서버 등)
```

Agent는 자격증명을 알 필요 없이 `method` 이름과 `args`만 전달한다. MCP 서버도 이 서비스 내부의 어댑터로 래핑되므로 Agent는 MCP의 존재를 인식하지 않는다.

---

## 2. gRPC over UDS 소켓 구성

소켓 경로: `/var/run/omnihub/ext-tools-grpc.sock`

Agent는 `ExtToolsService.CallTool` gRPC 단일 메서드로 모든 외부 도구를 호출한다. 어댑터 라우팅은 서비스 내부에서 처리한다.

proto 정의는 [ipc-contracts.md §7](ipc-contracts.md) 참조.

```
Agent gRPC Client → ext-tools-grpc.sock → ExtToolsService
  CallToolRequest { method: "call_webhook", args: {...} }
  → CallToolResponse { ok, result, error }
```

---

## 3. Service Manifest 등록

서비스 기동 시 Redis에 manifest를 등록한다. 어댑터 추가/제거 시 manifest를 갱신하면 Agent가 Tool을 자동으로 재등록한다.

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
  "context_contributions": {}
}
```

---

## 4. 어댑터 패턴

모든 외부 연동은 `BaseAdapter`를 구현하는 어댑터 클래스로 캡슐화한다.

```
어댑터 종류
├── HttpAdapter    → httpx 비동기 GET/POST
├── WebhookAdapter → HTTP POST (멱등성 없음, 재시도 안 함)
└── McpAdapter     → MCP SDK (stdio/SSE). tool 목록을 manifest tools[]에 자동 노출
```

```python
class AdapterRegistry:
    _adapters: dict[str, BaseAdapter]

    async def call(self, method: str, args: dict) -> dict:
        adapter = self._adapters.get(method)
        if not adapter:
            return {"ok": False, "error": f"unknown method: {method}"}
        return await adapter.execute(args)
```

**MCP 서버 통합:** `McpAdapter`가 초기화 시 MCP 서버에서 tool 목록을 가져와 manifest `tools[]`에 추가한다. Agent는 일반 Tool Call과 동일한 방식으로 호출한다.

---

## 5. 메시지 규약

`CallToolRequest` / `CallToolResponse` gRPC 메시지를 사용한다. (ipc-contracts.md §7 ext-tools.proto 참조)

| 필드 | 타입 | 설명 |
|---|---|---|
| `method` | string | 어댑터 메서드명 (`"call_webhook"` 등) |
| `args` | google.protobuf.Struct | 동적 인자 (Pydantic으로 서버 측 검증) |
| `ok` | bool | 성공 여부 |
| `result` | google.protobuf.Struct | 성공 시 결과 데이터 |
| `error` | string | 실패 시 에러 메시지 |

---

## 6. 자격증명 격리 (D9 기준)

모든 외부 API Key / OAuth 토큰은 Ext-Tools 프로세스 환경변수 또는 Vault 클라이언트에서만 로드한다. Agent 프로세스는 자격증명을 전달받지 않는다.

```
services/external-tools/.env
  BRAVE_SEARCH_API_KEY=...
  WEBHOOK_SIGNING_SECRET=...
  MCP_SERVER_TOKEN=...
```

소켓 파일 접근 권한은 `/var/run/omnihub/` 디렉토리 Unix 그룹 정책을 따른다 (D9 §4).

---

## 7. 에러 처리 & 타임아웃

| 경로 | 타임아웃 | 초과 시 동작 |
|---|---|---|
| Agent → ExtToolsService gRPC | 10초 (`DEADLINE_EXCEEDED`) | LLM에 에러 반환 → 대체 응답 생성 |
| 어댑터 개별 HTTP 요청 | 기본 8초 (어댑터별 설정 가능) | error 즉시 반환 |

**SSRF 방어 (Private/Loopback 차단):**

모든 아웃바운드 HTTP 요청 실행 전 URL을 검사하여 내부 네트워크 접근을 차단한다.

```python
import ipaddress, socket

BLOCKED_RANGES = [
    ipaddress.ip_network("127.0.0.0/8"),
    ipaddress.ip_network("10.0.0.0/8"),
    ipaddress.ip_network("172.16.0.0/12"),
    ipaddress.ip_network("192.168.0.0/16"),
    ipaddress.ip_network("::1/128"),
    ipaddress.ip_network("fc00::/7"),
]

def _check_ssrf(url: str) -> None:
    host = urlparse(url).hostname
    for addr in socket.getaddrinfo(host, None):
        ip = ipaddress.ip_address(addr[4][0])
        if any(ip in r for r in BLOCKED_RANGES):
            raise ValueError(f"SSRF blocked: {ip}")
```

차단 시 외부 HTTP 호출 없이 즉시 `error: "blocked_url"` 반환.

**재시도 정책:**

| 어댑터 유형 | 재시도 | 이유 |
|---|---|---|
| GET/조회 류 (HttpAdapter) | 최대 1회 | 멱등성 보장 |
| POST/Webhook | 재시도 없음 | 중복 실행 방지 |

**입력 검증:** Pydantic으로 `args` 스키마 검증. 유효하지 않은 인자는 외부 호출 전 즉시 `error` 반환.

**레이트리밋:** 어댑터별 토큰 버킷(Token Bucket) 내부 관리. 초과 시 `error: "rate_limit_exceeded"` 즉시 반환.

**서비스 크래시 복구:**
```
Agent gRPC 호출 타임아웃 (10초)
  → extensions["ext-tools"] 제거 → Tool 등록 해제
  → Ext-Tools 재시작 → manifest 재등록 → Tool 자동 복구
```

---

## 8. Cold Start 절차

```
Ext-Tools 기동
  1. Redis 연결 수립
  2. Redis HSET omnihub:services "ext-tools" [manifest_json]
  3. Redis PUBLISH omnihub:event:service:manifest "ext-tools"
  4. gRPC 서버 바인드: ext-tools-grpc.sock
  5. 요청 대기

Redis 연결 실패 시:
  지수 백오프 재시도 (1s → 2s → 4s → 최대 30s)

Agent 재시작 감지 시:
  manifest 재등록 → Agent가 Tool 재등록 → 자동 복구
```
