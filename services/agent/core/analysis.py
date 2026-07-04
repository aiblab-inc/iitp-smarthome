"""analysis — AnalysisGraph(자동화 룰 제안). core.py 순수 분해(로직 불변). 무 core 의존."""
import os
import sys
import json

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../../packages/shared-py")))
from omnihub_shared.logger import get_logger
from langchain_openai import ChatOpenAI
from langchain_core.messages import HumanMessage, SystemMessage

log = get_logger("agent")  # 규약: service="agent" 단일 (CLAUDE.md 로깅 규격)


class AnalysisGraph:
    """사용자 대화 이력에서 반복 패턴을 분석하여 자동화 제안을 생성하는 배치 분석 그래프"""

    def __init__(self):
        base_url = os.getenv("LLM_BASE_URL", "http://127.0.0.1:11434/v1")
        model = os.getenv("LLM_MODEL", "gemma4:26b-mlx")
        self._llm = ChatOpenAI(
            base_url=base_url,
            api_key="none",
            model=model,
            temperature=0.0
        )

    async def analyze(
        self,
        user_id: str,
        message_history: list,
        existing_rules: list,
        pending_suggestions: list,
        execution_summary: list = None,
        extension_log_summary: list = None,
    ) -> list:
        """대화 이력 분석 → 자동화 제안 목록 반환. 패턴 없으면 []."""
        if not message_history:
            return []

        history_text = self._format_history(message_history)
        rules_text = (
            json.dumps(existing_rules, ensure_ascii=False, indent=2)
            if existing_rules else "없음"
        )
        pending_text = (
            json.dumps([p["suggestion_text"] for p in pending_suggestions], ensure_ascii=False)
            if pending_suggestions else "없음"
        )
        exec_text = (
            json.dumps(execution_summary, ensure_ascii=False, indent=2)
            if execution_summary else "없음"
        )
        ext_log_text = (
            json.dumps(extension_log_summary, ensure_ascii=False, indent=2)
            if extension_log_summary else "없음"
        )

        # P7(plan-agent-prompt-tuning) — 제안 3건 캡·확신순, trigger 등록가능(구체) 형식,
        # 코드펜스 금지 명시. 캡은 _parse_json 에서도 방어적으로 재강제(모델 미준수 대비).
        system_prompt = """당신은 스마트홈 자동화 분석 에이전트입니다.
사용자 대화 이력, 자동화 실행 빈도, 확장 서비스 이벤트 빈도를 종합하여 반복 패턴을 찾아 자동화 룰을 제안하세요.

규칙:
1. 대화 이력에서 2회 이상 반복된 패턴만 제안하세요.
2. 기존 룰·미승인 제안과 의미가 같으면 제외하세요.
3. 실행 빈도가 높은 기존 룰과 유사한 제안은 하지 마세요.
4. 확장 서비스 이벤트(날씨·주차 등) 패턴과 대화 이력을 연결해 제안할 수 있습니다.
5. 최대 3건만, 확신이 높은 순서로 제안하세요.
6. trigger 는 등록 가능한 형태로 구체적으로 쓰세요 — 시간형은 시각·주기를 명시(예: "매일 23:00"), 이벤트형은 기기·조건을 명시(예: "거실 재실센서 감지 시").
7. 결과는 JSON 배열만 반환하세요. 코드펜스·설명 텍스트를 붙이지 마세요. 패턴이 없으면 [] 만 반환하세요.

출력 형식:
[
  {"trigger": "매일 23:00", "action": "거실 조명 OFF", "suggestion_text": "매일 밤 11시에 거실 조명을 자동으로 꺼 드릴까요?"}
]"""

        user_content = (
            f"기존 자동화 룰:\n{rules_text}\n\n"
            f"기존 미승인 제안:\n{pending_text}\n\n"
            f"최근 30일 자동화 실행 빈도:\n{exec_text}\n\n"
            f"최근 30일 확장 서비스 이벤트 빈도:\n{ext_log_text}\n\n"
            f"최근 대화 이력:\n{history_text}"
        )

        try:
            response = await self._llm.ainvoke([
                SystemMessage(content=system_prompt),
                HumanMessage(content=user_content),
            ])
            return self._parse_json(response.content, user_id)
        except Exception as e:
            log.error("AnalysisGraph LLM call failed", user_id=user_id, err=str(e))
            return []

    def _format_history(self, message_history: list) -> str:
        # P7 — 패턴 신호는 사용자 발화에 있다: 사용자 발화는 전문, 에이전트 응답(장문 안내·
        # 목록 나열)은 앞 120자만 주입해 토큰을 아낀다(응답은 발화 맥락 확인용).
        lines = []
        for msg in message_history[-100:]:
            role = msg.get("role", "")
            content = msg.get("content", "")
            if role == "human":
                lines.append(f"사용자: {content}")
            elif role == "ai" and content:
                text = content if len(content) <= 120 else content[:120] + "…"
                lines.append(f"에이전트: {text}")
        return "\n".join(lines) if lines else "대화 없음"

    def _parse_json(self, text: str, user_id: str) -> list:
        text = text.strip()
        for marker in ("```json", "```"):
            if marker in text:
                start = text.index(marker) + len(marker)
                rest = text[start:]
                end = rest.index("```") if "```" in rest else len(rest)
                text = rest[:end].strip()
                break
        try:
            result = json.loads(text)
        except json.JSONDecodeError as e:
            log.warning("AnalysisGraph JSON parse failed", user_id=user_id, err=str(e))
            return []
        if not isinstance(result, list):
            return []
        # P7 방어 — 프롬프트 캡(3건)·형식을 코드에서 재강제: suggestion_text 없는 항목은
        # 다운스트림(pending_suggestions 저장·프롬프트 노출)에서 무의미하므로 배제.
        return [s for s in result if isinstance(s, dict) and s.get("suggestion_text")][:3]
