// 공유 chat 프리미티브(§3·§11-11) — controlled. 메시지 상태/WS 는 소비 앱이 소유, 여기선 표시·입력만.
import { useEffect, useRef, useState } from 'react';
import type { ChatEntry } from './types';

export function ChatLog({ entries, emptyHint, stickSignal }: { entries: ChatEntry[]; emptyHint?: string; stickSignal?: number }) {
  const ref = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const onScroll = () => {
    const el = ref.current;
    if (el) stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
  };
  useEffect(() => {
    if (stick.current) ref.current?.scrollTo(0, ref.current.scrollHeight);
  }, [entries]);
  // stickSignal 변경 시 강제 하단 스크롤 (전송 on-send 복원)
  useEffect(() => {
    if (stickSignal === undefined) return;
    stick.current = true;
    ref.current?.scrollTo(0, ref.current.scrollHeight);
  }, [stickSignal]);
  return (
    <div className="chat-stream" ref={ref} onScroll={onScroll}>
      {entries.length === 0 && emptyHint && <div className="chat-hint">{emptyHint}</div>}
      {entries.map((e) => (
        <div key={e.id} className={`chat-bubble ${e.role}`}>
          {e.content || (e.pending ? <span className="chat-typing">…</span> : '')}
        </div>
      ))}
    </div>
  );
}

export function ChatComposer({
  disabled, placeholder, onSend,
}: {
  disabled?: boolean; placeholder?: string; onSend: (text: string) => void;
}) {
  const [input, setInput] = useState('');
  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    const msg = input.trim();
    if (!msg || disabled) return;
    onSend(msg);
    setInput('');
  };
  return (
    <form className="chat-input" onSubmit={submit}>
      <input value={input} onChange={(ev) => setInput(ev.target.value)} placeholder={placeholder} disabled={disabled} />
      <button type="submit" disabled={disabled || !input.trim()}>보내기</button>
    </form>
  );
}
