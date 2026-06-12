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

> `HttpAdapter` 구체 레퍼런스 사례는 **§9 카카오 로컬 지역검색(`KakaoLocalAdapter`)** 참조.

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
  2. Redis HSET omnihub:sys:services "ext-tools" [manifest_json]
  3. Redis PUBLISH omnihub:event:sys:service_manifest "ext-tools"
  4. gRPC 서버 바인드: ext-tools-grpc.sock
  5. 요청 대기

Redis 연결 실패 시:
  지수 백오프 재시도 (1s → 2s → 4s → 최대 30s)

Agent 재시작 감지 시:
  manifest 재등록 → Agent가 Tool 재등록 → 자동 복구
```

---

## 9. 어댑터 사례: 카카오 로컬 지역검색 (`KakaoLocalAdapter`)

> ext-tools **첫 구현 레퍼런스 어댑터**. `HttpAdapter` 계열의 구체 사례.
> 한국 로컬 장소검색(약국·병원·마트·식당 등)을 LLM에 pull형 도구로 제공한다.
> 키 발급/쿼터: 카카오 developers 로컬 API(무료 티어, 단일 세대는 쿼터 미달).

### 9.1 개요

| 항목 | 값 |
|---|---|
| 외부 API | 카카오 로컬 키워드 장소검색 `GET https://dapi.kakao.com/v2/local/search/keyword.json` |
| 호출 경로 | Agent `CallTool(method="search_local_places")` → AdapterRegistry → `KakaoLocalAdapter` |
| 자격증명 | `KAKAO_REST_API_KEY` (ext-tools `.env`, 운영자 배포시점 — D9/D19) |
| 성격 | 명령 수행(pull), context_contributions 없음 |

### 9.2 노출 툴 (manifest `tools[]` 항목)

```json
{
  "name": "search_local_places",
  "description": "세대 주소 주변의 장소(약국·병원·마트·식당·카페 등)를 검색한다. 장소명·주소·전화·거리·지도링크를 반환. ※영업시간은 제공하지 않음 — 지도링크 참고.",
  "input_schema": {
    "query": "string",
    "category": "string (선택: 약국|병원|마트|편의점|카페|음식점|주유소|은행)",
    "radius_m": "integer (선택, 기본 2000, 최대 20000)"
  }
}
```

### 9.3 입력 검증(Pydantic) + 카테고리 매핑

```python
class KakaoSearchArgs(BaseModel):
    query: str = Field(min_length=1, max_length=80)
    category: str | None = None
    radius_m: int | None = Field(default=None, ge=1, le=20000)

# 친화명 → 카카오 category_group_code
CATEGORY = {"약국":"PM9","병원":"HP8","마트":"MT1","편의점":"CS2",
            "카페":"CE7","음식점":"FD6","주유소":"OL7","은행":"BK9"}
```

### 9.4 카카오 요청 매핑

```
GET /v2/local/search/keyword.json
Header: Authorization: KakaoAK ${KAKAO_REST_API_KEY}
Query:
  query  = args.query
  size   = 5                         # 상위 5건만 (LLM 컨텍스트 절약)
  x, y   = 세대 좌표                  # household 주소 지오코딩 결과 (있으면 "근처")
  radius = args.radius_m or 2000      # 좌표 있을 때만
  sort   = distance(좌표 有) / accuracy(無)
  category_group_code = CATEGORY[args.category]   # 있으면
```

### 9.5 응답 매핑 (`documents[]` → 결과)

```json
{
  "ok": true,
  "result": {
    "places": [
      { "name":"온누리약국", "category":"약국", "phone":"02-...",
        "address":"서울 강남구 …(도로명 우선)", "distance_m":230,
        "map_url":"http://place.map.kakao.com/…" }
    ],
    "total": 12
  }
}
```
규칙: `address`=`road_address_name`→`address_name`, `distance_m`=`distance`(좌표 有일 때 정수), `total`=`meta.total_count`.

### 9.6 에러·타임아웃·재시도

| 상황 | 처리 |
|---|---|
| HTTP 8초 초과 | `{ok:false, error:"timeout"}` (gRPC 상위 10초) |
| 401 | `error:"auth_failed"` |
| 429 | `error:"rate_limited"` |
| 결과 0건 | `ok:true, places:[], total:0` (에러 아님) |
| 재시도 | GET 멱등 → 최대 1회 |

### 9.7 좌표("근처") 처리

- 출처: Redis `omnihub:state:home:household.address`(D19) → 카카오 주소검색으로 1회 지오코딩 → `(x=경도,y=위도)` 캐시.
- 갱신: `omnihub:state:home:household` 변경 이벤트 구독 시 재지오코딩.
- 좌표 없으면: x/y 생략 → 전국 키워드 검색(graceful degrade).

### 9.8 보안·약관

- **SSRF**: 호스트 `dapi.kakao.com` 고정(사용자 입력은 query 파라미터만, 호스트 주입 불가) → 위험 없음. httpx가 파라미터 URL-인코딩.
- **🔴 약관**: 카카오 로컬 결과를 Redis에 **장기 저장 금지**(캐싱 제한 약관 가능성). 결과는 즉석 조회→LLM 전달용 **ephemeral**. 좌표 지오코딩 캐시만 예외(착수 시 약관 확인).

### 9.9 어댑터 코드 스케치

```python
class KakaoLocalAdapter(BaseAdapter):
    BASE = "https://dapi.kakao.com/v2/local/search/keyword.json"

    def __init__(self, api_key: str, home_xy: tuple[float, float] | None):
        self._key, self._home = api_key, home_xy

    async def execute(self, args: dict) -> dict:
        p = KakaoSearchArgs(**args)
        q = {"query": p.query, "size": 5, "sort": "accuracy"}
        if self._home:
            q |= {"x": self._home[0], "y": self._home[1],
                  "radius": p.radius_m or 2000, "sort": "distance"}
        if p.category and (code := CATEGORY.get(p.category)):
            q["category_group_code"] = code
        try:
            r = await self._client.get(self.BASE, params=q, timeout=8.0,
                    headers={"Authorization": f"KakaoAK {self._key}"})
        except httpx.TimeoutException:
            return {"ok": False, "error": "timeout"}
        if r.status_code == 401: return {"ok": False, "error": "auth_failed"}
        if r.status_code == 429: return {"ok": False, "error": "rate_limited"}
        if r.status_code != 200: return {"ok": False, "error": f"http_{r.status_code}"}
        body = r.json()
        places = [{
            "name": d["place_name"],
            "category": d.get("category_group_name") or d.get("category_name", ""),
            "phone": d.get("phone", ""),
            "address": d.get("road_address_name") or d.get("address_name", ""),
            "distance_m": int(d["distance"]) if d.get("distance") else None,
            "map_url": d.get("place_url", ""),
        } for d in body.get("documents", [])]
        return {"ok": True, "result": {"places": places,
                "total": body.get("meta", {}).get("total_count", 0)}}
```

### 9.10 한계 / 후속

- **영업시간 미제공**(카카오 로컬 API에 없음) → "문 연" 판정 불가, 지도링크 안내. 필요 시 별도 약국/응급의료 공공데이터 어댑터.
- 좌표 지오코딩 1회 + 캐시는 부가 구현(주소검색 API).
- 카테고리 친화명 매핑 확장 가능.
- 이 어댑터 구현 전제로 ext-tools 서버 골격(AdapterRegistry·CallTool gRPC·manifest 등록)도 함께 필요(현재 미구현).
