// 대화 세션 목록 드로어(§11-6 항목5 · D29). GET /api/chat/sessions 로 본인 세션을 최근순 렌더.
// 자동 세션 제목 = preview(마지막 메시지 요약, 사용자 지정 제목 미도입). 클릭 시 해당 세션으로 전환.
// 본인 격리는 백엔드(Gateway 가 토큰 user.id 주입)라 프론트는 user_id 미전송 — 받은 목록이 곧 본인 것.
import { useEffect, useState } from 'react';
import { apiGet } from '../api';

interface ChatSession { session_id: string; last_active_at: string; preview: string }

function fmtTime(iso: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '';
  return d.toLocaleString('ko-KR', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' });
}

export function SessionDrawer({ currentSessionId, onSelect, onClose, refreshSignal }: {
  currentSessionId: string;
  onSelect: (sessionId: string) => void;
  onClose: () => void;
  refreshSignal: number;
}) {
  const [sessions, setSessions] = useState<ChatSession[]>([]);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let alive = true;
    setLoading(true);
    apiGet<ChatSession[]>('/api/chat/sessions')
      .then((s) => { if (alive) setSessions(s ?? []); })
      .catch(() => { if (alive) setSessions([]); })
      .finally(() => { if (alive) setLoading(false); });
    return () => { alive = false; };
  }, [refreshSignal]);

  return (
    <>
      <div className="drawer-scrim" onClick={onClose} />
      <aside className="session-drawer" role="dialog" aria-label="대화 세션 목록">
        <div className="pane-head">
          <span className="pane-title">대화 이력</span>
          <button className="drawer-close" onClick={onClose} aria-label="닫기">✕</button>
        </div>
        <div className="session-list">
          {loading && <div className="chat-hint">불러오는 중…</div>}
          {!loading && sessions.length === 0 && <div className="chat-hint">저장된 대화가 없습니다.</div>}
          {sessions.map((s) => (
            <button
              key={s.session_id}
              className={`session-item${s.session_id === currentSessionId ? ' active' : ''}`}
              onClick={() => { onSelect(s.session_id); onClose(); }}
            >
              <span className="session-preview">{s.preview || '새 대화'}</span>
              <span className="session-time">{fmtTime(s.last_active_at)}</span>
            </button>
          ))}
        </div>
      </aside>
    </>
  );
}
