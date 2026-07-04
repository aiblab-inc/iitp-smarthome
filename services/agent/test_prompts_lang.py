"""core/prompts LLM_PROMPT_LANG 스위치 회귀 가드 (P12).

검증: en 기본(2026-07-05 qwen3.5 채택과 세트)·ko 선택·미지값 en 폴백·__TZ__ 치환·
JSON 예시 단일 중괄호·automation 조건미충족 **한국어 센티널이 양 언어 공통**(이력 판별 계약 — 번역 금지).

실행(컨테이너 또는 venv): ../../.venv/bin/python3 test_prompts_lang.py
"""
import importlib
import os

from core import prompts as _prompts

SENTINEL = "조건 미충족으로 실행하지 않음"


def _reload(lang):
    if lang is None:
        os.environ.pop("LLM_PROMPT_LANG", None)
    else:
        os.environ["LLM_PROMPT_LANG"] = lang
    return importlib.reload(_prompts)


def main():
    # 1) 기본 = en (2026-07-05 qwen3.5:9b-mlx 채택과 세트 — plan §P12·사다리 L5)
    p = _reload(None)
    en = p.chat_static("Asia/Seoul")
    assert "## Rule 1" in en and "Always answer in Korean" in en

    # 2) ko 선택 가능
    p = _reload("ko")
    ko = p.chat_static("Asia/Seoul")
    assert "## 규칙 1" in ko and "Rule 1" not in ko

    # 3) 미지값 → en 폴백(기본과 동일)
    p = _reload("jp")
    assert "## Rule 1" in p.chat_static("Asia/Seoul")

    # 4) __TZ__ 치환 + JSON 예시 단일 중괄호 (양 언어)
    for lang, text in (("ko", ko), ("en", en)):
        assert "__TZ__" not in text and "TZID=Asia/Seoul" in text, lang
        assert '{"type":"cron","expression":"0 7 * * *"}' in text, lang
        assert "{{" not in text, lang  # f-string 이스케이프 잔재 금지

    # 5) automation 센티널 — 양 언어 공통 한국어(이력 판별 계약)
    for lang in ("ko", "en"):
        p = _reload(lang)
        auto = p.automation_static()
        assert SENTINEL in auto, f"{lang}: 센티널 누락"
        assert "5회" in auto or "5 tool-call" in auto

    # 6) analysis — 양 언어 모두 3건 캡·JSON-only 지시 유지
    for lang, cap_token in (("ko", "최대 3건"), ("en", "at most 3")):
        p = _reload(lang)
        a = p.analysis_system()
        assert cap_token.lower() in a.lower(), lang
        assert "suggestion_text" in a, lang

    _reload(None)  # 원복
    print("OK — prompts LLM_PROMPT_LANG 스위치 6종 통과")


if __name__ == "__main__":
    main()
