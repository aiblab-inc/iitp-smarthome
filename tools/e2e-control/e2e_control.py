#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""agent Chat(LLM) 경유 Matter 제어 E2E 드라이버 (컨테이너 내부).

경로: 발화 → AgentService.Chat(gRPC) → (Fast-Path 미스 → LLM) → control_device
      → MatterService(InvokeCommand/WriteAttribute) → matter-sim.
검증: matter GetNodeState 능동-read(전 스칼라 attribute)로 Redis 캐시를 강제 갱신한 뒤
      state:device:attr:{node}:{ep} 의 cl:{cl}:{attr} 필드를 assert.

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
    """agent Chat 스트림 소진 → (응답텍스트, [device_refs], error|None)."""
    user = types_pb2.User(id="e2e", name="e2e", scopes=["omnihub:resident", "omnihub:critical"])
    req = agent_pb2.ChatRequest(message=text, user=user, session_id=f"e2e-{uuid.uuid4().hex[:8]}")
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
    return "".join(tokens), refs, err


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
    for sc in SCENARIOS:
        node_id, ep = devs[sc["label"]]
        base = read_attr(r, matter_stub, node_id, ep, sc["cl"], sc["attr"])
        print(f"\n▶ {sc['name']}: \"{sc['say']}\"")
        print(f"    [{sc['label']} {node_id}:{ep} cl:{sc['cl']}:{sc['attr']}]  baseline={base}")
        reply, refs, err = send_chat(agent_stub, sc["say"])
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

    npass = sum(1 for _, ok in results if ok)
    print(f"\n{'=' * 52}\n결과: {npass}/{len(results)} PASS")
    for name, ok in results:
        print(f"  {'✓' if ok else '✗'} {name}")
    sys.exit(0 if npass == len(results) else 1)


if __name__ == "__main__":
    main()
