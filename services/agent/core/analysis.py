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

        system_prompt = """당신은 스마트홈 자동화 분석 에이전트입니다.
사용자 대화 이력, 자동화 실행 빈도, 확장 서비스 이벤트 빈도를 종합하여 반복 패턴을 찾아 자동화 룰을 제안하세요.

규칙:
1. 대화 이력에서 2회 이상 반복된 패턴만 제안하세요.
2. 기존 룰이나 미승인 제안과 의미적으로 같은 것은 제외하세요.
3. 자동화 실행 빈도가 높은 룰은 이미 잘 설정된 것이므로 유사 제안을 하지 마세요.
4. 확장 서비스 이벤트(날씨, 주차 등) 패턴과 대화 이력을 연결하여 제안할 수 있습니다.
5. 결과는 JSON 배열만 반환하세요. 다른 텍스트는 포함하지 마세요.
6. 패턴이 없으면 빈 배열 [] 을 반환하세요.

출력 형식:
[
  {
    "trigger": "트리거 조건 (예: 매일 밤 11시, 거실 재실 감지 시)",
    "action": "실행 액션 (예: 거실 조명 OFF)",
    "suggestion_text": "사용자에게 보여줄 친화적 설명"
  }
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
        lines = []
        for msg in message_history[-100:]:
            role = msg.get("role", "")
            content = msg.get("content", "")
            if role == "human":
                lines.append(f"사용자: {content}")
            elif role == "ai" and content:
                lines.append(f"에이전트: {content}")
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
            return result if isinstance(result, list) else []
        except json.JSONDecodeError as e:
            log.warning("AnalysisGraph JSON parse failed", user_id=user_id, err=str(e))
            return []
