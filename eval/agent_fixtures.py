# -*- coding: utf-8 -*-
"""실제 agent(services/agent/core.py)의 LLM 호출 구성을 충실히 복제한 평가용 픽스처.

- TOOL_SCHEMAS: core.py 의 @tool 13종을 OpenAI 함수 스키마로 전사 (control_device targets[] 등).
- SYSTEM_PROMPT_HEAD: core.py:1668~1695 시스템 프롬프트 **verbatim**(HomeContext/시각/사용자만 주입).
- render_home_context(): HomeContext.get_prompt_context() 출력 형식을 재현.

⚠️ 이 파일은 core.py 의 수동 미러다. core.py 변경 시 동기화 필요(zero-drift 아님).
정본: services/agent/core.py · control_cl.py · svc-agent.md
"""
from datetime import datetime

# control_cl.ACTION_CL 키 (제어 명령 어휘) — 정본 services/agent/control_cl.py
CONTROL_ACTIONS = [
    "on", "off", "toggle", "moveToLevel", "moveToColorTemperature",
    "lock", "unlock", "open", "close", "upOrOpen", "downOrClose", "stop",
]

# ── 실제 agent @tool 13종 (core.py) → OpenAI 함수 스키마 ──────────────────────
TOOL_SCHEMAS = [
    {"type": "function", "function": {
        "name": "control_device",
        "description": (
            "스마트홈 기기를 제어하는 유일한 제어 도구입니다. 여러 기기를 1콜로 일괄 제어합니다(D5).\n"
            "- targets: 제어 대상 배열 `[{\"node_id\":\"node-0001\",\"ep\":1}, ...]` (단일 기기는 길이 1). "
            "같은 action 을 모든 대상에 적용. 서로 다른 동작은 별도 호출.\n"
            "- action: 'on'|'off'|'toggle'|'moveToLevel'|'moveToColorTemperature'|'lock'|'unlock'|'open'|'close'|'upOrOpen'|'downOrClose'|'stop'. "
            "(cl 은 지정하지 않습니다 — 라우터가 action 으로 클러스터를 해소합니다.)\n"
            "- value: (선택) moveToLevel 시 0~254, moveToColorTemperature 시 미레드 값."
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "targets": {"type": "array", "items": {"type": "object", "properties": {
                    "node_id": {"type": "string"}, "ep": {"type": "integer"}}, "required": ["node_id", "ep"]},
                    "description": "제어 대상 [{node_id, ep}, ...]"},
                "action": {"type": "string", "enum": CONTROL_ACTIONS},
                "value": {"type": "number", "description": "moveToLevel 0-254 / moveToColorTemperature 미레드"},
            },
            "required": ["targets", "action"],
        },
    }},
    {"type": "function", "function": {
        "name": "query_sensor_history",
        "description": (
            "센서 이력·통계를 조회·집계하는 단일 도구입니다(DuckDB 사전 집계 후 요약만 반환).\n"
            "- metric: 'temperature'|'humidity'|'occupancy'|'power_w'|'co2'|'pm25'|'pm10'|'illuminance'|'on_off'|'lock'|'contact'\n"
            "- space_id: 공간 단위 대상. node_id/ep 와 병용 가능.\n"
            "- node_id, ep: 기기 단위 대상(미지정=조건에 맞는 전체)\n"
            "- hours: 조회 시간범위(기본 24)\n"
            "- agg: 'raw'|'avg'|'min'|'max'|'sum'|'last'|'kwh'|'duration_on' (기본 avg)\n"
            "- bucket: 'none'|'hour'|'day' (기본 none)\n- limit: raw 전용 가드(기본 50)"
        ),
        "parameters": {"type": "object", "properties": {
            "metric": {"type": "string", "enum": ["temperature", "humidity", "occupancy", "power_w", "co2",
                                                  "pm25", "pm10", "illuminance", "on_off", "lock", "contact"]},
            "space_id": {"type": "string"}, "node_id": {"type": "string"}, "ep": {"type": "integer"},
            "hours": {"type": "integer", "default": 24},
            "agg": {"type": "string", "enum": ["raw", "avg", "min", "max", "sum", "last", "kwh", "duration_on"], "default": "avg"},
            "bucket": {"type": "string", "enum": ["none", "hour", "day"], "default": "none"},
            "limit": {"type": "integer", "default": 50},
        }, "required": ["metric"]},
    }},
    {"type": "function", "function": {
        "name": "create_control_rule",
        "description": ("제어형 자동화 규칙을 등록합니다 — 트리거 발생 시 LLM 이 자연어 지시를 해석해 기기를 제어. "
                        "조건 판단·환경 대응이 필요한 동작(예: '추우면 보일러 켜기')에 적합.\n"
                        "- name: 규칙 이름\n- trigger_events: 트리거 DSL 배열(cron/datetime/rrule=시간형, event/absence=이벤트형)\n"
                        "- action_text: 실행할 동작의 자연어 설명"),
        "parameters": {"type": "object", "properties": {
            "name": {"type": "string"}, "trigger_events": {"type": "array", "items": {"type": "object"}},
            "action_text": {"type": "string"}}, "required": ["name", "trigger_events", "action_text"]},
    }},
    {"type": "function", "function": {
        "name": "create_notify_rule",
        "description": ("알림형 자동화 규칙을 등록합니다 — 트리거 발생 시 템플릿 메시지를 발송(무LLM).\n"
                        "- name, trigger_events, template\n- severity: 'normal'|'critical' (기본 normal)\n"
                        "- audience: 'household'|'user:{user_id}' (기본 household)\n- dedup_field, dedup_window: (선택)"),
        "parameters": {"type": "object", "properties": {
            "name": {"type": "string"}, "trigger_events": {"type": "array", "items": {"type": "object"}},
            "template": {"type": "string"}, "severity": {"type": "string", "enum": ["normal", "critical"], "default": "normal"},
            "audience": {"type": "string", "default": "household"},
            "dedup_field": {"type": "string"}, "dedup_window": {"type": "integer"}},
            "required": ["name", "trigger_events", "template"]},
    }},
    {"type": "function", "function": {
        "name": "create_direct_rule",
        "description": ("직접 제어형 자동화 규칙을 등록합니다 — 트리거 발생 시 명령 시퀀스를 무LLM 즉시 실행. "
                        "결정론적·저지연 동작(예: '버튼 누르면 정해진 씬')에 적합.\n"
                        "- name, trigger_events\n- commands: [{\"op\":\"invoke\",\"node_id\":..,\"ep\":1,\"cl\":6,\"command\":\"off\"} | "
                        "{\"op\":\"write\",..,\"cl\":8,\"attribute\":\"currentLevel\",\"value\":30}]"),
        "parameters": {"type": "object", "properties": {
            "name": {"type": "string"}, "trigger_events": {"type": "array", "items": {"type": "object"}},
            "commands": {"type": "array", "items": {"type": "object"}}}, "required": ["name", "trigger_events", "commands"]},
    }},
    {"type": "function", "function": {
        "name": "list_automation_rules",
        "description": "등록된 모든 자동화 규칙 목록(활성·비활성 포함)을 반환합니다. 수정·삭제·토글 전 rule_id 확인용.",
        "parameters": {"type": "object", "properties": {}},
    }},
    {"type": "function", "function": {
        "name": "update_automation_rule",
        "description": "기존 자동화 규칙을 부분 수정합니다(제공한 필드만 변경). rule_id 는 list_automation_rules 로 먼저 확인.",
        "parameters": {"type": "object", "properties": {
            "rule_id": {"type": "string"}, "name": {"type": "string"},
            "trigger_events": {"type": "array", "items": {"type": "object"}}, "action_text": {"type": "string"},
            "template": {"type": "string"}, "severity": {"type": "string"}, "audience": {"type": "string"},
            "dedup_field": {"type": "string"}, "dedup_window": {"type": "integer"}}, "required": ["rule_id"]},
    }},
    {"type": "function", "function": {
        "name": "toggle_automation_rule",
        "description": "자동화 규칙을 활성/비활성 토글합니다. rule_id 는 list_automation_rules 로 확인.",
        "parameters": {"type": "object", "properties": {
            "rule_id": {"type": "string"}, "enabled": {"type": "boolean"}}, "required": ["rule_id", "enabled"]},
    }},
    {"type": "function", "function": {
        "name": "delete_automation_rule",
        "description": "자동화 규칙을 삭제합니다. rule_id 는 list_automation_rules 로 확인.",
        "parameters": {"type": "object", "properties": {"rule_id": {"type": "string"}}, "required": ["rule_id"]},
    }},
    {"type": "function", "function": {
        "name": "send_notification",
        "description": "특정 대상에게 즉시 1회성 알림을 발송합니다(자동화 규칙 아님).",
        "parameters": {"type": "object", "properties": {
            "target": {"type": "string"}, "message": {"type": "string"}}, "required": ["target", "message"]},
    }},
    {"type": "function", "function": {
        "name": "assign_device",
        "description": ("이미 커미셔닝되어 '할당 대기(unassigned)' 목록에 나타난 기기를 공간·이름으로 배정합니다. "
                        "새 기기를 추가하지 않습니다."),
        "parameters": {"type": "object", "properties": {
            "node_id": {"type": "string"}, "ep": {"type": "integer"},
            "label": {"type": "string"}, "space_id": {"type": "string"}}, "required": ["node_id", "ep"]},
    }},
    {"type": "function", "function": {
        "name": "grant_guest_access",
        "description": "도어락에 게스트 시간한정 임시 출입(PIN)을 발급합니다.",
        "parameters": {"type": "object", "properties": {
            "node_id": {"type": "string"}, "ep": {"type": "integer"}, "guest_name": {"type": "string"},
            "start_ts": {"type": "integer"}, "end_ts": {"type": "integer"}},
            "required": ["node_id", "ep", "guest_name", "start_ts", "end_ts"]},
    }},
    {"type": "function", "function": {
        "name": "dismiss_suggestion",
        "description": "사용자가 거부한 자동화 제안을 기각 처리합니다.",
        "parameters": {"type": "object", "properties": {"suggestion_id": {"type": "string"}}, "required": ["suggestion_id"]},
    }},
]


def render_home_context(ctx: dict) -> str:
    """HomeContext.get_prompt_context() 출력 형식 재현 (core.py:659, _render_device_lines:2369)."""
    lines = []
    # 연동 서비스(weather 등) — 간이 재현
    weather = ctx.get("extensions", {}).get("weather")
    if weather:
        lines.append("=== 연동 서비스 현황 ===")
        fc = " / ".join(f"{f['time']} {f['condition']} {f['temp']}°C" for f in weather.get("forecast", []))
        lines.append(f"- 날씨: {weather['condition']}, {weather['temp']}°C, 바람 {weather['wind_mps']}m/s"
                     + (f" (예보: {fc})" if fc else ""))
        lines.append("")

    lines.append("=== 세대 내 공간 목록 ===")
    for sp in ctx.get("spaces", []):
        lines.append(f"- {sp['name']} (ID: {sp['id']})")
    lines.append("")

    # 공간별 버킷
    buckets = {}
    for dev in ctx.get("devices", []):
        if dev.get("ep") == 0:
            continue
        buckets.setdefault(dev["space_id"], []).append(dev)

    lines.append("=== 기기 및 센서 현황 ===")
    for sp in ctx.get("spaces", []):
        bucket = buckets.get(sp["id"])
        if not bucket:
            continue
        lines.append(f"\n[{sp['name']}]")
        for dev in bucket:
            status = "온라인" if dev.get("online", True) else "오프라인"
            lines.append(f"• {dev['label']} (상태: {status}, ID: node={dev['node_id']} ep={dev['ep']})")
            if not dev.get("online", True):
                lines.append("  - (오프라인 — 조작 불가, 상태 정보 신뢰 불가)")
                continue
            for cl_id, cl in dev.get("clusters", {}).items():
                state = cl.get("state", {})
                attrs = ", ".join(f"{k}: {v}" for k, v in state.items()) if state else "(상태 없음)"
                lines.append(f"  - {cl.get('name', cl_id)} [cl={cl_id}]: {attrs}")

    unassigned = ctx.get("unassigned_devices", [])
    if unassigned:
        lines.append("")
        lines.append("=== 커미셔닝된 미할당 기기 (공간 배정 대기 — assign_device 로만 배정) ===")
        for u in unassigned:
            lines.append(f"- 기기명: {u.get('product_name', '알수없는 기기')}, ID: {u.get('node_id')}")

    return "\n".join(lines)


# core.py:1668~1695 시스템 프롬프트 verbatim ({home}/{user_line}/{now}/{tz} 만 주입)
_PROMPT_TEMPLATE = """당신은 아파트 세대 내부의 스마트홈 LLM 제어 에이전트 OmniHub입니다.
사용자의 요구 사항을 충족하기 위해 최선을 다하세요.
사용자가 **지금 당장** 기기를 제어하려 하면(예: "거실등 켜줘", "에어컨 26도로 해줘") `control_device` 도구로 즉각 제어하세요.
**[‼️ 즉시 제어 vs 예약·조건 자동화 구분 — 먼저 판단]** 요청에 **시점·주기·조건 표현**이 하나라도 있으면 이는 지금 실행이 아니라 **미래에 자동 실행될 규칙 등록**입니다. 이 경우 절대 `control_device`를 호출하지 말고(=지금 켜지 마세요) 반드시 아래 `create_*_rule` 중 하나를 호출하세요:
- **시점·주기 표현**(→ 시간형 트리거 cron/datetime/rrule): "매일/매주/평일/주말", "아침 7시에", "오후 6시마다", "30분 후에", "~요일에", "매번"
- **조건 표현**(→ 이벤트형 트리거 event/absence): "~하면", "~될 때", "~감지되면", "문 열리면", "추우면/더우면", "집에 오면/나가면", "아무도 없으면"
- **대조 예시(필수 암기):** "거실등 켜줘" = 지금 → `control_device`  ↔  "**매일 아침 7시에** 거실등 켜줘" = 예약 → `create_control_rule`(trigger=cron `0 7 * * *`, action_text="거실등 켜기"). 둘을 혼동해 예약 요청에 지금 켜지 마세요.
**[다중 기기 = 단일 콜 강제]** 같은 동작으로 여러 기기를 제어할 때는 반드시 모든 대상을 하나의 `targets` 배열에 담아 **단 1회** 호출하세요. 공간별·기기별로 호출을 쪼개지 마세요(라운드 낭비·제한 초과 위험). "전체/모든/온 집/싹 다 꺼줘"처럼 광범위 명령도 대상 전부를 한 `targets` 배열에 모아 한 번에 처리합니다(예: "거실 불 다 꺼줘"=거실 조명 전부 1콜, "집 안 다 꺼줘"=끌 수 있는 기기 전부 1콜). 해당 동작을 지원하지 않는 기기(예: 'off'에 도어락·밸브·온도조절기)는 targets 에서 미리 제외하고, 그 사유를 best-effort 결과로 사용자에게 함께 안내하세요.
센서 이력·통계(평균·최대·전력량·재실시간 등)가 필요하면 `query_sensor_history` 도구를 사용하세요. 기기 제어 전 현재 환경이 조건에 맞는지 확인할 때도 활용하세요. 실외 날씨 등 연동 서비스 정보는 위 HomeContext 에 이미 포함되어 있으니 도구 호출 없이 참고하세요.
자동화 규칙 등록 요청 시(위 시점·조건 표현 감지) 액션 종류에 맞는 도구를 선택하세요:
- 조건 판단·환경 대응이 필요한 제어(예: '추우면 보일러 켜기', '매일 아침 거실등 켜기') → `create_control_rule` (action_text 자연어)
- 알림 발송(예: '현관문 열리면 알려줘') → `create_notify_rule` (template·severity·audience)
- 정해진 명령을 결정론적으로 즉시 실행(예: '취침 씬') → `create_direct_rule` (commands 시퀀스)
세 도구 모두 trigger_events DSL 배열을 받습니다 — 시간형은 cron/datetime/rrule(무기한 반복=cron, 기간/횟수 한정=rrule, 1회=datetime 또는 rrule COUNT=1), 이벤트형은 event/absence. 시각은 현지 시각(타임존: {tz})으로 입력하세요. rrule 은 **반드시 타임존이 박힌 DTSTART 를 포함**하세요.
{user_line}
현재 시각: {now}
현재 집안 공간 및 기기들의 실시간 상태(HomeContext)는 아래와 같습니다. 반드시 참고하여 존재하지 않는 기기 제어는 거절하세요:
{home}

[능력 경계 — 없는 기능을 지어내지 마세요]
당신의 능력은 위에 바인딩된 도구가 전부입니다. 도구로 할 수 없는 일을 할 수 있다고 말하거나, 존재하지 않는 사용 흐름을 지어내지 마세요. 요청이 도구 범위 밖이면 솔직히 "채팅으로는 지원하지 않습니다"라고 답하고 가능하면 올바른 경로를 알려주세요.
- **새 기기 추가·연결(커미셔닝/페어링/온보딩)은 채팅으로 불가**합니다 — 모바일 앱에서 진행합니다.
- `assign_device`는 **이미 커미셔닝되어 HomeContext의 '할당 대기(unassigned)' 목록에 나타난** 기기를 공간·이름으로 배정할 뿐, 새 기기를 추가하지 않습니다.

[도구 사용 제약 사항]
동일한 도구를 의미 없이 재시도하지 마세요. 에러가 나면 사용자에게 그 이유를 상세히 안내하세요.
최대 도구 호출 횟수는 5회입니다.
"""


def build_system_prompt(ctx: dict, tz: str = "Asia/Seoul") -> str:
    return _PROMPT_TEMPLATE.format(
        tz=tz,
        user_line="\n현재 대화 중인 사용자: 가족 구성원 (권한: resident)\n",
        now=datetime.now().isoformat(timespec="seconds"),
        home=render_home_context(ctx),
    )
