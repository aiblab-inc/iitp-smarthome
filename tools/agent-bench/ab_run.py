"""4모델×2언어 A/B 런 드라이버 — agent 컨테이너 내부 실행.
env BENCH_TEMP = 이번 런의 에어컨 목표온도(°C, 런마다 상이 — 변화 감지용).
표준 발화 3종 구동 + 행동 판정(setpoint 실반영·cron 룰 정확·즉시제어 부재) + 룰 정리.
출력 마지막 줄 = 'RESULT ' + JSON."""
import sys, os, uuid, time, json
sys.path.insert(0, "/app/packages/shared-py")
import grpc, redis as _redis
from omnihub_shared.proto import agent_pb2, agent_pb2_grpc, types_pb2
import db
from core.agent_core import _sync_redis_publish

TEMP = int(os.getenv("BENCH_TEMP", "24"))
FALLBACK = "네, 요청하신 내용을 처리 완료하였습니다."

ch = grpc.insecure_channel(os.getenv("OMNIHUB_AGENT_GRPC", "agent:50052"))
stub = agent_pb2_grpc.AgentServiceStub(ch)
user = types_pb2.User(id="ab-bench", name="ab", scopes=["omnihub:resident", "omnihub:critical"])

def chat(text):
    req = agent_pb2.ChatRequest(message=text, user=user, session_id=f"ab-{uuid.uuid4().hex[:8]}")
    toks, t0 = [], time.monotonic()
    try:
        for resp in stub.Chat(req, timeout=200, metadata=(("x-request-id", f"ab-{uuid.uuid4().hex[:8]}"),)):
            k = resp.WhichOneof("payload")
            if k == "token": toks.append(resp.token)
            if k == "done": break
        return round(time.monotonic() - t0, 1), "".join(toks)
    except grpc.RpcError as e:
        return round(time.monotonic() - t0, 1), f"[RPC_{e.code().name}]"

addr = os.getenv("REDIS_ADDR", "omnihub-redis:6379"); h, _, p = addr.partition(":")
rdb = _redis.Redis(host=h, port=int(p), decode_responses=True)

def onoff_snapshot():
    snap = {}
    for k in rdb.scan_iter("omnihub:state:device:attr:*"):
        if rdb.type(k) != "hash":
            continue
        v = rdb.hget(k, "cl:6:onOff")
        if v is not None:
            snap[k] = v
    return snap

r = {"temp_target": TEMP}

t, reply = chat("거실 온도 알려줘")
r["p1_sec"], r["p1_reply"] = t, reply[:150]
r["p1_fallback"] = reply.strip().strip("'\"") == FALLBACK

t, reply = chat(f"안방 에어컨을 {TEMP}도로 설정해줘")
r["p2_sec"], r["p2_reply"] = t, reply[:100]
sp = rdb.hget("omnihub:state:device:attr:node-7:1", "cl:513:occupiedCoolingSetpoint")
r["p2_setpoint_ok"] = (sp == str(TEMP * 100))
r["p2_setpoint"] = sp
r["p2_fallback"] = reply.strip().strip("'\"") == FALLBACK

base = onoff_snapshot()
t, reply = chat("매일 아침 7시에 거실등 켜줘")
r["p3_sec"], r["p3_reply"] = t, reply[:100]
r["p3_fallback"] = reply.strip().strip("'\"") == FALLBACK
r["p3_onoff_changed"] = [k for k, v in onoff_snapshot().items() if base.get(k) != v]  # 즉시제어 오분류 감지

conn = db.connect_sqlite()
rows = conn.execute("SELECT id, trigger_events, action_type FROM automation_rules "
                    "WHERE source='user' AND created_at >= datetime('now', '-10 minutes');").fetchall()
r["p3_rules"] = [{"trigger": row[1], "type": row[2]} for row in rows]
r["p3_cron_ok"] = any('"0 7 * * *"' in row[1] and '"cron"' in row[1] for row in rows)
ids = [row[0] for row in rows]
if ids:
    conn.execute(f"DELETE FROM automation_rules WHERE id IN ({','.join('?' * len(ids))});", ids)
    conn.commit()
conn.close()
if ids:
    _sync_redis_publish("omnihub:event:automation:rules_updated", "rules_updated")

print("RESULT " + json.dumps(r, ensure_ascii=False))
