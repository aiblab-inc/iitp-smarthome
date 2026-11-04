"""P1 smoke — Kev: 로컬 /v1/systemone 서버(kev.serve)에 HTTP 호출. 한국어 수용·응답 형식·지연.

서버 기동(승인 후): cd tools/decision-poc/third_party/kev && uv run --extra serve python -m kev.serve --run jaredpalmer/kev-4b@v1.0 --port 8009
실행: python3 tools/decision-poc/smoke/smoke_kev.py [base_url]
"""
import json
import sys
import time
import urllib.request

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:8009"
UTT = ["거실 불 켜줘", "퇴근할 때 거실등 켜줘", "지금 거실 온도 몇 도야?", "오늘 날씨 어때?"]
Q = {
    "intent": {"type": "choice", "instructions": "Classify the user's smart-home utterance.",
               "criteria": {"immediate_control": "The user wants a device operated right now.",
                            "create_automation": "The user wants an action to happen later, repeatedly, or when a condition occurs.",
                            "query": "The user asks about the current or past state of devices or sensors.",
                            "other": "Anything else: chit-chat, external information, general questions."}},
    "multi": {"type": "noul", "instructions": "The utterance asks for two or more distinct device actions."},
}

for u in UTT * 2:  # 2회전: 첫 회전은 워밍업
    body = json.dumps({"state": {"utterance": u}, "model": "kev", "questions": Q}).encode()
    req = urllib.request.Request(f"{BASE}/v1/systemone", data=body, headers={"Content-Type": "application/json"})
    t = time.perf_counter()
    with urllib.request.urlopen(req, timeout=120) as r:
        out = json.load(r)
    print(f"[{(time.perf_counter() - t) * 1000:8.1f} ms] {u}")
    print(json.dumps(out, ensure_ascii=False)[:500])
