"""P1 smoke — B1 기준선: LM Studio(OpenAI 호환) qwen/qwen3.5-9b, reasoning_effort=none, 단일 선택 프롬프트.

실행: python3 tools/decision-poc/smoke/smoke_qwen.py [base_url]   (기본 http://127.0.0.1:1235/v1)
"""
import json
import sys
import time
import urllib.request

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:1235/v1"
MODEL = "qwen/qwen3.5-9b"
UTT = ["거실 불 켜줘", "퇴근할 때 거실등 켜줘", "지금 거실 온도 몇 도야?", "오늘 날씨 어때?"]
SYSTEM = (
    "Classify the user's smart-home utterance into exactly one label.\n"
    "immediate_control: the user wants a device operated right now.\n"
    "create_automation: the user wants an action to happen later, repeatedly, or when a condition occurs.\n"
    "query: the user asks about the current or past state of devices or sensors.\n"
    "other: anything else (chit-chat, external information, general questions).\n"
    "Answer with only the label."
)

for u in UTT * 2:
    body = json.dumps({"model": MODEL, "temperature": 0, "max_tokens": 16, "reasoning_effort": "none",
                       "messages": [{"role": "system", "content": SYSTEM}, {"role": "user", "content": u}]}).encode()
    req = urllib.request.Request(f"{BASE}/chat/completions", data=body, headers={"Content-Type": "application/json"})
    t = time.perf_counter()
    with urllib.request.urlopen(req, timeout=300) as r:
        out = json.load(r)
    ms = (time.perf_counter() - t) * 1000
    print(f"[{ms:8.1f} ms] {u} -> {out['choices'][0]['message']['content'].strip()!r}")
