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
from pydantic import ValidationError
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

from core import prompts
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


def _current_turn_messages(messages: list) -> list:
    """마지막 HumanMessage 이후 슬라이스 — tool-loop 가드 근거를 현재 턴으로 한정(D30 M4).

    스레드 전체 이력(add_messages 리듀서+체크포인터, 턴·재시작 초월 누적)을 근거로 삼으면
    이전 턴의 stale 결과가 재생된다(실측: 복구 후에도 "'on' 미지원" 재생). 같은 턴 내
    다중 라운드 폭주 차단은 보존하고, 턴이 바뀌면 동일 인자도 정상 재실행한다(물리 제어의
    반복 요청은 사용자 의도). HumanMessage 부재(automation_graph)면 전체 반환(현행 유지).
    """
    from langchain_core.messages import HumanMessage
    for i in range(len(messages) - 1, -1, -1):
        if isinstance(messages[i], HumanMessage):
            return messages[i + 1:]
    return messages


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
        # 폴백 = 확정 규격 핀(DESIGN.md 기본 LLM 모델 락인) — LM Studio 서빙 qwen3.5 9B MLX.
        base_url = os.getenv("LLM_BASE_URL", "http://127.0.0.1:1234/v1")
        model = os.getenv("LLM_MODEL", "qwen/qwen3.5-9b")
        # 폭주 생성 백스톱(plan-agent-prompt-tuning §P13 운영 리스크, 라이브 실측 2026-07-05):
        # max_tokens = 흐르는 폭주(끝없는 생성) 캡 · timeout = 스톨 스트림(httpx read=청크 간) 캡.
        # 정상 턴은 수백 토큰·수십 초라 여유폭 큼 — 병리적 생성만 자른다. 둘은 상보적이며,
        # 취소 전파(_llm_node async 화)와 함께 단일 러너 LLM 서버의 무한 점유를 3중 차단.
        max_tokens = int(os.getenv("LLM_MAX_TOKENS", "2048"))
        request_timeout = float(os.getenv("LLM_REQUEST_TIMEOUT", "180"))
        # 하이브리드 추론(thinking) 제어 — OpenAI 호환 reasoning_effort(none|low|medium|high).
        # LM Studio 실측: none=추론 완전 오프(reasoning_content 0토큰). 빈값=파라미터 미전송(백엔드 기본).
        # chat_template_kwargs·/no_think 는 LM Studio qwen3.5 에서 무동작 — reasoning_effort 가 유일 경로.
        reasoning_effort = os.getenv("LLM_REASONING_EFFORT", "").strip().lower()
        llm_extra = {"reasoning_effort": reasoning_effort} if reasoning_effort else {}
        log.info("Initializing LangChain ChatOpenAI client", base_url=base_url, model=model,
                 max_tokens=max_tokens, request_timeout=request_timeout,
                 reasoning_effort=reasoning_effort or None)
        self.llm = ChatOpenAI(
            base_url=base_url,
            api_key="none",
            model=model,
            temperature=0.1,
            max_tokens=max_tokens,
            timeout=request_timeout,
            **llm_extra,
        )
        self.llm_auto = ChatOpenAI(
            base_url=base_url,
            api_key="none",
            model=model,
            temperature=0.0,
            max_tokens=max_tokens,
            timeout=request_timeout,
            **llm_extra,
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

    async def _automation_llm_node(self, state: AutomationState):
        messages = state["messages"]
        tool_call_count = state.get("tool_call_count", 0)
        # 트리거 시점에 고정된 HomeContext 스냅샷을 사용한다(그래프 실행 중 재조회 금지, §220).
        # 스냅샷 미주입(레거시 호출) 시에만 현재 컨텍스트로 폴백.
        home_ctx = state.get("home") or self.home.get_prompt_context()
        # P3(plan-agent-prompt-tuning) — control 룰의 본질은 조건 판단·환경 대응(create_control_rule).
        # 무조건 즉시-control_device 지시는 조건 검증을 건너뛰게 하고, 다중기기 1콜 규칙 부재는
        # 라운드 폭주(5회 캡)를 유발했다. 배치는 P1 과 동일: 정적 지시 앞, 동적 컨텍스트 뒤.
        # 정적부 정본 = core/prompts.py (P12 — LLM_PROMPT_LANG ko/en 스위치).
        system_instruction = prompts.automation_static()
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
        # async ainvoke — 취소 전파(§P13): 그래프 태스크가 취소되면 httpx 연결이 닫혀
        # LLM 서버측 생성이 중단된다(동기 invoke 는 스레드 실행이라 취소가 닿지 않았다).
        with metrics.stage_timer("llm_node"):
            response = await self.llm_auto.bind_tools(tools_list).ainvoke(full_messages)
        return {"messages": [response], "tool_call_count": tool_call_count}

    async def _llm_node(self, state: ChatState):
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
        # 로컬 LLM 서버(prefix KV-cache)의 재계산을 줄인다. 치환은 household_tz 뿐(세대 고정)이라
        # 라운드·턴 간 바이트 불변 — 새 지시문은 정적부에만 추가하고 동적 값을 끼워 넣지 말 것.
        # 정적부 정본 = core/prompts.py (P6 번호 규칙 6개 + P12 LLM_PROMPT_LANG ko/en 스위치).
        system_instruction = prompts.chat_static(self.home.household_tz)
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

        # async ainvoke — 취소 전파(§P13): gRPC 클라이언트 disconnect/deadline 로 핸들러 태스크가
        # 취소되면 httpx 연결이 닫혀 LLM 서버측 생성이 중단된다. 동기 invoke 는 LangGraph 가
        # 워커 스레드에서 실행해 취소가 닿지 않아, 폭주 생성이 단일 러너를 무한 점유했다(실측).
        with metrics.stage_timer("llm_node"):
            response = await llm_with_tools.ainvoke(full_messages)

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
        # prior_sigs = 현재 턴 내 직전 라운드들의 결과(D30 M4 — 턴 스코프, 이전 턴 stale 재생 금지),
        # seen_this_round = 같은 라운드 내 중복(병렬 tool_calls).
        prior_sigs = _prior_tool_sigs(_current_turn_messages(messages))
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
                        # D30 M2 — 전 예외 → ToolMessage(E6 동형: 개별 호출 실패는 그 호출만, 스트림 불사).
                        # LLM 이 잘못된 스키마로 호출하면 pydantic ValidationError 가 그래프 밖까지
                        # 전파돼 채팅 전체가 죽던 결함의 최종 안전망. 오류는 ToolMessage 로 되돌려
                        # 자가교정 유도(5회 캡·중복 가드가 폭주 차단).
                        try:
                            with metrics.stage_timer("tool_call", tool=tool_name):
                                res = t.invoke(tool_args)
                        except ValidationError as ve:
                            # PII: 인자 값(input_value) 미로깅 — loc·msg 요약만.
                            issues = "; ".join(
                                f"{'.'.join(str(p) for p in e.get('loc', ()))}: {e.get('msg', '')}"
                                for e in ve.errors()
                            )
                            log.warning("Tool args validation failed", tool=tool_name,
                                        issues=issues, event="tool.args_invalid")
                            res = (f"[인자 오류] '{tool_name}' 호출 인자가 도구 스키마와 다릅니다 — {issues}. "
                                   "도구 설명의 인자 스키마에 맞춰 인자를 수정해 다시 호출하세요.")
                        except Exception as e:
                            log.error("Tool invocation failed", tool=tool_name, err=str(e),
                                      event="tool.invoke_failed")
                            res = f"[도구 오류] '{tool_name}' 실행 중 내부 오류가 발생했습니다. 사용자에게 실패를 안내하세요."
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
        """The single tool for controlling smart-home devices. Controls multiple devices in ONE call (D5).
        Args:
        - targets: array of control targets — `[{"node_id": "node-0001", "ep": 1}, ...]` (length 1 for
                   a single device). The same action applies to every target; different actions
                   require separate calls.
        - action: command to execute —
                  'on' | 'off' | 'toggle' | 'moveToLevel' (brightness)
                  | 'moveToHue' | 'moveToSaturation' | 'moveToColorTemperature' (light color)
                  | 'lockDoor' | 'unlockDoor' | 'open' | 'close'
                  | 'upOrOpen' | 'downOrClose' | 'stopMotion' | 'goToLiftPercentage' (blinds)
                  | 'start' | 'pause' | 'resume' | 'stop' (appliance run: washer/dryer …)
                  | 'setCoolingSetpoint' | 'setHeatingSetpoint' | 'setThermostatMode' (HVAC absolute)
                  | 'setpointRaiseLower' (relative temperature step) | 'setFanMode' | 'setFanPercent' (fan).
                  (Never pass a cluster — the router resolves the cluster from the action.)
        - value: (optional) moveToLevel 0~254 · moveToHue/moveToSaturation 0~254 ·
                 moveToColorTemperature mireds · goToLiftPercentage 0~100 (%, 100 = fully closed) ·
                 setCoolingSetpoint/setHeatingSetpoint °C (e.g. 26) ·
                 setThermostatMode 'off'|'auto'|'cool'|'heat' · setpointRaiseLower ±°C (e.g. 1 = +1°C, -2 = -2°C) ·
                 setFanMode 'off'|'low'|'medium'|'high'|'on'|'auto' · setFanPercent 0~100.
                 setCoolingSetpoint = cooling (aircon) target, setHeatingSetpoint = heating target.
        Reports success/failure per target (best-effort — one target's failure does not block the rest).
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
        """Registers a control-type automation rule — on trigger, an LLM interprets the natural-language
        instruction and controls devices. Suited to actions needing condition judgment or environment
        response (e.g. '추우면 보일러 켜기').
        Args:
        - name: rule name (e.g. '평일 아침 거실 조명')
        - trigger_events: trigger DSL array — follow the trigger DSL in system prompt Rule 3 (규칙 3)
          (cron/datetime/rrule = time triggers, event/absence = event triggers;
           rrule REQUIRES a DTSTART line with an embedded TZID)
        - action_text: natural-language description of the action (e.g. '거실 조명을 켜고 밝기를 50%로 맞춰줘')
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
        """Registers a notify-type automation rule — on trigger, sends a template message (no LLM).
        Args:
        - name: rule name (e.g. '현관문 열림 알림')
        - trigger_events: trigger DSL array (follow the trigger DSL in system prompt Rule 3 / 규칙 3)
        - template: notification message template — trigger payload fields substitute as {field}
        - severity: 'normal' (presence routing, respects do-not-disturb) | 'critical' (forced to all
          channels). Default normal
        - audience: 'household' (all members) | 'user:{user_id}'. Default household
        - dedup_field: (optional) payload field name used for dedup. Omit = per-rule dedup
        - dedup_window: (optional) dedup window in seconds. Omit = default 60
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
        """Registers a direct-control automation rule — on trigger, executes a command sequence
        immediately without an LLM. Suited to deterministic low-latency actions
        (e.g. '버튼 누르면 정해진 씬 실행').
        Args:
        - name: rule name (e.g. '취침 씬')
        - trigger_events: trigger DSL array (follow the trigger DSL in system prompt Rule 3 / 규칙 3)
        - commands: command sequence array — item forms:
            {"op":"invoke","node_id":"node-1","ep":1,"cl":6,"command":"off"}
            {"op":"write","node_id":"node-1","ep":1,"cl":8,"attribute":"currentLevel","value":30}
          (Device existence and cluster support are fully validated at registration time.)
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
        """Returns every registered automation rule (enabled and disabled). To modify/delete/toggle
        a rule, call this first to find its rule_id. (Users never know rule_ids — match by the
        rule's name/content against what the user said.)"""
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
        """Partially updates an existing automation rule (only the provided fields change). Find the
        rule_id with list_automation_rules first. seed_key·source·action_type cannot be changed
        (to change the action class, delete and recreate). Always customize seed rules with this
        tool — never delete them (prevents duplicate re-seeding).
        Args: rule_id (required) · name · trigger_events (DSL array) · action_text (control) ·
              template/severity/audience/dedup_field/dedup_window (notify)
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
        """Enables/disables an automation rule. Find the rule_id with list_automation_rules first.
        Args: rule_id · enabled (true = enable, false = disable)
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
        """Deletes an automation rule. Find the rule_id with list_automation_rules first.
        Delete only when the user explicitly asks; if the target is ambiguous, ask back first and
        offer disabling (toggle) as the alternative. (Seed rules auto-restore on re-enable, but
        prefer update to preserve customizations.)
        Args: rule_id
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
        """Sends an immediate resident message/notification in one call, without any rule
        (e.g. "아빠한테 저녁 먹으래 전해줘").
        Args:
        - target: 'household' (all members) | 'user:{user_id}'. Resolve names to user_id via the
          family profiles in HomeContext.
        - message: the message to deliver (sent verbatim — no template substitution)
        severity is fixed to normal (critical forced delivery is reserved for emergency systems).
        One send per utterance.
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
        """Registers/changes the name (label) and space (space_id) of an already-commissioned device.
        The two are independent — partial updates work; omitted args keep their current values:
        - Name only: label — name an 'unassigned' device (controllable even without a space) or
          rename a registered device (space kept). e.g. "거실등으로 등록해줘" · "이름 안방등으로 바꿔줘"
        - Space only: space_id — move to another space (name kept). e.g. "거실등을 침실로 옮겨줘"
        - Both: assign name + space at once
        ⚠️ Does NOT add (commission) a new device to the network — adding is mobile-app only.
        Args:
        - node_id: target device node ID (must exist in HomeContext's device list or the unassigned list)
        - ep: endpoint number
        - label: name to set (omit = keep current name)
        - space_id: space ID to place into (omit = keep current space; see the space list in HomeContext)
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
        """Issues a visit-period-limited temporary PIN on a door lock
        (e.g. "손님 방문해 — 오늘 저녁부터 내일까지").
        Args:
        - node_id, ep: target door lock device
        - guest_name: visitor name
        - start_ts, end_ts: validity window (epoch seconds). Convert natural-language times to epoch.
        ※ Granting physical entry is high-risk — requires the 'omnihub:critical' scope.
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
        """The single tool for querying/aggregating sensor history (pre-aggregated in DuckDB;
        returns summaries only).
        Args:
        - metric: 'temperature'|'humidity'|'occupancy'|'power_w'|'co2'|'pm25'|'pm10'
                  |'illuminance'|'on_off'|'lock'|'contact' (closed set)
        - space_id: per-space target (e.g. 'space-living'). Combinable with node_id/ep.
        - node_id, ep: per-device target (omit = everything matching)
        - hours: time range to query (default 24)
        - agg: 'raw'|'avg'|'min'|'max'|'sum'|'last'|'kwh'|'duration_on' (default avg)
               kwh = time-weighted integral of power_w (kWh) · duration_on = ON duration of a 0/1 metric (hours)
        - bucket: 'none'|'hour'|'day' — time bucketing (default none)
        - limit: raw-only guard (default 50; excess returns the newest 50 rows + a truncation notice)
        Values are normalized to real-world units (°C·%RH·W·ppm·µg/m³·0/1); only illuminance stays
        Matter log-scale raw.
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
        """Call when the user declines an automation suggestion.
        Args:
        - suggestion_id: ID of the suggestion to dismiss (e.g. 'sug-a1b2c3d4')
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

