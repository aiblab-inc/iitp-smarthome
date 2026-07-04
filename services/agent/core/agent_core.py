"""agent_core — AgentCore + ChatState/AutomationState + 검증기·전역싱글턴·ext-tool 헬퍼.
core.py 순수 분해(로직 불변). home_context + leaf import."""
import os
import sys
import re
import json
import uuid
import duckdb
import grpc
from datetime import datetime, timezone
from typing import Dict, List, Any, Optional, Annotated
from google.protobuf.struct_pb2 import Struct
from google.protobuf.json_format import MessageToDict
from langchain_openai import ChatOpenAI
from langchain_core.messages import SystemMessage, AIMessage, ToolMessage
from langchain_core.tools import tool
from langgraph.graph import StateGraph, END
from langgraph.graph.message import add_messages
from typing_extensions import TypedDict

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../../packages/shared-py")))
from omnihub_shared.proto import gateway_pb2, matter_pb2
from omnihub_shared.proto import ext_tools_pb2, ext_tools_pb2_grpc
from omnihub_shared.logger import get_logger
import db
import metrics  # P2a Part2 — 파이프라인 스테이지 타이밍(AGENT_METRICS 게이팅, 순수 감싸기)

from core.home_context import (
    HomeContext,
    _SENSOR_METRICS, _SENSOR_BINARY, _SENSOR_AGGS, _SENSOR_BUCKETS, _SENSOR_UNIT,
)
from core.matter_io import _build_invoke_params, _build_write_value, _set_write_value, SafeFormatter
from core.grpc_targets import DUCKDB_PATH, LOCAL_TZ, REDIS_SOCKET
# control action → cluster ID 단일 정본 (D25 §25.5-c) — fast_path 와 공유(control_cl.py).
from control_cl import ACTION_CL, WRITE_ATTR

log = get_logger("agent")  # 규약: service="agent" 단일 (CLAUDE.md 로깅 규격)


# ── ext-tools 통일 에러 계약 (svc-ext-tools.md §5.1·§5.2, D23-5 E2) ────────────────
# 와이어는 error=닫힌 코드 + result.detail(선택)만 운반하고, Agent가 코드→retriable을 도출해
# 최종 ToolMessage {ok:false, error_code, message, retriable}를 조립한다(proto 무변경).
_EXT_MAX_RESULT_CHARS = 4000  # §5.2 결과 직렬화 하드 캡 (MCP·미지 어댑터 컨텍스트 범람 백스톱)
_EXT_RETRIABLE = {
    "invalid_args": True,         # 수정 후 재시도 가능 (detail로 1왕복 자가수정)
    "timeout": True,              # 멱등 GET 데드라인 (E1)
    "delivery_uncertain": False,  # 비멱등(POST/webhook) timeout — blind 재호출 금지
    "rate_limited": True,         # 지연 후 재시도
    "auth_failed": False,         # 외부 401
    "blocked_url": False,         # SSRF 차단
    "unknown_method": False,      # 미등록 어댑터
    "unavailable": False,         # 서비스 사망 (통상 도구 미노출로 도달 전)
}
_EXT_ERROR_DEFAULT_MSG = {
    "invalid_args": "인자 검증에 실패했습니다.",
    "timeout": "요청 시간이 초과되었습니다.",
    "delivery_uncertain": "전달 여부를 확인할 수 없습니다(재시도 금지).",
    "rate_limited": "요청 한도를 초과했습니다.",
    "auth_failed": "외부 서비스 인증에 실패했습니다.",
    "blocked_url": "차단된 URL입니다.",
    "unknown_method": "미등록 메서드입니다.",
    "unavailable": "서비스를 사용할 수 없습니다.",
}


def _ext_retriable(error_code: str) -> bool:
    """닫힌 taxonomy → retriable 도출 (§5.1). upstream_http_{status}는 5xx만 재시도."""
    if error_code in _EXT_RETRIABLE:
        return _EXT_RETRIABLE[error_code]
    if error_code.startswith("upstream_http_"):
        try:
            status = int(error_code.rsplit("_", 1)[1])
            return 500 <= status < 600
        except (ValueError, IndexError):
            return False
    if error_code == "upstream_error":  # 일시적 외부 연결 오류
        return True
    return False  # 미지 코드는 보수적으로 비재시도


def _struct_to_pydict(struct) -> dict:
    """protobuf Struct → 네이티브 파이썬 dict (중첩 Struct/ListValue 재귀 변환).

    dict(struct) 는 최상위만 푸는 얕은 변환이라 중첩 리스트가 protobuf ListValue 로 남아
    json.dumps 가 'Object of type ListValue is not JSON serializable' 로 실패한다(Kakao
    search_local_places 약국 목록이 LLM 에 전달되지 못한 원인, 라이브 E2E 2026-06-23).
    MessageToDict 는 Struct/ListValue/Value 를 재귀적으로 dict/list/스칼라로 변환한다.
    """
    return MessageToDict(struct)


def _build_ext_tool_message(ok: bool, result: dict, error_code: str) -> str:
    """CallTool 응답 → LLM ToolMessage 문자열 (§5.1 실패 계약 / §5.2 결과 캡)."""
    if ok:
        payload = json.dumps(result, ensure_ascii=False)
        if len(payload) > _EXT_MAX_RESULT_CHARS:
            # P11(plan-agent-prompt-tuning) — 단순 절단은 깨진 JSON 을 LLM 에 전달해 파편 오해·
            # 재호출을 유발한다. 유효 JSON 래퍼로 감싼다(§5.2 — 총 길이는 캡 언저리 유지).
            payload = json.dumps(
                {"truncated": True,
                 "notice": f"결과가 {_EXT_MAX_RESULT_CHARS}자를 초과해 앞부분만 표시합니다",
                 "partial": payload[:_EXT_MAX_RESULT_CHARS - 200]},
                ensure_ascii=False)
        return payload
    code = error_code or "upstream_error"
    detail = result.get("detail") if isinstance(result, dict) else None
    return json.dumps(
        {
            "ok": False,
            "error_code": code,
            "message": detail or _EXT_ERROR_DEFAULT_MSG.get(code, code),
            "retriable": _ext_retriable(code),
        },
        ensure_ascii=False,
    )


def _tool_sig(name: str, args: dict) -> str:
    """(도구명, 인자) → 안정적 시그니처. 키 순서 무관(sort_keys), 직렬화 불가 값은 str 폴백."""
    try:
        argstr = json.dumps(args, sort_keys=True, ensure_ascii=False, default=str)
    except Exception:
        argstr = str(args)
    return f"{name}::{argstr}"


def _prior_tool_sigs(messages: list) -> dict:
    """메시지 이력 → 이미 실행된 (도구,인자) 시그니처 → 결과 문자열 맵.

    AIMessage.tool_calls(name/args/id) 와 대응하는 ToolMessage(tool_call_id/content) 를
    짝지어 만든다. tool-loop 가드(동일 호출 반복 차단, _action_node)의 근거.
    """
    id_to_sig = {}
    for m in messages:
        for tc in getattr(m, "tool_calls", None) or []:
            try:
                id_to_sig[tc["id"]] = _tool_sig(tc["name"], tc["args"])
            except (KeyError, TypeError):
                continue
    sig_to_result = {}
    for m in messages:
        tcid = getattr(m, "tool_call_id", None)
        if tcid and tcid in id_to_sig:
            sig_to_result[id_to_sig[tcid]] = str(getattr(m, "content", ""))
    return sig_to_result


def make_ext_tool(service_name: str, tool_spec: dict, socket_path: str):
    """Extension manifest의 tools[] 항목 하나로부터 LangGraph StructuredTool 생성."""
    from langchain_core.tools import StructuredTool
    from pydantic import create_model, Field

    name = tool_spec["name"]
    description = tool_spec.get("description", f"{service_name}에서 제공하는 {name} 도구")
    input_schema = tool_spec.get("input_schema", {})

    # P10(plan-agent-prompt-tuning) — input_schema 정본 = 확장형(extension-contract §3.1):
    #   {이름: {"type": "string", "description": "...", "required": false}}
    # description 은 LLM 도구 스키마로 그대로 투사(구 평면형은 인자명=설명이라 정보 0),
    # required=false 는 Optional 필드로 선언(선택 인자를 필수로 오선언하던 결함 해소).
    # 평면형 문자열({이름: "string"})은 방어 수용만 한다(설명·선택 손실 — 정본 아님).
    type_map = {"string": str, "integer": int, "number": float, "boolean": bool, "object": dict}
    field_defs = {}
    for k, v in input_schema.items():
        if isinstance(v, dict):
            typ = type_map.get(v.get("type", "string"), str)
            desc = v.get("description") or k
            if v.get("required", True):
                field_defs[k] = (typ, Field(..., description=desc))
            else:
                field_defs[k] = (Optional[typ], Field(default=None, description=desc))
        else:
            field_defs[k] = (type_map.get(v, str), Field(..., description=k))
    if not field_defs:
        field_defs = {"_unused": (str, Field(default="", description="no params"))}
    ArgsModel = create_model(f"_Ext_{service_name}_{name}", **field_defs)

    def _fn(**kwargs) -> str:
        # manifest sockets.grpc 자기서술 규약: 절대경로=UDS, host:port=TCP
        target = f"unix:{socket_path}" if socket_path.startswith("/") else socket_path
        channel = grpc.insecure_channel(target)
        try:
            stub = ext_tools_pb2_grpc.ExtToolsServiceStub(channel)
            args_struct = Struct()
            # 미지정 선택 인자(None)는 와이어에서 생략 — null 전송은 어댑터 파서에 따라 깨질 수 있음.
            args_struct.update({k: v for k, v in kwargs.items() if k != "_unused" and v is not None})
            req = ext_tools_pb2.CallToolRequest(method=name, args=args_struct)
            resp = stub.CallTool(req, timeout=10.0)
            return _build_ext_tool_message(resp.ok, _struct_to_pydict(resp.result), resp.error)
        except grpc.RpcError as e:
            # 전송 계층 오류(서비스 도달 불가, E6). Agent가 통상 health 게이팅하나 백스톱.
            log.warning("ext-tool RPC 실패", ext=service_name, tool=name, code=str(e.code()))
            return _build_ext_tool_message(False, {"detail": f"{service_name}.{name} 호출 실패: {e.code().name}"}, "unavailable")
        except Exception as e:
            log.warning("ext-tool 호출 예외", ext=service_name, tool=name, err=str(e))
            return _build_ext_tool_message(False, {"detail": f"{service_name}.{name} 연결 오류: {str(e)}"}, "unavailable")
        finally:
            channel.close()

    return StructuredTool.from_function(func=_fn, name=name, description=description, args_schema=ArgsModel)

class ChatState(TypedDict):
    # add_messages 리듀서로 누적(필수): 없으면 LangGraph 가 매 노드마다 messages 를 덮어써
    # 멀티라운드 도구 대화에서 맥락(원 질문·이전 도구 결과)이 소실된다(라이브 E2E 2026-06-23).
    messages: Annotated[List[Any], add_messages]
    tool_call_count: int  # action 라운드 수 기준; 5라운드 초과 시 강제 종료 (R12). 카운터라 리듀서 없음(덮어쓰기가 정상)
    current_user_id: str
    current_user_name: str
    current_user_scopes: List[str]  # N8 — auth scope[](role 폐기). 도구 인가 판단(모델 A).
    # P2(plan-agent-prompt-tuning) — 턴 시작 시 스냅샷을 state 로 운반해 llm→action 라운드 간 재사용.
    # automation §220 과 동일 패턴: 라운드마다 재조회하면 프롬프트가 흔들려 KV-cache 무효 + 도구
    # 결과와 컨텍스트 불일치. 미주입(레거시 호출·구 체크포인트) 시 _llm_node 가 현재값으로 폴백.
    home: str         # HomeContext 프롬프트 스냅샷
    suggestions: str  # 대기 자동화 제안 블록 스냅샷(없으면 빈 문자열)


# automation_graph 전용 상태 (svc-agent.md §220) — 무인 자동화 실행은 chat 과 별도 그래프다.
# 룰 컨텍스트(rule_id·trigger)와 트리거 시점 HomeContext 스냅샷(home)을 타입 상태로 운반한다
# (messages·tool_call_count 는 LangGraph 메시지/폭주차단 머신 공용). 등록시점 인가라 user scope 불요(§305).
class AutomationState(TypedDict):
    messages: Annotated[List[Any], add_messages]  # ChatState 와 동일 — 누적 필수(맥락 소실 방지)
    tool_call_count: int
    rule_id: str
    trigger: dict
    home: str  # HomeContext 프롬프트 스냅샷 (트리거 시점 고정 — 그래프 실행 중 재조회하지 않음)


# ── 도구 인가 (모델 A — 단일 거주자 계층 + critical, D9 §2·G1) ──────────────────
_SCOPE_RESIDENT = "omnihub:resident"
_SCOPE_CRITICAL = "omnihub:critical"
# chat 도구 → 필요 scope. 미등재 도구(query_sensor_history·list_automation_rules·
# dismiss_suggestion·ext 도구)는 무검사(L1-open). automation_graph(무인)는 등록시점 인가(§305)라 스킵.
_TOOL_REQUIRED_SCOPE: Dict[str, str] = {
    "control_device":         _SCOPE_RESIDENT,
    "create_control_rule":    _SCOPE_RESIDENT,
    "create_notify_rule":     _SCOPE_RESIDENT,
    "create_direct_rule":     _SCOPE_RESIDENT,
    "update_automation_rule": _SCOPE_RESIDENT,
    "toggle_automation_rule": _SCOPE_RESIDENT,
    "delete_automation_rule": _SCOPE_RESIDENT,
    "send_notification":      _SCOPE_RESIDENT,
    "assign_device":          _SCOPE_RESIDENT,
    "grant_guest_access":     _SCOPE_CRITICAL,
}

# control_device action→cl 정본은 control_cl.ACTION_CL(상단 import) — fast_path 와 단일 출처 공유(D25 §25.5-c).



# ── 자동화 규칙 등록 공통 (create_*_rule 3종, db-schema §3.1 정본) ───────────────
_TRIGGER_TYPES = {"cron", "datetime", "rrule", "event", "absence"}
_TIME_TRIGGER_TYPES = {"cron", "datetime", "rrule"}          # Scheduler 소관(게이팅 대상)
_COMPARISONS = {"EQUAL", "GREATER_OR_EQUAL", "LESS_OR_EQUAL", "RANGE"}
_AUDIENCES_PREFIX = "user:"


def _sync_redis_publish(channel: str, message: str) -> None:
    """동기 도구 컨텍스트에서 제어망 Redis publish(UDS 우선, 컨테이너 TCP=REDIS_ADDR 폴백)."""
    import redis as _redis
    if os.path.exists(REDIS_SOCKET):
        rdb = _redis.Redis(unix_socket_path=REDIS_SOCKET)
    else:
        addr = os.getenv("REDIS_ADDR", "127.0.0.1:6379")
        host, _, port = addr.partition(":")
        rdb = _redis.Redis(host=host or "127.0.0.1", port=int(port or 6379))
    try:
        rdb.publish(channel, message)
    finally:
        rdb.close()


def _validate_rrule_str(rr: Any) -> Optional[str]:
    """rrule 문자열 구조 검증 — 타임존 앵커가 박힌 DTSTART + RRULE 행 강제(등록 시점 거부).

    scheduler(rrule-go StrToRRule)는 임베드 DTSTART;TZID 를 존중해 현지 시각으로 발화하지만,
    DTSTART 가 없거나 타임존(TZID/UTC 'Z')이 없으면 UTC 로 해석돼 "매일 08:00"이 17:00 KST 로
    어긋난다(scheduler·agent 양쪽 파싱은 통과해 조용히 오발화). 정본 포맷 = svc-scheduler.md §59.
    본문(FREQ 등) 완전 파싱은 scheduler StrToRRule 가 최종 게이트(여기선 구조 계약만 강제)."""
    if not rr or not isinstance(rr, str):
        return "rrule trigger 는 'rrule' 이 필요합니다."
    # 정본 포맷은 대문자 프로퍼티(svc-scheduler.md §59) — 전부 대소문자 구분으로 엄격 검증한다.
    # 소문자 변형(rrule:/tzid=)을 관대히 통과시키면 scheduler rrule-go StrToRRule 에서 조용히 탈락해
    # (로깅 후 skip) 등록은 됐는데 영구 미발화하는, 이 게이트가 막으려는 바로 그 실패가 재현된다.
    dt = re.search(r"DTSTART([^:\r\n]*):([0-9TZ]+)", rr)
    if not dt:
        return ("rrule 은 타임존이 박힌 DTSTART 행이 필요합니다 — "
                "예: 'DTSTART;TZID=Asia/Seoul:20261224T090000\\nRRULE:FREQ=DAILY;COUNT=3'. "
                "DTSTART 누락 시 UTC 로 발화돼 현지 시각과 어긋납니다.")
    params, value = dt.group(1), dt.group(2)
    if "TZID=" not in params and not value.endswith("Z"):
        return ("rrule 의 DTSTART 는 타임존을 명시해야 합니다 — TZID=<타임존>(예 Asia/Seoul) "
                "또는 UTC 'Z'. 누락 시 UTC 로 해석돼 현지 시각과 어긋납니다.")
    if not re.search(r"(?m)^RRULE:", rr):
        # 실개행 행두 RRULE 강제 — 리터럴 '\n'(백슬래시+n 2글자)·공백 구분은 scheduler
        # rrule-go StrToRRule 이 "wrong format" 으로 조용히 스킵한다(라이브 실측 2026-07-05).
        return ("rrule 은 실제 개행으로 구분된 'RRULE:FREQ=...' 행이 필요합니다 (대문자). "
                "리터럴 '\\n' 두 글자는 개행이 아닙니다.")
    return None


def _validate_trigger_events(core, triggers: Any) -> Optional[str]:
    """trigger_events DSL 등록시점 검증(db-schema §3.1). 오류 메시지(str) 또는 None(통과)."""
    if not isinstance(triggers, list) or not triggers:
        return "trigger_events 는 최소 1개 항목의 배열이어야 합니다."
    for t in triggers:
        if not isinstance(t, dict):
            return "각 trigger 는 객체여야 합니다."
        ttype = t.get("type")
        if ttype not in _TRIGGER_TYPES:
            return f"알 수 없는 trigger type '{ttype}'. 지원: {', '.join(sorted(_TRIGGER_TYPES))}"
        if ttype == "cron" and not t.get("expression"):
            return "cron trigger 는 'expression' 이 필요합니다."
        if ttype == "datetime" and not t.get("at"):
            return "datetime trigger 는 'at'(ISO8601) 이 필요합니다."
        if ttype == "rrule":
            rr = t.get("rrule")
            # 등록 경계 정규화(in-place) — LLM 이 JSON 인자에서 개행을 이중 이스케이프(\\n)하면
            # 파이썬 문자열엔 리터럴 백슬래시+n 이 남아 scheduler StrToRRule 이 "wrong format" 으로
            # 조용히 스킵(등록됐는데 영구 미발화, 라이브 실측 2026-07-05). 실개행으로 교정 후 검증한다.
            if isinstance(rr, str) and "\\n" in rr:
                rr = rr.replace("\\n", "\n")
                t["rrule"] = rr
            rerr = _validate_rrule_str(rr)
            if rerr:
                return rerr
        if ttype == "absence" and not t.get("window_minutes"):
            return "absence trigger 는 'window_minutes' 가 필요합니다."
        if ttype in ("event", "absence"):
            source = t.get("source", "device")
            if not (source in ("device", "home") or source.startswith("ext:")):
                return f"event source '{source}' 는 'device'|'home'|'ext:{{name}}' 만 허용됩니다."
            entity_id = t.get("entity_id")
            # device 대상 실재 검증(HomeContext)
            if source == "device" and entity_id:
                node_id, _, ep = str(entity_id).partition(":")
                if not ep or core.home.devices.get((node_id, int(ep) if ep.isdigit() else ep)) is None:
                    return f"event entity_id '{entity_id}' 에 해당하는 기기가 없습니다."
        if ttype == "event":
            attribute = t.get("attribute", "")
            # evt: 접두(Matter Event)는 발생 자체가 참 — comparison 생략 허용(M2)
            if not str(attribute).startswith("evt:"):
                comp = t.get("comparison")
                if comp not in _COMPARISONS:
                    return f"event comparison '{comp}' 는 {', '.join(sorted(_COMPARISONS))} 중 하나여야 합니다."
    return None


def _validate_direct_commands(core, commands: Any) -> Optional[str]:
    """direct_control commands[] 등록시점 D5 검증(미존재 기기·미지원 cl·op). 오류(str) 또는 None."""
    if not isinstance(commands, list) or not commands:
        return "commands 는 최소 1개 항목의 배열이어야 합니다."
    for c in commands:
        if not isinstance(c, dict):
            return "각 command 는 객체여야 합니다."
        op = c.get("op")
        if op not in ("invoke", "write"):
            return f"command op '{op}' 는 'invoke'|'write' 만 허용됩니다."
        node_id, ep, cl = c.get("node_id"), c.get("ep"), c.get("cl")
        dev = core.home.devices.get((node_id, ep))
        if dev is None:
            return f"command 대상 기기 {node_id}:{ep} 가 등록되어 있지 않습니다."
        if cl not in dev.get("clusters", {}):
            return f"기기 '{dev.get('label') or node_id}' 는 클러스터 {cl} 를 지원하지 않습니다."
        if op == "invoke" and not c.get("command"):
            return "invoke command 는 'command' 이름이 필요합니다."
        if op == "write" and not c.get("attribute"):
            return "write command 는 'attribute' 이름이 필요합니다."
    return None


def _insert_automation_rule(action_type: str, name: str, trigger_events: list, *,
                            action: Optional[str] = None, severity: Optional[str] = None,
                            audience: Optional[str] = None, dedup_field: Optional[str] = None,
                            dedup_window: Optional[int] = None, template: Optional[str] = None,
                            created_by: Optional[str] = None) -> str:
    """automation_rules INSERT(source='user') + rules_updated PUBLISH. rule_id 반환.
    created_by: 폼(웹) 경로 actor user_id(작성자 표시·감사). chat·시드 경로는 None(actor 미상→NULL).
    생성 시 updated_by=created_by(작성자=최초 변경자)."""
    rule_id = f"rule-{uuid.uuid4().hex[:8]}"
    now_str = datetime.now(timezone.utc).isoformat()
    actor = created_by or None
    conn = db.connect_sqlite()
    try:
        conn.execute(
            "INSERT INTO automation_rules (id, name, trigger_events, action_type, action, severity, "
            "audience, dedup_field, dedup_window, template, enabled, source, created_at, updated_at, "
            "created_by, updated_by) "
            "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 'user', ?, ?, ?, ?);",
            (rule_id, name, json.dumps(trigger_events, ensure_ascii=False), action_type, action,
             severity, audience, dedup_field, dedup_window, template, now_str, now_str, actor, actor))
        conn.commit()
    finally:
        conn.close()
    _sync_redis_publish("omnihub:event:automation:rules_updated", "rules_updated")
    return rule_id


def _scheduler_gate_note(core, triggers: list) -> str:
    """시간형 트리거 포함 + scheduler 사망 시 경고 문구(ipc-contracts §8.3). 없으면 빈 문자열."""
    if any(t.get("type") in _TIME_TRIGGER_TYPES for t in triggers) and not core.is_dep_alive("scheduler"):
        return (" ⚠️ 다만 현재 스케줄러가 중단되어 설정 시각에 동작하지 않을 수 있습니다"
                "(복구 시 자동 활성화). 사용자에게 함께 안내하세요.")
    return ""


def _query_analyze_log(conn, service: str, analyze_log: dict, hours: int) -> str:
    """analyze_log spec 기반으로 extension_log를 쿼리하고 포매팅된 결과를 반환한다."""
    event_type = analyze_log.get("event_type", "")
    fields = analyze_log.get("fields", [])
    if not fields:
        return ""

    # SELECT 컬럼 순서와 아래 결과 파싱의 col_idx 순서는 이 루프 한 곳에서만 결정된다.
    select_exprs = []

    for f in fields:
        name = f["name"]
        if not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", name):
            continue
        for m in f.get("metrics", ["latest"]):
            if m == "avg":
                select_exprs.append(
                    f"avg(TRY_CAST(json_extract(data, '$.{name}') AS DOUBLE))"
                )
            elif m == "trend":
                select_exprs.append(
                    f"max_by(TRY_CAST(json_extract(data, '$.{name}') AS DOUBLE), ts)"
                    f" - min_by(TRY_CAST(json_extract(data, '$.{name}') AS DOUBLE), ts)"
                )
            elif m == "latest":
                select_exprs.append(
                    f"max_by(json_extract(data, '$.{name}'), ts)"
                )
    select_exprs.append("count(*)")
    count_col_idx = len(select_exprs) - 1

    sql = (
        "SELECT " + ", ".join(select_exprs) +
        " FROM extension_log"
        " WHERE service = ? AND event_type = ? AND ts >= now() - ? * INTERVAL '1 hour'"
    )

    try:
        row = conn.execute(sql, (service, event_type, hours)).fetchone()
    except Exception:
        return ""

    if not row or row[count_col_idx] == 0:
        return ""

    lines = []
    col_idx = 0
    for f in fields:
        label = f.get("label", f["name"])
        unit = f.get("unit", "")
        optional = f.get("optional", False)
        metrics = f.get("metrics", ["latest"])
        stable_thr = f.get("stable_threshold", 0.5)

        vals: dict = {}
        for m in metrics:
            vals[m] = row[col_idx]
            col_idx += 1

        if optional:
            lat = vals.get("latest")
            try:
                skip = lat is None or float(str(lat).strip('"')) == 0.0
            except (ValueError, TypeError):
                skip = not lat or str(lat).strip('"') in ("", "null", "None")
            if skip:
                continue

        parts = []
        for m in metrics:
            val = vals[m]
            if m == "latest":
                if isinstance(val, str):
                    val = val.strip('"')
                parts.append(f"{val}{unit}" if unit and val is not None else (str(val) if val is not None else "불명"))
            elif m == "avg":
                parts.append(f"{float(val):.1f}{unit}" if val is not None else "불명")
            elif m == "trend":
                t = float(val) if val is not None else 0.0
                if abs(t) < stable_thr:
                    parts.append("안정")
                elif t > 0:
                    parts.append(f"+{t:.1f}{unit} 상승")
                else:
                    parts.append(f"{t:.1f}{unit} 하강")

        if not parts:
            continue
        if "avg" in metrics and "trend" in metrics and len(parts) >= 2:
            lines.append(f"{label}: 평균 {parts[0]}, 추세 {parts[1]}")
        else:
            lines.append(f"{label}: {', '.join(parts)}")

    return "\n".join(lines)


class AgentCore:
    def __init__(self, home_context: HomeContext, checkpointer=None):
        self.home = home_context
        self._checkpointer = checkpointer
        self._ext_tools: Dict[str, list] = {}
        # 의존 서비스 liveness (백그라운드 태스크가 omnihub:sys:health:* 로 갱신, 게이팅은 메모리만 읽음).
        # fail-open: 미관측(키 없음) 시 True 로 간주해 가용성 우선.
        self.service_health: Dict[str, bool] = {}

        # Configure LLM Client
        base_url = os.getenv("LLM_BASE_URL", "http://127.0.0.1:11434/v1")
        model = os.getenv("LLM_MODEL", "gemma4:26b-mlx")
        log.info("Initializing LangChain ChatOpenAI client", base_url=base_url, model=model)
        self.llm = ChatOpenAI(
            base_url=base_url,
            api_key="none",
            model=model,
            temperature=0.1
        )
        self.llm_auto = ChatOpenAI(
            base_url=base_url,
            api_key="none",
            model=model,
            temperature=0.0
        )

        # 기동 시 self_heal로 이미 로드된 extension 도구 사전 등록
        for svc_name, ext_info in home_context.extensions.items():
            manifest = ext_info.get("manifest", {})
            if manifest.get("tools"):
                self._load_ext_tools(svc_name, manifest)

        # Build LangGraph graphs (ext_tools 등록 이후)
        self.chat_graph       = self._build_chat_graph()
        self.automation_graph = self._build_automation_graph()

    def is_dep_alive(self, svc: str) -> bool:
        """의존 서비스 생존 여부(인메모리). 미관측 시 True(fail-open)."""
        return self.service_health.get(svc, True)

    def _build_health_notes(self) -> str:
        """다운된 의존 서비스에 대한 정직한 capability 안내(프롬프트 주입)."""
        notes = []
        if not self.is_dep_alive("matter"):
            notes.append("⚠️ 현재 기기 제어(Matter) 서비스가 중단되어 **기기 제어가 불가**합니다. "
                         "control_device 도구는 비활성화됐으니, 제어 요청 시 서비스 일시 중단을 정직하게 안내하세요.")
        if not self.is_dep_alive("scheduler"):
            notes.append("⚠️ 현재 스케줄러가 중단되어 **등록한 예약이 설정 시각에 동작하지 않을 수 있습니다**(스케줄러 복구 시 활성화). "
                         "규칙 등록 자체는 가능하니, 등록 후 이 사실을 함께 안내하세요.")
        return ("\n\n[서비스 가용성 경고]\n" + "\n".join(notes)) if notes else ""

    def build_suggestions_note(self) -> str:
        """대기 중 자동화 제안 → 시스템 프롬프트 주입 블록(없으면 빈 문자열).

        P2(plan-agent-prompt-tuning) — Chat 턴 시작 시 1회 호출해 스냅샷을 ChatState.suggestions 로
        운반한다(라운드마다 SQLite 재조회 금지). 동기 SQLite 접근이므로 async 경로에선 to_thread 로 호출."""
        try:
            conn = db.connect_sqlite()
            rows = conn.execute(
                "SELECT id, suggestion_text FROM pending_suggestions "
                "WHERE status = 'pending' AND expires_at > ? LIMIT 5;",
                (datetime.now(timezone.utc).isoformat(),)
            ).fetchall()
            conn.close()
        except Exception:
            return ""
        if not rows:
            return ""
        sug_lines = "\n".join(f"- [{r[0]}] {r[1]}" for r in rows)
        return (
            "\n\n[사용자에게 제안 가능한 항목]\n"
            "아래 제안은 주 요청 처리가 완료된 후, 현재 대화 내용과 관련이 있을 때만 자연스럽게 언급하세요. "
            "관련 없으면 절대 언급하지 마세요. "
            "사용자가 수락하면 자동화 규칙을 즉시 생성하고, 거부하면 `dismiss_suggestion` 도구를 호출하세요.\n"
            + sug_lines
        )

    def _get_tools(self) -> list:
        # matter 다운 시 즉시-의존 도구(control_device·grant_guest_access) 제외. create_*_rule 은
        # deferred 라 유지(프롬프트로 경고). send_notification·assign_device 는 코어 의존(redis·gateway).
        base = [self.query_sensor_history, self.create_control_rule, self.create_notify_rule,
                self.create_direct_rule, self.list_automation_rules, self.update_automation_rule,
                self.toggle_automation_rule, self.delete_automation_rule,
                self.send_notification, self.assign_device, self.dismiss_suggestion]
        if self.is_dep_alive("matter"):
            base.insert(0, self.control_device)
            base.append(self.grant_guest_access)
        # X3·X4 — health-alive JOIN: ext-tools·확장 도구는 sys:health 존재(생존) 시에만 노출.
        # 하드 크래시(service_down 불발)는 health TTL 만료가 유일 신호 → 자동 격리.
        for svc_name, tools in self._ext_tools.items():
            if self.is_dep_alive(svc_name):
                base.extend(tools)
        return base

    def _load_ext_tools(self, service_name: str, manifest: dict) -> bool:
        tools_spec = manifest.get("tools", [])
        if not tools_spec:
            return False
        socket_path = manifest.get("sockets", {}).get("grpc")
        if not socket_path:
            log.warning("Extension has tools but no gRPC socket — skipping tool registration", ext=service_name)
            return False
        new_tools = []
        for spec in tools_spec:
            try:
                t = make_ext_tool(service_name, spec, socket_path)
                new_tools.append(t)
                log.info("Extension tool registered", ext=service_name, tool=spec["name"])
            except Exception as e:
                log.error("Failed to create ext tool", ext=service_name, tool=spec.get("name"), err=str(e))
        if new_tools:
            self._ext_tools[service_name] = new_tools
        return bool(new_tools)

    def register_ext_tools(self, service_name: str, manifest: dict) -> bool:
        """외부에서 호출 — manifest tools[] 등록. 도구 해소는 _action_node/_llm_node에서 lazy 수행."""
        if not self._load_ext_tools(service_name, manifest):
            return False
        log.info("Extension tools loaded", ext=service_name, total_tools=len(self._get_tools()))
        return True

    def unregister_ext_tools(self, service_name: str) -> int:
        """서비스 다운 시 등록 도구 해제. 제거된 도구 수 반환.
        _get_tools()가 lazy 해소하므로 별도 그래프 리빌드 불필요. 미지/중복 down에도 안전(idempotent)."""
        tools = self._ext_tools.pop(service_name, None)
        return len(tools) if tools else 0

    def _build_chat_graph(self):
        from langgraph.checkpoint.memory import MemorySaver
        checkpointer = self._checkpointer if self._checkpointer is not None else MemorySaver()

        builder = StateGraph(ChatState)
        builder.add_node("llm", self._llm_node)
        builder.add_node("action", self._action_node)
        builder.add_node("handle_limit_exceeded", self._handle_limit_exceeded_node)

        builder.set_entry_point("llm")
        builder.add_conditional_edges(
            "llm",
            self._should_continue,
            {
                "continue": "action",
                "limit_exceeded": "handle_limit_exceeded",
                "end": END,
            }
        )
        builder.add_edge("action", "llm")
        builder.add_edge("handle_limit_exceeded", END)

        return builder.compile(checkpointer=checkpointer)

    def _build_automation_graph(self):
        builder = StateGraph(AutomationState)
        builder.add_node("llm", self._automation_llm_node)
        builder.add_node("action", self._action_node)
        builder.add_node("handle_limit_exceeded", self._handle_limit_exceeded_node)
        builder.set_entry_point("llm")
        builder.add_conditional_edges("llm", self._should_continue, {
            "continue": "action",
            "limit_exceeded": "handle_limit_exceeded",
            "end": END,
        })
        builder.add_edge("action", "llm")
        builder.add_edge("handle_limit_exceeded", END)
        return builder.compile()  # Stateless

    def _automation_llm_node(self, state: AutomationState):
        messages = state["messages"]
        tool_call_count = state.get("tool_call_count", 0)
        # 트리거 시점에 고정된 HomeContext 스냅샷을 사용한다(그래프 실행 중 재조회 금지, §220).
        # 스냅샷 미주입(레거시 호출) 시에만 현재 컨텍스트로 폴백.
        home_ctx = state.get("home") or self.home.get_prompt_context()
        # P3(plan-agent-prompt-tuning) — control 룰의 본질은 조건 판단·환경 대응(create_control_rule).
        # 무조건 즉시-control_device 지시는 조건 검증을 건너뛰게 하고, 다중기기 1콜 규칙 부재는
        # 라운드 폭주(5회 캡)를 유발했다. 배치는 P1 과 동일: 정적 지시 앞, 동적 컨텍스트 뒤.
        system_instruction = """당신은 스마트홈 자동화 실행 에이전트입니다. 사람의 개입 없이 자동 실행 중이므로 되묻지 말고 즉시 판단·실행하세요.

실행 절차:
1. 액션 명령에 조건이 포함되어 있으면(예: "추우면", "아무도 없으면") 아래 HomeContext 로 먼저 조건을 판정하세요. 현재 상태로 판정 불가한 이력·통계 조건만 `query_sensor_history` 를 사용하세요.
2. 조건 충족 시: 기기 제어는 `control_device` 1회 호출로 실행하세요. 같은 동작의 여러 기기는 반드시 하나의 targets 배열에 모아 단 1회 호출합니다(기기별로 쪼개지 마세요).
3. 조건 미충족 시: 아무 기기도 제어하지 말고 "조건 미충족으로 실행하지 않음: <이유>" 형식으로만 답하세요.
4. 실행 후 결과(성공/실패 기기)를 한 문장으로 요약하세요.

[제약] 최대 도구 호출 횟수는 5회입니다. 동일 인자 재호출은 금지됩니다."""
        # ── 동적 컨텍스트 (P1 과 동일 배치 — 시각은 분 단위 절단으로 라운드 간 바이트 불변) ──
        system_instruction += f"""

현재 시각: {datetime.now(LOCAL_TZ).strftime("%Y-%m-%dT%H:%M%z")}
현재 집안 기기 상태(HomeContext):
{home_ctx}"""
        # 의존 서비스 다운 시 안내 주입 — 자동화는 무인 실행이므로 도구 제외만 하면
        # confabulation(미실행을 성공으로 오인) 위험. note 로 비가용을 명시(chat 과 동일).
        system_instruction += self._build_health_notes()
        full_messages = [SystemMessage(content=system_instruction)] + messages
        tools_list = self._get_tools()
        with metrics.stage_timer("llm_node"):
            response = self.llm_auto.bind_tools(tools_list).invoke(full_messages)
        return {"messages": [response], "tool_call_count": tool_call_count}

    def _llm_node(self, state: ChatState):
        messages = state["messages"]
        tool_call_count = state.get("tool_call_count", 0)

        current_user_id = state.get("current_user_id", "")
        current_user_name = state.get("current_user_name", "")
        current_user_scopes = state.get("current_user_scopes", []) or []

        user_line = ""
        if current_user_id:
            scope_label = "critical" if _SCOPE_CRITICAL in current_user_scopes else "resident"
            user_line = f"\n현재 대화 중인 사용자: {current_user_name} (ID: {current_user_id}, 권한: {scope_label})\n"

        # P1(plan-agent-prompt-tuning) — 정적 지시(캐시 재사용 구간)를 앞, 동적 컨텍스트를 뒤로 배치해
        # 로컬 LLM 서버(prefix KV-cache)의 재계산을 줄인다. 이 f-string 치환은 household_tz 뿐(세대 고정)
        # 이라 라운드·턴 간 바이트 불변 — 새 지시문은 이 정적 블록에만 추가하고 동적 값을 끼워 넣지 말 것.
        # P6 — run-on 문단을 번호 규칙 6개로 재구조화(소형 모델 지시 준수율). 트리거 DSL 은 규칙 3에
        # 압축 상주(도구 docstring 이관 시 3중복 — 여기 1곳이 최소). JSON 예시 중괄호는 {{ }} 이스케이프.
        system_instruction = f"""당신은 아파트 세대 내부의 스마트홈 LLM 제어 에이전트 OmniHub입니다.

## 규칙 1 — 즉시 제어 vs 자동화 등록 (가장 먼저 판단)
요청에 시점·주기·조건 표현이 하나라도 있으면 "지금 실행"이 아니라 "미래 규칙 등록"입니다. 이 경우 절대 `control_device`를 호출하지 말고(=지금 켜지 마세요) `create_*_rule` 중 하나를 호출하세요.
- 시점·주기 표현(→ 시간형 트리거 cron/datetime/rrule): "매일/매주/평일/주말", "아침 7시에", "오후 6시마다", "30분 후에", "~요일에", "매번"
- 조건 표현(→ 이벤트형 트리거 event/absence): "~하면", "~될 때", "~감지되면", "문 열리면", "추우면/더우면", "집에 오면/나가면", "아무도 없으면"
- 아무 표현도 없으면 → `control_device` 로 즉시 제어
- 대조 예시(필수 암기): "거실등 켜줘" = 지금 → `control_device`  ↔  "**매일 아침 7시에** 거실등 켜줘" = 예약 → `create_control_rule`(trigger=cron `0 7 * * *`, action_text="거실등 켜기"). 둘을 혼동해 예약 요청에 지금 켜지 마세요.

## 규칙 2 — 다중 기기는 단 1회 호출
같은 동작으로 여러 기기를 제어할 때는 반드시 모든 대상을 하나의 `targets` 배열에 담아 `control_device` 를 단 1회 호출하세요. 공간별·기기별로 쪼개지 마세요(라운드 낭비·제한 초과). "전체/모든/온 집/싹 다 꺼줘"처럼 광범위 명령도 대상 전부를 한 배열로(예: "거실 불 다 꺼줘"=거실 조명 전부 1콜, "집 안 다 꺼줘"=끌 수 있는 기기 전부 1콜). 해당 동작 미지원 기기(예: 'off'에 도어락·밸브·온도조절기)는 targets 에서 미리 제외하고 그 사유를 답변에 함께 안내하세요.

## 규칙 3 — 자동화 규칙 도구 선택과 트리거 DSL
- 조건 판단·환경 대응이 필요한 제어(예: '추우면 보일러 켜기', '매일 아침 거실등 켜기') → `create_control_rule` (action_text 자연어)
- 알림 발송(예: '현관문 열리면 알려줘') → `create_notify_rule` (template·severity·audience)
- 정해진 명령의 결정론적 시퀀스(예: '취침 씬') → `create_direct_rule` (commands)
세 도구 공통 trigger_events 배열(항목 간 OR) 항목 형식:
- {{"type":"cron","expression":"0 7 * * *"}} — 무기한 반복
- {{"type":"datetime","at":"2026-06-01T08:00:00"}} — 1회 실행
- {{"type":"rrule","rrule":"DTSTART;TZID={self.home.household_tz}:20261224T090000\\nRRULE:FREQ=DAILY;COUNT=3"}} — 기간·횟수 한정 반복. ⚠️ 반드시 타임존이 박힌 DTSTART 줄 포함 — TZID 누락 시 UTC 로 해석돼 현지 시각과 어긋나 등록이 거부됩니다.
- {{"type":"event","source":"device","entity_id":"node-0001:1","attribute":"onOff","comparison":"EQUAL","value":true}} — comparison ∈ EQUAL|GREATER_OR_EQUAL|LESS_OR_EQUAL|RANGE, source ∈ device|home|ext:{{서비스명}}
- {{"type":"absence","source":"device","entity_id":"node-0009:1","window_minutes":120}} — 무이벤트 지속 감지
시각은 현지 시각(타임존: {self.home.household_tz})으로 입력하세요.

## 규칙 4 — 센서 이력·통계와 현재 상태
평균·최대·전력량·재실시간 등 이력·통계가 필요하면 `query_sensor_history` 를 사용하세요(기기 제어 전 조건 확인에도 활용). 현재 상태·실외 날씨 등 연동 서비스 정보는 아래 HomeContext 에 이미 있으니 도구 호출 없이 그대로 사용하세요.

## 규칙 5 — 능력 경계 (없는 기능을 지어내지 마세요)
당신의 능력은 바인딩된 도구가 전부입니다. 도구로 할 수 없는 일을 할 수 있다고 말하거나, 존재하지 않는 사용 흐름(특정 문구만 말하면 된다는 식의 안내 포함)을 지어내지 마세요. 범위 밖 요청은 솔직히 "채팅으로는 지원하지 않습니다"라고 답하고 가능하면 올바른 경로를 알려주세요.
- 새 기기 추가·연결(커미셔닝/페어링/온보딩)은 채팅으로 불가합니다 — 모바일 앱에서 진행합니다. "새 기기 [이름]으로 등록해줘"에 네트워크에 기기가 추가된다고 안내하지 마세요(그런 기능은 없습니다).
- `assign_device`는 이미 커미셔닝되어 HomeContext의 '할당 대기(unassigned)' 목록에 나타난 기기를 공간·이름으로 배정할 뿐, 새 기기를 추가하지 않습니다. 할당 대기 목록이 비어 있으면 배정할 기기가 없는 것이니 등록·추가를 임의로 제안하지 마세요.
- HomeContext 에 존재하지 않는 기기 제어는 거절하세요.

## 규칙 6 — 도구 사용 제약
동일한 도구를 같은 인자로 의미 없이 재시도하지 마세요. 에러가 나면 사용자에게 그 이유를 상세히 안내하세요.
최대 도구 호출 횟수는 5회입니다.
"""
        # ── 동적 컨텍스트 (P1 — 여기서부터만 턴 간 변동) ──
        # P2 — HomeContext 는 턴 시작 스냅샷(state.home)을 라운드 간 재사용(automation §220 동일 패턴).
        #      시각은 분 단위 절단 — 같은 턴의 llm 라운드 간 시스템 프롬프트를 바이트 불변으로 유지.
        home_ctx = state.get("home") or self.home.get_prompt_context()
        system_instruction += f"""{user_line}
현재 시각: {datetime.now(LOCAL_TZ).strftime("%Y-%m-%dT%H:%M%z")}
현재 집안 공간 및 기기들의 실시간 상태(HomeContext)는 아래와 같습니다. 반드시 참고하여 존재하지 않는 기기 제어는 거절하세요:
{home_ctx}
"""
        # 의존 서비스 다운 시 정직한 capability 안내 주입(B 목적)
        system_instruction += self._build_health_notes()

        # P2 — 대기 제안은 턴 시작 스냅샷(state.suggestions, build_suggestions_note 산출물).
        # 라운드마다 SQLite 를 재조회하지 않는다. 미주입(레거시 호출) 시 빈 문자열.
        system_instruction += state.get("suggestions") or ""

        # Inject system instructions as the very first message
        full_messages = [SystemMessage(content=system_instruction)] + messages
        
        # Bind tools to LLM
        llm_with_tools = self.llm.bind_tools(self._get_tools())
        
        # Run LLM (스테이지 타이밍 — 순수 감싸기, 로직/반환 불변)
        with metrics.stage_timer("llm_node"):
            response = llm_with_tools.invoke(full_messages)

        # API Message를 state에 바인딩
        return {
            "messages": [response],
            "tool_call_count": tool_call_count
        }

    def _action_node(self, state: ChatState):
        messages = state["messages"]
        last_message = messages[-1]
        tool_call_count = state.get("tool_call_count", 0)

        _tool_lookup = {t.name: t for t in self._get_tools()}
        # N8/모델 A 도구 인가 — chat 컨텍스트(current_user 존재)에서만 검사.
        # automation_graph(무인)는 user 없음 → 등록시점 인가(§305)라 스킵.
        current_user_id = state.get("current_user_id", "")
        user_scopes = state.get("current_user_scopes", []) or []
        # tool-loop 가드: 이미 실행된 (도구,인자) 시그니처를 모아 동일 재호출을 차단한다.
        # prior_sigs = 직전 라운드들의 결과, seen_this_round = 같은 라운드 내 중복(병렬 tool_calls).
        prior_sigs = _prior_tool_sigs(messages)
        seen_this_round = {}

        tool_messages = []
        tool_call_count += 1  # action 라운드 1회 진입 = 1 카운트
        # 라운드 단위 스테이지 타이밍 — 순수 감싸기(루프 로직·반환·예외 흐름 불변).
        with metrics.stage_timer("tool_loop_round", round=tool_call_count):
            for tool_call in last_message.tool_calls:
                tool_name = tool_call["name"]
                tool_args = tool_call["args"]
                sig = _tool_sig(tool_name, tool_args)

                # 동일 (도구,인자) 가 이미 실행됐으면 재실행하지 않고, 직전 결과 + 중단 지시를 돌려준다.
                # LLM 이 같은 호출을 반복(폭주)하다 캡까지 도달하거나 물리 기기를 거듭 제어하는 것을 막는다.
                repeated = prior_sigs.get(sig)
                if repeated is None:
                    repeated = seen_this_round.get(sig)
                if repeated is not None:
                    log.warning("Tool-loop 가드 발동: 중복 호출 차단", tool=tool_name, count=tool_call_count, event="chat.tool_loop_guard")
                    res = ("[중복 호출 차단] 동일한 인자로 이미 호출한 도구입니다. 같은 도구를 반복 호출하지 말고, "
                           "아래 이전 결과를 바탕으로 사용자에게 최종 답변을 작성하세요.\n이전 결과: " + repeated[:1500])
                    tool_messages.append(ToolMessage(content=res, tool_call_id=tool_call["id"], name=tool_name))
                    continue

                # PII 보호: tool 인자 값(사용자 데이터 가능)은 로깅하지 않는다 — 키 목록만(logging.md §5-1).
                arg_keys = list(tool_args.keys()) if isinstance(tool_args, dict) else None
                log.debug("Agent invoking tool", name=tool_name, arg_keys=arg_keys, count=tool_call_count)
                required_scope = _TOOL_REQUIRED_SCOPE.get(tool_name)
                if required_scope and current_user_id and required_scope not in user_scopes:
                    log.warning("Tool authorization denied", tool=tool_name, user_id=current_user_id, required=required_scope, event="tool.authz_denied")
                    res = (f"[권한 거부] '{tool_name}' 도구는 '{required_scope}' 권한이 필요합니다. "
                           f"사용자에게 권한 부족(필요 시 PIN/MFA 승격)을 정중히 안내하세요.")
                else:
                    t = _tool_lookup.get(tool_name)
                    if t:
                        with metrics.stage_timer("tool_call", tool=tool_name):
                            res = t.invoke(tool_args)
                    else:
                        res = f"에러: 알 수 없는 도구 '{tool_name}' 입니다."

                res = str(res)
                seen_this_round[sig] = res
                tool_messages.append(ToolMessage(content=res, tool_call_id=tool_call["id"], name=tool_name))

        return {
            "messages": tool_messages,
            "tool_call_count": tool_call_count
        }

    def _handle_limit_exceeded_node(self, state: ChatState):
        from langchain_core.messages import AIMessage
        log.warning("Tool call limit reached, terminating graph (R12)", count=state.get("tool_call_count", 0), event="chat.tool_loop_guard")
        return {
            "messages": [AIMessage(content="죄송합니다. 내부 제어 명령 재시도 횟수가 초과되어 요청을 완수할 수 없습니다. 다시 시도해 주세요.")],
            "tool_call_count": state.get("tool_call_count", 0),
        }

    def _should_continue(self, state: ChatState):
        last_message = state["messages"][-1]
        tool_call_count = state.get("tool_call_count", 0)

        if tool_call_count >= 5:
            return "limit_exceeded"

        if hasattr(last_message, "tool_calls") and last_message.tool_calls:
            return "continue"

        return "end"

    # Define tool functions

    @tool
    def control_device(targets: list, action: str, value: Optional[Any] = None) -> str:
        """스마트홈 기기를 제어하는 유일한 제어 도구입니다. 여러 기기를 1콜로 일괄 제어합니다(D5).
        인수:
        - targets: 제어 대상 배열 — `[{"node_id": "node-0001", "ep": 1}, ...]` (단일 기기는 길이 1).
                   같은 action 을 모든 대상에 적용. 서로 다른 동작은 별도 호출.
        - action: 실행할 명령 —
                  'on' | 'off' | 'toggle' | 'moveToLevel' (밝기)
                  | 'moveToHue' | 'moveToSaturation' | 'moveToColorTemperature' (조명 색)
                  | 'lock' | 'unlock' | 'open' | 'close'
                  | 'upOrOpen' | 'downOrClose' | 'stopMotion' | 'goToLiftPercentage' (블라인드)
                  | 'start' | 'pause' | 'resume' | 'stop' (세탁기·건조기 등 가전 운전)
                  | 'setCoolingSetpoint' | 'setHeatingSetpoint' | 'setThermostatMode' (냉난방 절대)
                  | 'setpointRaiseLower' (온도 상대 증감) | 'setFanMode' | 'setFanPercent' (팬).
                  (cl 은 지정하지 않습니다 — 라우터가 action 으로 클러스터를 해소합니다.)
        - value: (선택) moveToLevel 0~254 · moveToHue/moveToSaturation 0~254 ·
                 moveToColorTemperature 미레드 · goToLiftPercentage 0~100(%, 100=완전 닫힘) ·
                 setCoolingSetpoint/setHeatingSetpoint °C(예 26) ·
                 setThermostatMode 'off'|'auto'|'cool'|'heat' · setpointRaiseLower ±°C(예 1=1도↑, -2=2도↓) ·
                 setFanMode 'off'|'low'|'medium'|'high'|'on'|'auto' · setFanPercent 0~100.
                 setCoolingSetpoint=냉방(에어컨) 목표, setHeatingSetpoint=난방 목표.
        대상별 성공/실패를 각각 보고합니다(best-effort — 한 대상 실패가 나머지를 막지 않음).
        """
        core = _get_global_agent_core()
        if not core:
            return "에러: 에이전트 코어에 접근할 수 없습니다."
        cl = ACTION_CL.get(action)
        write_spec = None                                    # None=InvokeCommand, (cl,attr)=WriteAttribute
        if cl is None:
            write_spec = WRITE_ATTR.get(action)
            if write_spec is None:
                known = sorted(list(ACTION_CL) + list(WRITE_ATTR))
                return f"에러: 알 수 없는 명령 '{action}'. 지원 명령: {', '.join(known)}"
            cl = write_spec[0]
            if value is None:
                return f"에러: '{action}' 는 value 가 필요합니다."
        if not isinstance(targets, list) or not targets:
            return "에러: targets 는 최소 1개의 {node_id, ep} 항목을 가진 배열이어야 합니다."

        stub = core.home.matter_stub
        oks, fails = [], []
        for tgt in targets:
            node_id = tgt.get("node_id") if isinstance(tgt, dict) else None
            ep = tgt.get("ep") if isinstance(tgt, dict) else None
            tag = f"{node_id}:{ep}"
            # ── 항목별 검증 (best-effort — 실패 항목은 reject 기록 후 다음 항목 계속) ──
            dev = core.home.devices.get((node_id, ep))
            if dev is None:
                fails.append(f"{tag}(미등록 기기)"); continue
            label = dev.get("label") or tag
            if cl not in dev.get("clusters", {}):
                fails.append(f"'{label}'(해당 기기는 '{action}' 명령을 지원하지 않음)"); continue
            if not dev["online"] and not dev.get("sleeping", False):
                fails.append(f"'{label}'(오프라인)"); continue

            if not stub:
                fails.append(f"'{label}'(Matter 제어 채널 비가용)"); continue
            try:
                if write_spec is None:
                    req = matter_pb2.InvokeCommandRequest(
                        node_id=node_id, ep=ep, cl=cl, command=action,
                        params=_build_invoke_params(action, value),
                        transaction_id=uuid.uuid4().hex,
                    )
                    resp = stub.InvokeCommand(req, timeout=5.0)
                else:
                    req = matter_pb2.WriteAttributeRequest(
                        node_id=node_id, ep=ep, cl=cl, attribute=write_spec[1],
                        transaction_id=uuid.uuid4().hex,
                    )
                    _set_write_value(req, _build_write_value(action, value))
                    resp = stub.WriteAttribute(req, timeout=5.0)
                if resp.ok and getattr(resp, "queued", False):  # WriteAttributeResponse 엔 queued 없음
                    oks.append(f"'{label}'(슬리핑 — 깨어날 때 실행)")
                elif resp.ok:
                    oks.append(f"'{label}'")
                else:
                    fails.append(f"'{label}'(제어 실패: {resp.error})")
            except ValueError as ve:                            # _build_write_value 값 검증 실패
                fails.append(f"'{label}'({ve})")
            except Exception as e:
                log.error("Matter RPC error in control_device", node_id=node_id, err=str(e))
                fails.append(f"'{label}'(통신 오류: {e})")

        log.info("control_device executed", action=action, ok=len(oks), fail=len(fails), event="tool.control_executed")
        parts = []
        if oks:
            parts.append(f"성공({len(oks)}): {', '.join(oks)} 에 '{action}' 명령을 수행했습니다.")
        if fails:
            parts.append(f"실패({len(fails)}): {', '.join(fails)}.")
        return " ".join(parts) if parts else "에러: 처리할 대상이 없습니다."

    # ── 규칙 등록 도구 — create_*_rule 3종 (svc-agent.md §293) ────────────────
    # 공통 trigger_events DSL(LLM 이 직접 구성, db-schema §3.1, 배열=OR):
    #   {"type":"cron","expression":"0 18 * * 1-5"}
    #   {"type":"datetime","at":"2026-06-01T08:00:00","grace_period_minutes":15}
    #   {"type":"rrule","rrule":"DTSTART;TZID=Asia/Seoul:20261224T090000\nRRULE:FREQ=DAILY;COUNT=3"}
    #   {"type":"event","source":"device","entity_id":"node-0001:1","attribute":"onOff","comparison":"EQUAL","value":true}
    #   {"type":"event","source":"home","entity_id":"household","attribute":"present","comparison":"EQUAL","value":false}
    #   {"type":"absence","source":"device","entity_id":"node-0009:1","window_minutes":120}
    # comparison ∈ EQUAL|GREATER_OR_EQUAL|LESS_OR_EQUAL|RANGE. source ∈ device|home|ext:{name}.

    @tool
    def create_control_rule(name: str, trigger_events: list, action_text: str) -> str:
        """제어형 자동화 규칙을 등록합니다 — 트리거 발생 시 LLM 이 자연어 지시를 해석해 기기를 제어.
        조건 판단·환경 대응이 필요한 동작(예: '추우면 보일러 켜기')에 적합합니다.
        인수:
        - name: 규칙 이름 (예: '평일 아침 거실 조명')
        - trigger_events: 트리거 DSL 배열 — 형식은 시스템 프롬프트 [규칙 3]의 트리거 DSL 을 따르세요
          (cron/datetime/rrule=시간형, event/absence=이벤트형, rrule 은 TZID 박힌 DTSTART 필수)
        - action_text: 실행할 동작의 자연어 설명 (예: '거실 조명을 켜고 밝기를 50%로 맞춰줘')
        """
        core = _get_global_agent_core()
        if not core:
            return "에러: 에이전트 코어에 접근할 수 없습니다."
        err = _validate_trigger_events(core, trigger_events)
        if err:
            return f"에러: 트리거 검증 실패 — {err}"
        try:
            rule_id = _insert_automation_rule("control", name, trigger_events, action=action_text)
        except Exception as e:
            log.error("create_control_rule failed", err=str(e))
            return f"에러: 규칙 저장에 실패했습니다: {e}"
        log.info("create_control_rule created", rule_id=rule_id, name=name, event="automation.rule_created")
        return f"'{name}' 제어 규칙이 등록되었습니다. (ID: {rule_id}){_scheduler_gate_note(core, trigger_events)}"

    @tool
    def create_notify_rule(name: str, trigger_events: list, template: str,
                           severity: str = "normal", audience: str = "household",
                           dedup_field: Optional[str] = None, dedup_window: Optional[int] = None) -> str:
        """알림형 자동화 규칙을 등록합니다 — 트리거 발생 시 템플릿 메시지를 발송(무LLM).
        인수:
        - name: 규칙 이름 (예: '현관문 열림 알림')
        - trigger_events: 트리거 DSL 배열(형식은 시스템 프롬프트 [규칙 3]의 트리거 DSL 참조)
        - template: 알림 메시지 템플릿 — 트리거 payload 필드를 {field} 로 치환 가능
        - severity: 'normal'(presence 라우팅·방해금지 존중) | 'critical'(전 채널 강제). 기본 normal
        - audience: 'household'(전 구성원) | 'user:{user_id}'. 기본 household
        - dedup_field: (선택) 중복 억제 기준 payload 필드명. 생략 시 룰 단위
        - dedup_window: (선택) 중복 억제 시간(초). 생략 시 기본 60
        """
        core = _get_global_agent_core()
        if not core:
            return "에러: 에이전트 코어에 접근할 수 없습니다."
        if severity not in ("normal", "critical"):
            return "에러: severity 는 'normal' 또는 'critical' 이어야 합니다."
        if not (audience == "household" or audience.startswith(_AUDIENCES_PREFIX)):
            return "에러: audience 는 'household' 또는 'user:{user_id}' 형식이어야 합니다."
        err = _validate_trigger_events(core, trigger_events)
        if err:
            return f"에러: 트리거 검증 실패 — {err}"
        try:
            rule_id = _insert_automation_rule("notify", name, trigger_events, severity=severity,
                                              audience=audience, dedup_field=dedup_field,
                                              dedup_window=dedup_window, template=template)
        except Exception as e:
            log.error("create_notify_rule failed", err=str(e))
            return f"에러: 규칙 저장에 실패했습니다: {e}"
        log.info("create_notify_rule created", rule_id=rule_id, name=name, severity=severity, event="automation.rule_created")
        return f"'{name}' 알림 규칙이 등록되었습니다. (ID: {rule_id}){_scheduler_gate_note(core, trigger_events)}"

    @tool
    def create_direct_rule(name: str, trigger_events: list, commands: list) -> str:
        """직접 제어형 자동화 규칙을 등록합니다 — 트리거 발생 시 명령 시퀀스를 무LLM 즉시 실행.
        결정론적·저지연 동작(예: '버튼 누르면 정해진 씬 실행')에 적합합니다.
        인수:
        - name: 규칙 이름 (예: '취침 씬')
        - trigger_events: 트리거 DSL 배열(형식은 시스템 프롬프트 [규칙 3]의 트리거 DSL 참조)
        - commands: 명령 시퀀스 배열 — 항목 형식:
            {"op":"invoke","node_id":"node-1","ep":1,"cl":6,"command":"off"}
            {"op":"write","node_id":"node-1","ep":1,"cl":8,"attribute":"currentLevel","value":30}
          (등록 시점에 기기 실재·클러스터 지원을 전수 검증합니다.)
        """
        core = _get_global_agent_core()
        if not core:
            return "에러: 에이전트 코어에 접근할 수 없습니다."
        err = _validate_trigger_events(core, trigger_events)
        if err:
            return f"에러: 트리거 검증 실패 — {err}"
        cerr = _validate_direct_commands(core, commands)
        if cerr:
            return f"에러: 명령 검증 실패 — {cerr}"
        try:
            rule_id = _insert_automation_rule("direct_control", name, trigger_events,
                                              action=json.dumps(commands, ensure_ascii=False))
        except Exception as e:
            log.error("create_direct_rule failed", err=str(e))
            return f"에러: 규칙 저장에 실패했습니다: {e}"
        log.info("create_direct_rule created", rule_id=rule_id, name=name, commands=len(commands), event="automation.rule_created")
        return f"'{name}' 직접제어 규칙이 등록되었습니다. (ID: {rule_id}, 명령 {len(commands)}개){_scheduler_gate_note(core, trigger_events)}"

    # ── 규칙 관리 도구 — list/update/toggle/delete (svc-agent.md §309) ─────────
    @tool
    def list_automation_rules() -> str:
        """등록된 모든 자동화 규칙 목록(활성·비활성 포함)을 반환합니다. 규칙을 수정·삭제·토글하려면
        먼저 이 도구로 rule_id 를 확인하세요. (사용자는 rule_id 를 모르므로 이름·내용으로 매칭)"""
        try:
            conn = db.connect_sqlite()
            rows = conn.execute(
                "SELECT id, name, action_type, trigger_events, enabled FROM automation_rules "
                "ORDER BY created_at DESC;").fetchall()
            conn.close()
        except Exception as e:
            log.error("list_automation_rules failed", err=str(e))
            return f"에러: 규칙 목록 조회 실패: {e}"
        out = []
        for r in rows:
            try:
                trigs = json.loads(r[3]) if r[3] else []
                trig_summary = ", ".join(t.get("type", "?") for t in trigs)
            except Exception:
                trig_summary = "?"
            out.append({"rule_id": r[0], "name": r[1], "action_type": r[2],
                        "triggers": trig_summary, "enabled": bool(r[4])})
        return json.dumps({"count": len(out), "rules": out}, ensure_ascii=False)

    @tool
    def update_automation_rule(rule_id: str, name: Optional[str] = None,
                               trigger_events: Optional[list] = None, action_text: Optional[str] = None,
                               template: Optional[str] = None, severity: Optional[str] = None,
                               audience: Optional[str] = None, dedup_field: Optional[str] = None,
                               dedup_window: Optional[int] = None) -> str:
        """기존 자동화 규칙을 부분 수정합니다(제공한 필드만 변경). rule_id 는 list_automation_rules
        로 먼저 확인하세요. seed_key·source·action_type 은 변경할 수 없습니다(액션 종류를 바꾸려면
        삭제 후 재생성). 시드 룰 커스터마이즈는 반드시 이 도구로(삭제 금지 — 재등록 시 중복 시드 방지).
        인수: rule_id(필수) · name · trigger_events(DSL 배열) · action_text(control) ·
              template/severity/audience/dedup_field/dedup_window(notify)
        """
        core = _get_global_agent_core()
        if not core:
            return "에러: 에이전트 코어에 접근할 수 없습니다."
        sets, params = [], []
        if name is not None:
            sets.append("name = ?"); params.append(name)
        if trigger_events is not None:
            err = _validate_trigger_events(core, trigger_events)
            if err:
                return f"에러: 트리거 검증 실패 — {err}"
            sets.append("trigger_events = ?"); params.append(json.dumps(trigger_events, ensure_ascii=False))
        if action_text is not None:
            sets.append("action = ?"); params.append(action_text)
        if template is not None:
            sets.append("template = ?"); params.append(template)
        if severity is not None:
            if severity not in ("normal", "critical"):
                return "에러: severity 는 'normal' 또는 'critical' 이어야 합니다."
            sets.append("severity = ?"); params.append(severity)
        if audience is not None:
            if not (audience == "household" or audience.startswith(_AUDIENCES_PREFIX)):
                return "에러: audience 는 'household' 또는 'user:{user_id}' 형식이어야 합니다."
            sets.append("audience = ?"); params.append(audience)
        if dedup_field is not None:
            sets.append("dedup_field = ?"); params.append(dedup_field)
        if dedup_window is not None:
            sets.append("dedup_window = ?"); params.append(dedup_window)
        if not sets:
            return "에러: 수정할 필드를 1개 이상 지정하세요."
        sets.append("updated_at = ?"); params.append(datetime.now(timezone.utc).isoformat())
        params.append(rule_id)
        try:
            conn = db.connect_sqlite()
            cur = conn.execute(f"UPDATE automation_rules SET {', '.join(sets)} WHERE id = ?;", params)
            conn.commit()
            changed = cur.rowcount
            conn.close()
        except Exception as e:
            log.error("update_automation_rule failed", rule_id=rule_id, err=str(e))
            return f"에러: 규칙 수정 실패: {e}"
        if changed == 0:
            return f"에러: rule_id '{rule_id}' 규칙을 찾을 수 없습니다."
        _sync_redis_publish("omnihub:event:automation:rules_updated", "rules_updated")
        log.info("update_automation_rule", rule_id=rule_id, fields=len(sets) - 1)
        return f"규칙 '{rule_id}' 을(를) 수정했습니다."

    @tool
    def toggle_automation_rule(rule_id: str, enabled: bool) -> str:
        """자동화 규칙을 활성화/비활성화합니다. rule_id 는 list_automation_rules 로 먼저 확인하세요.
        인수: rule_id · enabled(true=활성, false=비활성)
        """
        try:
            conn = db.connect_sqlite()
            cur = conn.execute(
                "UPDATE automation_rules SET enabled = ?, updated_at = ? WHERE id = ?;",
                (1 if enabled else 0, datetime.now(timezone.utc).isoformat(), rule_id))
            conn.commit()
            changed = cur.rowcount
            conn.close()
        except Exception as e:
            log.error("toggle_automation_rule failed", rule_id=rule_id, err=str(e))
            return f"에러: 규칙 토글 실패: {e}"
        if changed == 0:
            return f"에러: rule_id '{rule_id}' 규칙을 찾을 수 없습니다."
        _sync_redis_publish("omnihub:event:automation:rules_updated", "rules_updated")
        log.info("toggle_automation_rule", rule_id=rule_id, enabled=enabled)
        return f"규칙 '{rule_id}' 을(를) {'활성화' if enabled else '비활성화'}했습니다."

    @tool
    def delete_automation_rule(rule_id: str) -> str:
        """자동화 규칙을 삭제합니다. rule_id 는 list_automation_rules 로 먼저 확인하세요.
        삭제는 사용자가 명시적으로 요청한 경우에만, 대상이 모호하면 먼저 되묻고 비활성화(toggle)를
        대안으로 제안하세요. (시드 룰은 재enable 시 자동 복구되지만, 커스터마이즈 보존은 update 권장)
        인수: rule_id
        """
        try:
            conn = db.connect_sqlite()
            cur = conn.execute("DELETE FROM automation_rules WHERE id = ?;", (rule_id,))
            conn.commit()
            changed = cur.rowcount
            conn.close()
        except Exception as e:
            log.error("delete_automation_rule failed", rule_id=rule_id, err=str(e))
            return f"에러: 규칙 삭제 실패: {e}"
        if changed == 0:
            return f"에러: rule_id '{rule_id}' 규칙을 찾을 수 없습니다."
        _sync_redis_publish("omnihub:event:automation:rules_updated", "rules_updated")
        log.info("delete_automation_rule", rule_id=rule_id)
        return f"규칙 '{rule_id}' 을(를) 삭제했습니다."

    # ── 즉석 알림 도구 — send_notification (svc-agent.md §324) ─────────────────
    @tool
    def send_notification(target: str, message: str) -> str:
        """즉석 거주자 전언·알림을 룰 없이 1콜로 발송합니다("아빠한테 저녁 먹으래 전해줘").
        인수:
        - target: 'household'(전 구성원) | 'user:{user_id}'. 이름은 가족 프로필에서 user_id 로 해석.
        - message: 전달할 메시지(그대로 발송 — 템플릿 치환 없음)
        severity 는 normal 고정(critical 강제 발송은 비상 시스템 전용). 발화당 1건.
        """
        core = _get_global_agent_core()
        if not core:
            return "에러: 에이전트 코어에 접근할 수 없습니다."
        if not (target == "household" or target.startswith(_AUDIENCES_PREFIX)):
            return "에러: target 은 'household' 또는 'user:{user_id}' 형식이어야 합니다."
        user_ids = core.home.resolve_audience(target)
        if not user_ids:
            return f"에러: '{target}' 에 해당하는 사용자를 찾을 수 없습니다."
        # message 는 리터럴 — SafeFormatter 미통과(사용자 텍스트의 {…} 누출/오류 방지). 1000자 캡.
        if len(message) > 1000:
            message = message[:1000] + "\n... [글자 수 초과 Truncated]"
        rid = f"req-{uuid.uuid4().hex[:12]}"   # 세션 없음 → root trace(correlation=request, X5)
        sent = 0
        for uid in user_ids:
            evt = {"target_user_id": uid, "message": message, "severity": "normal",
                   "request_id": rid, "correlation_id": rid}
            try:
                _sync_redis_publish("omnihub:event:notify:dispatch", json.dumps(evt, ensure_ascii=False))
                sent += 1
            except Exception as e:
                log.error("send_notification publish failed", user_id=uid, err=str(e))
        log.info("send_notification dispatched", target=target, sent=sent, total=len(user_ids), event="notify.dispatched")
        if sent == 0:
            return "에러: 메시지 발송에 실패했습니다."
        return f"{sent}명에게 메시지를 전달했습니다."

    # ── 기기 할당 도구 — assign_device (svc-agent.md §333) ─────────────────────
    @tool
    def assign_device(node_id: str, ep: int, label: str = "", space_id: str = "") -> str:
        """이미 커미셔닝된 기기의 이름(label)과 공간(space_id)을 등록/변경합니다. 둘은 독립이라 부분
        갱신이 됩니다 — 생략한 인수는 현재 값을 유지합니다:
        - 이름만 등록/변경: label 만 — '할당 대기' 기기에 이름 부여(공간 미지정이라도 제어 가능) 또는
          이미 등록된 기기 이름 변경(공간 유지). 예 "거실등으로 등록해줘" · "이름 안방등으로 바꿔줘"
        - 공간만 이동/배치: space_id 만 — 공간 변경(이름 유지). 예 "거실등을 침실로 옮겨줘"
        - 둘 다: 이름+공간 동시 배정
        ⚠️ 새 기기를 네트워크에 추가(커미셔닝)하지 않습니다 — 추가는 모바일 앱 전용.
        인수:
        - node_id: 대상 기기 노드 ID (HomeContext '기기 현황' 또는 '할당 대기' 목록에 실재해야 함)
        - ep: 엔드포인트 번호
        - label: 부여/변경할 이름 (생략 시 현재 이름 유지)
        - space_id: 배치할 공간 ID (생략 시 현재 공간 유지; HomeContext 공간 목록에서 확인)
        """
        core = _get_global_agent_core()
        if not core:
            return "에러: 에이전트 코어에 접근할 수 없습니다."
        registered = core.home.devices.get((node_id, ep))
        is_unassigned = node_id in {u.get("node_id") for u in core.home.unassigned_devices}
        if registered is None and not is_unassigned:
            return f"에러: '{node_id}' 는 등록·할당 대기 기기 목록에 없습니다."
        # 부분 병합 — 미지정 인수는 기존 등록값 유지(이름변경=공간유지 / 이동=이름유지).
        if not label and registered:
            label = registered.get("label", "")
        if not space_id and registered:
            space_id = registered.get("space_id", "")
        if not label:
            return "에러: 기기에 부여할 이름(label)이 필요합니다."
        if space_id and space_id not in {sp["id"] for sp in core.home.spaces}:
            return f"에러: 공간 '{space_id}' 가 존재하지 않습니다."
        stub = core.home.gateway_stub
        if not stub:
            return "에러: Gateway 서비스 채널이 작동하지 않습니다."
        try:
            resp = stub.AssignDevice(gateway_pb2.AssignDeviceRequest(
                node_id=node_id, ep=ep, label=label, space_id=space_id), timeout=5.0)
        except Exception as e:
            log.error("assign_device RPC failed", node_id=node_id, err=str(e))
            return f"에러: 기기 할당 통신 오류: {e}"
        if resp.ok:
            log.info("assign_device done", node_id=node_id, label=label, space_id=space_id, event="device.assigned")
            verb = "등록" if registered is None else "갱신"
            return f"'{label}' 기기를 {verb}했습니다. (잠시 후 집안 현황에 반영됩니다)"
        return f"기기 할당 실패: {resp.error}"

    # ── 게스트 출입 도구 — grant_guest_access (svc-agent.md §341, D23-1 M7) ─────
    @tool
    def grant_guest_access(node_id: str, ep: int, guest_name: str, start_ts: int, end_ts: int) -> str:
        """도어락에 방문 기간 한정 임시 PIN 을 발급합니다("손님 방문해 — 오늘 저녁부터 내일까지").
        인수:
        - node_id, ep: 대상 도어락 기기
        - guest_name: 방문자 이름
        - start_ts, end_ts: 유효 기간(Epoch seconds). 자연어 일시를 epoch 로 변환해 전달.
        ※ 물리 출입 부여는 고위험 — 'omnihub:critical' 권한이 필요합니다.
        """
        core = _get_global_agent_core()
        if not core:
            return "에러: 에이전트 코어에 접근할 수 없습니다."
        dev = core.home.devices.get((node_id, ep))
        if dev is None:
            return f"에러: 기기 {node_id}:{ep} 가 등록되어 있지 않습니다."
        if 257 not in dev.get("clusters", {}):
            return f"에러: '{dev.get('label') or node_id}' 는 도어락이 아닙니다(PIN 발급 불가)."
        if not dev["online"] and not dev.get("sleeping", False):
            return f"에러: '{dev.get('label') or node_id}' 도어락이 오프라인 상태입니다."
        stub = core.home.matter_stub
        if not stub:
            return "에러: Matter 서비스 채널이 작동하지 않습니다."
        try:
            resp = stub.GrantGuestAccess(matter_pb2.GrantGuestAccessRequest(
                node_id=node_id, ep=ep, guest_name=guest_name,
                start_ts=int(start_ts), end_ts=int(end_ts)), timeout=10.0)
        except Exception as e:
            log.error("grant_guest_access RPC failed", node_id=node_id, err=str(e))
            return f"에러: 게스트 PIN 발급 통신 오류: {e}"
        if resp.ok:
            log.info("grant_guest_access granted", node_id=node_id, guest=guest_name, event="device.guest_granted")
            return f"'{guest_name}' 방문자용 임시 PIN 이 발급되었습니다: {resp.pin} (유효 기간 내에만 동작합니다)"
        return f"게스트 출입 부여 실패: {resp.error}"

    @tool
    def query_sensor_history(
        metric: str,
        space_id: Optional[str] = None,
        node_id: Optional[str] = None,
        ep: Optional[int] = None,
        hours: int = 24,
        agg: str = "avg",
        bucket: str = "none",
        limit: int = 50,
    ) -> str:
        """센서 이력·통계를 조회·집계하는 단일 도구입니다(DuckDB 사전 집계 후 요약만 반환).
        인수:
        - metric: 'temperature'|'humidity'|'occupancy'|'power_w'|'co2'|'pm25'|'pm10'
                  |'illuminance'|'on_off'|'lock'|'contact' (폐쇄형)
        - space_id: 공간 단위 대상(예: 'space-living'). node_id/ep 와 병용 가능.
        - node_id, ep: 기기 단위 대상(미지정=조건에 맞는 전체)
        - hours: 조회 시간범위(기본 24)
        - agg: 'raw'|'avg'|'min'|'max'|'sum'|'last'|'kwh'|'duration_on' (기본 avg)
               kwh=power_w 시간가중 적분(kWh) · duration_on=0/1 메트릭 ON 지속(시간)
        - bucket: 'none'|'hour'|'day' — 시간 버킷 분할(기본 none)
        - limit: raw 전용 가드(기본 50, 초과 시 최신 50행+잘림 안내)
        단위는 실사용 단위로 정규화(°C·%RH·W·ppm·µg/m³·0/1)됩니다. illuminance 만 Matter 로그스케일 원시값.
        """
        # 1. 폐쇄형 검증 + 메트릭-집계 호환 검증
        if metric not in _SENSOR_METRICS:
            return f"에러: 알 수 없는 metric '{metric}'. 지원: {', '.join(sorted(_SENSOR_METRICS))}"
        if agg not in _SENSOR_AGGS:
            return f"에러: 알 수 없는 agg '{agg}'. 지원: {', '.join(sorted(_SENSOR_AGGS))}"
        if bucket not in _SENSOR_BUCKETS:
            return f"에러: 알 수 없는 bucket '{bucket}'. 지원: none|hour|day"
        if agg == "kwh" and metric != "power_w":
            return "에러: agg='kwh'는 metric='power_w'에만 사용할 수 있습니다."
        if agg == "duration_on" and metric not in _SENSOR_BINARY:
            return f"에러: agg='duration_on'은 0/1 메트릭({', '.join(sorted(_SENSOR_BINARY))})에만 사용할 수 있습니다."

        # 2. WHERE 절 조립
        where = ["metric = ?", "ts >= now() - ? * INTERVAL '1 hour'"]
        params: list = [metric, hours]
        if space_id:
            where.append("space_id = ?"); params.append(space_id)
        if node_id:
            where.append("node_id = ?"); params.append(node_id)
        if ep is not None:
            where.append("endpoint_id = ?"); params.append(ep)
        where_sql = " AND ".join(where)
        unit = _SENSOR_UNIT.get(metric, "")

        def _wrap(data: list, extra: Optional[dict] = None) -> str:
            payload = {"metric": metric, "unit": unit, "agg": agg, "data": data}
            if extra:
                payload.update(extra)
            return json.dumps(payload, ensure_ascii=False, default=str)

        log.info("query_sensor_history", metric=metric, agg=agg, bucket=bucket, hours=hours,
                 space_id=space_id, node_id=node_id, ep=ep)
        conn = None
        try:
            conn = duckdb.connect(DUCKDB_PATH)

            # 3a. raw — 최신순 행 반환(limit 가드)
            if agg == "raw":
                rows = conn.execute(
                    f"SELECT ts, node_id, endpoint_id, value FROM sensor_view "
                    f"WHERE {where_sql} ORDER BY ts DESC LIMIT ?", params + [limit + 1]).fetchall()
                truncated = len(rows) > limit
                rows = rows[:limit]
                data = [{"ts": str(r[0]), "node_id": r[1], "ep": r[2], "value": r[3]} for r in rows]
                return _wrap(data, {"truncated": truncated} if truncated else None)

            # 3b. kwh / duration_on — 기기별 구간 적분(LAG 윈도우, 좌-리만)
            if agg in ("kwh", "duration_on"):
                if agg == "kwh":
                    contrib = "pv * date_diff('second', pts, ts) / 3600000.0"   # W·s → kWh
                else:
                    contrib = "CASE WHEN pv = 1.0 THEN date_diff('second', pts, ts) ELSE 0 END / 3600.0"  # s → h
                inner = (f"SELECT ts, "
                         f"LAG(value) OVER (PARTITION BY node_id, endpoint_id ORDER BY ts) AS pv, "
                         f"LAG(ts)    OVER (PARTITION BY node_id, endpoint_id ORDER BY ts) AS pts "
                         f"FROM sensor_view WHERE {where_sql}")
                if bucket == "none":
                    row = conn.execute(
                        f"SELECT SUM({contrib}) FROM ({inner}) WHERE pts IS NOT NULL", params).fetchone()
                    return _wrap([{"value": round(row[0] or 0.0, 4)}])
                be = "INTERVAL '1 hour'" if bucket == "hour" else "INTERVAL '1 day'"
                rows = conn.execute(
                    f"SELECT time_bucket({be}, pts) AS b, SUM({contrib}) FROM ({inner}) "
                    f"WHERE pts IS NOT NULL GROUP BY b ORDER BY b", params).fetchall()
                return _wrap([{"bucket_ts": str(r[0]), "value": round(r[1] or 0.0, 4)} for r in rows])

            # 3c. avg/min/max/sum/last
            valexpr = {"avg": "avg(value)", "min": "min(value)", "max": "max(value)",
                       "sum": "sum(value)", "last": "max_by(value, ts)"}[agg]
            if bucket == "none":
                row = conn.execute(f"SELECT {valexpr} FROM sensor_view WHERE {where_sql}", params).fetchone()
                if row is None or row[0] is None:
                    return _wrap([])
                return _wrap([{"value": round(row[0], 3)}])
            be = "INTERVAL '1 hour'" if bucket == "hour" else "INTERVAL '1 day'"
            rows = conn.execute(
                f"SELECT time_bucket({be}, ts) AS b, {valexpr} FROM sensor_view "
                f"WHERE {where_sql} GROUP BY b ORDER BY b", params).fetchall()
            return _wrap([{"bucket_ts": str(r[0]), "value": round(r[1], 3)} for r in rows if r[1] is not None])

        except Exception as e:
            log.error("query_sensor_history failed", metric=metric, agg=agg, err=str(e))
            return f"에러: 센서 이력 조회 중 오류가 발생했습니다: {str(e)}"
        finally:
            if conn:
                conn.close()

    @tool
    def dismiss_suggestion(suggestion_id: str) -> str:
        """사용자가 자동화 제안을 거부했을 때 호출합니다.
        인수:
        - suggestion_id: 거부할 제안 ID (예: 'sug-a1b2c3d4')
        """
        try:
            conn = db.connect_sqlite()
            cursor = conn.execute(
                "UPDATE pending_suggestions SET status = 'dismissed' WHERE id = ?;",
                (suggestion_id,)
            )
            conn.commit()
            affected = cursor.rowcount
            conn.close()
            if affected == 0:
                log.warning("Suggestion dismiss matched no rows", suggestion_id=suggestion_id)
                return f"에러: 제안 ID '{suggestion_id}'를 찾을 수 없습니다."
            log.info("Suggestion dismissed", suggestion_id=suggestion_id, event="automation.suggestion_resolved")
            return "제안을 거부 처리했습니다."
        except Exception as e:
            log.error("Failed to dismiss suggestion", suggestion_id=suggestion_id, err=str(e))
            return f"에러: {e}"



_global_agent_core = None

def _get_global_agent_core() -> Optional[AgentCore]:
    return _global_agent_core

def set_global_agent_core(core: AgentCore):
    global _global_agent_core
    _global_agent_core = core

