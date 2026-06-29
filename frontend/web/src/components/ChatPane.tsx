// 좌측 chat 스파인(§11-6). 상태·WS 는 여기 소유, 표시/입력은 @omnihub/ui 공유 프리미티브(§2-B 추출).
import { useEffect, useRef, useState } from 'react';
import { ChatLog, ChatComposer, type ChatEntry, type WSChatMsg } from '@omnihub/ui';
import { useWS } from '../WSContext';

const SESSION_ID = `web-${crypto.randomUUID()}`;

export function ChatPane() {
  const ws = useWS();
  const [entries, setEntries] = useState<ChatEntry[]>([]);
  const [busy, setBusy] = useState(false);
  const [stickSignal, setStickSignal] = useState(0);
  const pendingId = useRef<string | null>(null);

  useEffect(() => {
    return ws.onChat((msg: WSChatMsg) => {
      const id = pendingId.current;
      if (!id) return;
      if (msg.error) {
        setEntries((p) => p.map((e) => (e.id === id ? { ...e, content: msg.error!, pending: false } : e)));
        setBusy(false); pendingId.current = null; return;
      }
      if (msg.token) setEntries((p) => p.map((e) => (e.id === id ? { ...e, content: e.content + msg.token } : e)));
      if (msg.done) { setEntries((p) => p.map((e) => (e.id === id ? { ...e, pending: false } : e))); setBusy(false); pendingId.current = null; }
    });
  }, [ws]);

  const send = (text: string) => {
    const uid = `u-${Date.now()}`;
    const aid = `a-${Date.now()}`;
    setEntries((p) => [...p, { id: uid, role: 'user', content: text }, { id: aid, role: 'assistant', content: '', pending: true }]);
    setStickSignal((n) => n + 1);
    pendingId.current = aid;
    setBusy(true);
    ws.sendChat(text, SESSION_ID);
  };

  return (
    <div className="chat-pane">
      <div className="pane-head"><span className="pane-title">대화</span></div>
      <ChatLog entries={entries} emptyHint='무엇이든 물어보거나 명령해 보세요. 예) "거실 불 켜줘"' stickSignal={stickSignal} />
      <ChatComposer disabled={!ws.connected || busy} placeholder={ws.connected ? '메시지 입력…' : '연결 중…'} onSend={send} />
    </div>
  );
}
