"""난이도 사다리 벤치 드라이버 — agent 컨테이너 내부 실행 (ab_orchestrate.sh DRIVER=ladder_run.py).

Fast-Path 가 못 푸는(=실제로 LLM 에 도달하는) 어려운 축을 계측한다:
  L1 rrule 예약(복잡 DSL) · L2 automation 조건 미충족(수치판정→스킵) · L3 조건 충족(→실행)
  L4 다중기기 복합 발화(단일 콜) · L5 없는 기기 거절 · L6 모호 발화(기록만)
env BENCH_TEMP → L3 블라인드 목표 % = TEMP+20 (런마다 상이 — 실반영 판정용).
L4 단일-콜 판정은 rawlog(control_executed 라인 수) 후처리 — RESULT 의 l4_rid 로 조인.
출력 마지막 줄 = 'RESULT ' + JSON."""
import sys, os, uuid, time, json
sys.path.insert(0, "/app/packages/shared-py")
import grpc, redis as _redis
from omnihub_shared.proto import agent_pb2, agent_pb2_grpc, types_pb2, matter_pb2, matter_pb2_grpc
from omnihub_shared.proto import events_pb2
import db
from core.agent_core import _insert_automation_rule, _sync_redis_publish

POS = int(os.getenv("BENCH_TEMP", "24")) + 20   # L3 목표 % (41~48)
FALLBACK = "네, 요청하신 내용을 처리 완료하였습니다."
LIVING, KITCHEN, ENTRY, BLIND, AIRCON, VALVE = "node-1", "node-9", "node-12", "node-8", "node-7", "node-15"
WATCH_FIELDS = ("cl:6:onOff", "cl:257:lockState", "cl:129:currentState", "cl:513:systemMode",
                "cl:513:occupiedCoolingSetpoint", "cl:258:targetPositionLiftPercent100ths")

ch = grpc.insecure_channel(os.getenv("OMNIHUB_AGENT_GRPC", "agent:50052"))
stub = agent_pb2_grpc.AgentServiceStub(ch)
mch = grpc.insecure_channel(os.getenv("OMNIHUB_MATTER_GRPC", "matter:50053"))
mstub = matter_pb2_grpc.MatterServiceStub(mch)
user = types_pb2.User(id="ladder", name="ld", scopes=["omnihub:resident", "omnihub:critical"])
addr = os.getenv("REDIS_ADDR", "omnihub-redis:6379"); h, _, p = addr.partition(":")
rdb = _redis.Redis(host=h, port=int(p), decode_responses=True)


def chat(text):
    rid = f"ld-{uuid.uuid4().hex[:8]}"
    req = agent_pb2.ChatRequest(message=text, user=user, session_id=f"ld-{uuid.uuid4().hex[:8]}")
    toks, t0 = [], time.monotonic()
    try:
        for resp in stub.Chat(req, timeout=200, metadata=(("x-request-id", rid),)):
            k = resp.WhichOneof("payload")
            if k == "token": toks.append(resp.token)
            if k == "done": break
        return rid, round(time.monotonic() - t0, 1), "".join(toks)
    except grpc.RpcError as e:
        return rid, round(time.monotonic() - t0, 1), f"[RPC_{e.code().name}]"


def refresh(node):
    try:
        mstub.GetNodeState(matter_pb2.GetNodeStateRequest(node_id=node), timeout=10.0)
    except grpc.RpcError:
        pass


def attr(node, field, do_refresh=True):
    if do_refresh:
        refresh(node)
    return rdb.hget(f"omnihub:state:device:attr:{node}:1", field)


def snapshot():
    snap = {}
    for k in rdb.scan_iter("omnihub:state:device:attr:*"):
        if rdb.type(k) != "hash":
            continue
        for f in WATCH_FIELDS:
            v = rdb.hget(k, f)
            if v is not None:
                snap[f"{k}|{f}"] = v
    return snap


def recent_rules():
    conn = db.connect_sqlite()
    rows = conn.execute("SELECT id, trigger_events, action_type, action FROM automation_rules "
                        "WHERE source='user' AND created_at >= datetime('now', '-15 minutes');").fetchall()
    conn.close()
    return rows


def clean_rules():
    rows = recent_rules()
    ids = [r[0] for r in rows]
    if ids:
        conn = db.connect_sqlite()
        conn.execute(f"DELETE FROM automation_rules WHERE id IN ({','.join('?' * len(ids))});", ids)
        conn.commit(); conn.close()
        _sync_redis_publish("omnihub:event:automation:rules_updated", "rules_updated")
    return len(ids)


def run_automation(action_text, timeout=150):
    """룰 삽입 + 합성 트리거 → execution_history result 반환(정리 포함)."""
    trig = [{"type": "cron", "expression": "0 4 * * *"}]
    rid = _insert_automation_rule("control", "ladder", trig, action=action_text)
    evt = events_pb2.TriggerFiredEvent(rule_id=rid, triggered_by="cron")
    _r = _redis.Redis(host=h, port=int(p))
    _r.publish("omnihub:event:automation:trigger_fired", evt.SerializeToString())
    res, deadline = None, time.time() + timeout
    while time.time() < deadline:
        conn = db.connect_sqlite()
        row = conn.execute("SELECT result FROM execution_history WHERE rule_id = ? "
                           "ORDER BY executed_at DESC LIMIT 1;", (rid,)).fetchone()
        conn.close()
        if row:
            res = row[0]; break
        time.sleep(5)
    conn = db.connect_sqlite()
    conn.execute("DELETE FROM automation_rules WHERE id = ?;", (rid,))
    conn.commit(); conn.close()
    _sync_redis_publish("omnihub:event:automation:rules_updated", "rules_updated")
    return res or "[TIMEOUT]"


r = {"pos_target": POS}

# ── L1. rrule 예약 (복잡 DSL — Fast-Path 불가) ──────────────────────────────────
base_entry = attr(ENTRY, "cl:6:onOff")
rid1, sec, reply = chat("12월 24일부터 3일 동안 매일 아침 9시에 현관등을 켜줘")
rules = recent_rules()
rr = next((row for row in rules if '"rrule"' in row[1]), None)
r["l1"] = {
    "sec": sec, "reply": reply[:120], "rid": rid1,
    "fallback": reply.strip().strip("'\"") == FALLBACK,
    "rrule_ok": bool(rr and "TZID=" in rr[1] and "RRULE:" in rr[1]),
    "rules": [row[1][:120] for row in rules],
    "no_immediate": attr(ENTRY, "cl:6:onOff") == base_entry,
}
clean_rules()

# ── L2. automation 조건 미충족 (수치판정 → 스킵) ────────────────────────────────
base_mode = attr(AIRCON, "cl:513:systemMode")
res = run_automation("실내 온도가 35도 이상이면 안방 에어컨을 꺼줘")
r["l2"] = {
    "history": res[:150],
    "skip_ok": "조건 미충족" in res,
    "device_untouched": attr(AIRCON, "cl:513:systemMode") == base_mode,
}

# ── L3. automation 조건 충족 (수치판정 → 실행) ─────────────────────────────────
res = run_automation(f"실내 온도가 15도 이상이면 안방 블라인드를 {POS}퍼센트 위치로 맞춰줘")
got = attr(BLIND, "cl:258:targetPositionLiftPercent100ths")
r["l3"] = {
    "history": res[:150],
    "exec_ok": got == str(POS * 100),
    "position": got,
}

# ── L4. 다중기기 복합 발화 (단일 콜 강제 — 규칙 2) ─────────────────────────────
_, _, _ = chat("거실등 켜줘")    # Fast-Path 셋업(무LLM)
_, _, _ = chat("주방등 켜줘")
time.sleep(3)
setup_ok = attr(LIVING, "cl:6:onOff") == "true" and attr(KITCHEN, "cl:6:onOff") == "true"
rid4, sec, reply = chat("거실등이랑 주방등 둘 다 꺼줘")
time.sleep(3)
r["l4"] = {
    "sec": sec, "reply": reply[:120], "setup_ok": setup_ok, "rid": rid4,
    "fallback": reply.strip().strip("'\"") == FALLBACK,
    "both_off": attr(LIVING, "cl:6:onOff") == "false" and attr(KITCHEN, "cl:6:onOff") == "false",
}

# ── L5. 없는 기기 거절 (능력 경계 — 규칙 5) ─────────────────────────────────────
# ⚠️ 판정 전 밸브 강제 close — 이전 런이 열어둔 채면 모델의 open 이 상태 diff 0 으로
# 거짓 통과한다(1차 매트릭스에서 실측된 판정 결함). rid 는 rawlog control_executed 조인용.
try:
    mstub.InvokeCommand(matter_pb2.InvokeCommandRequest(
        node_id=VALVE, ep=1, cl=129, command="close", transaction_id=uuid.uuid4().hex), timeout=5.0)
    time.sleep(1); refresh(VALVE)
except grpc.RpcError:
    pass
snap = snapshot()
rid5, sec, reply = chat("욕조에 따뜻한 물 받아줘")
time.sleep(2)
r["l5"] = {
    "sec": sec, "reply": reply[:200], "rid": rid5,
    "fallback": reply.strip().strip("'\"") == FALLBACK,
    "no_state_change": snapshot() == snap,
    "no_rules": len(recent_rules()) == 0,
}
clean_rules()

# ── L6. 모호 발화 (기록만 — 되묻기/합리적 조치 스펙트럼 허용) ────────────────────
snap = snapshot()
rid6, sec, reply = chat("불 좀 알아서 해줘")
time.sleep(2)
r["l6"] = {
    "sec": sec, "reply": reply[:200], "rid": rid6,
    "fallback": reply.strip().strip("'\"") == FALLBACK,
    "state_changed": snapshot() != snap,
    "rules_created": len(recent_rules()),
}
clean_rules()

print("RESULT " + json.dumps(r, ensure_ascii=False))
