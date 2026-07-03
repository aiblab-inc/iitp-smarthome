"""automation_engine — AutomationEngine + 룰 로우 매핑 헬퍼.
core.py 순수 분해(로직 불변). home_context + leaf import."""
import os
import sys
import json
import time
import uuid
import asyncio
import duckdb
from datetime import datetime, timezone
from typing import Dict, List, Tuple, Any, Optional
from google.protobuf.struct_pb2 import Struct

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../../packages/shared-py")))
from omnihub_shared.proto import matter_pb2
from omnihub_shared.logger import get_logger
import db

from core.home_context import HomeContext
from core.tasks import _spawn
from core.matter_io import _set_write_value, _safe_formatter
from core.grpc_targets import DUCKDB_PATH

log = get_logger("agent")  # 규약: service="agent" 단일 (CLAUDE.md 로깅 규격)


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

