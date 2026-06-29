// 좌측 chat 스파인(§11-6) — 자연어 제어. WS chat 스트리밍(토큰 누적). 인라인 액션 카드는 후속.
import { useEffect, useRef, useState } from 'react';
import type { ChatEntry, WSChatMsg } from '@omnihub/ui';
import { useWS } from '../WSContext';

const SESSION_ID = `web-${crypto.randomUUID()}`;

export function ChatPane() {
  const ws = useWS();
  const [entries, setEntries] = useState<ChatEntry[]>([]);
  const [input, setInput] = useState('');
  const [busy, setBusy] = useState(false);
  const pendingId = useRef<string | null>(null);
  const streamRef = useRef<HTMLDivElement>(null);
  // 사용자가 하단 근처에 머무를 때만 자동 스크롤(위로 읽는 중이면 끌어내리지 않음).
  const stick = useRef(true);
  const onStreamScroll = () => {
    const el = streamRef.current;
    if (el) stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
  };

  useEffect(() => {
    return ws.onChat((msg: WSChatMsg) => {
      const id = pendingId.current;
      if (!id) return;
      if (msg.error) {
        setEntries((p) => p.map((e) => (e.id === id ? { ...e, content: msg.error!, pending: false } : e)));
        setBusy(false);
        pendingId.current = null;
        return;
      }
      if (msg.token) {
        setEntries((p) => p.map((e) => (e.id === id ? { ...e, content: e.content + msg.token } : e)));
      }
      if (msg.done) {
        setEntries((p) => p.map((e) => (e.id === id ? { ...e, pending: false } : e)));
        setBusy(false);
        pendingId.current = null;
      }
    });
  }, [ws]);

  useEffect(() => {
    if (stick.current) streamRef.current?.scrollTo(0, streamRef.current.scrollHeight);
  }, [entries]);

  const send = (e: React.FormEvent) => {
    e.preventDefault();
    const msg = input.trim();
    if (!msg || busy) return;
    const uid = `u-${Date.now()}`;
    const aid = `a-${Date.now()}`;
    setEntries((p) => [...p, { id: uid, role: 'user', content: msg }, { id: aid, role: 'assistant', content: '', pending: true }]);
    pendingId.current = aid;
    stick.current = true; // 내가 보낸 메시지는 항상 보이도록 하단 고정 복귀
    setBusy(true);
    setInput('');
    ws.sendChat(msg, SESSION_ID);
  };

  return (
    <div className="chat-pane">
      <div className="pane-head"><span className="pane-title">대화</span></div>
      <div className="chat-stream" ref={streamRef} onScroll={onStreamScroll}>
        {entries.length === 0 && <div className="chat-hint">무엇이든 물어보거나 명령해 보세요. 예) "거실 불 켜줘"</div>}
        {entries.map((e) => (
          <div key={e.id} className={`chat-bubble ${e.role}`}>
            {e.content || (e.pending ? <span className="chat-typing">…</span> : '')}
          </div>
        ))}
      </div>
      <form className="chat-input" onSubmit={send}>
        <input
          value={input}
          onChange={(ev) => setInput(ev.target.value)}
          placeholder={ws.connected ? '메시지 입력…' : '연결 중…'}
          disabled={!ws.connected}
        />
        <button type="submit" disabled={!ws.connected || busy || !input.trim()}>보내기</button>
      </form>
    </div>
  );
}
