"""D29 대화 이력 조회 헬퍼 통합 회귀 테스트.

실제 AsyncSqliteSaver checkpointer + 임시 SQLite db 로 list_chat_sessions_for_user /
get_chat_history_for_session 를 검증한다:
  - 세션 목록: user_id LIKE 필터·thread_registry LEFT JOIN·최근순·preview(마지막 메시지)
  - 이력: role∈user|assistant 매핑, HumanMessage→user / AIMessage→assistant
  - 본인 격리: 타인 소유 session_id 는 빈 이력(thread_id LIKE 게이트)
  - LEFT JOIN: thread_registry 행이 없는 세션도 목록에서 누락되지 않음(last_active_at="")

실행: .venv/bin/python3 services/agent/test_chat_history.py
"""
import asyncio
import os
import tempfile
from typing import Annotated, TypedDict

import aiosqlite
from langchain_core.messages import HumanMessage, AIMessage
from langgraph.checkpoint.sqlite.aio import AsyncSqliteSaver
from langgraph.graph import StateGraph, END
from langgraph.graph.message import add_messages

import main


class _S(TypedDict):
    messages: Annotated[list, add_messages]


def _reply_node(_state):
    return {"messages": [AIMessage(content="응답입니다")]}


def _build_graph(saver):
    b = StateGraph(_S)
    b.add_node("reply", _reply_node)
    b.set_entry_point("reply")
    b.add_edge("reply", END)
    return b.compile(checkpointer=saver)


async def _seed(db_path):
    """세 세션 시드: u1:s1, u1:s2 (본인) + u2:s9 (타인). thread_registry 는 s1·s2 만."""
    conn = await aiosqlite.connect(db_path)
    saver = AsyncSqliteSaver(conn)
    await saver.setup()
    graph = _build_graph(saver)

    async def turn(thread_id, text):
        await graph.ainvoke(
            {"messages": [HumanMessage(content=text)]},
            {"configurable": {"thread_id": thread_id}},
        )

    await turn("u1:s1", "안녕하세요")
    await turn("u1:s2", "거실 불 켜줘")
    await turn("u2:s9", "타인 대화")  # 본인 격리 대상

    # thread_registry: s2 가 s1 보다 최근. s9(타인) 도 등록하되 u1 필터로 걸러져야 함.
    await conn.executescript(
        """
        CREATE TABLE IF NOT EXISTS thread_registry (
            thread_id TEXT PRIMARY KEY,
            last_active_at TEXT NOT NULL
        );
        INSERT OR REPLACE INTO thread_registry VALUES ('u1:s1', '2026-07-01T09:00:00+00:00');
        INSERT OR REPLACE INTO thread_registry VALUES ('u1:s2', '2026-07-01T10:00:00+00:00');
        INSERT OR REPLACE INTO thread_registry VALUES ('u2:s9', '2026-07-01T11:00:00+00:00');
        """
    )
    await conn.commit()
    return conn, saver


async def run():
    tmpdir = tempfile.mkdtemp(prefix="d29-test-")
    db_path = os.path.join(tmpdir, "agent.db")
    main.SQLITE_DB_PATH = db_path  # list 헬퍼는 모듈 전역 경로를 읽음

    conn, saver = await _seed(db_path)
    try:
        # ── 세션 목록 ─────────────────────────────────────────────
        sessions = await main.list_chat_sessions_for_user(saver, "u1", 50)
        assert len(sessions) == 2, f"본인 세션 2개 기대, got {len(sessions)}: {sessions}"
        # 최근순: s2(10:00) 먼저, s1(09:00) 나중
        assert [s["session_id"] for s in sessions] == ["s2", "s1"], sessions
        assert sessions[0]["last_active_at"] == "2026-07-01T10:00:00+00:00", sessions[0]
        # preview = 마지막 메시지(AIMessage "응답입니다")
        assert sessions[0]["preview"] == "응답입니다", sessions[0]
        # 타인 세션(u2:s9) 미포함
        assert all(s["session_id"] != "s9" for s in sessions), sessions
        print("✓ list_chat_sessions_for_user: 본인 2세션·최근순·preview·타인격리")

        # ── 이력 조회 + role 매핑 ─────────────────────────────────
        hist = await main.get_chat_history_for_session(saver, "u1", "s1")
        assert [m["role"] for m in hist] == ["user", "assistant"], hist
        assert hist[0]["content"] == "안녕하세요", hist
        assert hist[1]["content"] == "응답입니다", hist
        assert all(m["ts"] == "" for m in hist), hist  # per-message ts 미저장
        print("✓ get_chat_history_for_session: role user/assistant 매핑·본문")

        # ── 본인 격리: u1 이 타인(u2) s9 요청 → 빈 이력 ───────────
        leaked = await main.get_chat_history_for_session(saver, "u1", "s9")
        assert leaked == [], f"본인 격리 위반 — 타인 세션 노출: {leaked}"
        print("✓ 본인 격리: 타인 session_id → 빈 이력")

        # ── LEFT JOIN: thread_registry 행 없는 세션도 목록 포함 ────
        await conn.execute("DELETE FROM thread_registry WHERE thread_id='u1:s1';")
        await conn.commit()
        s2 = await main.list_chat_sessions_for_user(saver, "u1", 50)
        ids = [s["session_id"] for s in s2]
        assert "s1" in ids, f"LEFT JOIN 누락 — 레지스트리 없는 세션 탈락: {s2}"
        s1row = next(s for s in s2 if s["session_id"] == "s1")
        assert s1row["last_active_at"] == "", s1row  # 레지스트리 없음 → 빈 문자열
        print("✓ LEFT JOIN: thread_registry 없는 세션도 목록 유지(last_active_at='')")

        print("\nALL D29 CHAT-HISTORY TESTS PASSED")
    finally:
        await conn.close()


if __name__ == "__main__":
    asyncio.run(run())
