import os
import sys
import time
import json
import sqlite3
import asyncio
import contextlib
import signal
import uuid
import grpc
import duckdb
from datetime import datetime, timedelta, timezone
import redis.asyncio as aioredis
from google.protobuf.struct_pb2 import Struct
from google.protobuf.json_format import MessageToDict

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../packages/shared-py")))

from omnihub_shared.proto import agent_pb2, agent_pb2_grpc
from omnihub_shared.proto import events_pb2
from omnihub_shared.logger import configure, get_logger, bind_trace, clear_trace

import db

from core import (
    HomeContext,
    AutomationEngine,
    AgentCore,
    AnalysisGraph,
    set_global_agent_core,
    SQLITE_DB_PATH,
    DUCKDB_PATH,
    get_runtime_dir,
    LOCAL_TZ,
    resolve_grpc_target,
    grpc_bind_target,
    is_uds_target,
    uds_path,
    health_key,
    HEALTH_TTL,
    HEALTH_INTERVAL,
    _validate_trigger_events,
    _validate_direct_commands,
    _insert_automation_rule,
    _TIME_TRIGGER_TYPES,
    _AUDIENCES_PREFIX,
)

ANALYSIS_MAX_SESSIONS = 50
SUGGESTION_EXPIRY_DAYS = 30

# 데이터 보존 기간 (일)
RETENTION_CHECKPOINTS_DAYS   = 365
RETENTION_DEVICE_LOG_DAYS    = 365
RETENTION_EXEC_HISTORY_DAYS  = 180
RETENTION_EXTENSION_LOG_DAYS = 180

log = get_logger("agent")

# 백그라운드 태스크 강참조 레지스트리 — asyncio 는 task 를 약참조로만 보유하므로(Python 공식
# 문서 경고), 참조를 저장하지 않은 create_task 는 suspended 상태에서 GC 에 수거될 수 있다.
# 특히 async-generator(pubsub.listen()) 에 매달린 구독 루프가 chat 등 할당-유발 작업 시
# GC 로 파괴돼 "Task was destroyed but it is pending" + "aclose(): async generator already
# running" 으로 전 이벤트 구독이 영구 정지됐다(L3). set 으로 강참조를 들고 완료 시 자동 해제한다.
_background_tasks: "set[asyncio.Task]" = set()


def _spawn(coro) -> "asyncio.Task":
    """create_task + 강참조 유지(GC 수거 방지). 완료 시 set 에서 자동 제거."""
    task = asyncio.create_task(coro)
    _background_tasks.add(task)
    task.add_done_callback(_background_tasks.discard)
    return task


async def _aclose_quietly(*closeables) -> None:
    """pubsub/redis 등을 best-effort 로 닫는다(정리 경로 — close 중 예외는 무시).

    구독 루프 재연결 시 직전 반복의 연결을 닫지 않으면 소켓·연결 객체(및 등록된
    connect-callback)가 누적된다(잠복 누수). 정리 경로이므로 닫기 실패는 삼킨다.
    """
    for c in closeables:
        if c is None:
            continue
        try:
            await c.aclose()
        except Exception:
            pass


def _insert_extension_log(svc_name: str, event_type: str, data_str: str) -> None:
    """extension_log DuckDB 단건 INSERT (append-only, asyncio.to_thread 대상)."""
    conn = duckdb.connect(DUCKDB_PATH)
    try:
        conn.execute(
            "INSERT INTO extension_log (ts, service, event_type, data) VALUES (now(), ?, ?, ?);",
            (svc_name, event_type, data_str),
        )
    finally:
        conn.close()


def _sync_load_analysis_inputs(now: datetime) -> tuple:
    """run_periodic_analysis용 DB 조회를 동기 함수로 분리 (asyncio.to_thread 대상)."""
    conn = db.connect_sqlite()
    try:
        cur = conn.cursor()
        cur.execute("SELECT name, trigger_events, action FROM automation_rules WHERE enabled = 1;")
        existing_rules = [{"name": r[0], "trigger_events": r[1], "action": r[2]} for r in cur.fetchall()]
        cur.execute(
            "SELECT suggestion_text FROM pending_suggestions WHERE status = 'pending' AND expires_at > ?;",
            (now.isoformat(),)
        )
        pending_texts = [{"suggestion_text": r[0]} for r in cur.fetchall()]
        cur.execute(
            """SELECT ar.name, ar.action, COUNT(eh.id) AS exec_count
               FROM execution_history eh
               JOIN automation_rules ar ON eh.rule_id = ar.id
               WHERE eh.executed_at > ?
               GROUP BY eh.rule_id ORDER BY exec_count DESC LIMIT 20;""",
            ((now - timedelta(days=30)).isoformat(),)
        )
        execution_summary = [{"name": r[0], "action": r[1], "exec_count": r[2]} for r in cur.fetchall()]
    finally:
        conn.close()

    extension_log_summary = []
    try:
        _dconn = duckdb.connect(DUCKDB_PATH)
        _rows = _dconn.execute("""
            SELECT service, event_type, COUNT(*) AS event_count, MAX(ts)::TEXT AS last_seen
            FROM extension_log
            WHERE ts > now() - INTERVAL '30 days'
            GROUP BY service, event_type ORDER BY event_count DESC LIMIT 20;
        """).fetchall()
        _dconn.close()
        extension_log_summary = [
            {"service": r[0], "event_type": r[1], "event_count": r[2], "last_seen": r[3]}
            for r in _rows
        ]
    except Exception as e:
        log.warning("Failed to load extension_log summary for analysis", err=str(e))

    return existing_rules, pending_texts, execution_summary, extension_log_summary


async def _read_ext_state(redis, key):
    """확장 slot 상태를 Redis 타입에 맞게 읽어 (네이티브 dict, JSON 문자열) 튜플로 반환(계약 §114).

    확장 slot = Hash(JSON_PER_FIELD) → HGETALL + 필드별 json.loads. 코어 string(JSON) → GET 폴백.
    과거 redis.get() 단독은 Hash 키에서 WRONGTYPE 으로 cached_states 적재가 실패했다(2026-06-23 버그5).
    반환 두 번째 값은 analyze_log(extension_log.data)용 JSON 직렬화 문자열.
    """
    ktype = await redis.type(key)
    if isinstance(ktype, bytes):
        ktype = ktype.decode("utf-8")
    if ktype == "hash":
        h = await redis.hgetall(key)
        if not h:
            return None, None
        out = {}
        for k, v in h.items():
            ks = k.decode("utf-8") if isinstance(k, bytes) else k
            vs = v.decode("utf-8") if isinstance(v, bytes) else v
            try:
                out[ks] = json.loads(vs)
            except (ValueError, TypeError):
                out[ks] = vs
        return out, json.dumps(out, ensure_ascii=False)
    if ktype == "string":
        raw = await redis.get(key)
        if not raw:
            return None, None
        raw_str = raw.decode("utf-8") if isinstance(raw, bytes) else raw
        return json.loads(raw_str), raw_str
    return None, None


def _sync_upsert_thread_registry(thread_id: str, last_active_at: str) -> None:
    conn = db.connect_sqlite()
    try:
        conn.execute(
            "INSERT OR REPLACE INTO thread_registry (thread_id, last_active_at) VALUES (?, ?);",
            (thread_id, last_active_at)
        )
        conn.commit()
    finally:
        conn.close()


def _sync_load_pending_suggestions(now_iso: str) -> list:
    """미해결 자동화 제안 (id, suggestion_text) — 인라인 SuggestionCard(frontend.md §11-6 ④ B1) done 동봉용."""
    conn = db.connect_sqlite()
    try:
        cur = conn.cursor()
        cur.execute(
            "SELECT id, suggestion_text FROM pending_suggestions "
            "WHERE status = 'pending' AND expires_at > ? ORDER BY created_at;",
            (now_iso,)
        )
        return [(str(r[0]), r[1]) for r in cur.fetchall()]
    finally:
        conn.close()


def _detect_device_patterns(home, now: datetime) -> list:
    """device_state_log source='user' 에서 반복 제어 패턴을 감지해 제안 목록을 반환한다."""
    if now.tzinfo is None:
        raise ValueError("_detect_device_patterns: now는 timezone-aware datetime이어야 합니다.")

    if not home.spaces:
        log.warning("_detect_device_patterns: home.spaces가 비어 있어 제안 텍스트에 방 이름이 포함되지 않습니다.")

    # 기존 device_log 유형 제안 dedup — (node_id, ep, hour) 키로 중복 방지
    existing_keys: set = set()
    try:
        conn = db.connect_sqlite()
        rows = conn.execute(
            "SELECT pattern_json FROM pending_suggestions WHERE status = 'pending' AND expires_at > ?;",
            (now.isoformat(),)
        ).fetchall()
        conn.close()
        for (pj,) in rows:
            try:
                p = json.loads(pj)
                if p.get("source") == "device_log":
                    existing_keys.add((p["node_id"], p["ep"], p["hour"]))
            except Exception:
                pass
    except Exception:
        pass

    try:
        dconn = duckdb.connect(DUCKDB_PATH)
        pattern_rows = dconn.execute("""
            SELECT node_id, endpoint_id, cluster_id, attribute, value,
                   CAST(EXTRACT(hour FROM ts) AS INTEGER) AS hour,
                   count(*) AS freq
            FROM device_state_log
            WHERE source = 'user'
              AND ts >= now() - 14 * INTERVAL '1 day'
            GROUP BY node_id, endpoint_id, cluster_id, attribute, value,
                     EXTRACT(hour FROM ts)
            HAVING count(*) >= 5
            ORDER BY freq DESC
            LIMIT 10
        """).fetchall()
        dconn.close()
    except Exception:
        return []

    suggestions = []
    for node_id, ep, cl, attr, val, hour, freq in pattern_rows:
        key = (node_id, int(ep), int(hour))
        if key in existing_keys:
            continue

        dev = home.devices.get((node_id, int(ep)), {})
        label = dev.get("label") or node_id
        space_id = dev.get("space_id", "")
        space_name = next((s["name"] for s in home.spaces if s["id"] == space_id), "") if space_id else ""
        prefix = f"{space_name} " if space_name else ""

        freq_str = "매일" if freq >= 10 else "거의 매일"
        suggestion_text = (
            f"{prefix}{label}을(를) {int(hour)}시경에 {freq_str} 제어하시는 패턴이 있어요. "
            f"자동화 규칙으로 만들까요?"
        )
        suggestions.append({
            "pattern_json": {
                "source": "device_log",
                "node_id": node_id, "ep": int(ep), "cl": int(cl),
                "attr": attr, "val": val,
                "hour": int(hour), "freq": int(freq),
                "space_id": space_id,
            },
            "suggestion_text": suggestion_text,
        })

    return suggestions

RUNTIME_DIR = get_runtime_dir()
AGENT_SOCKET = os.path.join(RUNTIME_DIR, "agent-grpc.sock")
REDIS_SOCKET = os.path.join(RUNTIME_DIR, "redis.sock")
# gRPC listen 엔드포인트: OMNIHUB_AGENT_GRPC 미설정 시 UDS 소켓 경로를 기본값으로 한다.
AGENT_GRPC = os.getenv("OMNIHUB_AGENT_GRPC") or f"unix:{AGENT_SOCKET}"


def _redis_tcp() -> tuple[str, int]:
    """제어망 Redis TCP 주소 (REDIS_ADDR=host:port, 미설정 시 127.0.0.1:6379)."""
    h, _, p = os.getenv("REDIS_ADDR", "127.0.0.1:6379").partition(":")
    return h or "127.0.0.1", int(p or 6379)


# ---------------------------------------------------------------------------
# SQLite sync helpers (B7~B16) — asyncio.to_thread 에서 호출. 순수 DB I/O만 담는다.
# ---------------------------------------------------------------------------

def _db_scheduled_rules():
    """B7: 활성 자동화 룰 (id, trigger_events) 전체 반환. 필터링은 호출자(핸들러) 담당."""
    conn = db.connect_sqlite()
    cur = conn.cursor()
    cur.execute("SELECT id, trigger_events FROM automation_rules WHERE enabled = 1;")
    rows = cur.fetchall()
    conn.close()
    return rows


# 전체 컬럼(메시지 직렬화 정본 — List/Create/Toggle/Update 공통). 순서 = _rule_row_to_msg 와 1:1.
_RULE_MSG_COLS = (
    "id, name, trigger_events, action, enabled, source, created_at, updated_at, "
    "action_type, severity, audience, dedup_field, dedup_window, template, seed_key, "
    "created_by, updated_by"
)


def _rule_row_to_msg(row):
    """_RULE_MSG_COLS 순서 row → AutomationRuleMsg(None→"" / dedup_window None→0)."""
    return agent_pb2.AutomationRuleMsg(
        rule_id=row[0], name=row[1], trigger_events=row[2], action=row[3] or "",
        enabled=bool(row[4]), source=row[5], created_at=row[6], updated_at=row[7],
        action_type=row[8] or "control", severity=row[9] or "", audience=row[10] or "",
        dedup_field=row[11] or "", dedup_window=row[12] or 0, template=row[13] or "",
        seed_key=row[14] or "", created_by=row[15] or "", updated_by=row[16] or "")


def _db_list_rules():
    """B8: 자동화 룰 전체 목록 반환(전체 컬럼)."""
    conn = db.connect_sqlite()
    cur = conn.cursor()
    cur.execute(f"SELECT {_RULE_MSG_COLS} FROM automation_rules ORDER BY created_at DESC;")
    rows = cur.fetchall()
    conn.close()
    return rows


def _db_get_rule(rule_id):
    """단일 룰 전체 컬럼 SELECT(없으면 None) — Create 직후 메시지 구성용."""
    conn = db.connect_sqlite()
    row = conn.execute(
        f"SELECT {_RULE_MSG_COLS} FROM automation_rules WHERE id = ?;", (rule_id,)
    ).fetchone()
    conn.close()
    return row


def _db_toggle_rule(enabled, now, rule_id, updated_by=None):
    """B10: enabled 업데이트(+updated_by 스탬프) + commit + SELECT(전체 컬럼). 룰 부재 시 None 반환.
    updated_by: 폼 경로 actor user_id(빈 값/None=미상 → updated_by 갱신 생략, 기존 보존)."""
    conn = db.connect_sqlite()
    if updated_by:
        conn.execute(
            "UPDATE automation_rules SET enabled = ?, updated_at = ?, updated_by = ? WHERE id = ?;",
            (1 if enabled else 0, now, updated_by, rule_id))
    else:
        conn.execute(
            "UPDATE automation_rules SET enabled = ?, updated_at = ? WHERE id = ?;",
            (1 if enabled else 0, now, rule_id))
    conn.commit()
    row = conn.execute(
        f"SELECT {_RULE_MSG_COLS} FROM automation_rules WHERE id = ?;", (rule_id,)
    ).fetchone()
    conn.close()
    return row  # None 이면 핸들러가 NOT_FOUND abort


def _db_update_rule(sets, params, rule_id):
    """B11: 동적 UPDATE + commit + SELECT. (changed, row) 반환. row=None 또는 changed=0 이면 NOT_FOUND."""
    conn = db.connect_sqlite()
    cur = conn.execute(f"UPDATE automation_rules SET {', '.join(sets)} WHERE id = ?;", params)
    conn.commit()
    changed = cur.rowcount
    row = conn.execute(
        f"SELECT {_RULE_MSG_COLS} FROM automation_rules WHERE id = ?;", (rule_id,)
    ).fetchone()
    conn.close()
    return changed, row


def _db_delete_rule(rule_id):
    """B12: 자동화 룰 DELETE + commit."""
    conn = db.connect_sqlite()
    conn.execute("DELETE FROM automation_rules WHERE id = ?;", (rule_id,))
    conn.commit()
    conn.close()


def _db_pending_suggestions(now_iso):
    """B13: 만료되지 않은 pending 제안 목록 반환."""
    conn = db.connect_sqlite()
    cur = conn.cursor()
    cur.execute(
        "SELECT id, pattern_json, suggestion_text, created_at, expires_at "
        "FROM pending_suggestions WHERE status = 'pending' AND expires_at > ? "
        "ORDER BY created_at DESC;",
        (now_iso,)
    )
    rows = cur.fetchall()
    conn.close()
    return rows


def _db_approve_suggestion(sug_id, rule_id, now):
    """B14: 제안 승인 — SELECT + INSERT automation_rules + UPDATE status, 단일 트랜잭션.
    제안 미존재 시 None 반환(핸들러가 NOT_FOUND abort). 성공 시 True 반환."""
    conn = db.connect_sqlite()
    cur = conn.cursor()
    cur.execute(
        "SELECT pattern_json, suggestion_text FROM pending_suggestions "
        "WHERE id = ? AND status = 'pending';",
        (sug_id,)
    )
    row = cur.fetchone()
    if not row:
        conn.close()
        return None  # 핸들러가 NOT_FOUND abort
    pattern = json.loads(row[0])
    trigger_events = json.dumps(
        [{"type": "description", "description": pattern.get("trigger", "")}],
        ensure_ascii=False
    )
    action = pattern.get("action", row[1])
    conn.execute(
        "INSERT INTO automation_rules (id, name, trigger_events, action, enabled, source, created_at, updated_at) "
        "VALUES (?, ?, ?, ?, 1, 'suggestion', ?, ?);",
        (rule_id, row[1], trigger_events, action, now, now)
    )
    conn.execute(
        "UPDATE pending_suggestions SET status = 'approved' WHERE id = ?;",
        (sug_id,)
    )
    conn.commit()
    conn.close()
    return True


def _db_reject_suggestion(sug_id):
    """B15: 제안 status = 'rejected' 업데이트 + commit."""
    conn = db.connect_sqlite()
    conn.execute(
        "UPDATE pending_suggestions SET status = 'rejected' WHERE id = ?;",
        (sug_id,)
    )
    conn.commit()
    conn.close()


def _db_record_dead_letter(dl_id, stream_id, target_user_id, message, severity,
                            delivery_count, reason, correlation_id, failed_at):
    """B16: notification_dead_letter INSERT + commit."""
    conn = db.connect_sqlite()
    conn.execute(
        "INSERT INTO notification_dead_letter "
        "(id, stream_id, target_user_id, message, severity, delivery_count, reason, correlation_id, failed_at) "
        "VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);",
        (dl_id, stream_id, target_user_id, message, severity, delivery_count, reason, correlation_id, failed_at),
    )
    conn.commit()
    conn.close()


class AgentServiceServicer(agent_pb2_grpc.AgentServiceServicer):
    def __init__(self, core: AgentCore):
        self.core = core

    async def Chat(self, request, context):
        # Extract trace IDs propagated by Gateway via gRPC metadata
        metadata = dict(context.invocation_metadata())
        request_id = metadata.get("x-request-id", f"req-{int(time.time())}")
        correlation_id = metadata.get("x-correlation-id", request_id)
        bind_trace(request_id, correlation_id)

        try:
            message = request.message
            session_id = request.session_id
            user = request.user

            # PII 보호: 사용자 발화 본문은 로깅하지 않는다 — 길이만(logging.md §5-1). scopes=authz 메타(비-PII) 보존.
            log.info("Chat requested",
                     session_id=session_id,
                     user_id=user.id,
                     user_scopes=list(user.scopes),
                     msg_len=len(message), event="chat.request")

            # [D18 Fast-Path Bypass Parser 연동]
            # 사용자 단순 기기 제어 발화에 대해 LLM 추론을 거치지 않는 0.05ms대 초고속 바이패스 홉
            fast_path_result = None
            if hasattr(self.core, "fast_path"):
                try:
                    fast_path_result = self.core.fast_path.parse(message)
                except Exception as fpe:
                    log.error("Fast-Path Parser execution failed", err=str(fpe))

            if fast_path_result:
                node_id = fast_path_result["node_id"]
                ep = fast_path_result["ep"]
                action = fast_path_result["action"]
                value = fast_path_result["value"]
                target_label = fast_path_result["target_label"]

                log.info("Fast-Path Bypass MATCHED. Executing direct control.", node_id=node_id, ep=ep, action=action, value=value, event="chat.fast_path_hit")

                control_success = False
                control_msg = ""

                # Fast-Path 직접 Matter gRPC Direct 홉 호출 (MOCK_MATTER 우회 제거 — full-real)
                if self.core.home.matter_stub:
                    try:
                        from omnihub_shared.proto import matter_pb2
                        dev = self.core.home.devices.get((node_id, ep))
                        cl_id = fast_path_result["cl"]
                        params = Struct()
                        # fast_path는 verb 액션만 방출(on/off·lock/unlock·open/close·up/down).
                        # 디밍·색온도(moveToLevel/moveToColorTemperature)는 LLM slow-path 전담이라
                        # 여기 도달하지 않음 → 블라인드 위치값(targetPercent)만 처리한다.
                        if action in ("upOrOpen", "downOrClose") and value is not None:
                            params.update({"targetPercent": int(value)})
                        req = matter_pb2.InvokeCommandRequest(
                            transaction_id=f"tx-{uuid.uuid4()}",
                            node_id=node_id,
                            ep=ep,
                            cl=cl_id,
                            command=action,
                            params=params,
                        )
                        res = await asyncio.to_thread(self.core.home.matter_stub.InvokeCommand, req, timeout=3.0)
                        if res.ok:
                            control_success = True
                            if res.queued:
                                control_msg = f"'{target_label}' 기기가 슬리핑 중입니다. 깨어날 때 '{action}' 명령이 실행됩니다."
                            else:
                                control_msg = f"성공적으로 '{target_label}' 기기에 '{action}' 명령을 전송하여 완료하였습니다."
                        else:
                            control_msg = f"물리 제어 실패: {res.error}"
                    except Exception as rpc_ex:
                        control_msg = f"Matter gRPC UDS 채널 오류: {str(rpc_ex)}"
                else:
                    control_msg = "Matter 제어 UDS 채널이 작동하지 않습니다."

                # 최종 자연어 ACK 스트림 릴레이 및 done=True 마커 반환 후 조기 종료
                yield agent_pb2.ChatStreamResponse(
                    req_id=request_id,
                    token=control_msg
                )
                # 인라인 DeviceControlCard(§11-6 ④ A1) — fast-path 는 제어 대상이 자명하다.
                yield agent_pb2.ChatStreamResponse(
                    req_id=request_id, done=True,
                    device_refs=[agent_pb2.DeviceRef(node_id=node_id, ep=ep)],
                )
                return  # Fast-Path Zero-Downtime Early Exit

            # 2. Run LangGraph chat graph with Streaming (astream_events) (Slow-Path Fallback)
            thread_id = f"{user.id}:{session_id}"
            try:
                await asyncio.to_thread(
                    _sync_upsert_thread_registry, thread_id, datetime.now(timezone.utc).isoformat()
                )
            except Exception as e:
                log.warning("Failed to update thread_registry", err=str(e))
            config = {"configurable": {"thread_id": thread_id}}
            from langchain_core.messages import HumanMessage

            log.info("Running LangGraph chat_graph stream", thread_id=thread_id)
            
            # gRPC Server Streaming을 통해 LLM 스트림 토큰을 실시간으로 클라이언트에 중계 (R12)
            has_sent_tokens = False
            # 인라인 DeviceControlCard(§11-6 ④ A1) — control_device 도구 호출의 targets({node_id,ep})를
            # 이벤트 스트림에서 포착(LLM 이 인자로 직접 전달하므로 결정적). 순서·중복 제거.
            touched_devices: list = []
            touched_seen: set = set()
            async for event in self.core.chat_graph.astream_events(
                {
                    "messages": [HumanMessage(content=message)],
                    "tool_call_count": 0,
                    "current_user_id": user.id,
                    "current_user_name": user.name,
                    "current_user_scopes": list(user.scopes),
                },
                config,
                version="v1"
            ):
                kind = event["event"]
                # LLM 토큰 수신 시 실시간 yield
                if kind == "on_chat_model_stream":
                    content = event["data"]["chunk"].content
                    if content:
                        has_sent_tokens = True
                        yield agent_pb2.ChatStreamResponse(
                            req_id=request_id,
                            token=content
                        )
                elif kind == "on_tool_start" and event.get("name") == "control_device":
                    tool_input = (event.get("data") or {}).get("input") or {}
                    for tgt in (tool_input.get("targets") or []):
                        if not isinstance(tgt, dict):
                            continue
                        nid, ep_v = tgt.get("node_id"), tgt.get("ep")
                        if nid is None or ep_v is None:
                            continue
                        try:
                            key = (str(nid), int(ep_v))
                        except (TypeError, ValueError):
                            continue
                        if key not in touched_seen:
                            touched_seen.add(key)
                            touched_devices.append(key)

            # 만어 하나 아무 토큰도 나가지 않았을 경우 대체 조치
            if not has_sent_tokens:
                yield agent_pb2.ChatStreamResponse(
                    req_id=request_id,
                    token="네, 요청하신 내용을 처리 완료하였습니다."
                )

            # done 프레임에 인라인 카드 ref 동봉(§11-6 ④). device_refs=이번 턴 제어 기기,
            # suggestions=미해결 자동화 제안(세션당 1회만 — 매 턴 재노출 방지).
            device_refs = [agent_pb2.DeviceRef(node_id=n, ep=e) for (n, e) in touched_devices]
            suggestions = []
            try:
                if not hasattr(self, "_shown_suggestions"):
                    self._shown_suggestions = set()
                pend = await asyncio.to_thread(
                    _sync_load_pending_suggestions, datetime.now(timezone.utc).isoformat()
                )
                for sid, text in pend:
                    sk = f"{thread_id}:{sid}"
                    if sk in self._shown_suggestions:
                        continue
                    self._shown_suggestions.add(sk)
                    suggestions.append(agent_pb2.PendingSuggestionMsg(id=sid, suggestion_text=text))
            except Exception as se:
                log.warning("Failed to load pending suggestions for inline card", err=str(se))

            # done = True 마커 반환하여 스트림 채널 정상 종료 고지
            yield agent_pb2.ChatStreamResponse(
                req_id=request_id, done=True,
                device_refs=device_refs, suggestions=suggestions,
            )

        except Exception as e:
            log.error("Error occurred in Chat stream handler", err=str(e))
            yield agent_pb2.ChatStreamResponse(
                req_id=request_id,
                token=f"[시스템 에러] 요청 처리 중 예외 발생: {str(e)}"
            )
            yield agent_pb2.ChatStreamResponse(req_id=request_id, done=True)
        finally:
            clear_trace()

    async def GetScheduledRules(self, request, context):
        metadata = dict(context.invocation_metadata())
        request_id = metadata.get("x-request-id", "")
        correlation_id = metadata.get("x-correlation-id", request_id)
        bind_trace(request_id, correlation_id)

        try:
            log.info("GetScheduledRules called by scheduler")

            rules_list = []
            try:
                rows = await asyncio.to_thread(_db_scheduled_rules)
                for r in rows:
                    raw = r[1]
                    # 시간형 트리거(cron/datetime/rrule)를 하나라도 가진 룰만 Scheduler에 반환한다
                    # (svc-agent.md §474 — event/absence 전용 룰은 Scheduler 소관 아님).
                    try:
                        triggers = json.loads(raw) if raw else []
                    except (json.JSONDecodeError, TypeError):
                        triggers = []
                    if not isinstance(triggers, list):
                        triggers = []
                    if not any(isinstance(t, dict) and t.get("type") in _TIME_TRIGGER_TYPES for t in triggers):
                        continue
                    rules_list.append(
                        agent_pb2.ScheduledRule(
                            rule_id=r[0],
                            trigger_events=raw # raw JSON string
                        )
                    )
            except Exception as e:
                log.error("Failed to load scheduled rules from SQLite", err=str(e))

            # 룰이 없으면 빈 목록을 반환한다 (svc-scheduler.md §261 — Scheduler는 빈 규칙으로 기동).
            # 가짜 기본 룰을 합성하지 않는다(유령 예약이 Scheduler 타이머 힙을 오염시킴).
            return agent_pb2.ScheduledRulesResponse(rules=rules_list)
        finally:
            clear_trace()

    async def ListAutomationRules(self, request, context):
        try:
            rows = await asyncio.to_thread(_db_list_rules)
            rules = [_rule_row_to_msg(r) for r in rows]
            return agent_pb2.ListAutomationRulesResponse(rules=rules)
        except Exception as e:
            log.error("ListAutomationRules failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))

    async def CreateAutomationRule(self, request, context):
        # 폼(웹) 경로 생성 — chat create_*_rule 도구와 동일 검증·삽입 정본(_insert_automation_rule) 재사용.
        # action_type 별 전수 검증: 트리거(전 클래스) + direct_control commands(D5) + notify severity/audience.
        action_type = request.action_type or "control"
        if action_type not in ("control", "notify", "direct_control"):
            await context.abort(grpc.StatusCode.INVALID_ARGUMENT, "action_type 는 control|notify|direct_control")
        try:
            triggers = json.loads(request.trigger_events or "[]")
        except Exception:
            await context.abort(grpc.StatusCode.INVALID_ARGUMENT, "trigger_events JSON 파싱 실패")
            return
        terr = _validate_trigger_events(self.core, triggers)
        if terr:
            await context.abort(grpc.StatusCode.INVALID_ARGUMENT, f"트리거 검증 실패: {terr}")
        kwargs = {"created_by": request.created_by or None}
        if action_type == "control":
            kwargs["action"] = request.action
        elif action_type == "notify":
            if request.severity and request.severity not in ("normal", "critical"):
                await context.abort(grpc.StatusCode.INVALID_ARGUMENT, "severity 는 normal|critical")
            if request.audience and not (request.audience == "household" or request.audience.startswith(_AUDIENCES_PREFIX)):
                await context.abort(grpc.StatusCode.INVALID_ARGUMENT, "audience 는 household|user:{id}")
            kwargs.update(severity=request.severity or "normal", audience=request.audience or "household",
                          dedup_field=request.dedup_field or None,
                          dedup_window=request.dedup_window or None, template=request.template)
        else:  # direct_control — commands JSON(=action) D5 전수 검증
            try:
                commands = json.loads(request.action or "[]")
            except Exception:
                await context.abort(grpc.StatusCode.INVALID_ARGUMENT, "direct_control commands JSON 파싱 실패")
                return
            cerr = _validate_direct_commands(self.core, commands)
            if cerr:
                await context.abort(grpc.StatusCode.INVALID_ARGUMENT, f"명령 검증 실패: {cerr}")
            kwargs["action"] = json.dumps(commands, ensure_ascii=False)
            # direct_control 결과통지(선택)
            if request.severity:
                kwargs["severity"] = request.severity
            if request.audience:
                kwargs["audience"] = request.audience
            if request.template:
                kwargs["template"] = request.template
        try:
            # _insert_automation_rule 가 rules_updated PUBLISH 까지 수행(중복 발행 회피 — 핸들러 자체 publish 없음).
            rule_id = await asyncio.to_thread(
                _insert_automation_rule, action_type, request.name, triggers, **kwargs)
            row = await asyncio.to_thread(_db_get_rule, rule_id)
        except Exception as e:
            log.error("CreateAutomationRule failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
            return
        log.info("CreateAutomationRule done", rule_id=rule_id, action_type=action_type,
                 created_by=request.created_by or "", event="automation.rule_created")
        return _rule_row_to_msg(row)

    async def ToggleAutomationRule(self, request, context):
        now = datetime.now(timezone.utc).isoformat()
        try:
            row = await asyncio.to_thread(_db_toggle_rule, request.enabled, now, request.rule_id,
                                          request.updated_by or None)
        except Exception as e:
            log.error("ToggleAutomationRule failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
            return
        if not row:
            await context.abort(grpc.StatusCode.NOT_FOUND, f"Rule {request.rule_id} not found")
        try:
            await self.core.home.redis.publish("omnihub:event:automation:rules_updated", "rules_updated")
        except Exception as e:
            log.warning("Failed to publish rules_updated", err=str(e))
        return _rule_row_to_msg(row)

    async def UpdateAutomationRule(self, request, context):
        # 웹 UI→Gateway 프록시 경로의 전필드 부분수정(채팅 update_automation_rule 도구와 동일 SQLite 경로).
        # seed_key·source·action_type 불변(클래스 변경=삭제+재생성). 전달된 필드만 동적 UPDATE.
        sets, params = [], []
        if request.HasField("name"):
            sets.append("name = ?"); params.append(request.name)
        if request.HasField("trigger_events"):
            try:
                triggers = json.loads(request.trigger_events)
            except Exception:
                await context.abort(grpc.StatusCode.INVALID_ARGUMENT, "trigger_events JSON 파싱 실패")
                return
            err = _validate_trigger_events(self.core, triggers)
            if err:
                await context.abort(grpc.StatusCode.INVALID_ARGUMENT, f"트리거 검증 실패: {err}")
            sets.append("trigger_events = ?"); params.append(request.trigger_events)
        if request.HasField("action"):
            # 저장된 action_type 이 direct_control 이면 commands 재검증(생성과 대칭 — D5, advisor 2026-06-30).
            # _db_get_rule 은 _RULE_MSG_COLS 순서 → action_type=row[8].
            row0 = await asyncio.to_thread(_db_get_rule, request.rule_id)
            if row0 and (row0[8] or "control") == "direct_control":
                try:
                    cmds = json.loads(request.action or "[]")
                except Exception:
                    await context.abort(grpc.StatusCode.INVALID_ARGUMENT, "direct_control commands JSON 파싱 실패")
                    return
                cerr = _validate_direct_commands(self.core, cmds)
                if cerr:
                    await context.abort(grpc.StatusCode.INVALID_ARGUMENT, f"명령 검증 실패: {cerr}")
                sets.append("action = ?"); params.append(json.dumps(cmds, ensure_ascii=False))
            else:
                sets.append("action = ?"); params.append(request.action)
        if request.HasField("severity"):
            if request.severity not in ("normal", "critical"):
                await context.abort(grpc.StatusCode.INVALID_ARGUMENT, "severity 는 normal|critical")
            sets.append("severity = ?"); params.append(request.severity)
        if request.HasField("audience"):
            if not (request.audience == "household" or request.audience.startswith(_AUDIENCES_PREFIX)):
                await context.abort(grpc.StatusCode.INVALID_ARGUMENT, "audience 는 household|user:{id}")
            sets.append("audience = ?"); params.append(request.audience)
        if request.HasField("dedup_field"):
            sets.append("dedup_field = ?"); params.append(request.dedup_field)
        if request.HasField("dedup_window"):
            sets.append("dedup_window = ?"); params.append(request.dedup_window)
        if request.HasField("template"):
            sets.append("template = ?"); params.append(request.template)
        if not sets:
            await context.abort(grpc.StatusCode.INVALID_ARGUMENT, "수정할 필드를 1개 이상 지정하세요")
        sets.append("updated_at = ?"); params.append(datetime.now(timezone.utc).isoformat())
        # 작성자 표시·감사: 폼 경로 actor 가 있으면 updated_by 스탬프(빈 값=chat→기존 보존).
        if request.updated_by:
            sets.append("updated_by = ?"); params.append(request.updated_by)
        params.append(request.rule_id)
        try:
            changed, row = await asyncio.to_thread(_db_update_rule, sets, params, request.rule_id)
        except Exception as e:
            log.error("UpdateAutomationRule failed", rule_id=request.rule_id, err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
            return
        if changed == 0 or not row:
            await context.abort(grpc.StatusCode.NOT_FOUND, f"Rule {request.rule_id} not found")
        try:
            await self.core.home.redis.publish("omnihub:event:automation:rules_updated", "rules_updated")
        except Exception as e:
            log.warning("Failed to publish rules_updated", err=str(e))
        log.info("UpdateAutomationRule done", rule_id=request.rule_id, fields=len(sets) - 1)
        return _rule_row_to_msg(row)

    async def DeleteAutomationRule(self, request, context):
        try:
            await asyncio.to_thread(_db_delete_rule, request.rule_id)
        except Exception as e:
            log.error("DeleteAutomationRule failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
        try:
            await self.core.home.redis.publish("omnihub:event:automation:rules_updated", "rules_updated")
        except Exception as e:
            log.warning("Failed to publish rules_updated", err=str(e))
        return agent_pb2.DeleteAutomationRuleResponse(ok=True)

    async def GetPendingSuggestions(self, request, context):
        try:
            now_iso = datetime.now(timezone.utc).isoformat()
            rows = await asyncio.to_thread(_db_pending_suggestions, now_iso)
            suggestions = [
                agent_pb2.PendingSuggestionMsg(
                    id=r[0], pattern_json=r[1], suggestion_text=r[2],
                    created_at=r[3], expires_at=r[4]
                ) for r in rows
            ]
            return agent_pb2.GetPendingSuggestionsResponse(suggestions=suggestions)
        except Exception as e:
            log.error("GetPendingSuggestions failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))

    async def ApproveSuggestion(self, request, context):
        now = datetime.now(timezone.utc).isoformat()
        rule_id = f"rule-{uuid.uuid4().hex[:8]}"
        try:
            result = await asyncio.to_thread(_db_approve_suggestion, request.suggestion_id, rule_id, now)
        except Exception as e:
            log.error("ApproveSuggestion failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
            return
        if result is None:
            await context.abort(grpc.StatusCode.NOT_FOUND,
                                f"Suggestion {request.suggestion_id} not found or already processed")
        try:
            await self.core.home.redis.publish("omnihub:event:automation:rules_updated", "rules_updated")
        except Exception as e:
            log.warning("Failed to publish rules_updated", err=str(e))
        return agent_pb2.ApproveSuggestionResponse(ok=True, rule_id=rule_id)

    async def RejectSuggestion(self, request, context):
        try:
            await asyncio.to_thread(_db_reject_suggestion, request.suggestion_id)
        except Exception as e:
            log.error("RejectSuggestion failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
        return agent_pb2.RejectSuggestionResponse(ok=True)

    # ── 대화 이력 조회 (Chat History — D29) ────────────────────────────────────
    # 읽기 전용. user_id 는 Gateway 가 토큰 user.id 를 주입(클라 지정 무시) → thread_id
    # ("{user_id}:{session_id}") LIKE 필터가 곧 본인 격리 게이트(§29.1). PII(content) 로깅 금지.
    async def ListChatSessions(self, request, context):
        metadata = dict(context.invocation_metadata())
        request_id = metadata.get("x-request-id", "")
        bind_trace(request_id, metadata.get("x-correlation-id", request_id))
        try:
            limit = request.limit if request.limit and request.limit > 0 else ANALYSIS_MAX_SESSIONS
            sessions = await list_chat_sessions_for_user(self.core._checkpointer, request.user_id, limit)
            # PII: preview(발화 요약) 는 로깅하지 않는다 — 세션 수만(logging.md §5-1).
            log.info("ListChatSessions served", user_id=request.user_id,
                     count=len(sessions), event="chat.sessions_listed")
            return agent_pb2.ListChatSessionsResponse(sessions=[
                agent_pb2.ChatSessionMsg(
                    session_id=s["session_id"],
                    last_active_at=s["last_active_at"],
                    preview=s["preview"],
                ) for s in sessions
            ])
        except Exception as e:
            log.error("ListChatSessions failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
        finally:
            clear_trace()

    async def GetChatHistory(self, request, context):
        metadata = dict(context.invocation_metadata())
        request_id = metadata.get("x-request-id", "")
        bind_trace(request_id, metadata.get("x-correlation-id", request_id))
        try:
            messages = await get_chat_history_for_session(
                self.core._checkpointer, request.user_id, request.session_id
            )
            # PII: content 는 로깅하지 않는다 — 메시지 수만(logging.md §5-1).
            log.info("GetChatHistory served", user_id=request.user_id,
                     session_id=request.session_id, count=len(messages), event="chat.history_served")
            return agent_pb2.GetChatHistoryResponse(messages=[
                agent_pb2.ChatMessageMsg(role=m["role"], content=m["content"], ts=m["ts"])
                for m in messages
            ])
        except Exception as e:
            log.error("GetChatHistory failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
        finally:
            clear_trace()

    async def RecordDeadLetter(self, request, context):
        # 전달불가 critical 알림 dead-letter 단일-writer 기록 (Messenger → Agent, db-schema §3.5 X1·N5).
        # Messenger는 이 응답 ok=true 수신 후에만 XACK → 여기서 실패(abort)하면 미-ack로 PEL 잔류·재청구.
        dl_id = f"dl-{uuid.uuid4().hex[:12]}"
        try:
            await asyncio.to_thread(
                _db_record_dead_letter,
                dl_id,
                request.stream_id or None,
                request.target_user_id,
                request.message,
                request.severity or "critical",
                int(request.delivery_count),
                request.reason,
                request.correlation_id or None,
                datetime.now(timezone.utc).isoformat(),
            )
        except Exception as e:
            log.error("RecordDeadLetter failed", err=str(e), target_user_id=request.target_user_id)
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
            return
        log.warning(
            "notification dead-lettered",
            id=dl_id, target_user_id=request.target_user_id,
            reason=request.reason, delivery_count=int(request.delivery_count),
        )
        return agent_pb2.RecordDeadLetterResponse(ok=True, id=dl_id)


async def run_automation_rule(rule: dict, trigger: dict):
    """control 분기 실행기 — 룰 액션을 stateless LangGraph LLM으로 기동(temperature=0.0, R06).
    이력 기록은 호출자(AutomationEngine.process_rule_execution)가 단일 경로로 수행하므로,
    여기서는 (result_status, detail) 만 반환한다."""
    log.info("Stateless execution of automation action", rule_id=rule["id"], action=rule["action"], event="automation.executed")

    # 1. global core singleton 획득
    from core import _get_global_agent_core
    core = _get_global_agent_core()
    if not core:
        log.error("Global AgentCore is not initialized, cannot run automation")
        return "error", "AgentCore not initialized"

    try:
        from langchain_core.messages import HumanMessage
        # automation_graph: Stateless (MemorySaver 없음), temperature=0.0.
        # AutomationState(§220): 룰 컨텍스트 + 트리거 시점 HomeContext 스냅샷을 상태로 운반.
        response = await core.automation_graph.ainvoke(
            {
                "messages": [HumanMessage(content=f"다음 자동화 명령을 즉각 실행하세요: {rule['action']}")],
                "tool_call_count": 0,
                "rule_id": rule["id"],
                "trigger": trigger,
                "home": core.home.get_prompt_context(),
            },
        )

        # AI 응답 파싱
        ai_reply = response["messages"][-1].content
        log.info("Automation rule execution completed", rule_id=rule["id"], reply=ai_reply, event="automation.executed")
        return "success", ai_reply

    except Exception as e:
        log.error("Critical error running automation action", rule_id=rule["id"], err=str(e), event="automation.execution_failed")
        return "failed", f"에러: {str(e)}"


async def run_absence_scan_loop(engine: AutomationEngine):
    """absence 룰 5분 주기 스캔(automation-engine §4). 룰은 런타임에 변동하므로 태스크는 상시
    가동하고 매 틱 absence 룰을 재조회한다(absence 0건이면 scan 내부에서 즉시 반환)."""
    while True:
        try:
            await engine.scan_absence_rules()
        except Exception as e:
            log.error("absence scan loop error", err=str(e))
        await asyncio.sleep(300)


def derive_manifest_event_channels(service_name: str, events) -> list:
    """manifest events[] → 구독 채널 목록 도출. redis-keys.md 의 두 형식을 모두 처리한다:
      - str            → 코어 서비스 완성형 채널(omnihub:event:{domain}:{detail}), verbatim 구독.
                         (matter device:*, scheduler automation:trigger_fired 등 — ext 아닌 임의 네임스페이스)
      - {"type": "x"}  → 확장 토큰 → omnihub:event:ext:{name}:{type} 도출(relay 격리, §188).
    9803abf 가 {type} 도출 전용으로 바꿔 코어 완성형을 표현 못 하던 회귀를 정정(라이브 E2E 2026-06-23).
    비-event 문자열(상태키·오타)은 방어적으로 거부 — 잘못된 채널 구독 방지."""
    channels = []
    for evt in events or []:
        if isinstance(evt, str):
            if not evt.startswith("omnihub:event:"):
                continue  # 코어 완성형은 event 채널이어야(방어)
            ch = evt
        elif isinstance(evt, dict):
            etype = evt.get("type")
            if not etype:
                continue
            ch = f"omnihub:event:ext:{service_name}:{etype}"
        else:
            continue
        if ch not in channels:
            channels.append(ch)
    return channels


async def start_redis_subscription(home: HomeContext, engine: AutomationEngine, agent_core: AgentCore):
    """제어망 Redis의 비동기 이벤트를 무한 구독(SUBSCRIBE)하고 실시간 동기화/자동화 및 Fast-Path Hot-Compile 처리"""
    # M2 — matter_event event_number 기준 bounded dedup(재구독 시 중복 수신 방지).
    # 재연결을 가로질러 유지되도록 while 루프 밖에 둔다.
    _seen_evt: set = set()
    _seen_evt_order: list = []

    def _mark_seen_event(key, cap: int = 4000) -> bool:
        if key in _seen_evt:
            return False
        _seen_evt.add(key)
        _seen_evt_order.append(key)
        if len(_seen_evt_order) > cap:
            _seen_evt.discard(_seen_evt_order.pop(0))
        return True

    # 자가 치유 + Fast-Path 재컴파일(루프 밖 — 재연결 콜백과 공유)
    async def run_self_heal_and_recompile():
        await home.self_heal()
        if hasattr(agent_core, "fast_path"):
            agent_core.fast_path.hot_compile()

    # X2 — Redis 재연결 시 소비자 self-heal(SUBSCRIBE→HGETALL §11.6). redis-py 의
    # connect_callback 이 (재)연결마다 발화(gateway OnConnect 동형) → self_heal 태스크 스케줄
    # (콜백 블로킹 방지·storm coalesce). bound method 필요(weakref) → 인스턴스로 강참조 유지.
    class _ReconnectHealer:
        def __init__(self):
            self._pending = False

        async def on_reconnect(self, _connection):
            if self._pending:
                return
            self._pending = True

            async def _do():
                try:
                    log.info("Redis reconnect detected (X2) — self-healing HomeContext", event="service.redis_reconnect")
                    await run_self_heal_and_recompile()
                finally:
                    self._pending = False
            _spawn(_do())

    healer = _ReconnectHealer()

    while True:
        # 직전 반복 연결 정리(finally)를 위해 try 밖에서 선언 — 생성 전 예외도 안전.
        redis = None
        pubsub = None
        try:
            # X2 — socket_timeout=None 필수: redis-py 8.0 기본 socket_timeout=5 는 idle pubsub
            # blocking read 를 5s 마다 타임아웃시켜 내부 재연결 폭주(connect_callback 5s 루프)를
            # 유발(실측). pubsub 은 메시지를 무기한 대기해야 하므로 read 타임아웃 비활성.
            if os.path.exists(REDIS_SOCKET):
                log.info("Connecting to Control Redis Pub/Sub via UDS", socket=REDIS_SOCKET)
                redis = aioredis.Redis(unix_socket_path=REDIS_SOCKET, socket_timeout=None)
            else:
                _h, _p = _redis_tcp()
                log.warning("Redis UDS not found, falling back to TCP Pub/Sub", socket=REDIS_SOCKET, addr=f"{_h}:{_p}")
                redis = aioredis.Redis(host=_h, port=_p, socket_timeout=None)

            pubsub = redis.pubsub()

            # 고정 채널 (코어 서비스)
            # 메타 채널 + gateway(edge, manifest 미등록) 만 하드코딩.
            # matter·scheduler 등 omnihub:services 에 manifest 를 등록하는 서비스의 이벤트는
            # events[] 로 동적 구독한다(self_heal→ext_channels, service:manifest 핸들러).
            core_channels = [
                "omnihub:event:home:profile_updated",
                "omnihub:event:home:presence_updated",
                "omnihub:event:sys:service_manifest",
                "omnihub:event:sys:service_down",
                "omnihub:event:request:fast_path_updated",
            ]
            # manifest events[] → 채널 도출(코어=완성형 verbatim / 확장={type}→ext:{name}:{type}).
            # self_heal 이 복구한 코어(matter device:*, scheduler automation:*)·확장(kma) 모두 포함.
            ext_channels = []
            for _svc, _ext_info in home.extensions.items():
                _mf = _ext_info.get("manifest", {})
                _name = _mf.get("name") or _svc
                for _ch in derive_manifest_event_channels(_name, _mf.get("events", [])):
                    if _ch not in core_channels and _ch not in ext_channels:
                        ext_channels.append(_ch)
            await pubsub.subscribe(*core_channels, *ext_channels)
            if ext_channels:
                log.info("Subscribed to extension service channels", channels=ext_channels)

            log.info("Successfully subscribed to all Core control/sensor events")

            # X2 — pubsub 전용 연결에 재연결 콜백 등록(구독 후 = 초기연결엔 미발화, 재연결에만).
            if pubsub.connection is not None:
                pubsub.connection.register_connect_callback(healer.on_reconnect)

            async for message in pubsub.listen():
                if message["type"] != "message":
                    continue
                
                channel = message["channel"].decode("utf-8")
                payload = message["data"]

                # 1. Gateway Profile Updated
                if channel == "omnihub:event:home:profile_updated":
                    log.info("Profile update event received, running self-heal & Fast-Path recompile...")
                    _spawn(run_self_heal_and_recompile())

                # 2. Matter Attribute Changed (Sensor or Control changes)
                elif channel == "omnihub:event:device:attribute_changed":
                    event = events_pb2.AttributeChangedEvent()
                    try:
                        event.ParseFromString(payload)
                        # oneof 값 추출
                        val_field = event.WhichOneof("value")
                        if val_field == "bool_val":
                            val = str(event.bool_val).lower()
                        elif val_field == "int32_val":
                            val = str(event.int32_val)
                        elif val_field == "double_val":
                            val = str(event.double_val)
                        elif val_field == "string_val":
                            val = event.string_val  # M8 char-string 속성
                        else:
                            val = ""

                        # HomeContext 인메모리 캐시 갱신 및 DuckDB 영속 기록 (triggered_by 전파)
                        home.update_device_state(
                            event.node_id,
                            event.ep,
                            event.cl,
                            event.attribute,
                            val,
                            event.triggered_by
                        )

                        # AutomationEngine 자동화 판단 실행.
                        # L1 — 콜드스타트 backfill 이벤트는 실제 기기 변화가 아니라 ephemeral redis
                        # 유실분 재구축(현재값 재발행)이다. 위 update_device_state 로 상태·멤버십·값은
                        # 갱신하되, 자동화 평가는 건너뛴다 → 콜드스타트 오발화(예: "켜져 있음"을
                        # "켜짐"으로 오인) 방지. (engine.evaluate 는 edge-trigger 가 아니라 현재값
                        # 평가이므로 가드가 필수.)
                        if event.triggered_by != "backfill":
                            _spawn(
                                engine.evaluate(
                                    event.node_id,
                                    event.ep,
                                    event.cl,
                                    event.attribute,
                                    val
                                )
                            )
                    except Exception as e:
                        log.error("Failed to parse AttributeChangedEvent Protobuf", err=str(e))

                # 3. Matter Catalog Unassigned New Device
                elif channel == "omnihub:event:device:catalog":
                    log.info("Catalog unassigned device event received, refreshing HomeContext & Fast-Path...")
                    _spawn(run_self_heal_and_recompile())

                # 4. Matter Node Removed
                elif channel == "omnihub:event:device:node_removed":
                    event = events_pb2.NodeRemovedEvent()
                    try:
                        event.ParseFromString(payload)
                        log.info("Node removed event received", node_id=event.node_id)
                        # Remove from memory state
                        for key in list(home.devices.keys()):
                            if key[0] == event.node_id:
                                del home.devices[key]
                    except Exception as e:
                        log.error("Failed to parse NodeRemovedEvent", err=str(e))

                # 4.5. Matter Protocol Event (M2) — evt: 트리거 평가 + DuckDB 적재 (debounce 미경유, 일회성)
                elif channel == "omnihub:event:device:matter_event":
                    event = events_pb2.MatterEventMsg()
                    try:
                        event.ParseFromString(payload)
                        dkey = (event.node_id, event.ep, event.cl, event.event_number)
                        if not _mark_seen_event(dkey):
                            log.debug("duplicate matter_event ignored", node_id=event.node_id,
                                      event=event.event, event_number=event.event_number)
                            continue
                        payload_dict = MessageToDict(event.payload) if event.HasField("payload") else {}
                        # DuckDB 적재 (source='device')
                        home.log_matter_event(event.node_id, event.ep, event.cl, event.event, payload_dict)
                        # evt: 트리거 평가 — 발생 자체가 참
                        _spawn(engine._evaluate_event(
                            source="device", entity_id=f"{event.node_id}:{event.ep}",
                            attribute=f"evt:{event.event}", triggered_by="matter_event",
                            payload=payload_dict))
                        log.info("matter_event processed", node_id=event.node_id, matter_event=event.event, event="device.event")
                    except Exception as e:
                        log.error("Failed to parse MatterEventMsg Protobuf", err=str(e))

                # 4.6. Device Availability Changed (M4) — HomeContext 격리(룰 평가 없음)
                elif channel == "omnihub:event:device:availability":
                    event = events_pb2.AvailabilityChangedEvent()
                    try:
                        event.ParseFromString(payload)
                        n = home.update_availability(event.node_id, event.ep, event.state)
                        log.info("availability updated", node_id=event.node_id, ep=event.ep,
                                 state=event.state, endpoints=n, event="device.availability_changed")
                    except Exception as e:
                        log.error("Failed to parse AvailabilityChangedEvent Protobuf", err=str(e))

                # 4.7. Home Presence Changed (G2) — presence 캐시 갱신 + source:home 트리거 평가
                elif channel == "omnihub:event:home:presence_updated":
                    try:
                        rec = json.loads(payload.decode("utf-8") if isinstance(payload, bytes) else payload)
                        uid = rec.get("user_id")
                        present = bool(rec.get("present", False))
                        # 갱신-먼저-집계: household = any(present) (마지막 1인 외출 트랜지션 정합)
                        household = home.set_presence(uid, present)
                        log.info("presence updated", user_id=uid, present=present, household=household, event="home.presence_changed")
                        # source:home 평가 — 개인(user_id) + household 집계 양쪽
                        _spawn(engine._evaluate_event(
                            source="home", entity_id=uid, attribute="present",
                            triggered_by="presence_updated", value=present))
                        _spawn(engine._evaluate_event(
                            source="home", entity_id="household", attribute="present",
                            triggered_by="presence_updated", value=household))
                    except Exception as e:
                        log.error("Failed to handle presence_updated", err=str(e))

                # 4.8. Queued Command Failed (M3) — ICD 큐잉 명령 실패 이력보정 (성공은 미발행)
                elif channel == "omnihub:event:device:queued_result":
                    event = events_pb2.QueuedCommandFailedEvent()
                    try:
                        event.ParseFromString(payload)
                        caller = event.caller or ""
                        log.warning("queued command failed", node_id=event.node_id, ep=event.ep,
                                    command=event.command, reason=event.reason, caller=caller,
                                    tx=event.transaction_id, event="device.queued_failed")
                        # 이력보정: caller=rule:{id} 만 귀속 룰이 있어 execution_history 보정 가능.
                        # caller=user 는 귀속 룰 없음 → log-only(NOT NULL rule_id/rule_name 위조 금지).
                        # 사용자 통지는 Phase 4(direct_control 결과통지)에서.
                        if caller.startswith("rule:"):
                            rule_id = caller.split(":", 1)[1]
                            rule = await asyncio.to_thread(engine._load_rule_by_id, rule_id)
                            if rule:
                                await asyncio.to_thread(
                                    engine._log_execution_history,
                                    rule, "queued_result", f"queued_failed:{event.reason}:{event.command}")
                            else:
                                log.warning("queued_result for unknown/disabled rule — log only",
                                            rule_id=rule_id)
                    except Exception as e:
                        log.error("Failed to parse QueuedCommandFailedEvent Protobuf", err=str(e))

                # 5. Service Extension Manifest Registered
                elif channel == "omnihub:event:sys:service_manifest":
                    service_name = payload.decode("utf-8")
                    log.info("Service manifest registered", ext=service_name, event="service.ext_registered")
                    try:
                        manifest_str = await redis.hget("omnihub:sys:services", service_name)
                        if manifest_str:
                            manifest = json.loads(manifest_str)
                            if service_name not in home.extensions:
                                home.extensions[service_name] = {"manifest": manifest, "cached_states": {}}
                            else:
                                home.extensions[service_name]["manifest"] = manifest

                            # 신규 이벤트 채널 동적 구독 — 코어=완성형 verbatim / 확장={type}→ext:{name}:{type} 도출.
                            # (matter·scheduler 코어 서비스의 완성형 채널도 여기서 구독 — 9803abf 회귀 정정)
                            new_channels = []
                            for _ch in derive_manifest_event_channels(service_name, manifest.get("events", [])):
                                if _ch not in core_channels and _ch not in new_channels:
                                    new_channels.append(_ch)
                            if new_channels:
                                await pubsub.subscribe(*new_channels)
                                log.info("Dynamically subscribed to extension events", ext=service_name, channels=new_channels)

                            # context_contributions[].redis_cache_key → cached_states 즉시 로딩
                            for contrib in manifest.get("context_contributions", []):
                                cache_key = contrib.get("redis_cache_key")
                                if not cache_key:
                                    continue
                                try:
                                    state, _ = await _read_ext_state(redis, cache_key)
                                    if state is not None:
                                        home.extensions[service_name]["cached_states"][cache_key] = state
                                        log.info("Initial cached_states loaded for extension", ext=service_name, key=cache_key)
                                except Exception as ex:
                                    log.error("Failed to load initial cached_states", ext=service_name, key=cache_key, err=str(ex))

                            # tools[]가 있는 manifest → LangGraph 동적 Tool 등록 + 그래프 재빌드
                            if manifest.get("tools"):
                                agent_core.register_ext_tools(service_name, manifest)
                            if hasattr(agent_core, "fast_path"):
                                agent_core.fast_path.hot_compile()
                            log.info("Extension manifest processed", ext=service_name, event="service.ext_registered")
                    except Exception as e:
                        log.error("Failed to process extension manifest", ext=service_name, err=str(e))

                # 6.2. Service Extension Down — 도구 해제 및 컨텍스트 정리
                # NOTE: graceful shutdown 가정. 구(舊)/신(新) 인스턴스가 겹치는 동시 재기동에서는
                #       down 이 늦게 도착해 살아있는 서비스를 일시 해제할 수 있음(다음 manifest 재발행 시 복구).
                elif channel == "omnihub:event:sys:service_down":
                    service_name = payload.decode("utf-8")
                    log.info("Service down event received", ext=service_name, event="service.ext_down")
                    removed = agent_core.unregister_ext_tools(service_name)
                    home.extensions.pop(service_name, None)
                    if hasattr(agent_core, "fast_path"):
                        agent_core.fast_path.hot_compile()
                    log.info("Extension deregistered on service down", ext=service_name, tools_removed=removed, event="service.ext_down")

                # 6.5. Redis Fast-Path Custom Word Override Changed (D18 Hot-Compile 무중단 합성)
                elif channel == "omnihub:event:request:fast_path_updated":
                    log.info("Fast-Path custom keyword overrides updated, hot-compiling...")
                    async def run_fast_path_config_update():
                        if hasattr(agent_core, "fast_path"):
                            await agent_core.fast_path.merge_redis_override(redis)
                            agent_core.fast_path.hot_compile()
                    _spawn(run_fast_path_config_update())

                # 7. Scheduler Trigger Fired (시간 기반 자동화 트리거 수신) (D14/D15)
                elif channel == "omnihub:event:automation:trigger_fired":
                    event = events_pb2.TriggerFiredEvent()
                    try:
                        event.ParseFromString(payload)
                        log.info("Time trigger fired by Scheduler", rule_id=event.rule_id, triggered_by=event.triggered_by, event="automation.trigger_fired")
                        # 통합 디스패처로 위임 — 룰 로드 + action_type 분기 + 타이밍 게이트는 엔진이 일원화.
                        # (S4 datetime DELETE-게이트 원자 소비는 D22-6 Phase 4에서 추가)
                        rule = await asyncio.to_thread(engine._load_rule_by_id, event.rule_id)
                        if not rule:
                            log.warning("trigger_fired for inactive/missing rule, ignoring", rule_id=event.rule_id)
                            continue
                        # X5 — Scheduler 발화 root trace 계승(notify 분기에서 사용)
                        inherited_trace = None
                        if event.HasField("trace"):
                            inherited_trace = {
                                "request_id": event.trace.request_id,
                                "correlation_id": event.trace.correlation_id,
                            }
                        # S4 — datetime(1회성) 원자 소비 게이트. 중복 trigger_fired 흡수(at-most-once).
                        if event.triggered_by == "datetime":
                            if not await asyncio.to_thread(engine._consume_datetime_rule, event.rule_id):
                                log.warning("datetime rule already consumed, ignoring dup", rule_id=event.rule_id)
                                continue
                            # Scheduler 인메모리 맵에서 drop
                            try:
                                await redis.publish("omnihub:event:automation:rules_updated", "rules_updated")
                            except Exception as ex:
                                log.warning("Failed to publish rules_updated after datetime consume", err=str(ex))
                        _spawn(
                            engine.process_rule_execution(rule, event.triggered_by, trace=inherited_trace))
                    except Exception as e:
                        log.error("Failed to parse TriggerFiredEvent Protobuf", err=str(e))

                # 8. Generic Extension Service State Updated
                else:
                    parts = channel.split(":")
                    # 확장 이벤트 채널: omnihub:event:ext:{name}:{type} (name=parts[3]·type=parts[4] 도출).
                    # 과거 svc_name=parts[2]("ext")로 오추출돼 확장 라이브 갱신이 동작 안 했다(2026-06-23 정정).
                    if len(parts) == 5 and parts[0] == "omnihub" and parts[1] == "event" and parts[2] == "ext":
                        svc_name = parts[3]
                        event_type = parts[4]
                        ext_info = home.extensions.get(svc_name)
                        if ext_info:
                            contribs = ext_info.get("manifest", {}).get("context_contributions", [])
                            # context_contributions.events(타입 참조)와 수신 채널의 type 을 매칭(도출형 — 채널 하드코딩 제거)
                            matched_contrib = next(
                                (c for c in contribs if event_type in c.get("events", [])),
                                None
                            )
                            if matched_contrib:
                                matched_key = matched_contrib.get("redis_cache_key")
                                if not matched_key:
                                    continue
                                try:
                                    state, data_str = await _read_ext_state(redis, matched_key)
                                    if state is not None:
                                        home.extensions[svc_name]["cached_states"][matched_key] = state
                                        log.debug("Extension cached_states updated", ext=svc_name, key=matched_key)
                                        if matched_contrib.get("analyze_log"):
                                            # event_type 은 위에서 parts[4]로 추출됨(채널 type)
                                            try:
                                                await asyncio.to_thread(_insert_extension_log, svc_name, event_type, data_str)
                                            except Exception as le:
                                                log.warning("Failed to insert extension_log", ext=svc_name, err=str(le))
                                except Exception as e:
                                    log.error("Failed to update extension cached_states", ext=svc_name, key=matched_key, err=str(e))

        except Exception as e:
            log.error("Connection error in Redis Pub/Sub subscription loop, retrying in 5 seconds...", err=str(e))
        finally:
            # 누수 방지: 재시도 전 직전 반복 연결을 닫는다. healthy-path 는 위 async for 가
            # 무한이라 예외로만 빠져나오므로 살아있는 연결은 닫히지 않는다(X2 self-heal 무영향).
            await _aclose_quietly(pubsub, redis)
        await asyncio.sleep(5.0)


def _cleanup_sqlite(now: datetime) -> None:
    """startup_cleanup의 SQLite DELETE 블록 — asyncio.to_thread 대상.
    busy_timeout은 db.connect_sqlite()가 보장(SQLITE_BUSY 흡수)."""
    # 1. pending_suggestions: 만료·거절된 제안 삭제
    try:
        conn = db.connect_sqlite()
        conn.execute(
            "DELETE FROM pending_suggestions WHERE expires_at < ? OR status = 'rejected';",
            (now.isoformat(),)
        )
        conn.commit()
        conn.close()
        log.info("Cleaned up expired and rejected pending suggestions")
    except Exception as e:
        log.warning("Failed to clean up pending suggestions", err=str(e))

    # 2. execution_history: 6개월 초과 실행 이력 제거
    try:
        conn = db.connect_sqlite()
        conn.execute(
            "DELETE FROM execution_history WHERE executed_at < ?;",
            ((now - timedelta(days=RETENTION_EXEC_HISTORY_DAYS)).isoformat(),)
        )
        conn.commit()
        conn.close()
        log.info("Cleaned up expired execution history")
    except Exception as e:
        log.warning("Failed to clean up execution history", err=str(e))

    # 3. LangGraph checkpoints: 1년 미활동 thread_id 삭제 (thread_registry 기반)
    try:
        cutoff = (now - timedelta(days=RETENTION_CHECKPOINTS_DAYS)).isoformat()
        conn = db.connect_sqlite()
        conn.execute("""
            DELETE FROM checkpoints
            WHERE thread_id IN (
                SELECT thread_id FROM thread_registry WHERE last_active_at < ?
            );
        """, (cutoff,))
        deleted_checkpoints = conn.execute("SELECT changes()").fetchone()[0]
        conn.execute("""
            DELETE FROM writes
            WHERE checkpoint_id NOT IN (
                SELECT checkpoint_id FROM checkpoints
            );
        """)
        deleted_writes = conn.execute("SELECT changes()").fetchone()[0]
        conn.execute("DELETE FROM thread_registry WHERE last_active_at < ?;", (cutoff,))
        conn.commit()
        conn.close()
        log.info("Cleaned up LangGraph checkpoints", deleted_checkpoints=deleted_checkpoints, deleted_writes=deleted_writes)
    except Exception as e:
        log.warning("Failed to clean up LangGraph checkpoints", err=str(e))


def _cleanup_duckdb(now: datetime) -> None:
    """startup_cleanup의 DuckDB DELETE 블록 — db.duckdb_mutate 경유(재시도 보호) 대상.
    TransactionException은 re-raise → duckdb_mutate 재시도 루프가 흡수.
    broad except는 로그 후 계속(비치명적 cleanup 실패)."""
    # 1. device_state_log: 1년 초과 레코드 제거
    try:
        conn = duckdb.connect(DUCKDB_PATH)
        try:
            conn.execute(f"DELETE FROM device_state_log WHERE ts < now() - INTERVAL '{RETENTION_DEVICE_LOG_DAYS}' DAY;")
            conn.commit()
        finally:
            conn.close()
        log.info("Cleaned up expired DuckDB device state logs")
    except duckdb.TransactionException:
        raise   # duckdb_mutate가 재시도
    except Exception as e:
        log.warning("Failed to clean up DuckDB device state logs", err=str(e))

    # 2. extension_log: 6개월 초과 레코드 제거
    try:
        conn = duckdb.connect(DUCKDB_PATH)
        try:
            conn.execute(f"DELETE FROM extension_log WHERE ts < now() - INTERVAL '{RETENTION_EXTENSION_LOG_DAYS}' DAY;")
            conn.commit()
        finally:
            conn.close()
        log.info("Cleaned up expired DuckDB extension logs")
    except duckdb.TransactionException:
        raise   # duckdb_mutate가 재시도
    except Exception as e:
        log.warning("Failed to clean up DuckDB extension logs", err=str(e))


def _db_insert_suggestions(rows: list) -> None:
    """pending_suggestions 일괄 INSERT — asyncio.to_thread 대상.
    rows: list of (id, created_at, pattern_json_str, suggestion_text, expires_at)"""
    conn = db.connect_sqlite()
    try:
        for row in rows:
            conn.execute(
                "INSERT INTO pending_suggestions "
                "(id, created_at, pattern_json, suggestion_text, status, expires_at) "
                "VALUES (?, ?, ?, ?, 'pending', ?);",
                row
            )
        conn.commit()
    finally:
        conn.close()


async def startup_cleanup(extensions: dict):
    """기동 시 오래된 DB 레코드 정리 — HomeContext와 무관한 독립 유지보수 작업"""
    now = datetime.now(timezone.utc)
    await asyncio.to_thread(_cleanup_sqlite, now)
    await asyncio.to_thread(db.duckdb_mutate, _cleanup_duckdb, now)


async def extract_messages_for_user(checkpointer, user_id: str) -> list:
    """LangGraph checkpoints에서 사용자별 최근 ANALYSIS_MAX_SESSIONS개 세션 메시지 추출"""
    import aiosqlite
    from langchain_core.messages import HumanMessage, AIMessage
    messages = []
    try:
        async with aiosqlite.connect(SQLITE_DB_PATH) as db:
            async with db.execute(
                "SELECT DISTINCT thread_id FROM checkpoints WHERE thread_id LIKE ? ORDER BY rowid DESC LIMIT ?",
                (f"{user_id}:%", ANALYSIS_MAX_SESSIONS)
            ) as cursor:
                thread_ids = [row[0] for row in await cursor.fetchall()]

        tuples = await asyncio.gather(*[
            checkpointer.aget_tuple({"configurable": {"thread_id": tid}})
            for tid in thread_ids
        ])
        for tup in tuples:
            if not tup:
                continue
            for msg in tup.checkpoint.get("channel_values", {}).get("messages", []):
                if isinstance(msg, HumanMessage) and msg.content:
                    messages.append({"role": "human", "content": str(msg.content)})
                elif isinstance(msg, AIMessage) and msg.content:
                    messages.append({"role": "ai", "content": str(msg.content)})
    except Exception as e:
        log.error("Failed to extract messages for user", user_id=user_id, err=str(e))
    return messages


async def list_chat_sessions_for_user(checkpointer, user_id: str, limit: int) -> list:
    """사용자 대화 세션 목록(최근순) — D29 ListChatSessions.

    checkpoints(세션 존재) LEFT JOIN thread_registry(활성 시각). 레지스트리 upsert 가
    실패한 세션(main.py Chat 559)도 목록에서 누락되지 않도록 LEFT JOIN(last_active_at NULL→"").
    preview = 각 세션 마지막 메시지 요약(= 자동 세션 제목). 본인 격리 = user_id LIKE 필터(§29.1).
    """
    import aiosqlite
    sessions = []
    try:
        async with aiosqlite.connect(SQLITE_DB_PATH) as db_:
            async with db_.execute(
                """
                SELECT DISTINCT c.thread_id, r.last_active_at
                FROM checkpoints c
                LEFT JOIN thread_registry r ON r.thread_id = c.thread_id
                WHERE c.thread_id LIKE ?
                ORDER BY r.last_active_at DESC
                LIMIT ?
                """,
                (f"{user_id}:%", limit),
            ) as cursor:
                rows = await cursor.fetchall()

        # preview(마지막 메시지) 는 그래프 상태에서 추출 — 세션별 aget_tuple 병렬.
        tuples = await asyncio.gather(*[
            checkpointer.aget_tuple({"configurable": {"thread_id": tid}})
            for (tid, _) in rows
        ])
        for (tid, last_active), tup in zip(rows, tuples):
            _, _, session_id = tid.rpartition(":")  # user_id 내 ':' 안전(생성 규칙 대칭)
            preview = ""
            if tup:
                msgs = tup.checkpoint.get("channel_values", {}).get("messages", [])
                for msg in reversed(msgs):
                    if getattr(msg, "content", None):
                        preview = str(msg.content)[:80]
                        break
            sessions.append({
                "session_id": session_id,
                "last_active_at": last_active or "",
                "preview": preview,
            })
    except Exception as e:
        log.error("Failed to list chat sessions for user", user_id=user_id, err=str(e))
    return sessions


async def get_chat_history_for_session(checkpointer, user_id: str, session_id: str) -> list:
    """단일 세션 메시지 이력 — D29 GetChatHistory. role∈user|assistant.

    thread_id 에 user_id 가 포함되므로 타인 session_id 는 aget_tuple 이 None → 빈 목록(본인 격리).
    per-message ts 는 미저장(add_messages 리듀서 특성) → 빈 문자열(프론트 ChatEntry 미소비).
    """
    from langchain_core.messages import HumanMessage, AIMessage
    thread_id = f"{user_id}:{session_id}"
    out = []
    try:
        tup = await checkpointer.aget_tuple({"configurable": {"thread_id": thread_id}})
        if tup:
            for msg in tup.checkpoint.get("channel_values", {}).get("messages", []):
                if isinstance(msg, HumanMessage) and msg.content:
                    out.append({"role": "user", "content": str(msg.content), "ts": ""})
                elif isinstance(msg, AIMessage) and msg.content:
                    out.append({"role": "assistant", "content": str(msg.content), "ts": ""})
    except Exception as e:
        log.error("Failed to get chat history for session", user_id=user_id, err=str(e))
    return out


async def run_periodic_analysis(home, checkpointer, analysis_graph):
    """매일 03:30 현지 시각 사용자별 대화 이력 분석 → 자동화 제안 생성"""
    import aiosqlite
    while True:
        now_local = datetime.now(LOCAL_TZ)
        next_run = now_local.replace(hour=3, minute=30, second=0, microsecond=0)
        if next_run <= now_local:
            next_run += timedelta(days=1)
        wait_seconds = (next_run - now_local).total_seconds()
        log.info("Periodic analysis scheduled",
                 next_run_local=next_run.strftime("%Y-%m-%d %H:%M %Z"),
                 wait_seconds=int(wait_seconds))
        await asyncio.sleep(wait_seconds)
        log.info("Running periodic automation suggestion analysis...")
        try:
            # 1. checkpoints에서 모든 user_id 추출
            async with aiosqlite.connect(SQLITE_DB_PATH) as db:
                async with db.execute("SELECT DISTINCT thread_id FROM checkpoints") as cursor:
                    all_thread_ids = [row[0] for row in await cursor.fetchall()]

            user_ids = set()
            for tid in all_thread_ids:
                parts = tid.split(":", 1)
                if len(parts) == 2:
                    user_ids.add(parts[0])

            if not user_ids:
                log.info("No users found in checkpoints, skipping analysis")
                continue

            # 2. 기존 룰 + pending 제안 + 실행 빈도 + extension_log 집계 (스레드 풀)
            now = datetime.now(timezone.utc)
            existing_rules, pending_texts, execution_summary, extension_log_summary = \
                await asyncio.to_thread(_sync_load_analysis_inputs, now)

            # 3. 사용자별 분석 및 제안 저장
            for user_id in user_ids:
                try:
                    messages = await extract_messages_for_user(checkpointer, user_id)
                    if not messages:
                        continue
                    suggestions = await analysis_graph.analyze(
                        user_id, messages, existing_rules, pending_texts,
                        execution_summary, extension_log_summary
                    )
                    if not suggestions:
                        log.info("No new suggestions for user", user_id=user_id)
                        continue
                    expires = now + timedelta(days=SUGGESTION_EXPIRY_DAYS)
                    _rows_b23 = [
                        (
                            f"sug-{uuid.uuid4().hex[:8]}",
                            now.isoformat(),
                            json.dumps(
                                {"trigger": s.get("trigger", ""), "action": s.get("action", "")},
                                ensure_ascii=False
                            ),
                            s.get("suggestion_text", ""),
                            expires.isoformat(),
                        )
                        for s in suggestions
                    ]
                    await asyncio.to_thread(_db_insert_suggestions, _rows_b23)
                    log.info("Automation suggestions created", user_id=user_id, count=len(suggestions), event="automation.suggested")
                except Exception as e:
                    log.error("Failed to analyze user", user_id=user_id, err=str(e))

            # 4. device_state_log 패턴 기반 제안 (결정적, LLM 불필요)
            device_suggestions = await asyncio.to_thread(_detect_device_patterns, home, now)
            if device_suggestions:
                expires = now + timedelta(days=SUGGESTION_EXPIRY_DAYS)
                _rows_b24 = [
                    (
                        f"sug-{uuid.uuid4().hex[:8]}",
                        now.isoformat(),
                        json.dumps(s["pattern_json"], ensure_ascii=False),
                        s["suggestion_text"],
                        expires.isoformat(),
                    )
                    for s in device_suggestions
                ]
                await asyncio.to_thread(_db_insert_suggestions, _rows_b24)
                log.info("Device pattern suggestions created", count=len(device_suggestions), event="automation.suggested")
        except Exception as e:
            log.error("Periodic analysis failed", err=str(e))


async def run_periodic_cleanup(home):
    """매일 03:00 현지 시각 정기 DB cleanup 백그라운드 태스크"""
    while True:
        now_local = datetime.now(LOCAL_TZ)
        next_run = now_local.replace(hour=3, minute=0, second=0, microsecond=0)
        if next_run <= now_local:
            next_run += timedelta(days=1)
        wait_seconds = (next_run - now_local).total_seconds()
        log.info("Periodic cleanup scheduled", next_run_local=next_run.strftime("%Y-%m-%d %H:%M %Z"), wait_seconds=int(wait_seconds))
        await asyncio.sleep(wait_seconds)
        log.info("Running periodic cleanup...")
        await startup_cleanup(home.extensions)


async def warmup_llm(agent_core):
    """LLM 백엔드 프리로드 — 백엔드-무관(OpenAI 호환 어디든). 기동 시 최소 추론을 1회 날려
    모델을 상주시켜, 첫 사용자 발화가 콜드 로드(대용량 모델 적재)를 떠안지 않게 한다.
    비차단(_spawn)·재시도(백엔드 미기동 대비). 실경로(langchain→/v1)를 그대로 덥힌다.

    상주(keep_alive)는 백엔드 소관이라 여기서 다루지 않는다 — Ollama면 호스트 `OLLAMA_KEEP_ALIVE`,
    vLLM/TGI/llama.cpp면 프로세스 생명주기 상주(불필요), LM Studio/LocalAI면 각자 TTL.
    클라우드·항상-웜 백엔드에선 낭비이므로 `LLM_WARMUP=0` 으로 끈다.
    """
    if os.getenv("LLM_WARMUP", "1").strip().lower() in ("0", "false", "no", "off"):
        log.info("LLM warmup disabled", reason="LLM_WARMUP", event="llm.warmup_skipped")
        return
    attempts = int(os.getenv("LLM_WARMUP_ATTEMPTS", "10"))
    delay = float(os.getenv("LLM_WARMUP_RETRY_SEC", "6"))
    model = os.getenv("LLM_MODEL", "gemma4:26b-mlx")
    for i in range(1, attempts + 1):
        try:
            t0 = time.monotonic()
            await agent_core.llm.ainvoke("ping", max_tokens=1)   # 1토큰 — 생성 비용 최소
            log.info("LLM warmup ok", attempt=i, model=model,
                     elapsed_sec=round(time.monotonic() - t0, 1), event="llm.warmup_ok")
            return
        except Exception as e:
            log.warning("LLM warmup attempt failed — retrying",
                        attempt=i, attempts=attempts, err=str(e))
            await asyncio.sleep(delay)
    log.warning("LLM warmup gave up — first request will cold-load", event="llm.warmup_giveup")


async def serve():
    configure()

    # 1. Initialize databases
    from db import init_databases
    init_databases()

    # 2. Setup Redis Connection
    if os.path.exists(REDIS_SOCKET):
        log.info("Connecting to Core Control Redis via UDS", socket=REDIS_SOCKET)
        redis_client = aioredis.Redis(unix_socket_path=REDIS_SOCKET)
    else:
        _h, _p = _redis_tcp()
        log.warning("Redis UDS not found, falling back to TCP", socket=REDIS_SOCKET, addr=f"{_h}:{_p}")
        redis_client = aioredis.Redis(host=_h, port=_p)

    # 3. Initialize HomeContext & AutomationEngine
    home = HomeContext(redis_client)
    await home.init_grpc_stubs()
    
    # 4. Self-Heal initially to construct the profile
    await home.self_heal()

    # 5. Initialize Agent Core & LangGraph (AsyncSqliteSaver — 세션 영속화)
    import aiosqlite
    from langgraph.checkpoint.sqlite.aio import AsyncSqliteSaver
    _aio_conn = await aiosqlite.connect(SQLITE_DB_PATH)
    checkpointer = AsyncSqliteSaver(_aio_conn)
    await checkpointer.setup()
    log.info("AsyncSqliteSaver checkpointer initialized", db=SQLITE_DB_PATH)

    # 5.5. Startup DB cleanup — checkpointer.setup() 이후 실행 (checkpoints 테이블 보장)
    await startup_cleanup(home.extensions)

    agent_core = AgentCore(home, checkpointer=checkpointer)
    set_global_agent_core(agent_core)

    engine = AutomationEngine(home, run_automation_rule)

    # 6. Start background Redis subscription event loop
    _spawn(start_redis_subscription(home, engine, agent_core))

    # 6.1. Start daily 03:00 local time periodic DB cleanup task
    _spawn(run_periodic_cleanup(home))

    # 6.2. Start daily 03:30 local time automation suggestion analysis task
    analysis_graph = AnalysisGraph()
    _spawn(run_periodic_analysis(home, checkpointer, analysis_graph))

    # 6.2.5. absence 5분 주기 스캔 루프(automation-engine §4 — DuckDB lookback)
    _spawn(run_absence_scan_loop(engine))

    # 6.3. Self-heartbeat (omnihub:sys:health:agent) — 멀티 리더 liveness 모델
    async def heartbeat_loop():
        key = health_key("agent")
        while True:
            try:
                await redis_client.set(key, datetime.now(timezone.utc).isoformat(), ex=HEALTH_TTL)
            except Exception as e:
                log.warning("health heartbeat write failed", service="agent", err=str(e))
            await asyncio.sleep(HEALTH_INTERVAL)
    _spawn(heartbeat_loop())

    # 6.4. 의존 서비스 liveness 갱신 → agent_core.service_health (게이팅은 이 인메모리 맵만 읽음).
    #      매 LLM 요청 Redis 조회 금지(extension-contract 인메모리 캐시 원칙) → 백그라운드 폴링.
    async def liveness_refresh_loop():
        # 코어 즉시의존 + 동적 등록 확장(ext-tools·kma 등)을 매 사이클 health JOIN(X3·X4).
        # 확장은 manifest 수신 시 home.extensions 에 등재 → 그 키를 health 폴링 대상에 합류.
        core_deps = ["matter", "scheduler"]
        while True:
            try:
                deps = list(dict.fromkeys(core_deps + list(home.extensions.keys())))
                pipe = redis_client.pipeline()
                for d in deps:
                    pipe.exists(health_key(d))
                results = await pipe.execute()
                new_health = {d: bool(r) for d, r in zip(deps, results)}
                if new_health != agent_core.service_health:
                    log.info("Dependency liveness changed", health=new_health, event="service.liveness_changed")
                agent_core.service_health = new_health
                home.service_health = new_health  # X4 — context_contributions 게이팅 미러
            except Exception as e:
                log.warning("liveness refresh failed", err=str(e))
            await asyncio.sleep(HEALTH_INTERVAL)
    _spawn(liveness_refresh_loop())

    # 6.5. Initialize FastPathParser dynamically to inject into agent_core (D18)
    try:
        from fast_path import FastPathParser
        agent_core.fast_path = FastPathParser(home_context=home)
        agent_core.fast_path.hot_compile()
    except Exception as e:
        log.warning("FastPathParser initialization failed — fast-path disabled", err=str(e))

    # 6.6. LLM 워밍업 — 기동 시 모델 프리로드(비차단·재시도). 첫 발화 콜드 로드 방지.
    #      백엔드-무관(프리로드만), keep_alive/상주는 백엔드 env 소관. LLM_WARMUP=0 으로 opt-out.
    _spawn(warmup_llm(agent_core))

    # 7. Start Async gRPC Server over UDS
    server = grpc.aio.server()
    agent_pb2_grpc.add_AgentServiceServicer_to_server(
        AgentServiceServicer(agent_core),
        server
    )

    # UDS 모드에서만 잔존 소켓 정리 및 디렉토리 생성 (TCP는 해당 없음)
    if is_uds_target(AGENT_GRPC):
        sock = uds_path(AGENT_GRPC)
        if os.path.exists(sock):
            try:
                os.unlink(sock)
                log.info("Obsolete gRPC socket removed", socket=sock)
            except OSError as e:
                log.error("Failed to remove obsolete gRPC socket", socket=sock, err=str(e))
                sys.exit(1)
        os.makedirs(os.path.dirname(sock), exist_ok=True)

    port_target = grpc_bind_target(AGENT_GRPC)
    server.add_insecure_port(port_target)
    await server.start()
    log.info("Async gRPC Agent Service started", target=port_target)

    # UDS 소켓 0770 권한 부여 (보안 사양 준수 R04/D9) — UDS 모드에서만
    if is_uds_target(AGENT_GRPC):
        try:
            os.chmod(uds_path(AGENT_GRPC), 0o770)
            log.info("gRPC Socket permissions set to 0770", socket=uds_path(AGENT_GRPC))
        except Exception as e:
            log.warning("Failed to set gRPC socket permissions, this is expected in non-posix or restricted runtimes", err=str(e))

    # graceful 종료: SIGTERM/SIGINT 시 health 키 DEL(즉시 신호) 후 서버 정지
    stop_event = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGINT, signal.SIGTERM):
        with contextlib.suppress(NotImplementedError):
            loop.add_signal_handler(sig, stop_event.set)
    try:
        await stop_event.wait()
    finally:
        log.info("Termination signal received, deleting health key")
        with contextlib.suppress(Exception):
            await redis_client.delete(health_key("agent"))
        await server.stop(0)


if __name__ == "__main__":
    # Run the asyncio event loop
    try:
        asyncio.run(serve())
    except KeyboardInterrupt:
        log.info("Agent Service stopped by User")
