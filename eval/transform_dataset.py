# -*- coding: utf-8 -*-
"""dataset.jsonl (구 단순 스키마) → dataset_agent.jsonl (실제 agent control_device 스키마).

변환 규칙:
- action: turn_on→on, turn_off→off, set_level→moveToLevel, set_temperature→on(⚠️ setpoint 드롭)
- 같은 (action, value) 의 control_device 호출들을 **1콜 targets[] 로 collapse** (실제 프롬프트 강제).
- no_call/clarify 케이스는 그대로.
정본: services/agent/control_cl.py · core.py:1675(다중기기 단일콜)
"""
import json

ACTION_MAP = {"turn_on": "on", "turn_off": "off", "set_level": "moveToLevel"}

src = [json.loads(l) for l in open("eval/dataset.jsonl", encoding="utf-8") if l.strip()]
out = []
notes = []

for c in src:
    exp = c["expected"]
    calls = exp.get("tool_calls", [])
    if not calls:
        out.append(c)
        continue

    # control_device 호출만 처리 (데이터셋은 control_device 만 사용)
    groups = {}  # (action, value) -> [targets]
    order = []
    setpoint_dropped = False
    for tc in calls:
        if tc["name"] != "control_device":
            order.append(("__raw__", tc)); continue
        a = tc["args"]
        old_action = a.get("action")
        value = a.get("value")
        if old_action == "set_temperature":
            new_action = "on"; value = None; setpoint_dropped = True
        else:
            new_action = ACTION_MAP.get(old_action, old_action)
        key = (new_action, value)
        if key not in groups:
            groups[key] = []; order.append(("group", key))
        tgt = {"node_id": a["node_id"], "ep": a.get("ep", 1)}
        if tgt not in groups[key]:  # targets 내 중복 제거
            groups[key].append(tgt)

    new_calls = []
    for kind, ref in order:
        if kind == "__raw__":
            new_calls.append(ref); continue
        action, value = ref
        args = {"targets": groups[ref], "action": action}
        if value is not None:
            args["value"] = value
        new_calls.append({"name": "control_device", "args": args})

    nc = dict(c)
    ne = dict(exp); ne["tool_calls"] = new_calls
    if setpoint_dropped:
        ne["_setpoint_dropped"] = True
        notes.append(f"  [온도-setpoint 드롭] {c['id']}: \"{c['messages'][-1]['content']}\" → action='on' (온도값 미표현)")
    if len(calls) > 1 and len(new_calls) == 1:
        notes.append(f"  [다중→1콜 collapse] {c['id']}: {len(calls)}콜 → targets[{len(new_calls[0]['args']['targets'])}] 1콜")
    nc["expected"] = ne
    out.append(nc)

with open("eval/dataset_agent.jsonl", "w", encoding="utf-8") as f:
    for c in out:
        f.write(json.dumps(c, ensure_ascii=False) + "\n")

print(f"변환 완료: {len(out)}케이스 → eval/dataset_agent.jsonl")
print("\n[주요 변환 노트]")
print("\n".join(notes) if notes else "  (없음)")
# 샘플 출력
print("\n[변환 샘플 — control_device 케이스]")
shown = 0
for c in out:
    tcs = c["expected"].get("tool_calls", [])
    if tcs and tcs[0]["name"] == "control_device" and shown < 6:
        print(f"  {c['id']}: {json.dumps(tcs, ensure_ascii=False)}")
        shown += 1
