"""약국 E2E A/B 런 드라이버 — agent 컨테이너 내부 실행 (ab_orchestrate.sh DRIVER=ph_run.py).
경로: chat → LLM ext 도구 선택(search_local_places) → ext-tools → Kakao Local 실API → 응답 제시.
판정: ext-tools 직접 CallTool 로 정답 약국 이름(쿼리/카테고리 변형 합집합)을 확보한 뒤,
chat 응답에서 정답 이름 매칭 수를 센다(역사적 기준 "약국 5곳 단일호출 제시" = 5/5).
출력 마지막 줄 = 'RESULT ' + JSON. 도구 호출 횟수는 metric.stage(tool_call) 리포트로 별도 확인."""
import sys, os, uuid, time, json
sys.path.insert(0, "/app/packages/shared-py")
import grpc
from google.protobuf.struct_pb2 import Struct
from omnihub_shared.proto import agent_pb2, agent_pb2_grpc, types_pb2
from omnihub_shared.proto import ext_tools_pb2, ext_tools_pb2_grpc
from core.agent_core import _struct_to_pydict

EXT_TARGET = os.getenv("OMNIHUB_EXT_TOOLS_GRPC", "ext-tools:50054")
FALLBACK = "네, 요청하신 내용을 처리 완료하였습니다."


def ground_truth():
    """정답 약국 이름 집합 — LLM 이 어떤 인자 변형을 쓰든 커버되게 두 변형 합집합."""
    ch = grpc.insecure_channel(EXT_TARGET)
    stub = ext_tools_pb2_grpc.ExtToolsServiceStub(ch)
    names = set()
    for args in ({"query": "약국"}, {"query": "약국", "category": "약국"}):
        s = Struct(); s.update(args)
        try:
            resp = stub.CallTool(ext_tools_pb2.CallToolRequest(method="search_local_places", args=s), timeout=15.0)
            if resp.ok:
                d = _struct_to_pydict(resp.result)
                for p in d.get("places", []):
                    if p.get("name"):
                        names.add(p["name"])
        except grpc.RpcError as e:
            print("ground_truth RPC:", e.code().name)
    ch.close()
    return sorted(names)


ch = grpc.insecure_channel(os.getenv("OMNIHUB_AGENT_GRPC", "agent:50052"))
stub = agent_pb2_grpc.AgentServiceStub(ch)
user = types_pb2.User(id="ph-bench", name="ph", scopes=["omnihub:resident"])

gt = ground_truth()
req = agent_pb2.ChatRequest(message="집 근처 약국 5곳 알려줘", user=user,
                            session_id=f"ph-{uuid.uuid4().hex[:8]}")
toks, t0 = [], time.monotonic()
err = None
try:
    for resp in stub.Chat(req, timeout=200, metadata=(("x-request-id", f"ph-{uuid.uuid4().hex[:8]}"),)):
        k = resp.WhichOneof("payload")
        if k == "token": toks.append(resp.token)
        if k == "done": break
except grpc.RpcError as e:
    err = e.code().name
sec = round(time.monotonic() - t0, 1)
reply = "".join(toks)

hits = [n for n in gt if n in reply]
r = {
    "sec": sec, "error": err,
    "gt_count": len(gt), "gt": gt,
    "hits": len(hits), "hit_names": hits,
    "fallback": reply.strip().strip("'\"") == FALLBACK,
    "reply": reply[:400],
}
print("RESULT " + json.dumps(r, ensure_ascii=False))
