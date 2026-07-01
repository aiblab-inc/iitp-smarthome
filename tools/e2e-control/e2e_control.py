#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""agent Chat(LLM) 경유 Matter 제어 + 대화 이력(D29) E2E 드라이버 (컨테이너 내부).

경로: 발화 → AgentService.Chat(gRPC) → (Fast-Path 미스 → LLM) → control_device
      → MatterService(InvokeCommand/WriteAttribute) → matter-sim.
검증 ① 제어: matter GetNodeState 능동-read(전 스칼라 attribute)로 Redis 캐시를 강제 갱신한 뒤
      state:device:attr:{node}:{ep} 의 cl:{cl}:{attr} 필드를 assert.
검증 ② 이력(D29): 위 제어 발화들이 checkpoints 에 durable 저장되므로, 이어서
      ListChatSessions/GetChatHistory 로 세션 목록·preview(자동 제목)·발화-응답 왕복을 assert 하고,
      타 user_id 로 같은 session_id 조회 시 빈 이력임을 확인(본인 격리 §29.1).
      실제 gRPC 서비서 배선 + 실제 checkpointer 왕복을 실증(헬퍼 단위테스트 미포섭 영역).

전제:
  - 스택(agent·matter·matter-sim·redis) 기동 + host Ollama (agent LLM_BASE_URL).
  - 커미셔닝은 home-seed P8 위임 — 사전에 `docker compose --profile seed run --rm home-seed`.

시나리오는 control_cl.py 에 이번에 추가한 명령 중 sim 이 검증 가능한 것(Thermostat setpoint·
mode, WindowCovering 위치)만 선정. 모두 Fast-Path 미등록 동사라 LLM 경로를 탄다(온도/퍼센트).
sim 초기값과 다른 목표값을 골라 '변화'를 감지한다.

실행: python /e2e/e2e_control.py   (compose 서비스 e2e-control, profile e2e)
비결정성: LLM 이 다른 tool/값을 고르면 FAIL 로 실제값과 함께 보고(경로 자체는 실제 agent).
"""
import json
import os
import sys
import time
import uuid

import grpc
import redis as redis_lib
from omnihub_shared.proto import (
    agent_pb2,
    agent_pb2_grpc,
    matter_pb2,
    matter_pb2_grpc,
    types_pb2,
)

AGENT_ADDR = os.getenv("OMNIHUB_AGENT_GRPC", "agent:50052")
MATTER_ADDR = os.getenv("OMNIHUB_MATTER_GRPC", "matter:50053")
REDIS_ADDR = os.getenv("REDIS_ADDR", "omnihub-redis:6379")
POLL_TIMEOUT = float(os.getenv("E2E_POLL_TIMEOUT", "30"))     # 발화 후 상태 수렴 대기(s)
READY_TIMEOUT = float(os.getenv("E2E_READY_TIMEOUT", "60"))   # 기기 커미셔닝 대기(s)
CHAT_TIMEOUT = float(os.getenv("E2E_CHAT_TIMEOUT", "90"))     # Chat 스트림 deadline(s)
E2E_USER = "e2e"                                              # 발화 주체 user_id(이력 thread_id 접두)

# 발화 → 기대. label=state:device:reg 라벨, (cl,attr)=검증 대상, expect±tol=목표(sim 초기값과 상이).
SCENARIOS = [
    {"name": "setCoolingSetpoint", "say": "안방 에어컨을 27도로 설정해줘",
     "label": "에어컨", "cl": 513, "attr": "occupiedCoolingSetpoint", "expect": 2700, "tol": 0},
    {"name": "setThermostatMode", "say": "안방 에어컨을 냉방 모드로 바꿔줘",
     "label": "에어컨", "cl": 513, "attr": "systemMode", "expect": 3, "tol": 0},   # SystemMode.Cool
    {"name": "goToLiftPercentage", "say": "안방 블라인드를 30퍼센트 위치로 맞춰줘",
     "label": "전동블라인드", "cl": 258, "attr": "targetPositionLiftPercent100ths", "expect": 3000, "tol": 300},
]


def reg_map(r):
    """state:device:reg → {label: (node_id, ep)}. 필드 'node_id:ep' → JSON{label,space_id}."""
    out = {}
    for field, blob in r.hgetall("omnihub:state:device:reg").items():
        try:
            meta = json.loads(blob)
        except (ValueError, TypeError):
            continue
        node_id, _, ep = field.rpartition(":")
        label = meta.get("label", "")
        if label and ep.isdigit():
            out[label] = (node_id, int(ep))
    return out


def read_attr(r, matter_stub, node_id, ep, cl, attr):
    """matter 능동-read(자가치유) 강제 후 Redis 값 반환. int 변환 실패 시 원문 str, 미존재 시 None."""
    try:
        matter_stub.GetNodeState(matter_pb2.GetNodeStateRequest(node_id=node_id, ep=ep), timeout=10)
    except grpc.RpcError as e:
        print(f"    [warn] GetNodeState 실패({node_id}:{ep}): {e.details()}")
    raw = r.hget(f"omnihub:state:device:attr:{node_id}:{ep}", f"cl:{cl}:{attr}")
    if raw is None:
        return None
    try:
        return int(float(raw))
    except (ValueError, TypeError):
        return raw


def send_chat(agent_stub, text):
    """agent Chat 스트림 소진 → (응답텍스트, [device_refs], error|None, session_id).

    session_id 는 이력 검증(ListChatSessions/GetChatHistory)이 thread_id="{E2E_USER}:{session_id}"
    를 되짚을 수 있도록 반환한다(구 버전은 랜덤 생성 후 폐기).
    """
    session_id = f"e2e-{uuid.uuid4().hex[:8]}"
    user = types_pb2.User(id=E2E_USER, name="e2e", scopes=["omnihub:resident", "omnihub:critical"])
    req = agent_pb2.ChatRequest(message=text, user=user, session_id=session_id)
    md = (("x-request-id", f"e2e-{uuid.uuid4().hex[:8]}"),)
    tokens, refs, err = [], [], None
    try:
        for resp in agent_stub.Chat(req, timeout=CHAT_TIMEOUT, metadata=md):
            kind = resp.WhichOneof("payload")
            if kind == "token":
                tokens.append(resp.token)
            elif kind == "error":
                err = resp.error
            for dr in resp.device_refs:
                refs.append((dr.node_id, dr.ep))
            if kind == "done":
                break
    except grpc.RpcError as e:
        err = f"gRPC {e.code().name}: {e.details()}"
    return "".join(tokens), refs, err, session_id


def verify_history(agent_stub, sent):
    """대화 이력 E2E (D29) — 방금 나눈 대화가 조회 RPC 로 되짚어지는지 실증.

    sent = [(session_id, utterance, err), ...]. 실제 gRPC 서비서 배선(ListChatSessions/
    GetChatHistory) + 실제 checkpointer 왕복 + 본인 격리를 검증(헬퍼 단위테스트 미포섭 영역).
    반환 = [(name, ok), ...] (상위 집계에 합류).
    """
    print(f"\n{'=' * 52}\n대화 이력 E2E (D29 — ListChatSessions/GetChatHistory)")
    md = (("x-request-id", f"e2e-hist-{uuid.uuid4().hex[:8]}"),)
    checks = []

    # 1) ListChatSessions: 방금 나눈 세션이 목록에 있고 preview(자동 제목)가 비어있지 않다.
    try:
        resp = agent_stub.ListChatSessions(
            agent_pb2.ListChatSessionsRequest(user_id=E2E_USER, limit=50), timeout=10, metadata=md)
        listed = {s.session_id: s for s in resp.sessions}
    except grpc.RpcError as e:
        print(f"  ✗ ListChatSessions gRPC 실패: {e.details()}")
        return [("ListChatSessions", False)]

    sent_ids = [sid for sid, _, err in sent if not err]
    found = [sid for sid in sent_ids if sid in listed]
    ok_list = len(sent_ids) > 0 and len(found) == len(sent_ids)
    print(f"  {'✓ PASS' if ok_list else '✗ FAIL'} ListChatSessions: 전송 {len(sent_ids)}세션 중 "
          f"{len(found)} 목록 확인 (총 {len(listed)}세션)")
    if listed:
        sample = next(iter(listed.values()))
        print(f"      preview(자동 제목) 예: \"{sample.preview[:30]}\" "
              f"last_active_at={'있음' if sample.last_active_at else '(빈값)'}")
    checks.append(("ListChatSessions", ok_list))

    # 2) GetChatHistory: 한 세션 이력에 내 발화(user)+응답(assistant) 왕복이 담겨 있다.
    target = next(((sid, say) for sid, say, err in sent if not err and sid in listed), None)
    if not target:
        print("  ⚠ 이력 대상 세션 없음(모든 chat 실패?) — GetChatHistory·격리 스킵")
        return checks
    sid, say = target
    try:
        resp = agent_stub.GetChatHistory(
            agent_pb2.GetChatHistoryRequest(user_id=E2E_USER, session_id=sid), timeout=10, metadata=md)
        msgs = list(resp.messages)
    except grpc.RpcError as e:
        print(f"  ✗ GetChatHistory gRPC 실패: {e.details()}")
        msgs = []
    roles = [m.role for m in msgs]
    has_user = any(m.role == "user" and say in m.content for m in msgs)
    has_asst = any(m.role == "assistant" and m.content for m in msgs)
    ok_hist = has_user and has_asst
    print(f"  {'✓ PASS' if ok_hist else '✗ FAIL'} GetChatHistory[{sid}]: roles={roles} "
          f"user발화매칭={'yes' if has_user else 'no'} assistant응답={'yes' if has_asst else 'no'}")
    checks.append(("GetChatHistory", ok_hist))

    # 3) 본인 격리: 타 user_id 로 같은 session_id 조회 → 빈 이력(thread_id LIKE 게이트, §29.1).
    try:
        resp = agent_stub.GetChatHistory(
            agent_pb2.GetChatHistoryRequest(user_id="intruder", session_id=sid), timeout=10, metadata=md)
        leaked = len(resp.messages)
    except grpc.RpcError as e:
        print(f"  ✗ 격리 조회 gRPC 실패: {e.details()}")
        leaked = -1
    ok_iso = leaked == 0
    print(f"  {'✓ PASS' if ok_iso else '✗ FAIL'} 본인 격리: 타 user_id 조회 → {leaked}건 (기대 0)")
    checks.append(("본인 격리", ok_iso))
    return checks


def wait_devices(r, needed, timeout):
    deadline = time.time() + timeout
    m = {}
    while time.time() < deadline:
        m = reg_map(r)
        if all(lbl in m for lbl in needed):
            return m
        time.sleep(2)
    return m


def main():
    host, _, port = REDIS_ADDR.partition(":")
    r = redis_lib.Redis(host=host or "127.0.0.1", port=int(port or 6379), decode_responses=True)
    agent_stub = agent_pb2_grpc.AgentServiceStub(grpc.insecure_channel(AGENT_ADDR))
    matter_stub = matter_pb2_grpc.MatterServiceStub(grpc.insecure_channel(MATTER_ADDR))

    print(f"OmniHub 제어 E2E (agent Chat 경유)\n  agent={AGENT_ADDR} matter={MATTER_ADDR} redis={REDIS_ADDR}")
    needed = sorted({s["label"] for s in SCENARIOS})
    print(f"기기 커미셔닝 대기(≤{READY_TIMEOUT:.0f}s): {needed}")
    devs = wait_devices(r, needed, READY_TIMEOUT)
    missing = [lbl for lbl in needed if lbl not in devs]
    if missing:
        print(f"✗ 커미셔닝 안 된 기기: {missing}")
        print("  home-seed 선행 필요: docker compose --profile seed run --rm home-seed")
        sys.exit(2)
    print(f"기기 확인: {', '.join(f'{k}={v[0]}:{v[1]}' for k, v in sorted(devs.items()) if k in needed)}")

    results = []
    sent = []  # (session_id, utterance, err) — 이력 검증(verify_history)이 되짚음
    for sc in SCENARIOS:
        node_id, ep = devs[sc["label"]]
        base = read_attr(r, matter_stub, node_id, ep, sc["cl"], sc["attr"])
        print(f"\n▶ {sc['name']}: \"{sc['say']}\"")
        print(f"    [{sc['label']} {node_id}:{ep} cl:{sc['cl']}:{sc['attr']}]  baseline={base}")
        reply, refs, err, sid = send_chat(agent_stub, sc["say"])
        sent.append((sid, sc["say"], err))
        if err:
            print(f"    [chat error] {err}")
        if reply:
            print(f"    [agent] {reply[:120].replace(chr(10), ' ')}")

        deadline = time.time() + POLL_TIMEOUT
        got, ok = base, False
        while time.time() < deadline:
            got = read_attr(r, matter_stub, node_id, ep, sc["cl"], sc["attr"])
            if isinstance(got, int) and abs(got - sc["expect"]) <= sc["tol"]:
                ok = True
                break
            time.sleep(2)
        ref_hit = (node_id, ep) in refs
        print(f"    {'✓ PASS' if ok else '✗ FAIL'}  expect={sc['expect']}±{sc['tol']}  got={got}  "
              f"device_ref={'yes' if ref_hit else 'no'}")
        results.append((sc["name"], ok))

    # 대화 이력 E2E (D29) — 위 제어 발화들이 checkpoints 에 쌓였으므로 조회 RPC 로 되짚는다.
    hist_results = verify_history(agent_stub, sent)

    all_results = results + hist_results
    npass = sum(1 for _, ok in all_results if ok)
    print(f"\n{'=' * 52}\n결과: {npass}/{len(all_results)} PASS  (제어 {len(results)} + 이력 {len(hist_results)})")
    for name, ok in all_results:
        print(f"  {'✓' if ok else '✗'} {name}")
    sys.exit(0 if npass == len(all_results) else 1)


if __name__ == "__main__":
    main()
