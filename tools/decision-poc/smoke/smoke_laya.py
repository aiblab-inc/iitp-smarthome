"""P1 smoke — Laya: 한국어 입력 수용·응답 형식·지연 확인 (설계 §8 P1).

실행: tools/decision-poc/.venv/bin/python tools/decision-poc/smoke/smoke_laya.py [checkpoint]
checkpoint = multilingual(기본) | english | typed-decisions
"""
import json
import sys
import time

import laya

CHECKPOINT = sys.argv[1] if len(sys.argv) > 1 else "multilingual"

UTTERANCES = [
    "거실 불 켜줘",
    "퇴근할 때 거실등 켜줘",
    "지금 거실 온도 몇 도야?",
    "오늘 날씨 어때?",
]

QUESTIONS = {
    "intent": {
        "type": "choice",
        "instructions": "Classify the user's smart-home utterance.",
        "criteria": {
            "immediate_control": "The user wants a device operated right now.",
            "create_automation": "The user wants an action to happen later, repeatedly, or when a condition occurs.",
            "query": "The user asks about the current or past state of devices or sensors.",
            "other": "Anything else: chit-chat, external information, general questions.",
        },
    },
    "multi": {
        "type": "noul",
        "instructions": "The utterance asks for two or more distinct device actions.",
    },
}


def main():
    router = laya.Router(default=CHECKPOINT)
    for utt in UTTERANCES:
        state = {"utterance": utt}
        t0 = time.perf_counter()
        out = router.predict(state, QUESTIONS, model=CHECKPOINT)
        dt = (time.perf_counter() - t0) * 1000
        print(f"[{dt:7.1f} ms] {utt}")
        print(json.dumps(out, ensure_ascii=False, default=str)[:600])


if __name__ == "__main__":
    main()
