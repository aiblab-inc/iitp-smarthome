"""P1 smoke — LiquidAI d1-3B: 한국어 수용·응답 형식·지연 (설계 §8 P1). MPS fp16."""
import json
import sys
import time

import torch
from transformers import AutoModel

REPO = sys.argv[1] if len(sys.argv) > 1 else "LiquidAI/d1-3B"
UTT = ["거실 불 켜줘", "퇴근할 때 거실등 켜줘", "지금 거실 온도 몇 도야?", "오늘 날씨 어때?"]
Q = {
    "intent": {"type": "choice", "instructions": "Classify the user's smart-home utterance.",
               "criteria": {"immediate_control": "The user wants a device operated right now.",
                            "create_automation": "The user wants an action to happen later, repeatedly, or when a condition occurs.",
                            "query": "The user asks about the current or past state of devices or sensors.",
                            "other": "Anything else: chit-chat, external information, general questions."}},
    "multi": {"type": "noul", "instructions": "The utterance asks for two or more distinct device actions."},
}

dev = "mps" if torch.backends.mps.is_available() else "cpu"
t0 = time.perf_counter()
model = AutoModel.from_pretrained(REPO, trust_remote_code=True, dtype=torch.float16).to(dev).eval()
print(f"load {time.perf_counter() - t0:.1f}s device={dev}")
for u in UTT * 2:  # 2회전: 첫 회전은 컴파일·워밍업
    t = time.perf_counter()
    out = model.system_one({"utterance": u}, Q)
    print(f"[{(time.perf_counter() - t) * 1000:8.1f} ms] {u}")
    print(json.dumps(out, ensure_ascii=False, default=str)[:500])
