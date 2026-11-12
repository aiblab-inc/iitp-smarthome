# External Tools 서비스 설계

> 기술 스택: Python · grpcio · httpx · asyncio  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [extension-contract.md](extension-contract.md), [auth.md](auth.md)

> **구현 현황: 핵심 구현 완료, 일부 미구현**  
> 서버 코드는 `services/ext-tools/`에 존재한다(주의: `external-tools/` 아님). 구현됨 — gRPC 서버·어댑터 레지스트리(`registry.py`)·manifest(`manifest.py`)·SSRF 방어 인프라(`ssrf.py`)·HTTP 어댑터(Kakao, `adapters/kakao.py`)·데드라인 전파·self-heartbeat·어댑터별 레이트리밋 토큰버킷(`ratelimit.py`).  
> **구현 대상 제외(2026-11-12 확정):** ① McpAdapter(§4) ② 비동기 디스패치·job-proxy(§10). 설계만 유지하며 구현하지 않는다.  
> (§5.1 통일 에러 계약·§5.2 결과 4000자 캡은 `services/agent/core.py`에, §7 어댑터별 레이트리밋 토큰버킷은 `services/ext-tools/ratelimit.py`에 구현 완료.)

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
  │  Tool Call: method="search_local_places", args={query, ...}
  │  gRPC → ext-tools:50054
  ▼
External Tools Service
  │  API Key 보유, 외부 HTTP 직접 실행
  │  어댑터별 타임아웃 관리
  ▼
외부 API (Webhook URL, Brave Search, MCP 서버 등)
```

Agent는 자격증명을 알 필요 없이 `method` 이름과 `args`만 전달한다. MCP 서버도 이 서비스 내부의 어댑터로 래핑되므로 Agent는 MCP의 존재를 인식하지 않는다.

---

## 2. gRPC 소켓 구성

주소: **코드 기본=UDS 폴백**(`unix:/var/run/omnihub/ext-tools-grpc.sock` → 쓰기 불가 시 `/tmp/omnihub/...`, `services/ext-tools/main.py`), **운영=TCP `ext-tools:50054`**(`OMNIHUB_EXT_TOOLS_GRPC=host:port` env 오버라이드, compose 에서 핀). 멀티컨테이너에서는 netns 분리로 UDS 공유 불가 → TCP 가 운영 norm(`extension-contract.md §7`). 자기서술 규약: manifest `sockets.grpc` 가 **절대경로=UDS / `host:port`=TCP** 를 그대로 광고하고 Agent 가 광고된 target 으로 dial(`manifest.py`).

Agent는 `ExtToolsService.CallTool` gRPC 단일 메서드로 모든 외부 도구를 호출한다. 어댑터 라우팅은 서비스 내부에서 처리한다.

proto 정의는 [ipc-contracts.md §7](ipc-contracts.md) 참조.

```
Agent gRPC Client → ext-tools:50054 → ExtToolsService
  CallToolRequest { method: "search_local_places", args: {...} }
  → CallToolResponse { ok, result, error }
```

---

## 3. Service Manifest 등록

서비스 기동 시 Redis에 manifest를 등록한다. 어댑터 추가/제거 시 manifest를 갱신해 재발행하면 Agent가 그 서비스 capability를 **전체 swap**(tools·구독·캐시 비우고 manifest 기준 재구성)하여 add/remove/change를 균일 반영한다 — 부분 갱신 시 stale 도구 잔존 없음(D23-5 E3, extension-contract §5.1).

> **현재 등록 도구 = `search_local_places`(kakao 어댑터) 1종뿐.** 아래 `mcp_brave_search` 는 **미구현 예시**(McpAdapter §4 미구현 — §6 참조)로, McpAdapter 도입 시 어떻게 노출될지를 보여주는 forward-spec 이다. `sockets.grpc` 는 운영 TCP 값을 보였으나 코드 기본은 UDS 폴백(§2).

```jsonc
{
  "name": "ext-tools",
  "version": "1.0.0",
  "sockets": {
    "grpc": "ext-tools:50054"          // 운영 TCP — 코드 기본은 UDS 폴백(§2)
  },
  "tools": [
    {
      "name": "search_local_places",   // 현재 유일 등록 도구(kakao 어댑터, §9)
      "description": "세대 주변 장소(약국·병원·마트 등)를 검색한다(고정 호스트 dapi.kakao.com, §9).",
      "input_schema": { "query": "string", "category": "string", "radius_m": "integer" }
    },
    {
      "name": "mcp_brave_search",       // ⚠️ 미구현 예시 — McpAdapter(§4) 미구현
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
├── HttpAdapter → httpx 비동기 GET/POST. 외부 API별 전용 어댑터(고정/구성 엔드포인트·타입 검증·자격증명)
│                 — 현재 구현: KakaoLocalAdapter(§9) 1종뿐(adapters/kakao.py·base.py)
└── McpAdapter  → MCP SDK (stdio/SSE). 구성된 MCP 서버. tool 목록을 manifest tools[]에 자동 노출
                  — ⚠️ 미구현(forward-spec, §6). 아래 MCP 단락 전체가 설계의도이며 코드 전무
```

> **generic `call_webhook`(임의-URL POST) 폐기 (D23-5 E7):** 호출자가 LLM(인젝션 영향권)인데 목적지 없는 범용 POST는 최고위험 SSRF/exfil 표면이었다. 외부 연동은 **목적별 전용 어댑터**(고정/구성 엔드포인트, kakao §9가 레퍼런스)로만 한다 — 새 webhook 연동이 필요하면 "고정 엔드포인트·서명·타입 검증"을 갖춘 전용 어댑터로 추가(LLM은 url 자유지정 불가). 호스트 성분을 받는 어댑터는 §7 SSRF baseline 적용.

> `HttpAdapter` 구체 레퍼런스 사례는 **§9 카카오 로컬 지역검색(`KakaoLocalAdapter`)** 참조.

```python
class AdapterRegistry:
    _adapters: dict[str, BaseAdapter]

    async def call(self, method: str, args: dict) -> dict:
        adapter = self._adapters.get(method)
        if not adapter:
            return {"ok": False, "error": "unknown_method"}   # §5.1 taxonomy
        return await adapter.execute(args)
```

**MCP 서버 통합:** `McpAdapter`가 초기화 시 MCP 서버에서 tool 목록을 가져와 manifest `tools[]`에 추가한다. Agent는 일반 Tool Call과 동일한 방식으로 호출한다.

**MCP 어댑터 lifecycle (D23-5 E8):** MCP 서버는 ext-tools의 sub-dependency다 — 기존 메커니즘 합성으로 다룬다.

- **tool 목록 변경**(MCP list-change 통지·증감·복구) → ext-tools가 **manifest 재발행** → Agent가 **E3 전체 swap**으로 reconcile(추가/제거 균일). 별도 경로 없음.
- **MCP 서버 크래시/연결끊김** → 해당 tool을 manifest에서 빼고 재발행(드롭) + **bounded 재연결(backoff)**, 복구 시 재발행으로 복원.
- **MCP 장애는 ext-tools 자체 `sys:health`에 영향 없음**(E6) — ext-tools는 살아있고 그 어댑터 tool만 사라진다(adapter 가용성 ≠ 서비스 liveness). stdio/SSE 공통.

---

## 5. 메시지 규약

`CallToolRequest` / `CallToolResponse` gRPC 메시지를 사용한다. (ipc-contracts.md §7 ext-tools.proto 참조)

| 필드 | 타입 | 설명 |
|---|---|---|
| `method` | string | 어댑터 메서드명 (`"search_local_places"` 등) |
| `args` | google.protobuf.Struct | 동적 인자 (Pydantic으로 서버 측 검증) |
| `ok` | bool | 성공 여부 |
| `result` | google.protobuf.Struct | 성공 시 결과 데이터. **실패 시**(ok=false)엔 선택적 `{"detail": "..."}`로 필드별 사유(예 Pydantic 오류) 운반 |
| `error` | string | 실패 시 **error_code**(아래 닫힌 taxonomy 토큰). 자유 문장 아님 |

### 5.1 통일 에러 계약 & taxonomy (D23-5 E2)

모든 CallTool 실패는 **단일 구조**로 LLM에 도달한다. 와이어는 `error`=코드 + `result.detail`(선택)만 운반하고, **Agent(`make_ext_tool`)가 닫힌 코드→retriable 표에서 `retriable`을 도출**해 최종 ToolMessage `{ok:false, error_code, message, retriable}`를 조립한다(proto 무변경 — 코드 렌더링은 D22 정렬). `message`는 `result.detail` 또는 코드별 기본 문구.

| error_code | retriable | 발생 |
|---|---|---|
| `invalid_args` | 수정 후 O | 클라/서버 검증 실패(서버 권위) — `result.detail`에 필드별 사유 |
| `timeout` | O | 멱등 GET 데드라인 (E1) |
| `delivery_uncertain` | **X** | 비멱등(POST/webhook) timeout — blind 재호출 금지 (E1) |
| `rate_limited` | 지연 후 O | 어댑터 토큰버킷·외부 429 |
| `auth_failed` | X | 외부 401 |
| `blocked_url` | X | SSRF 차단 (§7·E7) |
| `unknown_method` | X | 미등록 어댑터 |
| `upstream_http_{status}` / `upstream_error` | 상황별 | 그 외 외부 HTTP/연결 오류 |
| `unavailable` | X | 서비스 사망(`service:down`/`sys:health` 부재, E6) — Agent가 도구 미노출이라 통상 도달 전 |

> **검증 2층(A안):** 클라이언트 `ArgsModel`(`core.py`)은 **값싼 타입/필수 선검사**, 서버 어댑터 Pydantic이 **권위**(min/max·enum 등 풍부). 어느 층 실패든 `invalid_args`로 통일, `detail`에 필드 사유를 실어 LLM이 **1왕복 자가수정**. manifest `input_schema`는 거친 타입 유지(제약은 서버가 권위·피드백 주도).

### 5.2 결과 크기 가드 (D23-5 E2)

`ok=true`의 `result`를 ToolMessage로 직렬화할 때 **하드 캡 4000자** — 초과 시 유효 JSON 래퍼 `{"truncated":true,"notice":"...","partial":"<앞부분>"}` 로 감싼다(단순 절단 마커는 깨진 JSON 파편을 LLM 에 전달해 오해·재호출 유발 — 2026-07-05 P11 정정). 어댑터 자체 제한(예 kakao `size=5`)이 1차, 4000자 백스톱은 MCP·미지 어댑터의 컨텍스트 범람 차단(context_contributions 1000자 캡과 비대칭 — 도구 결과는 실행 데이터라 상향).

---

## 6. 자격증명 격리 (D9 기준)

모든 외부 API Key / OAuth 토큰은 Ext-Tools 프로세스 환경변수 또는 Vault 클라이언트에서만 로드한다. Agent 프로세스는 자격증명을 전달받지 않는다.

```
services/external-tools/.env
  KAKAO_REST_API_KEY=...      # 전용 어댑터별 자격증명 (예: kakao §9)
  BRAVE_SEARCH_API_KEY=...
  MCP_SERVER_TOKEN=...
```

서비스 접근은 컨테이너 네트워크 세그멘테이션으로 격리한다 (D9 §4).

---

## 7. 에러 처리 & 타임아웃

**타임아웃 예산 = 데드라인 전파 (D23-5 E1 — gRPC 데드라인이 단일 master 예산):**

Agent가 건 gRPC 데드라인(기본 10초)이 **유일한 권위 예산**이다. 서버는 `context.time_remaining()`을 읽어 어댑터의 per-attempt HTTP 타임아웃과 재시도 가부를 **잔여 예산에서 도출**한다. 어댑터별 고정 타임아웃을 독립 설정하지 않는다(8s×재시도가 10s를 넘는 비중첩 모순 제거).

| 항목 | 규칙 |
|---|---|
| master 예산 | inbound gRPC 데드라인(`core.py` `timeout=10.0`). 서버가 `DEADLINE_EXCEEDED` 전에 모든 시도를 끝내야 함 |
| margin | `잔여 예산`에서 **1초**를 빼고 작업(응답 직렬화·반환 여유) |
| per-attempt HTTP 타임아웃 | `min(어댑터 선호값, (잔여−margin) / 남은_시도수)` — 어댑터는 *선호* 타임아웃만 선언, 잔여로 clamp |
| 재시도 진입 | **`잔여 ≥ 다음 시도 타임아웃`일 때만**. 예산 부족 시 재시도 생략(무리한 초과 금지) |
| 초과 시 | 멱등(GET): `error:"timeout"` 반환. 비멱등(POST): 아래 *비멱등 의미론* |

> 예: kakao(GET, 선호 8s)는 단일 시도면 8s<10s 정상. 재시도가 필요한 GET 어댑터는 잔여 예산에 맞춰 per-attempt가 자동 축소(예 ~4s×2)되어 데드라인을 넘지 않는다.

**SSRF 방어 (D23-5 E7 — baseline, 호스트 성분을 받는 어댑터용 · 현재 미사용):**

호출자가 LLM(인젝션 영향권)인 도구는 임의-URL 표면 자체를 제거했다(generic `call_webhook` 폐기, §4). 외부 연동은 **고정/구성 엔드포인트 전용 어댑터**(kakao §9.8처럼)로만 한다. 현 유일 어댑터(kakao)는 고정 호스트 raw httpx 라 이 baseline 을 쓰지 않는다 — `services/ext-tools/ssrf.py`의 `safe_client` 는 **구현돼 있으나 어떤 어댑터도 import 하지 않는 미사용 인프라**(향후 호스트-가변 어댑터 도입 시 적용 예정). 호스트 성분을 받는 어댑터를 위한 baseline 으로 다음 하드닝을 둔다 — **4대 결함(rebinding TOCTOU·리다이렉트·denylist 누락·스킴) 제거**:

```python
import ipaddress, socket
from urllib.parse import urlparse

def _resolve_safe_ips(url: str) -> tuple[str, list[str]]:
    # ① 스킴 allowlist (http/https만 — file://·gopher:// 등 차단)
    u = urlparse(url)
    if u.scheme not in ("http", "https"):
        raise ValueError("blocked_url: scheme")
    # ② 호스트 1회 해석 → 해석된 '모든' IP를 is_global(default-deny)로 검증
    ips = {ai[4][0] for ai in socket.getaddrinfo(u.hostname, u.port or (443 if u.scheme=="https" else 80))}
    for ip in ips:
        if not ipaddress.ip_address(ip).is_global:   # 공인 아니면 차단 (private·loopback·169.254·100.64·fe80·IPv4-mapped 전부)
            raise ValueError(f"blocked_url: non-global {ip}")
    return u.hostname, list(ips)   # ③ 검증된 IP를 그대로 연결에 고정(pin) → 재해석(rebinding) 차단
```

- **③ IP pin**: httpx 커스텀 트랜스포트로 검증된 IP에 직접 연결(Host 헤더 보존). 검사 후 DNS 재해석을 막아 **TOCTOU/DNS rebinding** 차단.
- **④ 리다이렉트 비추종**: `follow_redirects=False`(공인→내부 302 우회 차단). 불가피 시 매 홉 `_resolve_safe_ips` 재검증.
- denylist 폐기 → `is_global`로 전환(범위 누락 불가능, §E7 분석).

차단 시 외부 HTTP 호출 없이 즉시 `error:"blocked_url"` 반환(§5.1 taxonomy).

**재시도 정책:**

| 어댑터 유형 | 재시도 | 이유 |
|---|---|---|
| GET/조회 류 (HttpAdapter) | 최대 1회 (단, 예산 허용 시 — 위 데드라인 전파) | 멱등성 보장 |
| POST/Webhook | 재시도 없음 | 중복 실행 방지 |

**비멱등(POST/webhook) timeout 의미론 (D23-5 E1):**

- **서버 재시도 0회 유지** → 서버측 더블파이어 차단.
- 데드라인 도달 시 in-flight httpx 요청을 **best-effort 취소**(아직 미전송이면 부수효과 차단, 전송 중이면 보장 불가).
- timeout 결과는 **"실패"가 아니라 "전송 불확실(at-most-once 시도·전달 미보장)"**로 구분 표면화한다 → **LLM이 자동 재호출하지 않도록** 신호(blind 재호출 시 webhook 중복 발사 위험). 멱등 GET의 timeout은 안전 재시도 대상이라 구분된다. (에러 토큰 형식은 E2 소관 — 여기선 의미론만 확정.)

**입력 검증:** Pydantic으로 `args` 스키마 검증(서버 권위). 유효하지 않은 인자는 외부 호출 전 즉시 `error:"invalid_args"` + `result.detail`(필드별 사유) 반환 (§5.1).

**레이트리밋:** 어댑터별 토큰 버킷(Token Bucket) 내부 관리. 초과 시 `error:"rate_limited"` 즉시 반환 (§5.1 taxonomy).

**서비스 사망 판정 & 복구 (D23-5 E6 — health-gating 모델):**

개별 `CallTool` 실패·타임아웃(10초)은 **그 호출만** ToolMessage 에러로 LLM에 반환할 뿐 **서비스를 사망 처리하지 않는다**(transient ≠ 사망). 도구 등록 해제는 **`service:down` 수신** 또는 **`sys:health:ext-tools` TTL 부재**(크래시 backstop)로만 트리거된다(extension-contract §5.2). 재시작 시 manifest 재등록 → Tool 자동 복구(gRPC 채널은 호출 시점 생성이라 새 주소로 자동 복구).

---

## 8. Cold Start 절차

```
Ext-Tools 기동
  1. Redis 연결 수립 (실패 시 지수 백오프 1s → 2s → 4s → 최대 30s)
  2. gRPC 서버 바인드 + Listening 완료: UDS 기본(`unix:.../ext-tools-grpc.sock`) · 운영=TCP `ext-tools:50054`(`OMNIHUB_EXT_TOOLS_GRPC` 핀, §2)
     (extension-contract §417 — 바인딩 100% 완료 직후에 등록, 불완전 바인딩 연결오류 차단)
  3. Redis HSET omnihub:sys:services "ext-tools" [manifest_json]
     + PUBLISH omnihub:event:sys:service_manifest "ext-tools"   (원자적, §417)
  4. Liveness heartbeat asyncio 태스크 시작: 5초 주기 SET omnihub:sys:health:ext-tools EX 15s (D23-5 E6)
  5. 요청 대기

Agent 재시작 감지 시:
  manifest 재등록 → Agent가 Tool 재등록 → 자동 복구

정상 종료 (graceful teardown — 코어 서비스, Redis 직접):
  → DEL omnihub:sys:health:ext-tools + HDEL omnihub:sys:services "ext-tools"
  → PUBLISH omnihub:event:sys:service_down "ext-tools"
  → 하드 크래시(SIGKILL/OOM) 시: sys:health TTL 15s 자동 만료가 liveness 정본
    (규격: ipc-contracts §8.3 · extension-contract §5.2)
```

> **Liveness (D23-5 E6 반영):** ext-tools는 **코어 백엔드**(Redis 직접쓰기)이므로 `sys:health:ext-tools`를 **직접 self-heartbeat**(5s SET·TTL 15s, 확장의 relay 대행 아님)하고 종료 시 DEL한다 — scheduler(S6①)와 동형. 단, **criticality는 보조 계층**: ext-tools 부재는 G6 `/api/health/services` 롤업에서 **`degraded`**(필수 3종 agent·matter·scheduler 부재만 `down`). 외부도구(webhook·검색·kakao) 상실은 홈 제어 코어 루프 마비가 아니기 때문. heartbeat 5s×3 = TTL 15s 규격은 ipc-contracts §8.3 정본.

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
| HTTP 8초 초과 | `{ok:false, error:"timeout"}`. 8초는 *선호값* — §7 데드라인 전파로 gRPC 잔여 예산에 clamp(단일 GET 시도라 8s<10s 정상) |
| 401 | `error:"auth_failed"` |
| 429 | `error:"rate_limited"` |
| 결과 0건 | `ok:true, places:[], total:0` (에러 아님) |
| 재시도 | GET 멱등 → 최대 1회 |

### 9.7 좌표("근처") 처리

- 출처: Redis `omnihub:state:home:household.address`(D19) → 카카오 주소검색으로 1회 지오코딩 → `(x=경도,y=위도)` 캐시.
- 갱신: ext-tools(코어, Redis 직접)가 **`omnihub:event:home:household_updated`**(S2 정본 채널 — Gateway가 PUT /api/household 시 발행) 구독 시 재지오코딩(§952 "weather 주소 재도출"의 소비자, D23-5 E8).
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

---

## 10. 비동기 도구 디스패치 (일반 원시)

장시간 실행되는 도구는 동기 CallTool(10s 데드라인, §7)로 처리할 수 없다. 이를 위한 **비동기 디스패치는 특정 백엔드에 묶이지 않은 범용 원시(primitive)**다 — manifest 스키마에 있는 `tools[].dispatch`로 선언하므로 **도구를 노출하는 모든 서비스·확장**이 쓸 수 있다(느린 외부 API·배치, 롱러닝 MCP 도구, 미래 확장의 장시간 도구 등). **job-proxy는 이 원시의 한 드라이버 사례일 뿐이며 운영은 차기 예정**(§10.4). 동기 어댑터(webhook·kakao·MCP 조회)는 §1~§9 그대로.

### 10.1 디스패치 모드 식별

manifest의 `tools[].dispatch`(`"sync"` 기본 \| `"async"`)로 선언한다(extension-contract §3.1, D23-5 E4). **async 선언이 계약의 핵심** — Agent가 이를 보고 결과 대기가 아닌 fire-and-notify로 처리하고, 도구 설명에 "비동기·완료 시 알림"을 노출해 LLM이 첫 응답부터 "작업 시작됨, 완료되면 알려드릴게요"로 안내한다.

### 10.2 CallTool 비동기 반환 (즉시 접수)

```
Agent CallTool(method="<async_tool>", args={...})
  → ext-tools(또는 도구 노출 서비스): 비동기 작업 비차단 기동
  → 데드라인 내 즉시 반환: { ok:true, result:{ job_id, status:"accepted" } }
```

- job_id는 디스패치 주체가 할당. 결과(`status:"accepted"`)는 **실행 완료가 아니라 접수**다.
- 이 반환은 동기 CallTool과 동일한 `CallToolResponse`를 재사용한다(별도 RPC 없음) — `result`에 job_id·status를 싣는다.

### 10.3 결과 전달은 이벤트 (ToolMessage 아님)

진행·완료는 CallTool 응답이 아니라 **비동기 통지 채널**(Redis 이벤트 → 사용자 채널 WS·Messenger)로 전달된다. LLM의 도구 호출은 10.2의 "accepted"에서 **종료**되며, 완료 통지는 LLM 추론 루프로 되돌아가지 않는다(사용자 채널은 WS·Messenger). 구체 완료 채널은 드라이버별로 정한다(job-proxy는 §10.4).

### 10.4 드라이버 사례: job-proxy (D13) — ⚠️ 차기 예정 (Phase-2)

`cctv_transcode`·`system_backup` 등 로컬 무거운 잡(예 spec `timeout_seconds: 300`)을 격리 실행하는 **Local Driver 사례**. **운영은 차기 예정** — 아래는 D13 설계의 반영이며 현 단계 구현 대상 아님.

```
Agent CallTool(method="cctv_transcode", ...)
  → ext-tools: spec JSON(/var/run/omnihub/specs/{job_id}.json) + aib-jobproxy 비차단 기동(D13 §1)
  → 즉시 {ok:true, result:{job_id, status:"accepted"}}
job-proxy(격리 프로세스, Redis 비접근) → callback(HTTP) → ext-tools(Redis 소유) → PUBLISH
  → omnihub:event:tools:progress      → Gateway WS(진행바)
  → omnihub:event:tools:job_completed → Messenger S2S(결과 파일)
```

> **콜백 ingress 원칙 (E5):** 콜백 수신 주체는 **ext-tools**(격리 잡 프로세스 → Redis 소유 코어로의 좁은 신뢰 경계, relay 패턴의 잡 버전)이며 **내부 전용**(Tyk:8080/Gateway 경유 아님 — D13 §759의 `:8080`은 stale). **구체 ingress 주소(loopback TCP vs UDS)와 `tools:progress`·`tools:job_completed`의 redis-keys 등재는 job-proxy 운영과 함께 차기(Phase-2)에서 확정** — 현재 redis-keys 미등재.
