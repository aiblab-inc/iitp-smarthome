import { useEffect, useRef, useState, type MutableRefObject } from 'react';
import type { ChatEntry, WSChatMsg } from '@omnihub/ui';

interface Props {
  sendWS: (payload: object) => void;
  chatHandlerRef: MutableRefObject<((msg: WSChatMsg) => void) | null>;
}

export function ChatConsole({ sendWS, chatHandlerRef }: Props) {
  const [entries, setEntries] = useState<ChatEntry[]>([]);
  const [input, setInput]     = useState('');
  const [busy, setBusy]       = useState(false);
  const bottomRef             = useRef<HTMLDivElement>(null);
  const pendingIdRef          = useRef<string | null>(null);

  useEffect(() => {
    chatHandlerRef.current = (msg: WSChatMsg) => {
      const id = pendingIdRef.current;
      if (!id) return;

      if (msg.error) {
        setEntries(prev => prev.map(e =>
          e.id === id ? { ...e, content: msg.error!, pending: false } : e
        ));
        setBusy(false);
        pendingIdRef.current = null;
        return;
      }
      if (msg.token) {
        setEntries(prev => prev.map(e =>
          e.id === id ? { ...e, content: e.content + msg.token } : e
        ));
      }
      if (msg.done) {
        setEntries(prev => prev.map(e =>
          e.id === id ? { ...e, pending: false } : e
        ));
        setBusy(false);
        pendingIdRef.current = null;
      }
    };
  }, [chatHandlerRef]);

  useEffect(() => {
    bottomRef.current?.scrollIntoView({ behavior: 'smooth' });
  }, [entries]);

  function send() {
    const msg = input.trim();
    if (!msg || busy) return;

    const userEntry: ChatEntry = { id: `u-${Date.now()}`, role: 'user', content: msg };
    const assistId = `a-${Date.now()}`;
    const assistEntry: ChatEntry = { id: assistId, role: 'assistant', content: '', pending: true };

    setEntries(prev => [...prev, userEntry, assistEntry]);
    pendingIdRef.current = assistId;
    setBusy(true);
    setInput('');

    sendWS({ type: 'chat', message: msg, session_id: 'sess-app' });
  }

  return (
    <section className="col col-chat">
      <div className="col-header">Agent Chat</div>
      <div className="chat-history">
        {entries.map(e => (
          <div key={e.id} className={`chat-bubble ${e.role}${e.pending ? ' pending' : ''}`}>
            {e.content || (e.pending ? '▌' : '')}
          </div>
        ))}
        <div ref={bottomRef} />
      </div>
      <div className="chat-input-row">
        <textarea
          className="chat-input"
          value={input}
          onChange={ev => setInput(ev.target.value)}
          onKeyDown={ev => { if (ev.key === 'Enter' && ev.ctrlKey) send(); }}
          placeholder="메시지 입력 (Ctrl+Enter)"
          rows={2}
          disabled={busy}
        />
        <button className="send-btn" onClick={send} disabled={busy || !input.trim()}>
          전송
        </button>
      </div>
    </section>
  );
}
