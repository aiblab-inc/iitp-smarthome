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

**(A) 코어 서비스** (matter·scheduler — `core-net`에서 Redis(TCP `omnihub-redis:6379`) 직접 접근):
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

```jsonc
{
  // name/version: 코어 서비스(matter·scheduler·ext-tools)만 manifest 에 직접 선언.
  //   확장(D20)은 선언 금지 — entry.name/version 이 정본이고 Supervisor 가 name 을 주입(§8.5 게이트가 선언 거부).
  "name": "service-name",
  "version": "1.0.0",

  "sockets": {
    "grpc": "{service-name}:{port}"
  },

  "tools": [
    {
      "name": "tool_name",
      "description": "도구 설명 (LLM이 사용 여부를 판단하는 텍스트)",
      // input_schema 확장형 정본(P10, 2026-07-05): type ∈ string|integer|number|boolean|object,
      // description = LLM 도구 스키마로 그대로 투사(인자 사용법 안내), required 생략 시 true.
      // (구 평면형 {이름: "타입문자열"} 은 Agent 가 방어 수용만 — 설명·선택 표현 손실, 정본 아님)
      "input_schema": {
        "param1": { "type": "string", "description": "인자 설명 (LLM이 값 구성에 사용)", "required": true },
        "param2": { "type": "object", "description": "선택 인자 예", "required": false }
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
      "slot": "확장 상태 슬롯 (예: current) — Supervisor가 redis_cache_key=omnihub:state:ext:{name}:{slot} 도출",
      "format_template": "자연어 프롬프트 렌더링 템플릿 (예: 기온: {temp}°C, 미세먼지: {pm25}ug)",
      "events": ["{event_type}"]
    }
  ],

  // ui: 확장 전용 웹 UI 선언(D32, 선택 — 생략 시 전용 화면 없음). 선언적 스키마만 —
  //   렌더 코드는 전부 1st-party @omnihub/ui(확장 공급 마크업/JS 금지). read-only 표시 한정
  //   (UI에서 확장 툴 실행 금지 — enable=무승격 전제 보존, extension-lifecycle.md §4).
  "ui": {
    "title": { "en": "Weather", "ko": "날씨" },
    "icon": "weather",                    // 1st-party 아이콘 키(미존재 키 = 제네릭 폴백)
    "home_widget": {                      // 선택 — 홈 2-pane glance 카드(위젯 1개 한정)
      "widget": "stat", "slot": "current",
      "fields": [ { "key": "temp", "label": { "ko": "기온" }, "unit": "°C" } ]
    },
    "page": [                             // /ext/{name} 풀페이지 — 위젯 세로 스택
      { "widget": "stat",  "slot": "current",  "fields": [ { "key": "temp", "label": { "ko": "기온" }, "unit": "°C" } ] },
      { "widget": "list",  "slot": "forecast", "item_field": "hours",
        "columns": [ { "key": "at", "label": { "ko": "시각" } }, { "key": "temp", "label": { "ko": "기온" }, "unit": "°C" } ] },
      { "widget": "chart", "slot": "forecast", "item_field": "hours", "x": "at", "y": "temp" },
      { "widget": "text",  "slot": "current",  "template": "기온: {temp}°C (체감 {feelsLikeC}°C)" }
    ]
  }
}
```

### 3.1 필드 설명

| 필드 | 필수 | 설명 |
|---|---|---|
| `name` | 코어 ✅ / 확장 ✗ | 서비스 고유 식별자. **코어**(matter·scheduler·ext-tools)는 self-register라 직접 선언. **확장(D20)은 manifest 에 선언 금지** — `entry.name` 이 정본이고 Supervisor 가 기록 시 manifest 에 주입한다(§8.5 검증 게이트가 선언된 `name` 거부). |
| `version` | 코어 ✅ / 확장 ✗ | 서비스 버전. **코어만** 선언. **확장은 선언 금지**(`entry.version` 정본·manifest 비선언·미사용 — 게이트 거부). |
| `sockets.grpc` | 조건부 | gRPC 서버를 노출하는 경우에만. 자기서술 target — **TCP `host:port`**(컨테이너 네트워크 DNS service-name:port). 확장은 `{name}:{OMNIHUB_LISTEN_PORT}`. Agent는 광고된 값을 그대로 dial한다 |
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
| `context_contributions[].events` | ✅ | **라우팅 맵**(구독 원천 아님 — 구독은 top-level `events[]`). 값은 **이벤트 타입 참조**(`[a-z0-9_]`, full 채널 문자열 아님 — §8.5 게이트가 콜론 포함 거부). 수신한 이벤트 채널의 type suffix 가 이 목록에 속하면 해당 `redis_cache_key`를 읽어(자료형별 — `redis-keys.md §10`; 확장 slot=HGETALL) 캐시 갱신. 무파싱 |
| `context_contributions[].analyze_log` | 선택 | **[분석 로그 기여 규격]** Agent가 이 기여 항목의 상태 데이터를 DuckDB `extension_log` 테이블에 기록할 때 사용하는 메타데이터. 생략 시 해당 항목은 로깅되지 않는다 |
| `context_contributions[].analyze_log.event_type` | ✅ (analyze_log 내) | DuckDB `extension_log` 테이블에 기록되는 이벤트 타입 식별자 문자열 |
| `context_contributions[].analyze_log.fields[]` | ✅ (analyze_log 내) | 기록할 필드 목록. 각 항목은 `name`(캐시 JSON 키), `label`(한국어 표시명), `unit`(단위 문자열, 선택), `metrics`(집계 방식 목록: `"avg"`, `"trend"`, `"latest"` 중 하나 이상) 로 구성 |
| `ui` | 선택 (확장 전용) | **[확장 전용 웹 UI 선언 — D32, 2026-07-16]** 선언 시 웹 사용자 라우트 `/ext/{name}`(풀페이지) + 홈 glance 위젯이 생긴다. **선언적 스키마만** — 렌더 코드는 전부 1st-party `@omnihub/ui`(확장 공급 마크업/JS 절대 금지 — SPA origin 토큰 탈취 표면·Gateway 유일 웹 엣지 불변식). **read-only 표시 한정**: UI 에서 확장 툴 직접 실행 금지(enable=무승격의 전제 "확장은 결과적 행위를 직접 못 일으킴" 보존 — `extension-lifecycle.md §4`; 액션은 chat→Agent 경로). 데이터 소비 = Gateway `GET /api/extensions/{name}/ui`(resident, `{ui, slots}` 단일 fetch — GetConfig 미사용·env 비노출) + WS `ext_state_changed` signal-only refetch(`frontend.md` §11-5-ui). 생략 시 전용 화면·홈 위젯 없음(admin §11-5 표면은 무관하게 존속) |
| `ui.title` | ✅ (ui 내) | 화면·내비 표시명 `{en, ko}` |
| `ui.icon` | 선택 | 1st-party 아이콘 키(`@omnihub/ui` 세트 — device-canon icon 동형). 미존재 키 = 제네릭 폴백 |
| `ui.home_widget` | 선택 | 홈 2-pane glance 카드 — **위젯 1개 한정**(아래 위젯 객체와 동일 규격). 생략 시 홈 미노출·라우트만 |
| `ui.page[]` | ✅ (ui 내) | `/ext/{name}` 풀페이지 위젯 세로 스택. **위젯 4종(MVP)**: `text`(`template` — `format_template` 동형 `{field}` 치환·SafeFormatter) · `stat`(`fields[]` = `{key, label{en,ko}, unit?}` 수치 카드) · `list`(`item_field` = 슬롯 Hash 안의 배열 필드 + `columns[]`) · `chart`(`item_field` 배열 + `x`/`y` 키 — **슬롯 내 배열 데이터 한정**: 확장 슬롯은 whole-snapshot REPLACE Hash 라 서버 시계열 이력이 없다. 이력 차트 = 이력 저장 인프라와 함께 forward-spec). 바인딩은 `slot` 참조만(반드시 `context_contributions[].slot` 에 존재 — 자유 URL·임의 데이터소스 없음). **검증 2단**: Supervisor `catalogFromStruct` 가 구조·slot 존재를 검증(느슨)하고, 렌더러는 unknown 위젯 타입을 `text` 폴백으로 graceful degrade(렌더러가 카탈로그보다 뒤처져도 안 깨짐) |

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

#### analyze_log 스키마 예시 (manifest 정본 = `deploy/seeds/kma.json` entry.manifest — extensions/kma/main.py 에서 카탈로그 엔트리로 이전)

```json
{
  "section_title": "현재 야외 기상 실황",
  "slot": "current",
  "format_template": "기온: {temp}°C ...",
  "events": ["current_updated"],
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

> **코어 vs 확장 events[] 형식(중요):** scheduler 는 **코어 서비스**라 `events[]`에 **완성형 전체 채널 문자열**(`omnihub:event:{domain}:{detail}`)을 적고 Agent 가 verbatim 구독한다. **확장**만 `{type}` 토큰을 적고 Agent 가 `omnihub:event:ext:{name}:{type}`로 도출한다(`redis-keys.md §13·§188`, 소비자 `derive_manifest_event_channels`·`svc-agent.md §3`). 코어는 `ext:` 아닌 임의 네임스페이스(`automation:`·`device:`)를 소유하므로 `{type}`로 표현 불가.

```json
{
  "name": "scheduler",
  "version": "1.0.0",
  "tools": [],
  "events": ["omnihub:event:automation:trigger_fired"],
  "context_contributions": []
}
```

> **엣지·허브는 manifest 미등록 (확정):** `omnihub:sys:services`는 **Agent가 발견·소비하는 백엔드 서비스**(matter·scheduler·확장)만 등록한다. **Gateway(엣지)** 와 **Agent(허브)** 는 등록하지 않는다 — Gateway는 manifest의 *리더*(health 집계 `GET /api/health/services`)이자 외부 경계이고, Agent는 manifest *소비자* 본체이기 때문이다. 따라서 Gateway가 발행하는 `omnihub:event:home:profile_updated`는 manifest events[]가 아니라 Agent의 고정 구독 채널(`core_channels`)로 유지하는 것이 정본이다. (이는 "모든 서비스 동급" 원칙 — 확장/백엔드를 특별취급하지 않는다 — 과 충돌하지 않는다. 그 대상은 백엔드·확장이지 엣지·허브가 아니다.)

### 3.3 공통 확장 도구 gRPC 프로토콜 (Common Tool Protocol - 확정)
> **전송 규약(확장 vs 코어):** **확장**은 컨테이너 netns 분리로 UDS 공유 불가 → **TCP `service-name:port` 가 운영 norm**(본 절). 단 코어 백엔드 ext-tools 는 **코드 기본=UDS 폴백, 운영=TCP**(`OMNIHUB_EXT_TOOLS_GRPC` env 핀, `svc-ext-tools.md §2`) 이중 규약이다 — manifest `sockets.grpc` 의 절대경로=UDS / `host:port`=TCP 를 Agent 가 그대로 dial 한다.
- 도구(`tools[]`)를 노출하여 gRPC 서버를 가동하는 모든 확장 서비스는 개별 `.proto` 인터페이스를 독립적으로 작성하지 않고 배제합니다.
- 오직 범용 인터페이스 규격인 **`packages/proto/ext-tools.proto`**에 선언된 `ExtToolsService` 서비스 및 `CallTool` RPC를 **자신의 gRPC 서버(TCP `service-name:port`)에 그대로 상속 구현하여 제공**해야 합니다. 확장 서비스가 bind한 실제 target을 `sockets.grpc`에 광고하며(확장=`{name}:{OMNIHUB_LISTEN_PORT}`), Agent는 `host:port` TCP로 dial한다.
- **이점**: Agent는 확장 서비스의 종류와 관계없이 동일한 범용 `ExtToolsServiceClient` Stub 단 하나만을 인메모리에 생성하여 모든 동적 외부 도구 실행 및 파라미터 전달을 완수하므로, 에이전트 내부의 통신 Stub 복잡성이 극단적으로 단순화 및 격리됩니다.

---

## 4. 서비스별 Manifest 예시

### 4.1 KMA Service (기상청 실외 기상) — 확장(OmniHub 부트스트랩 시 설치), Supervisor 등록

Supervisor가 배포 시 sys:services에 기록하는 capability manifest. **`slot`만 선언**하면 **Supervisor가 기록 시 `redis_cache_key=omnihub:state:ext:kma:{slot}`를 도출해 채운다**(상태 Hash 자체는 relay가 `publish_state`로 기록). top-level `events[]`는 `payload_schema` 없음 → **구독만·무파싱**(상태 갱신 신호). 상세 `svc-kma.md §9`.

```jsonc
{
  // name 은 Supervisor가 entry.name 에서 주입(확장 manifest 는 name/version 선언 금지 — §8.5 게이트).
  "name": "kma",
  "tools": [],
  "events": [
    { "type": "current_updated" },   // 채널 omnihub:event:ext:kma:current_updated 로 도출
    { "type": "forecast_updated" }
  ],
  "context_contributions": [
    {
      "section_title": "현재 야외 기상 실황",
      "slot": "current",
      "format_template": "기온: {temp}°C (체감: {feelsLikeC}°C), 습도: {humidityPct}%, 강수량: {precipitationMm}mm, 풍속: {wind_mps}m/s, 강수형태: {pty_condition}",
      "events": ["current_updated"]    // 타입 참조(라우팅 맵) — full 채널 아님
    },
    {
      "section_title": "야외 기상 단기 예보",
      "slot": "forecast",
      "format_template": "1시간 후: {forecast_1h} {temp_1h}°C, 3시간 후: {forecast_3h} {temp_3h}°C, 6시간 후: {forecast_6h} {temp_6h}°C",
      "events": ["forecast_updated"]
    }
  ]
}
```

### 4.2 Indoor-Air Service (실내 종합 공기질 모니터링 - 확장 시나리오 예시)
새로운 확장 서비스를 추가하더라도 아래의 Manifest 등록만으로 Agent 재컴파일 없이 즉각 LLM 프롬프트에 이식됩니다.

```jsonc
{
  // name 은 Supervisor 주입(entry.name 정본). name=[a-z0-9_] — 채널 도출에 그대로 쓰이므로 언더스코어.
  "name": "indoor_air",
  "tools": [
    {
      "name": "activate_air_purifier",
      "description": "실내 공기청정기를 특정 운전 모드로 가동합니다.",
      "input_schema": { "mode": { "type": "string", "description": "운전 모드 — auto|turbo|sleep" } }
    }
  ],
  "events": [{ "type": "quality_changed" }],   // 채널 omnihub:event:ext:indoor_air:quality_changed 도출
  "context_contributions": [
    {
      "section_title": "실내 종합 공기질 상태 (Indoor Air Quality)",
      "slot": "current",                        // Supervisor가 redis_cache_key=omnihub:state:ext:indoor_air:current 도출
      "format_template": "미세먼지(PM2.5): {pm25}ug/m3 (등급: {pm25_grade}), CO2 농도: {co2}ppm, 환기 필요 여부: {ventilation_required}",
      "events": ["quality_changed"]             // 타입 참조(라우팅 맵)
    }
  ]
}
```

### External Tools Service

> 현재 등록 도구 = `search_local_places`(kakao 어댑터) 1종뿐. `mcp_brave_search` 는 **미구현 예시**(McpAdapter 미구현, `svc-ext-tools.md §4·§6`). `grpc` 는 운영 TCP — 코드 기본은 UDS 폴백(`svc-ext-tools.md §2`).

```jsonc
{
  "name": "ext-tools",
  "version": "1.0.0",
  "sockets": {
    "grpc": "ext-tools:50054"          // 운영 TCP — 코드 기본은 UDS 폴백
  },
  "tools": [
    {
      "name": "search_local_places",   // 현재 유일 등록 도구(kakao)
      "description": "세대 주변 장소를 검색한다(고정 호스트, svc-ext-tools §9).",
      "input_schema": {
        "query": { "type": "string", "description": "검색어 — 장소명 또는 업종 키워드" },
        "category": { "type": "string", "description": "카테고리 필터(약국|병원|마트|…)", "required": false },
        "radius_m": { "type": "integer", "description": "검색 반경(미터). 기본 2000, 최대 20000", "required": false }
      }
    },
    {
      "name": "mcp_brave_search",       // ⚠️ 미구현 예시 — McpAdapter 미구현
      "description": "Brave Search MCP 서버를 통해 웹 검색을 수행합니다.",
      "input_schema": { "query": { "type": "string", "description": "웹 검색어" } }
    }
  ],
  "events": [],
  "context_contributions": []
}
```

### Scheduler Service

코어 서비스 — `events[]`는 완성형 전체 채널(§3.2 노트 참조).

```json
{
  "name": "scheduler",
  "version": "1.0.0",
  "tools": [],
  "events": ["omnihub:event:automation:trigger_fired"],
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
    # 코어=완성형 채널 verbatim / 확장={type}→omnihub:event:ext:{name}:{type} 도출 (svc-agent.md §3)
    for channel in derive_manifest_event_channels(service_name, manifest.get("events", [])):
        await redis_subscriber.subscribe(channel)

### 5.2 Agent의 Agnostic Context Builder 프롬프트 조립 로직 (Fail-Safe & High Performance)
Agent는 매 LLM 요청 시 제어망 Redis 아웃바운드 쿼리 병목을 전면 회피하기 위해, 100% 인메모리 2단계 캐시(`self.extensions`)와 크래시 방지용 `SafeFormatter` 및 1000자 Prompt Overflow 가드레일을 결합하여 완벽한 실시간 동적 조립을 수행합니다.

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
- **한계 — 재기동 레이스**: 구 인스턴스가 완전히 종료되기 전 신 인스턴스가 manifest 를 재발행하는 **동시 재기동**에서는, 늦게 도착한 down 이 살아있는 서비스를 일시 해제할 수 있다(다음 manifest 재발행 시 복구). 순차 재시작(`docker compose up -d` 재기동)에서는 발생하지 않는다.

---

## 6. 서비스 기동 순서 의존성

서비스 기동 순서에 의존하지 않는다. 단, 아래 선결 조건을 충족해야 한다.

```
omnihub-redis (core-net, compose)
  └─ 모든 OmniHub 서비스의 depends_on: {condition: service_healthy} 의존성
```

Agent가 먼저 기동되어 `HGETALL omnihub:sys:services`로 기존 manifest를 복구하거나, 서비스가 먼저 기동되어 manifest를 등록하고 대기하는 양방향 모두 정상 동작한다.

---

## 7. 아키텍처 제약

- **소켓/주소 규칙:** 컨테이너 운영에서 서비스는 **TCP `service-name:port`**(컨테이너 네트워크 DNS)로 통신한다(전면 컨테이너화, `ipc-contracts.md §9`). 서비스는 bind한 실제 target을 `sockets.grpc`에 광고한다(코어=`{name}:{고정포트}`, 확장=`{name}:{OMNIHUB_LISTEN_PORT}`). **단 코어 ext-tools 는 코드 기본=UDS 폴백, 운영=TCP 핀**(`OMNIHUB_EXT_TOOLS_GRPC`, `svc-ext-tools.md §2`)이며 manifest `sockets.grpc` 절대경로=UDS / `host:port`=TCP 를 그대로 광고한다 — Agent 는 광고된 값을 dial 하므로 양쪽을 균일 처리.
- **이벤트 토픽 규칙:** `omnihub:event:ext:{name}:{event_type}` 형식을 따르며, `ipc-contracts.md`의 events.proto에 정의된 토픽만 사용한다.
- **단일 책임:** 서비스의 역할이 비대해지면 분리를 검토한다.
- **기동 및 Manifest 등록 엄격 시점 규칙**: 확장 서비스는 기동 시 gRPC 소켓 바인딩 및 Listening 상태가 **100% 완료된 직후**에 `HSET` 및 `PUBLISH`를 원자적으로 수행해야 합니다. (불완전 바인딩 상태에서의 Agent 연결 오류 차단)
- **Gateway 데이터 격리 1홉 규칙**: Gateway는 확장 서비스 데이터를 획득하기 위해 Agent를 우회하거나 의존할 수 없으며, 외부 REST API 및 WebSocket 브로드캐스트용 모든 데이터는 제어망 Redis 공유 캐시로부터 **다이렉트 1홉(Direct HGETALL)**으로 획득하여 성능 격리와 장애 전파 차단을 달성해야 합니다.

---

## 8. 확장 개발 계약 (개발자 통합 뷰 — 3축)

확장 서비스 개발자가 알아야 할 인터페이스는 **딱 3축**이다. 확장은 **Redis도, 코어 서비스도 직접 모른다** — 아래 ②(relay)와 ③(공통 도구 proto)만 구현하고 ①(주입 env)만 읽으면 된다. (각 항목의 **정본**은 우측 출처 — 본 절은 흩어진 규칙의 개발자용 통합 뷰이며 와이어 세부는 정본을 따른다.)

### 8.1 축 ① — 고정 환경변수 (런타임 입력, 읽기 전용)

Supervisor가 컨테이너 생성 시 주입하는 **예약 env**(고정 변수명, 사용자·벤더 불가침). 확장은 기동 시 **읽기만** 한다. 정본 = `extension-lifecycle.md §7.3`.

| 변수 | 의미 | 개발 규칙 |
|---|---|---|
| `OMNIHUB_EXT_TOKEN` | Supervisor 발급 신원 토큰(claim=canonical `service_name`) | relay 호출 metadata `x-ext-token`에 **그대로 첨부**(직접 파싱·검증 불요) |
| `OMNIHUB_RELAY_GRPC` | relay gRPC 엔드포인트(예 `relay:50055`, ext-net service-name:port) | 축 ② relay 클라이언트 dial 타깃 |
| `OMNIHUB_LISTEN_PORT` | Supervisor 할당 포트 | 축 ③ 자기 gRPC 서버 **바인딩 포트** |
| (`env_schema` 선언 키) | 자기 운영 입력값(API 키 등, §7.1) | 카탈로그 `env_schema` 선언 키만 주입됨. 예약 변수명과 충돌 금지(`extension-lifecycle.md §8.5`) |

### 8.2 축 ② — relay gRPC (아웃바운드 · 확장 = 클라이언트)

Redis 직접 접근 대신 **`relay`의 좁은 API로만** 비동기 쓰기(D20·`extension-lifecycle.md §5`). 정본 = `packages/proto/relay.proto`(`RelayService`).

- **호출**: `PublishState(slot, state)`(상태 Hash 전체 교체) · `EmitEvent(type, payload)`(휘발 사건, `Struct`) · `Heartbeat()`(liveness — 미호출 시 `sys:health:{name}` TTL 만료로 dead 판정).
- **신원**: 모든 호출에 `OMNIHUB_EXT_TOKEN`을 metadata `x-ext-token`으로 첨부. **키 prefix(`{name}`)는 relay가 토큰에서 강제 도출** → 확장이 페이로드에 이름을 적어도 무시(범위 밖 키는 이름조차 못 댐, §5).
- **가드**: relay 페이로드 크기 상한 = **64 KiB**(Struct 직렬화 wire 바이트, `services/relay/config.go` `defaultPayloadMaxBytes`·설정 노브, 초과 시 `INVALID_ARGUMENT`) · `slot`은 charset 검증 · **Redis 키 컨벤션 비의존**(relay가 흡수). ※ 이는 **컨텍스트 프롬프트 1,000자 가드**(`build_dynamic_extension_context`, Agent 측 prompt overflow 방어, §5.2)와 **별개** — 혼동 금지.

### 8.3 축 ③ — 자기 명령 실행 gRPC (인바운드 · 확장 = 서버)

도구를 노출하는 확장은 **개별 `.proto`를 만들지 않고** 공통 인터페이스를 상속 구현(§3.3 Common Tool Protocol). 정본 = `packages/proto/ext-tools.proto`(`ExtToolsService.CallTool`).

- **구현**: `ExtToolsService.CallTool` 단일 RPC만 구현. 노출 도구·파라미터는 manifest `tools[]`로 선언(§3).
- **바인딩(컨테이너 특수화)**: **`OMNIHUB_LISTEN_PORT`에 TCP 바인딩**. 컨테이너는 netns가 분리돼 UDS 공유 불가 → 확장은 §7(§410)의 "bind한 실제 target 광고" 규칙에 따라 **service-name:port TCP가 운영 norm**(컨테이너 확장 경로 한정 — `ipc-contracts.md §9`. 단 코어 ext-tools 는 코드 기본=UDS 폴백/운영=TCP 이중 규약, §3.3·`svc-ext-tools.md §2`). 주소(`sockets.grpc="{name}:{port}"`)는 **Supervisor가 광고**하므로 확장이 직접 `sys:services`에 쓰지 않는다.
- **호출자**: **Agent가 직접 dial**(CallTool은 **relay 미경유** — 동기 핫패스, `extension-lifecycle.md §7`).
- **기동 시점**: 소켓 바인딩·Listening 100% 완료 후에야 ready(§7 엄격 시점 규칙). Supervisor가 레코드 기록 → 확장 기동 → `heartbeat`로 readiness 표시.

### 8.4 방향·격리 요약

```
                  ① env 읽기 (OMNIHUB_EXT_TOKEN·RELAY_GRPC·LISTEN_PORT + env_schema)
                     │
 [Agent] ─CallTool(직접 dial, relay 미경유)─▶ [확장] ─relay.{PublishState/EmitEvent/Heartbeat}(+x-ext-token)─▶ [relay] ─▶ Redis
   인바운드 ③ (확장=서버, TCP :OMNIHUB_LISTEN_PORT)        아웃바운드 ② (확장=클라이언트, OMNIHUB_RELAY_GRPC)
```

- **③ = 동기 명령**(Agent→확장), **② = 비동기 상태/이벤트**(확장→Redis 중계) — 경로 완전 분리.
- 확장이 **보는 것**: 주입 env(①) · relay(②) · 공통 도구 proto(③) **뿐**. **못 보는 것**: Redis·코어 서비스(라우트 자체 없음 §7.3) · 다른 확장의 키 영역(토큰 신원으로 차단).
- **남은 와이어 미결**: 신원 토큰 형식·서명 알고리즘(JWT vs HMAC — `extension-lifecycle.md §337`). 그 외 3축은 계약 확정.

