import os
import re
import json
import time
import uuid
import asyncio
import sqlite3
import zoneinfo
import duckdb
import grpc
from datetime import datetime, timedelta, timezone
from typing import Dict, List, Tuple, Any, Optional, Annotated
import string
from google.protobuf.struct_pb2 import Struct
from google.protobuf.json_format import MessageToDict
from langchain_openai import ChatOpenAI
from langchain_core.messages import HumanMessage, SystemMessage, AIMessage, ToolMessage
from langchain_core.tools import tool
from langgraph.graph import StateGraph, END
from langgraph.graph.message import add_messages
from typing_extensions import TypedDict

import sys
sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../packages/shared-py")))

from omnihub_shared.proto import gateway_pb2, gateway_pb2_grpc
from omnihub_shared.proto import matter_pb2, matter_pb2_grpc
from omnihub_shared.proto import ext_tools_pb2, ext_tools_pb2_grpc
from omnihub_shared.logger import get_logger
import db

log = get_logger("agent")  # 규약: service="agent" 단일 (CLAUDE.md 로깅 규격)

SQLITE_DB_PATH = "/tmp/omnihub/agent.db"
DUCKDB_PATH = "/tmp/omnihub/agent.duckdb"

def get_runtime_dir() -> str:
    runtime_dir = "/var/run/omnihub"
    if os.path.exists(runtime_dir) and os.access(runtime_dir, os.W_OK):
        return runtime_dir
    fallback_dir = "/tmp/omnihub"
    os.makedirs(fallback_dir, exist_ok=True)
    return fallback_dir

RUNTIME_DIR = get_runtime_dir()
GATEWAY_SOCKET = os.path.join(RUNTIME_DIR, "gateway-grpc.sock")
MATTER_SOCKET = os.path.join(RUNTIME_DIR, "matter-grpc.sock")
REDIS_SOCKET = os.path.join(RUNTIME_DIR, "redis.sock")


def resolve_grpc_target(target: str) -> str:
    """env target("unix:/path" | "host:port") → grpcio 채널/포트 문자열.

    grpcio는 "unix:/abs/path"(UDS)와 "host:port"(TCP)를 그대로 받는다.
    """
    if target.startswith("unix:"):
        return "unix:/" + target[len("unix:"):].lstrip("/")
    return target


def grpc_bind_target(target: str) -> str:
    """server bind 용. UDS=unix:/path 그대로, TCP=0.0.0.0:port(전 인터페이스).
    dial(resolve_grpc_target)은 host:port 유지 — 멀티컨테이너 bind/dial 분리."""
    if target.startswith("unix:"):
        return resolve_grpc_target(target)
    return "0.0.0.0:" + target.rsplit(":", 1)[-1]


def is_uds_target(target: str) -> bool:
    return target.startswith("unix:")


def uds_path(target: str) -> str:
    """UDS target에서 소켓 파일 절대경로 추출."""
    return "/" + target[len("unix:"):].lstrip("/")


# gRPC 엔드포인트: OMNIHUB_*_GRPC 미설정 시 UDS 소켓 경로를 기본값으로 한다.
GATEWAY_GRPC = os.getenv("OMNIHUB_GATEWAY_GRPC") or f"unix:{GATEWAY_SOCKET}"
MATTER_GRPC = os.getenv("OMNIHUB_MATTER_GRPC") or f"unix:{MATTER_SOCKET}"

# 서비스 liveness(self-heartbeat + 멀티 리더) 공통 규약.
HEALTH_TTL = 15       # 키 만료(초) — 3회 누락=사망
HEALTH_INTERVAL = 5   # heartbeat 주기(초)


def health_key(svc: str) -> str:
    return f"omnihub:sys:health:{svc}"  # 정본: redis-keys §8 (sys:health:{name})
LOCAL_TZ = zoneinfo.ZoneInfo(os.getenv("TZ", "Asia/Seoul"))

# Matter 클러스터 ID → 표시명 (DM3 기준 21개)
CLUSTER_NAMES: Dict[int, str] = {
    6:     "OnOff (전원 제어)",
    8:     "LevelControl (밝기 제어)",
    768:   "ColorControl (색상 제어)",
    513:   "Thermostat (냉난방 온도조절)",
    514:   "FanControl (팬 제어)",
    516:   "ThermostatUserInterfaceConfiguration (온도조절기 UI 잠금)",
    1024:  "IlluminanceMeasurement (조도 측정)",
    1026:  "TemperatureMeasurement (온도 측정)",
    1029:  "RelativeHumidityMeasurement (습도 측정)",
    1030:  "OccupancySensing (재실 감지)",
    1280:  "IasZone (보안/누수 감지)",
    257:   "DoorLock (도어락 제어)",
    258:   "WindowCovering (블라인드/커튼 제어)",
    64636: "AirQuality (공기질 등급)",
    1037:  "CarbonDioxideConcentrationMeasurement (CO2 농도)",
    91:    "PowerSource (배터리/전원 상태)",
    144:   "ElectricalPowerMeasurement (전력 계측)",
    96:    "OperationalState (세탁기/건조기 동작 상태)",
    129:   "ValveConfigurationAndControl (급수 밸브)",
    1066:  "Pm25ConcentrationMeasurement (PM2.5 미세먼지)",
    1069:  "Pm10ConcentrationMeasurement (PM10 미세먼지)",
}

# control action → cluster ID 단일 정본 (D25 §25.5-c) — fast_path 와 공유(control_cl.py).
from control_cl import ACTION_CL, WRITE_ATTR

# ── device_type canon (D25 §25.4) — device_type_id → {en, ko} 공유 정적 JSON ────────
# en=LLM 추론(matter.js 표준명 미러) · ko=UI/응답(수기). 키=숫자 device_type_id(cluster_id 아님).
_CANON_PATH = os.path.abspath(os.path.join(os.path.dirname(__file__), "../../packages/device-canon/device-types.json"))

def _load_device_canon() -> Dict[str, Dict[str, str]]:
    try:
        with open(_CANON_PATH, "r", encoding="utf-8") as f:
            return json.load(f).get("types", {})
    except Exception as e:
        log.error("Failed to load device-type canon; degrading to numeric labels", path=_CANON_PATH, err=str(e))
        return {}

_DEVICE_CANON: Dict[str, Dict[str, str]] = _load_device_canon()

def device_type_names(device_type: int) -> Tuple[str, str]:
    """device_type(숫자) → (en, ko). canon-miss/미번역은 빈 문자열로 graceful degrade(§25.4).

    reg 의 device_type 은 정수이므로 문자열 키로 조회. ko 미번역 시 호출측에서 en 폴백."""
    entry = _DEVICE_CANON.get(str(device_type)) if device_type else None
    if not entry:
        return ("", "")
    return (entry.get("en", ""), entry.get("ko", ""))


class SafeFormatter(string.Formatter):
    def get_value(self, key, args, kwargs):
        if isinstance(key, str):
            return kwargs.get(key, f"{{N/A: {key} 누락}}")
        return string.Formatter.get_value(self, key, args, kwargs)

_safe_formatter = SafeFormatter()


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
            payload = payload[:_EXT_MAX_RESULT_CHARS] + " … [결과 절단]"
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

    type_map = {"string": str, "integer": int, "number": float, "boolean": bool, "object": dict}
    field_defs = {k: (type_map.get(v, str), Field(..., description=k)) for k, v in input_schema.items()}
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
            args_struct.update({k: v for k, v in kwargs.items() if k != "_unused"})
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


# 백그라운드 태스크 강참조 레지스트리 — asyncio 는 task 를 약참조로만 보유하므로(Python 공식
# 문서 경고), 참조를 저장하지 않은 create_task 는 suspended 상태에서 GC 에 수거될 수 있다(main.py
# _spawn 과 동형 — L3 회귀 가드 참조). core.py 는 main.py 를 import 하지 않으므로(순환 방지)
# 동일 패턴을 자체 보유한다.
_background_tasks: "set[asyncio.Task]" = set()


def _spawn(coro) -> "asyncio.Task":
    """create_task + 강참조 유지(GC 수거 방지). 완료 시 set 에서 자동 제거."""
    task = asyncio.create_task(coro)
    _background_tasks.add(task)
    task.add_done_callback(_background_tasks.discard)
    return task


def _mirror_regs_to_duckdb(devices: dict):
    """B2 — DuckDB device_registrations_cache 전체 재구축 (DELETE+INSERT mutate).
    db.duckdb_mutate 경유(재시도 래퍼) 전용 sync 헬퍼."""
    conn = duckdb.connect(DUCKDB_PATH)
    try:
        conn.execute("DELETE FROM device_registrations_cache;")
        for (node_id, ep), dev in devices.items():
            conn.execute(
                "INSERT OR REPLACE INTO device_registrations_cache (node_id, endpoint_id, label, space_id) VALUES (?, ?, ?, ?);",
                (node_id, ep, dev["label"], dev["space_id"])
            )
        conn.commit()
    finally:
        conn.close()


def _insert_state_log(node_id: str, ep: int, cl: int, attribute: str, value: str, source: str):
    """B3 — DuckDB device_state_log append-only INSERT (firehose).
    asyncio.to_thread 직접 경유 — mutate 래퍼 불요(lock/retry-free 정책)."""
    conn = duckdb.connect(DUCKDB_PATH)
    try:
        conn.execute(
            "INSERT INTO device_state_log (ts, node_id, endpoint_id, cluster_id, attribute, value, source) VALUES (?, ?, ?, ?, ?, ?, ?);",
            (datetime.now(timezone.utc), node_id, ep, cl, attribute, value, source)
        )
        conn.commit()
    finally:
        conn.close()


class HomeContext:
    def __init__(self, redis_client):
        self.redis = redis_client
        self.spaces: List[Dict[str, str]] = []
        # key: (node_id, ep) -> value: {label, space_id, online, clusters: {cl_id: {attr: val}}}
        self.devices: Dict[Tuple[str, int], Dict[str, Any]] = {}
        self.unassigned_devices: List[Dict[str, Any]] = []
        self.user_profiles: Dict[str, Dict[str, Any]] = {}
        self.presence: Dict[str, bool] = {}  # user_id -> present (home source 평가 + household 집계)
        self.household_tz = LOCAL_TZ  # absence active_window 경계 산정용(state:home:household.timezone, S2 정합)
        self.extensions: Dict[str, Any] = {}
        # X4 — 확장 health-alive 게이팅용 미러(liveness_refresh_loop가 갱신). 미관측=fail-open(True).
        self.service_health: Dict[str, bool] = {}

        # gRPC stubs
        self.gateway_stub: Optional[gateway_pb2_grpc.GatewayServiceStub] = None
        self.matter_stub: Optional[matter_pb2_grpc.MatterServiceStub] = None

    async def init_grpc_stubs(self):
        # Configure gRPC serviceConfig for resilient retries
        retry_policy = {
            "methodConfig": [{
                "name": [{}],
                "retryPolicy": {
                    "maxAttempts": 5,
                    "initialBackoff": "0.1s",
                    "maxBackoff": "1.5s",
                    "backoffMultiplier": 2.0,
                    "retryableStatusCodes": ["UNAVAILABLE", "ABORTED"]
                }
            }]
        }
        options = [("grpc.service_config", json.dumps(retry_policy))]
        
        gw_target = resolve_grpc_target(GATEWAY_GRPC)
        log.info("Connecting to Gateway Service", target=gw_target)
        gw_channel = grpc.insecure_channel(gw_target, options=options)
        self.gateway_stub = gateway_pb2_grpc.GatewayServiceStub(gw_channel)

        mat_target = resolve_grpc_target(MATTER_GRPC)
        log.info("Connecting to Matter Service", target=mat_target)
        mat_channel = grpc.insecure_channel(mat_target, options=options)
        self.matter_stub = matter_pb2_grpc.MatterServiceStub(mat_channel)

    async def self_heal(self):
        """자가 치유: Gateway gRPC 또는 Redis Shared Cache로부터 최신 집 구조와 기기 상태 복구"""
        log.info("Starting HomeContext self-heal...")
        
        # 1. Fetch Home Profile (Spaces and Registrations)
        profile_loaded = False
        if self.gateway_stub:
            try:
                log.info("Fetching home profile from Gateway via gRPC...")
                response = await asyncio.to_thread(
                    self.gateway_stub.GetHomeProfile,
                    gateway_pb2.GetHomeProfileRequest(), timeout=5.0
                )
                self.spaces = [{"id": s.id, "name": s.name} for s in response.spaces]
                
                # 원자적 재구축을 위한 임시 맵
                temp_devices = {}
                for reg in response.device_registrations:
                    temp_devices[(reg.node_id, reg.endpoint_id)] = {
                        "label": reg.label,
                        "space_id": reg.space_id,
                        "device_type": reg.device_type,  # D25 §25.3 스냅샷 → canon(en/ko) 조회 키
                        "online": True,
                        "sleeping": False,
                        "clusters": {}
                    }
                self.devices = temp_devices
                profile_loaded = True
                log.info("Successfully fetched profile via gRPC", spaces_count=len(self.spaces), devices_count=len(self.devices))
            except Exception as e:
                log.warning("Failed to fetch home profile via Gateway gRPC, falling back to Redis", err=str(e))

        if not profile_loaded:
            try:
                # Fallback: Redis Cache (state:home:spaces & state:device:reg)
                spaces_raw = await self.redis.hgetall("omnihub:state:home:spaces")
                self.spaces = [{"id": k, "name": v} for k, v in spaces_raw.items()]

                regs_raw = await self.redis.hgetall("omnihub:state:device:reg")
                temp_devices = {}
                for k, v in regs_raw.items():
                    # k format: "node_id:ep"
                    try:
                        node_id, ep_str = k.rsplit(":", 1)
                        ep = int(ep_str)
                        info = json.loads(v)
                        temp_devices[(node_id, ep)] = {
                            "label": info.get("label", ""),
                            "space_id": info.get("space_id", ""),
                            "device_type": int(info.get("device_type", 0)),  # D25 §25.3 reg 스냅샷
                            "online": True,
                            "sleeping": False,
                            "clusters": {}
                        }
                    except Exception as ex:
                        log.error("Failed to parse device registration from Redis", key=k, val=v, err=str(ex))
                self.devices = temp_devices
                log.info("Successfully loaded profile from Redis cache", spaces_count=len(self.spaces), devices_count=len(self.devices))
            except Exception as e:
                log.error("Critically failed to load home profile from Redis cache", err=str(e), event="service.context_load_failed")

        # 2. Fetch Unassigned Devices
        try:
            unassigned_raw = await self.redis.hgetall("omnihub:state:device:unassigned")
            self.unassigned_devices = []
            for node_id, catalog_str in unassigned_raw.items():
                try:
                    self.unassigned_devices.append(json.loads(catalog_str))
                except Exception as ex:
                    log.error("Failed to parse unassigned device catalog", node_id=node_id, err=str(ex))
        except Exception as e:
            log.error("Failed to fetch unassigned devices from Redis", err=str(e))

        # 3. Populate devices' real-time cluster state from Redis.
        #    정본: state:device:attr:{node}:{ep} (Hash, 필드 cl:{cl}:{attr}·availability).
        #    열거 = index Set SMEMBERS → HGETALL (SCAN MATCH 금지, redis-keys §1.4·§3).
        try:
            members = await self.redis.smembers("omnihub:state:device:attr:index")
            for m in members:
                member = m.decode("utf-8") if isinstance(m, bytes) else m
                # member format: "{node_id}:{ep}"
                try:
                    node_id, ep_str = member.rsplit(":", 1)
                    ep = int(ep_str)
                except ValueError:
                    continue
                if (node_id, ep) not in self.devices:
                    continue
                state_raw = await self.redis.hgetall(f"omnihub:state:device:attr:{member}")
                clusters = {}
                for cl_attr, val in state_raw.items():
                    cl_attr_str = cl_attr.decode("utf-8") if isinstance(cl_attr, bytes) else cl_attr
                    val_str = val.decode("utf-8") if isinstance(val, bytes) else val
                    if cl_attr_str == "availability":
                        # M4 3-상태(online | offline | sleeping) → online/sleeping 파생
                        self.devices[(node_id, ep)]["online"] = (val_str == "online")
                        self.devices[(node_id, ep)]["sleeping"] = (val_str == "sleeping")
                    else:
                        # cl_attr format: cl:(cluster_id):(attribute)
                        subparts = cl_attr_str.split(":")
                        if len(subparts) >= 3 and subparts[0] == "cl":
                            try:
                                cl_id = int(subparts[1])
                            except ValueError:
                                continue
                            clusters.setdefault(cl_id, {})[subparts[2]] = val_str
                self.devices[(node_id, ep)]["clusters"] = clusters
            log.info("Successfully populated real-time device states from Redis (attr index)")
        except Exception as e:
            log.error("Failed to load real-time device states from Redis", err=str(e))

        # 4. Mirror to DuckDB device_registrations_cache (mutate: DELETE+INSERT → duckdb_mutate 재시도 래퍼)
        try:
            await asyncio.to_thread(db.duckdb_mutate, _mirror_regs_to_duckdb, self.devices)
            log.info("Successfully mirrored device registrations to DuckDB Cache")
        except Exception as e:
            log.error("Failed to mirror device registrations to DuckDB", err=str(e))

        # 4.5. Fetch User Profiles from Redis Shared Cache (state:home:profiles)
        try:
            profiles_raw = await self.redis.hgetall("omnihub:state:home:profiles")
            temp_profiles = {}
            for user_id, profile_json in profiles_raw.items():
                user_id_str = user_id.decode("utf-8") if isinstance(user_id, bytes) else user_id
                profile_json_str = profile_json.decode("utf-8") if isinstance(profile_json, bytes) else profile_json
                try:
                    temp_profiles[user_id_str] = json.loads(profile_json_str)
                except Exception as ex:
                    log.error("Failed to parse user profile from Redis cache", user_id=user_id_str, err=str(ex))
            self.user_profiles = temp_profiles
            log.info("Successfully loaded user profiles from Redis cache", profiles_count=len(self.user_profiles))
        except Exception as e:
            log.error("Failed to fetch user profiles from Redis Shared Cache", err=str(e))

        # 4.6. Presence 캐시 self-heal (state:home:presence, X2 소비자 측 — home source 평가용)
        try:
            presence_raw = await self.redis.hgetall("omnihub:state:home:presence")
            temp_presence = {}
            for uid, rec in presence_raw.items():
                uid_str = uid.decode("utf-8") if isinstance(uid, bytes) else uid
                rec_str = rec.decode("utf-8") if isinstance(rec, bytes) else rec
                try:
                    temp_presence[uid_str] = bool(json.loads(rec_str).get("present", False))
                except Exception:
                    pass
            self.presence = temp_presence
            log.info("Loaded presence cache from Redis", users=len(self.presence))
        except Exception as e:
            log.error("Failed to fetch presence from Redis Shared Cache", err=str(e))

        # 4.7. Household timezone self-heal (state:home:household.timezone, S2 정합 — absence active_window용)
        try:
            tz_raw = await self.redis.hget("omnihub:state:home:household", "timezone")
            if tz_raw:
                tz_str = tz_raw.decode("utf-8") if isinstance(tz_raw, bytes) else tz_raw
                self.household_tz = zoneinfo.ZoneInfo(tz_str)
                log.info("Loaded household timezone", tz=tz_str)
        except Exception as e:
            log.warning("Failed to load household timezone — fallback to LOCAL_TZ", err=str(e))

        # 5. Recover extension service manifests (omnihub:services Self-Healing)
        try:
            services_raw = await self.redis.hgetall("omnihub:sys:services")
            for svc_key, manifest_bytes in services_raw.items():
                svc_name = svc_key.decode("utf-8") if isinstance(svc_key, bytes) else svc_key
                manifest_str = manifest_bytes.decode("utf-8") if isinstance(manifest_bytes, bytes) else manifest_bytes
                try:
                    manifest = json.loads(manifest_str)
                    if svc_name not in self.extensions:
                        self.extensions[svc_name] = {"manifest": manifest, "cached_states": {}}
                    else:
                        self.extensions[svc_name]["manifest"] = manifest
                except Exception as ex:
                    log.error("Failed to parse extension manifest during self-heal", ext=svc_name, err=str(ex))
            if services_raw:
                log.info("Extension manifests recovered from Redis", count=len(services_raw))
        except Exception as e:
            log.error("Failed to recover extension manifests from Redis", err=str(e))


    def update_device_state(self, node_id: str, ep: int, cl: int, attribute: str, value: str, triggered_by: str = "user"):
        """GIL 원자적으로 인메모리 상태 갱신 및 DuckDB 영속화"""
        # cl=0, ep=0: matter 서비스 발행 노드 레벨 시스템 이벤트 → 해당 노드의 모든 엔드포인트에 전파
        if cl == 0 and ep == 0 and attribute in ('online', 'sleeping'):
            bool_val = value not in ('0', 'false', 'False')
            for (nid, ep_num), dev in self.devices.items():
                if nid == node_id and ep_num != 0:
                    dev[attribute] = bool_val
            return

        key = (node_id, ep)
        if key not in self.devices:
            # 프로필에 없는 경우 자가 치유 예약 또는 임시 등록
            self.devices[key] = {
                "label": f"Unknown {node_id}:{ep}",
                "space_id": "",
                "device_type": 0,  # attr-only 임시 등록 — reg 스냅샷 부재(canon-miss degrade)
                "online": True,
                "sleeping": False,
                "clusters": {}
            }

        clusters = self.devices[key]["clusters"]
        if cl not in clusters:
            clusters[cl] = {}

        # 1. 인메모리 상태 동기 갱신 (no await)
        clusters[cl][attribute] = value

        # 2. DuckDB 비동기 영속화 (triggered_by → source 도출)
        source = "rule" if triggered_by.startswith("rule") else "user"
        _spawn(self._log_state_to_duckdb(node_id, ep, cl, attribute, value, source))

    def log_matter_event(self, node_id: str, ep: int, cl: int, event_name: str, payload: dict):
        """M2 — Matter 프로토콜 Event 를 device_state_log 에 적재.
        attribute=`evt:{event_name}`, value=payload JSON, source='device'(db-schema §241).
        sensor_view 는 (cluster_id, attribute) 필터라 evt 행이 자동 제외(정규화 오염 없음)."""
        value = json.dumps(payload, ensure_ascii=False) if payload else "{}"
        _spawn(
            self._log_state_to_duckdb(node_id, ep, cl, f"evt:{event_name}", value, source="device"))

    async def _log_state_to_duckdb(self, node_id: str, ep: int, cl: int, attribute: str, value: str, source: str = "user"):
        try:
            await asyncio.to_thread(_insert_state_log, node_id, ep, cl, attribute, str(value), source)
        except Exception as e:
            log.error("Failed to write state log to DuckDB", node_id=node_id, ep=ep, cl=cl, err=str(e))

    def update_availability(self, node_id: str, ep: int, state: str) -> int:
        """M4 — availability 3-상태를 HomeContext 격리 반영(self_heal 파싱과 동형).
        online=즉시 도달 / sleeping=ICD 휴면(큐 허용) / offline=차단. 룰 평가는 하지 않는다.
        (node,ep) 추적 시 그 엔드포인트만, 아니면 노드 전 엔드포인트(물리 도달성)."""
        online = (state == "online")
        sleeping = (state == "sleeping")
        if (node_id, ep) in self.devices:
            targets = [(node_id, ep)]
        else:
            targets = [k for k in self.devices if k[0] == node_id]
        for k in targets:
            self.devices[k]["online"] = online
            self.devices[k]["sleeping"] = sleeping
        return len(targets)

    def set_presence(self, user_id: str, present: bool) -> bool:
        """presence 캐시 갱신 후 household 집계(any=재실) 반환.
        갱신-먼저-집계: 마지막 1인 외출 트랜지션이 stale 상태로 평가되지 않도록(advisor)."""
        self.presence[user_id] = bool(present)
        return any(self.presence.values())

    def build_dynamic_extension_context(self) -> str:
        """등록된 확장 서비스의 context_contributions를 100% 인메모리로 조립 (SafeFormatter + 1000자 가드레일)"""
        section_lines = []
        for name, ext_info in self.extensions.items():
            # X4 — health-alive JOIN: health 키 부재(하드 크래시=service_down 불발) 확장은
            # stale 상태 주입 금지. 미관측(아직 폴링 전)은 fail-open(True).
            if not self.service_health.get(name, True):
                continue
            manifest = ext_info.get("manifest", {})
            contribs = manifest.get("context_contributions")
            if not contribs or not isinstance(contribs, list):
                continue
            cached_states = ext_info.get("cached_states", {})
            for contrib in contribs:
                section_title = contrib.get("section_title")
                format_template = contrib.get("format_template")
                if not section_title or not format_template:
                    continue
                cache_key = contrib.get("redis_cache_key", "")
                state_dict = cached_states.get(cache_key, {})
                rendered = _safe_formatter.format(format_template, **state_dict)
                if len(rendered) > 1000:
                    rendered = rendered[:1000] + "\n... [글자 수 초과로 보안 차단 Truncated]"
                section_lines.append(f"=== {section_title} ===")
                section_lines.append(rendered)
                section_lines.append("")
        if not section_lines:
            return ""
        return "\n".join(["아래는 연동 서비스에서 제공하는 참고 정보입니다.", ""] + section_lines)

    def resolve_audience(self, audience: Optional[str]) -> List[str]:
        """notify audience(`household` | `user:{id}`)를 profiles 캐시 기반 user_id 집합으로 전개.
        Agent는 사람(user_id)까지만 안다 — 전송수단은 Messenger 소유(integration-messengers §2.7)."""
        if not audience:
            return []
        if audience == "household":
            return list(self.user_profiles.keys())
        if audience.startswith("user:"):
            uid = audience[len("user:"):]
            if uid in self.user_profiles:
                return [uid]
            log.warning("notify audience user_id not in profiles cache — skip", user_id=uid)
            return []
        log.warning("notify audience format unrecognized — skip", audience=audience)
        return []

    def get_prompt_context(self) -> str:
        """LLM 시스템 프롬프트에 주입하기 위해 HomeContext 구조를 예쁘게 직렬화"""
        lines = []

        # Extension Services Context (동적 — extension-contract.md)
        ext_context = self.build_dynamic_extension_context()
        if ext_context:
            lines.append(ext_context)

        lines.append("=== 세대 내 공간 목록 ===")
        space_map = {}
        for sp in self.spaces:
            space_map[sp["id"]] = sp["name"]
            lines.append(f"- {sp['name']} (ID: {sp['id']})")
        lines.append("")

        # 공간별 기기 버킷 구성 (ep=0 제외)
        space_buckets: Dict[str, list] = {}
        unplaced: list = []
        for (node_id, ep), dev in self.devices.items():
            if ep == 0:
                continue
            sid = dev["space_id"]
            if sid:
                space_buckets.setdefault(sid, []).append((node_id, ep, dev))
            else:
                unplaced.append((node_id, ep, dev))

        lines.append("=== 기기 및 센서 현황 ===")

        # spaces 순서 유지, 기기 없는 공간은 건너뜀 (공간 목록 섹션에서 이미 인식)
        for sp in self.spaces:
            bucket = space_buckets.get(sp["id"])
            if not bucket:
                continue
            lines.append(f"\n[{sp['name']}]")
            for node_id, ep, dev in bucket:
                _render_device_lines(lines, node_id, ep, dev)

        if unplaced:
            lines.append("\n[공간 미지정 기기]")
            for node_id, ep, dev in unplaced:
                _render_device_lines(lines, node_id, ep, dev)

        if self.unassigned_devices:
            lines.append("")
            lines.append("=== 커미셔닝된 미할당 기기 (공간 배정 대기 — assign_device 로만 배정) ===")
            for udev in self.unassigned_devices:
                lines.append(f"- 기기명: {udev.get('product_name', '알수없는 기기')}, ID: {udev.get('node_id')}")

        if hasattr(self, "user_profiles") and self.user_profiles:
            lines.append("")
            lines.append("=== 가족 구성원 상세 프로필 (신체 제약, 극비 민감 정보 및 선호도) ===")
            for user_id, p in self.user_profiles.items():
                p_lines = []
                if "role_in_family" in p: p_lines.append(f"가족역할: {p['role_in_family']}")
                if "age_group" in p: p_lines.append(f"연령: {p['age_group']}")
                if "dependency_level" in p: p_lines.append(f"의존도: {p['dependency_level']}")
                if "mobility" in p: p_lines.append(f"이동성: {p['mobility']}")
                if "cognitive_level" in p: p_lines.append(f"인지수준: {p['cognitive_level']}")
                if "chronic_conditions" in p and p["chronic_conditions"]: p_lines.append(f"만성질환: {p['chronic_conditions']}")
                if "medications" in p and p["medications"]: p_lines.append(f"복약스케줄: {p['medications']}")
                if "preferred_temp_min" in p or "preferred_temp_max" in p:
                    p_lines.append(f"선호온도: {p.get('preferred_temp_min', 'N/A')}°C ~ {p.get('preferred_temp_max', 'N/A')}°C")
                if "preferred_lux" in p: p_lines.append(f"선호조도: {p['preferred_lux']} lux")
                if "wake_time" in p: p_lines.append(f"기상시각: {p['wake_time']}")
                if "sleep_time" in p: p_lines.append(f"취침시각: {p['sleep_time']}")
                
                desc = ", ".join(p_lines)
                lines.append(f"• ID: {user_id} ({desc})")

        return "\n".join(lines)


# automation_rules 전체 컬럼 (3-클래스 + notify 컬럼, db-schema §3.1 정본)
_RULE_COLS = "id, name, trigger_events, action_type, action, severity, audience, dedup_field, dedup_window, template"

_ABSENCE_UNFIRED = object()  # absence 에피소드 미발화 센티넬(에피소드 키가 None일 수 있어 dict 기본값과 구분)


def _row_to_rule(r) -> dict:
    return {
        "id": r[0],
        "name": r[1],
        "trigger_events": json.loads(r[2]) if r[2] else [],
        "action_type": r[3] or "control",
        "action": r[4],
        "severity": r[5],
        "audience": r[6],
        "dedup_field": r[7],
        "dedup_window": r[8],
        "template": r[9],
    }


class AutomationEngine:
    def __init__(self, home_context: HomeContext, run_automation_callback):
        self.home = home_context
        self.run_automation = run_automation_callback  # control 분기 LLM 실행기 → (status, detail) 반환
        self._cooldown_map: Dict[str, float] = {}  # rule_id -> last_fired_ts (control·direct_control)
        self._notify_dedup_map: Dict[Tuple[str, Any], float] = {}  # (rule_id, dedup_value) -> last_ts (notify)
        self._debounce_map: Dict[Tuple[str, int, int, str], float] = {}  # (node_id, ep, cl, attr) -> last_event_ts
        self._absence_fired: Dict[str, Any] = {}  # rule_id -> 발화한 에피소드 키(마지막 이벤트 ts) — cooldown/dedup과 별개

    def check_debounce(self, node_id: str, ep: int, cl: int, attribute: str) -> bool:
        """200ms Debounce: 동일 기기/속성에 대해 200ms 내 폭주 방지 (R20). Matter 센서 전용."""
        key = (node_id, ep, cl, attribute)
        now = time.time()
        last = self._debounce_map.get(key, 0.0)
        self._debounce_map[key] = now
        return (now - last) >= 0.2

    # ── 규칙 로더 ────────────────────────────────────────────────────────────
    def _load_active_rules(self) -> List[dict]:
        try:
            conn = db.connect_sqlite()
            cur = conn.cursor()
            cur.execute(f"SELECT {_RULE_COLS} FROM automation_rules WHERE enabled = 1;")
            rows = cur.fetchall()
            conn.close()
            return [_row_to_rule(r) for r in rows]
        except Exception as e:
            log.error("Failed to load automation rules from SQLite", err=str(e))
            return []

    def _load_rule_by_id(self, rule_id: str) -> Optional[dict]:
        try:
            conn = db.connect_sqlite()
            cur = conn.cursor()
            cur.execute(f"SELECT {_RULE_COLS} FROM automation_rules WHERE id = ? AND enabled = 1;", (rule_id,))
            row = cur.fetchone()
            conn.close()
            return _row_to_rule(row) if row else None
        except Exception as e:
            log.error("Failed to load rule by id", rule_id=rule_id, err=str(e))
            return None

    def _consume_datetime_rule(self, rule_id: str) -> bool:
        """S4 — datetime(1회성) 룰 원자 소비(at-most-once). DELETE...RETURNING 1행 반환 시
        이 호출이 소비권을 획득(중복 trigger_fired 흡수). rule_name 스냅샷은 호출자가 이미
        인메모리 보유(execution_history 기록에 사용)."""
        try:
            conn = db.connect_sqlite()
            rows = conn.execute(
                "DELETE FROM automation_rules WHERE id = ? RETURNING id;", (rule_id,)).fetchall()
            conn.commit()
            conn.close()
            return len(rows) > 0
        except Exception as e:
            log.error("datetime rule consume failed", rule_id=rule_id, err=str(e))
            return False

    def _log_execution_history(self, rule: dict, triggered_by: str, result: str):
        """execution_history 1행 기록 — rule_name 스냅샷 동봉(S4·db-schema §3.2).
        모든 분기(control·direct_control·notify·skip)의 이력은 이 단일 경로로 기록한다."""
        try:
            conn = db.connect_sqlite()
            conn.execute(
                "INSERT INTO execution_history (id, rule_id, rule_name, triggered_by, executed_at, result) "
                "VALUES (?, ?, ?, ?, ?, ?);",
                (
                    f"exec-{rule['id']}-{uuid.uuid4().hex[:8]}",
                    rule["id"],
                    rule.get("name") or "",
                    triggered_by,
                    datetime.now(timezone.utc).isoformat(),
                    result,
                ),
            )
            conn.commit()
            conn.close()
        except Exception as e:
            log.error("Failed to write execution history to SQLite", rule_id=rule.get("id"), err=str(e))

    # ── 진입점 1: 속성 변경(반응형) — Unified DSL device-attr 어댑터 ───────────
    async def evaluate(self, node_id: str, ep: int, cl: int, attribute: str, value: str):
        """Matter 속성 변경 수신 시 200ms Debounce 후 통합 평가기로 위임.
        entity_id=`{node_id}:{ep}`(DSL은 cl 미포함, db-schema §3.1 entity_id 포맷)."""
        if not self.check_debounce(node_id, ep, cl, attribute):
            return
        await self._evaluate_event(
            source="device", entity_id=f"{node_id}:{ep}", attribute=attribute,
            triggered_by="attribute_changed", value=value,
            payload={"node_id": node_id, "ep": ep, "cl": cl, "attribute": attribute, "value": value},
        )

    # ── 통합 이벤트 평가기 (Unified DSL — source/entity_id/comparison) ─────────
    async def _evaluate_event(self, source: str, entity_id: str, attribute: str, triggered_by: str,
                              value: Any = None, payload: Optional[dict] = None,
                              inherited_trace: Optional[dict] = None):
        """모든 이벤트 소스(device·home·ext)를 단일 진입점으로 수렴 — automation-engine §4 단계1.
        `{type:"event", source, entity_id, attribute, comparison, value}` 트리거를 대조하고,
        매칭 룰을 process_rule_execution 으로 디스패치(배열=OR)."""
        payload = payload or {}
        rules = await asyncio.to_thread(self._load_active_rules)
        for rule in rules:
            for trig in rule["trigger_events"]:
                if trig.get("type") != "event":
                    continue
                if trig.get("source") != source or trig.get("entity_id") != entity_id:
                    continue
                if trig.get("attribute") != attribute:
                    continue
                # evt: 접두 — Matter 프로토콜 Event. 발생 자체가 참(comparison/value 생략, M2)
                if isinstance(attribute, str) and attribute.startswith("evt:"):
                    matched = True
                else:
                    matched = self._compare(value, trig.get("comparison"), trig.get("value"))
                if matched:
                    log.info("event rule matched", rule_id=rule["id"], rule_name=rule["name"],
                             source=source, entity_id=entity_id, attribute=attribute,
                             action_type=rule["action_type"], event="automation.rule_matched")
                    evt = dict(payload)
                    if value is not None and "value" not in evt:
                        evt["value"] = value
                    _spawn(
                        self.process_rule_execution(rule, triggered_by, event=evt, trace=inherited_trace))
                    break  # 한 룰은 회당 1회만 디스패치

    def _compare(self, current_val: Any, comparison: Optional[str], target_val: Any) -> bool:
        """Unified DSL comparison enum → 값 비교. RANGE 는 [min, max] 폐구간."""
        if comparison == "RANGE":
            try:
                lo, hi = target_val[0], target_val[1]
                c = float(current_val)
                return float(lo) <= c <= float(hi)
            except (TypeError, ValueError, IndexError):
                return False
        op = {"EQUAL": "==", "GREATER_OR_EQUAL": ">=", "LESS_OR_EQUAL": "<="}.get(comparison or "")
        if op is None:
            log.warning("unknown comparison operator", comparison=comparison)
            return False
        return self._check_condition(str(current_val), op, target_val)

    # ── absence 평가 (5분 주기 스캔 루프 — automation-engine §4·db-schema §3.1) ──
    def _duckdb_last_event_ts(self, source: str, entity_id: Optional[str], attribute: Optional[str]):
        """absence lookback — device_state_log 마지막 이벤트 ts(UTC tz-aware) 조회. 없으면 None.
        entity_id 생략=source 전체. 재시작 견고(DuckDB 영속 조회)."""
        where, params = [], []
        if attribute:
            where.append("attribute = ?"); params.append(attribute)
        if entity_id and source == "device":
            node_id, _, ep = str(entity_id).partition(":")
            if node_id:
                where.append("node_id = ?"); params.append(node_id)
            if ep:
                where.append("endpoint_id = ?"); params.append(int(ep))
        clause = (" WHERE " + " AND ".join(where)) if where else ""
        conn = None
        try:
            conn = duckdb.connect(DUCKDB_PATH)
            row = conn.execute(f"SELECT max(ts) FROM device_state_log{clause};", params).fetchone()
            return row[0] if row and row[0] else None
        except Exception as e:
            log.error("absence lookback query failed", err=str(e))
            return None
        finally:
            if conn is not None:
                conn.close()

    def _active_window_start_utc(self, now_local: datetime, active_window: str):
        """active_window "HH:MM-HH:MM" 의 '오늘 시작'(household tz)을 UTC tz-aware 로 반환."""
        try:
            start_s = active_window.split("-")[0].strip()
            hh, mm = (int(x) for x in start_s.split(":"))
            local_start = now_local.replace(hour=hh, minute=mm, second=0, microsecond=0)
            return local_start.astimezone(timezone.utc)
        except Exception as e:
            log.warning("invalid active_window", active_window=active_window, err=str(e))
            return None

    async def scan_absence_rules(self):
        """absence 룰 DuckDB lookback 평가(룰 변동 대응 위해 매 틱 재조회).
        경과 = now − max(마지막 이벤트 ts, 당일 active_window 시작) ≥ window_minutes → 발화.
        에피소드 억제: (rule_id, 마지막 이벤트 ts)당 1회(새 이벤트 도착 시 리셋, cooldown/dedup과 별개)."""
        now_utc = datetime.now(timezone.utc)
        now_local = now_utc.astimezone(self.home.household_tz)
        for rule in await asyncio.to_thread(self._load_active_rules):
            for trig in rule["trigger_events"]:
                if trig.get("type") != "absence":
                    continue
                window_min = trig.get("window_minutes")
                if not window_min:
                    continue
                source = trig.get("source", "device")
                entity_id = trig.get("entity_id")
                attribute = trig.get("attribute")
                last_ts = await asyncio.to_thread(self._duckdb_last_event_ts, source, entity_id, attribute)
                baseline = last_ts
                active_window = trig.get("active_window")
                if active_window:
                    win_start = self._active_window_start_utc(now_local, active_window)
                    if win_start and (baseline is None or win_start > baseline):
                        baseline = win_start
                if baseline is None:
                    continue  # 이벤트 이력 없음 + active_window 없음 → 판정 보류
                elapsed_min = (now_utc - baseline).total_seconds() / 60.0
                if elapsed_min < window_min:
                    continue
                episode = last_ts  # 에피소드 키 — 새 이벤트 도착 시 변동 → 재무장
                if self._absence_fired.get(rule["id"], _ABSENCE_UNFIRED) == episode:
                    continue  # 이미 발화한 에피소드
                self._absence_fired[rule["id"]] = episode
                log.info("absence rule fired", rule_id=rule["id"], entity_id=entity_id,
                         elapsed_min=round(elapsed_min, 1), window_min=window_min, event="automation.absence_fired")
                evt = {"source": source, "entity_id": entity_id, "attribute": attribute,
                       "elapsed_min": round(elapsed_min, 1)}
                await self.process_rule_execution(rule, "absence", event=evt)
                break  # 한 룰 회당 1회

    # ── 통합 디스패처: action_type 3-클래스 분기 (automation-engine §5) ────────
    async def process_rule_execution(self, rule: dict, triggered_by: str,
                                     event: Optional[dict] = None, trace: Optional[dict] = None):
        """단계 1.5 — action_type 에 따라 실행·타이밍이 갈린다.
        게이트 check-and-set 은 await 없이 동기 수행한다(asyncio 단일스레드 원자성 — 동일 룰
        동시 발화의 이중 통과 방지). 타임스탬프 set 이후에만 await(전송/실행)로 진입한다.
        `event`=트리거 페이로드(dedup/render용), `trace`=상류 계승 TraceContext(X5, notify 전용)."""
        now = time.time()
        rule_id = rule["id"]
        action_type = rule.get("action_type", "control")

        # notify — payload dedup (rule_id cooldown 미상속; 서로 다른 사건은 각각 전달)
        if action_type == "notify":
            dedup_field = rule.get("dedup_field")
            dedup_val = event.get(dedup_field) if (event and dedup_field) else None
            dkey = (rule_id, dedup_val)
            window = rule.get("dedup_window") or 60
            if now - self._notify_dedup_map.get(dkey, 0.0) < window:
                await asyncio.to_thread(self._log_execution_history, rule, triggered_by, "skipped_dedup")
                return
            self._notify_dedup_map[dkey] = now  # set-before-await
            await self._dispatch_notify(rule, triggered_by, event or {}, trace)
            return

        # direct_control — 60s Cooldown, 무LLM 결정론 실행(D5 검증 → Matter gRPC 직접)
        if action_type == "direct_control":
            if now - self._cooldown_map.get(rule_id, 0.0) < 60.0:
                await asyncio.to_thread(self._log_execution_history, rule, triggered_by, "skipped_cooldown")
                return
            self._cooldown_map[rule_id] = now  # set-before-await
            caller = f"rule:{rule_id}"
            try:
                items = json.loads(rule.get("action") or "[]")
            except Exception as e:
                log.error("direct_control action JSON parse failed", rule_id=rule_id, err=str(e))
                items = []
            outcomes = [await self.run_direct_item(item, caller) for item in items]
            if not outcomes:
                result = "error"
            elif all(outcomes):
                result = "success"
            elif not any(outcomes):
                result = "error"
            else:
                result = "partial_failure"
            detail = result
            if rule.get("template"):  # 선택 결과통지(무LLM, 실패 포함) — notify 컬럼 재사용
                payload = {"result": result, "ok": sum(1 for o in outcomes if o), "total": len(outcomes)}
                sent, total = await self._send_notification(rule, payload, trace)
                detail = f"{result} notice[{sent}/{total}]"
            await asyncio.to_thread(self._log_execution_history, rule, triggered_by, detail)
            return

        # control — 60s Cooldown + LangGraph automation_graph (LLM)
        if now - self._cooldown_map.get(rule_id, 0.0) < 60.0:
            log.info("control rule skipped due to 60s cooldown", rule_id=rule_id, event="automation.skipped")
            await asyncio.to_thread(self._log_execution_history, rule, triggered_by, "skipped_cooldown")
            return
        self._cooldown_map[rule_id] = now  # set-before-await
        trigger = {"type": triggered_by}
        try:
            result_status, detail = await self.run_automation(rule, trigger)
        except Exception as e:
            log.error("control automation execution raised", rule_id=rule_id, err=str(e))
            result_status, detail = "error", str(e)
        await asyncio.to_thread(self._log_execution_history, rule, triggered_by, f"[{result_status}] {detail}")

    @staticmethod
    def _resolve_trace(inherited: Optional[dict]) -> dict:
        """X5 — 상류 trace 계승(correlation_id 유지 + child request_id) 또는 자기루트 생성.
        device 기원 notify 는 상류 trace 가 없어 자기루트(correlation_id=request_id, §608)."""
        if inherited and inherited.get("correlation_id"):
            return {"request_id": uuid.uuid4().hex, "correlation_id": inherited["correlation_id"]}
        root = uuid.uuid4().hex
        return {"request_id": root, "correlation_id": root}

    async def _send_notification(self, rule: dict, payload: dict, inherited_trace: Optional[dict]):
        """렌더 → audience 전개 → severity transport. (sent, total) 반환 — 이력 기록 없음.
        notify 분기와 direct_control 결과통지가 공유(이력 이중기록 방지).
        와이어 계약(redis-keys §6): {target_user_id, message, severity, request_id, correlation_id}.
        critical → durable Stream(xadd, consumer-group ack) / normal → ephemeral pub/sub(publish JSON)."""
        template = rule.get("template") or ""
        message = _safe_formatter.format(template, **payload) if template else ""
        if len(message) > 1000:
            message = message[:1000] + "\n... [글자 수 초과로 보안 차단 Truncated]"

        user_ids = self.home.resolve_audience(rule.get("audience"))
        if not user_ids:
            return (0, 0)

        severity = rule.get("severity") or "normal"
        trace = self._resolve_trace(inherited_trace)
        redis = self.home.redis
        sent = 0
        for uid in user_ids:
            evt = {
                "target_user_id": uid,
                "message": message,
                "severity": severity,
                "request_id": trace["request_id"],
                "correlation_id": trace["correlation_id"],
            }
            try:
                if severity == "critical":
                    # 인라인 trim(maxlen approximate) — Stream 소유자=Agent
                    await redis.xadd("omnihub:stream:notify:dispatch", evt, maxlen=1000, approximate=True)
                else:
                    await redis.publish("omnihub:event:notify:dispatch", json.dumps(evt, ensure_ascii=False))
                sent += 1
            except Exception as e:
                log.error("notify dispatch failed", rule_id=rule["id"], user_id=uid, severity=severity, err=str(e))
        log.info("notify dispatched", rule_id=rule["id"], severity=severity, sent=sent, total=len(user_ids),
                 correlation_id=trace["correlation_id"], event="notify.dispatched")
        return (sent, len(user_ids))

    async def _dispatch_notify(self, rule: dict, triggered_by: str, payload: dict, inherited_trace: Optional[dict]):
        """notify 액션 — _send_notification + 이력 1행."""
        sent, total = await self._send_notification(rule, payload, inherited_trace)
        if total == 0:
            log.warning("notify rule resolved no audience", rule_id=rule["id"], audience=rule.get("audience"))
            await asyncio.to_thread(self._log_execution_history, rule, triggered_by, "notified_no_audience")
            return
        await asyncio.to_thread(self._log_execution_history, rule, triggered_by, f"notified[{sent}/{total}]")

    async def run_direct_item(self, item: dict, caller: str) -> bool:
        """direct_control 단일 명령 — D5 검증(기기 실재 + 오프라인 차단; min/max/enum 등록시점
        검증은 D22-5) → Matter Invoke/Write gRPC(caller metadata). queued=accepted(True).
        항목 실패는 False(나머지 계속 — best-effort). 재시도는 gRPC ServiceConfig(D8)만."""
        node_id, ep, cl, op = item.get("node_id"), item.get("ep"), item.get("cl"), item.get("op")
        dev = self.home.devices.get((node_id, ep))
        if dev is None:
            log.warning("direct_control target not registered", node_id=node_id, ep=ep)
            return False
        if not dev.get("online") and not dev.get("sleeping", False):
            log.warning("direct_control target offline — blocked", node_id=node_id, ep=ep)
            return False
        stub = self.home.matter_stub
        if not stub:
            log.error("matter_stub unavailable for direct_control")
            return False
        md = (("caller", caller),)
        tx = uuid.uuid4().hex
        try:
            if op == "invoke":
                params = Struct()
                if item.get("params"):
                    params.update(item["params"])
                req = matter_pb2.InvokeCommandRequest(
                    node_id=node_id, ep=ep, cl=cl, command=item.get("command", ""),
                    params=params, transaction_id=tx)
                resp = await asyncio.to_thread(stub.InvokeCommand, req, timeout=5.0, metadata=md)
                return bool(resp.ok or resp.queued)  # queued=수락(M3가 사후 실패 보정)
            elif op == "write":
                req = matter_pb2.WriteAttributeRequest(
                    node_id=node_id, ep=ep, cl=cl, attribute=item.get("attribute", ""), transaction_id=tx)
                _set_write_value(req, item.get("value"))
                resp = await asyncio.to_thread(stub.WriteAttribute, req, timeout=5.0, metadata=md)
                return bool(resp.ok)
            else:
                log.warning("unknown direct_control op", op=op, node_id=node_id)
                return False
        except Exception as e:
            log.error("direct_control item failed", node_id=node_id, op=op, err=str(e))
            return False

    def _check_condition(self, current_val_str: str, operator: str, target_val: Any) -> bool:
        try:
            curr_val = float(current_val_str)
            t_val = float(target_val)
        except ValueError:
            # 문자열 비교 또는 불리언 비교
            curr_str = str(current_val_str).lower()
            t_str = str(target_val).lower()
            if curr_str in ("true", "1", "on"): curr_val = True
            elif curr_str in ("false", "0", "off"): curr_val = False
            else: curr_val = curr_str

            if t_str in ("true", "1", "on"): t_val = True
            elif t_str in ("false", "0", "off"): t_val = False
            else: t_val = t_str

        try:
            if operator == "==" or operator == "=":
                return curr_val == t_val
            elif operator == "!=":
                return curr_val != t_val
            elif operator == ">":
                return curr_val > t_val
            elif operator == "<":
                return curr_val < t_val
            elif operator == ">=":
                return curr_val >= t_val
            elif operator == "<=":
                return curr_val <= t_val
        except Exception:
            return False
        return False


# LangGraph state & logic

class ChatState(TypedDict):
    # add_messages 리듀서로 누적(필수): 없으면 LangGraph 가 매 노드마다 messages 를 덮어써
    # 멀티라운드 도구 대화에서 맥락(원 질문·이전 도구 결과)이 소실된다(라이브 E2E 2026-06-23).
    messages: Annotated[List[Any], add_messages]
    tool_call_count: int  # action 라운드 수 기준; 5라운드 초과 시 강제 종료 (R12). 카운터라 리듀서 없음(덮어쓰기가 정상)
    current_user_id: str
    current_user_name: str
    current_user_scopes: List[str]  # N8 — auth scope[](role 폐기). 도구 인가 판단(모델 A).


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


# ── query_sensor_history 폐쇄형 어휘 (db-schema §4.4 sensor_view 정본) ──────────
_SENSOR_METRICS = {"temperature", "humidity", "occupancy", "power_w", "co2", "pm25",
                   "pm10", "illuminance", "on_off", "lock", "contact"}
_SENSOR_BINARY = {"occupancy", "on_off", "lock", "contact"}  # 0/1 메트릭(duration_on 대상)
_SENSOR_AGGS = {"raw", "avg", "min", "max", "sum", "last", "kwh", "duration_on"}
_SENSOR_BUCKETS = {"none", "hour", "day"}
_SENSOR_UNIT = {"temperature": "°C", "humidity": "%RH", "power_w": "W", "co2": "ppm",
                "pm25": "µg/m³", "pm10": "µg/m³", "illuminance": "raw(log)",
                "occupancy": "0/1", "on_off": "0/1", "lock": "0/1", "contact": "0/1"}


def _build_invoke_params(action: str, value: Any) -> "Struct":
    """action+value → Matter 명령 인자 Struct. 무인자 명령(on/off/lock 등)은 빈 Struct.
    param 이름은 matter.js 클러스터 명령 시그니처 정본(level·colorTemperatureMireds)."""
    p = Struct()
    if value is None:
        return p
    # matter.js moveToLevel/moveToColorTemperature 는 transitionTime·optionsMask·
    # optionsOverride 가 필수(누락 시 ValidationMandatoryFieldMissingError). 기본값으로
    # 채운다 — transitionTime=0(즉시), optionsMask=0·optionsOverride=0(옵션 비트 미설정).
    _MATTER_CMD_DEFAULTS = {"transitionTime": 0, "optionsMask": 0, "optionsOverride": 0}
    if action == "moveToLevel":
        p.update({"level": int(value), **_MATTER_CMD_DEFAULTS})
    elif action == "moveToColorTemperature":
        p.update({"colorTemperatureMireds": int(value), **_MATTER_CMD_DEFAULTS})
    elif action == "moveToHue":
        # direction=0(Shortest 최단경로). hue 0~254.
        p.update({"hue": int(value), "direction": 0, **_MATTER_CMD_DEFAULTS})
    elif action == "moveToSaturation":
        p.update({"saturation": int(value), **_MATTER_CMD_DEFAULTS})
    elif action == "goToLiftPercentage":
        # value=닫힘 정도 %(0=완전 열림, 100=완전 닫힘) → Matter liftPercent100ths(0~10000).
        p.update({"liftPercent100thsValue": int(value) * 100})
    elif action == "setpointRaiseLower":
        # value=증감 °C(부호, 예 +1/-2) → Matter amount=0.1°C 스텝(×10). mode=Both(2): 존재하는 setpoint 전부.
        p.update({"mode": 2, "amount": int(round(float(value) * 10))})
    return p


# ── 속성쓰기 값 인코딩 (WRITE_ATTR 소비, matter.js attribute 원시값) ───────────────
_THERMOSTAT_MODE = {"off": 0, "auto": 1, "cool": 3, "heat": 4}                # SystemMode enum
_FAN_MODE = {"off": 0, "low": 1, "medium": 2, "high": 3, "on": 4, "auto": 5}  # FanMode enum


def _build_write_value(action: str, value: Any):
    """속성쓰기 action+value → matter.js attribute 원시 스칼라.
    setpoint °C→centi-°C(×100, 0.01°C 단위) · mode 문자열→enum 코드. 잘못된 값은 ValueError."""
    if action in ("setCoolingSetpoint", "setHeatingSetpoint"):
        return int(round(float(value) * 100))              # 26 → 2600
    if action in ("setThermostatMode", "setFanMode"):
        table = _THERMOSTAT_MODE if action == "setThermostatMode" else _FAN_MODE
        if isinstance(value, int) and not isinstance(value, bool):
            return value                                    # enum 코드 직접 전달 허용
        code = table.get(str(value).strip().lower())
        if code is None:
            raise ValueError(f"'{action}' 지원 값: {', '.join(table)} (받음: {value!r})")
        return code
    if action == "setFanPercent":
        return int(value)
    return value


def _set_write_value(req, value) -> None:
    """WriteAttributeRequest oneof 를 값 타입으로 설정(AttributeChangedEvent 파서의 역).
    AutomationEngine(자동화 실행)·control_device(LLM 제어) 공용 단일 출처."""
    if isinstance(value, bool):
        req.bool_val = value
    elif isinstance(value, int):
        req.int32_val = value
    elif isinstance(value, float):
        req.double_val = value
    else:
        req.string_val = str(value)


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
    if "RRULE:" not in rr:
        return "rrule 은 'RRULE:FREQ=...' 행이 필요합니다 (대문자)."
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
            rerr = _validate_rrule_str(t.get("rrule"))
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
        system_instruction = f"""당신은 스마트홈 자동화 실행 에이전트입니다.
주어진 자동화 액션 명령을 즉각적이고 정확하게 실행하세요.
불필요한 대화 없이 `control_device` 도구를 즉시 사용하세요.

현재 시각: {datetime.now(LOCAL_TZ).isoformat()}
현재 집안 기기 상태(HomeContext):
{home_ctx}

[제약 사항] 최대 도구 호출 횟수는 5회입니다."""
        # 의존 서비스 다운 시 안내 주입 — 자동화는 무인 실행이므로 도구 제외만 하면
        # confabulation(미실행을 성공으로 오인) 위험. note 로 비가용을 명시(chat 과 동일).
        system_instruction += self._build_health_notes()
        full_messages = [SystemMessage(content=system_instruction)] + messages
        tools_list = self._get_tools()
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

        # 시스템 프롬프트 구성에 실시간 HomeContext를 정밀 투사
        system_instruction = f"""당신은 아파트 세대 내부의 스마트홈 LLM 제어 에이전트 OmniHub입니다.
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
세 도구 모두 trigger_events DSL 배열을 받습니다 — 시간형은 cron/datetime/rrule(무기한 반복=cron, 기간/횟수 한정=rrule, 1회=datetime 또는 rrule COUNT=1), 이벤트형은 event/absence. 시각은 현지 시각(타임존: {self.home.household_tz})으로 입력하세요. rrule 은 **반드시 타임존이 박힌 DTSTART 를 포함**하세요 — 형식 `DTSTART;TZID={self.home.household_tz}:<YYYYMMDDThhmmss>` 줄 + `RRULE:FREQ=...` 줄(예: `DTSTART;TZID={self.home.household_tz}:20261224T090000\nRRULE:FREQ=DAILY;COUNT=3`). DTSTART 의 TZID 를 빠뜨리면 UTC 로 해석돼 현지 시각과 어긋나며 등록이 거부됩니다.
{user_line}
현재 시각: {datetime.now(LOCAL_TZ).isoformat()}
현재 집안 공간 및 기기들의 실시간 상태(HomeContext)는 아래와 같습니다. 반드시 참고하여 존재하지 않는 기기 제어는 거절하세요:
{self.home.get_prompt_context()}

[능력 경계 — 없는 기능을 지어내지 마세요]
당신의 능력은 위에 바인딩된 도구가 전부입니다. 도구로 할 수 없는 일을 할 수 있다고 말하거나, 존재하지 않는 사용 흐름(특정 문구만 말하면 된다는 식의 안내 포함)을 지어내지 마세요. 요청이 도구 범위 밖이면 솔직히 "채팅으로는 지원하지 않습니다"라고 답하고 가능하면 올바른 경로를 알려주세요.
- **새 기기 추가·연결(커미셔닝/페어링/온보딩)은 채팅으로 불가**합니다 — 모바일 앱에서 진행합니다. "새 기기 [이름]으로 등록해줘"처럼 말하면 네트워크에 기기가 추가된다고 안내하지 마세요(그런 기능은 없습니다).
- `assign_device`는 **이미 커미셔닝되어 HomeContext의 '할당 대기(unassigned)' 목록에 나타난** 기기를 공간·이름으로 배정할 뿐, 새 기기를 추가하지 않습니다. 할당 대기 목록이 비어 있으면 배정할 기기가 없는 것이니, 등록·추가를 임의로 제안하지 마세요.

[도구 사용 제약 사항]
동일한 도구를 의미 없이 재시도하지 마세요. 에러가 나면 사용자에게 그 이유를 상세히 안내하세요.
최대 도구 호출 횟수는 5회입니다.
"""
        # 의존 서비스 다운 시 정직한 capability 안내 주입(B 목적)
        system_instruction += self._build_health_notes()

        # 대기 중 제안 조회 — 주 요청 완료 후 관련 있을 때만 자연스럽게 언급
        try:
            _sconn = db.connect_sqlite()
            _srows = _sconn.execute(
                "SELECT id, suggestion_text FROM pending_suggestions "
                "WHERE status = 'pending' AND expires_at > ? LIMIT 5;",
                (datetime.now(timezone.utc).isoformat(),)
            ).fetchall()
            _sconn.close()
            if _srows:
                sug_lines = "\n".join(f"- [{r[0]}] {r[1]}" for r in _srows)
                system_instruction += (
                    "\n\n[사용자에게 제안 가능한 항목]\n"
                    "아래 제안은 주 요청 처리가 완료된 후, 현재 대화 내용과 관련이 있을 때만 자연스럽게 언급하세요. "
                    "관련 없으면 절대 언급하지 마세요. "
                    "사용자가 수락하면 자동화 규칙을 즉시 생성하고, 거부하면 `dismiss_suggestion` 도구를 호출하세요.\n"
                    + sug_lines
                )
        except Exception:
            pass

        # Inject system instructions as the very first message
        full_messages = [SystemMessage(content=system_instruction)] + messages
        
        # Bind tools to LLM
        llm_with_tools = self.llm.bind_tools(self._get_tools())
        
        # Run LLM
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
        - trigger_events: 트리거 DSL 배열(위 공통 설명 참조. cron/datetime/rrule=시간형, event/absence=이벤트형)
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
        - trigger_events: 트리거 DSL 배열(위 공통 설명 참조)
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
        - trigger_events: 트리거 DSL 배열(위 공통 설명 참조)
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


def _device_type_label(device_type: int) -> str:
    """label 미할당 시 폴백 표시명 — device_type canon(§25.4 ko) 기반.

    cluster-set 추론 금지(§25.1): 능력(cluster)이 아니라 Matter Device Type ID로 결정.
    ko 미번역 시 en 폴백, canon-miss 는 일반 라벨로 graceful degrade."""
    en, ko = device_type_names(device_type)
    if ko:
        return f"{ko} (이름 미지정)"
    if en:
        return f"{en} (이름 미지정)"
    return "스마트 기기 (이름 미지정)"


def _render_device_lines(lines: list, node_id: str, ep: int, dev: Dict[str, Any]) -> None:
    """단일 기기를 프롬프트 라인으로 렌더링"""
    sleeping = dev.get("sleeping", False)
    online = dev.get("online", True)
    if sleeping:
        status = "슬리핑 중"
    elif online:
        status = "온라인"
    else:
        status = "오프라인"
    label = dev["label"] or _device_type_label(dev.get("device_type", 0))
    type_en, _ = device_type_names(dev.get("device_type", 0))  # canon en → LLM 타입 추론(§25.3)
    type_hint = f" [유형: {type_en}]" if type_en else ""
    lines.append(f"• {label}{type_hint} (상태: {status}, ID: node={node_id} ep={ep})")
    if not online and not sleeping:
        lines.append("  - (오프라인 — 조작 불가, 상태 정보 신뢰 불가)")
    else:
        if sleeping:
            lines.append("  - (슬리핑 중 — 명령 가능하나 수십 초 지연 있음. 아래는 마지막 알려진 상태)")
        clusters_desc = [
            f"  - {CLUSTER_NAMES[cl_id]} [cl={cl_id}]: {', '.join(f'{k}: {v}' for k, v in attrs.items())}"
            for cl_id, attrs in dev.get("clusters", {}).items()
            if cl_id in CLUSTER_NAMES
        ]
        lines.extend(clusters_desc) if clusters_desc else lines.append("  - (속성 데이터 없음)")


# Global Agent Core Singleton reference for Tools static call
_global_agent_core = None

def _get_global_agent_core() -> Optional[AgentCore]:
    return _global_agent_core

def set_global_agent_core(core: AgentCore):
    global _global_agent_core
    _global_agent_core = core


class AnalysisGraph:
    """사용자 대화 이력에서 반복 패턴을 분석하여 자동화 제안을 생성하는 배치 분석 그래프"""

    def __init__(self):
        base_url = os.getenv("LLM_BASE_URL", "http://127.0.0.1:11434/v1")
        model = os.getenv("LLM_MODEL", "gemma4:26b-mlx")
        self._llm = ChatOpenAI(
            base_url=base_url,
            api_key="none",
            model=model,
            temperature=0.0
        )

    async def analyze(
        self,
        user_id: str,
        message_history: list,
        existing_rules: list,
        pending_suggestions: list,
        execution_summary: list = None,
        extension_log_summary: list = None,
    ) -> list:
        """대화 이력 분석 → 자동화 제안 목록 반환. 패턴 없으면 []."""
        if not message_history:
            return []

        history_text = self._format_history(message_history)
        rules_text = (
            json.dumps(existing_rules, ensure_ascii=False, indent=2)
            if existing_rules else "없음"
        )
        pending_text = (
            json.dumps([p["suggestion_text"] for p in pending_suggestions], ensure_ascii=False)
            if pending_suggestions else "없음"
        )
        exec_text = (
            json.dumps(execution_summary, ensure_ascii=False, indent=2)
            if execution_summary else "없음"
        )
        ext_log_text = (
            json.dumps(extension_log_summary, ensure_ascii=False, indent=2)
            if extension_log_summary else "없음"
        )

        system_prompt = """당신은 스마트홈 자동화 분석 에이전트입니다.
사용자 대화 이력, 자동화 실행 빈도, 확장 서비스 이벤트 빈도를 종합하여 반복 패턴을 찾아 자동화 룰을 제안하세요.

규칙:
1. 대화 이력에서 2회 이상 반복된 패턴만 제안하세요.
2. 기존 룰이나 미승인 제안과 의미적으로 같은 것은 제외하세요.
3. 자동화 실행 빈도가 높은 룰은 이미 잘 설정된 것이므로 유사 제안을 하지 마세요.
4. 확장 서비스 이벤트(날씨, 주차 등) 패턴과 대화 이력을 연결하여 제안할 수 있습니다.
5. 결과는 JSON 배열만 반환하세요. 다른 텍스트는 포함하지 마세요.
6. 패턴이 없으면 빈 배열 [] 을 반환하세요.

출력 형식:
[
  {
    "trigger": "트리거 조건 (예: 매일 밤 11시, 거실 재실 감지 시)",
    "action": "실행 액션 (예: 거실 조명 OFF)",
    "suggestion_text": "사용자에게 보여줄 친화적 설명"
  }
]"""

        user_content = (
            f"기존 자동화 룰:\n{rules_text}\n\n"
            f"기존 미승인 제안:\n{pending_text}\n\n"
            f"최근 30일 자동화 실행 빈도:\n{exec_text}\n\n"
            f"최근 30일 확장 서비스 이벤트 빈도:\n{ext_log_text}\n\n"
            f"최근 대화 이력:\n{history_text}"
        )

        try:
            response = await self._llm.ainvoke([
                SystemMessage(content=system_prompt),
                HumanMessage(content=user_content),
            ])
            return self._parse_json(response.content, user_id)
        except Exception as e:
            log.error("AnalysisGraph LLM call failed", user_id=user_id, err=str(e))
            return []

    def _format_history(self, message_history: list) -> str:
        lines = []
        for msg in message_history[-100:]:
            role = msg.get("role", "")
            content = msg.get("content", "")
            if role == "human":
                lines.append(f"사용자: {content}")
            elif role == "ai" and content:
                lines.append(f"에이전트: {content}")
        return "\n".join(lines) if lines else "대화 없음"

    def _parse_json(self, text: str, user_id: str) -> list:
        text = text.strip()
        for marker in ("```json", "```"):
            if marker in text:
                start = text.index(marker) + len(marker)
                rest = text[start:]
                end = rest.index("```") if "```" in rest else len(rest)
                text = rest[:end].strip()
                break
        try:
            result = json.loads(text)
            return result if isinstance(result, list) else []
        except json.JSONDecodeError as e:
            log.warning("AnalysisGraph JSON parse failed", user_id=user_id, err=str(e))
            return []
