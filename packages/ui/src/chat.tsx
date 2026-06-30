// 공유 chat 프리미티브(§3·§11-11) — controlled. 메시지 상태/WS 는 소비 앱이 소유, 여기선 표시·입력만.
import type { ReactNode } from 'react';
import { useEffect, useRef, useState } from 'react';
import type { ChatEntry, InlineCard } from './types';

// 인라인 액션 카드 렌더는 소비 앱이 소유(§11-6 ④·§436 controlled — 스토어 배선은 앱). ChatLog 는
// 텍스트 버블 직후 renderCards 결과를 InlineActionSlot 자리에 그릴 뿐 카드 상태를 모른다.
export function ChatLog({ entries, emptyHint, stickSignal, renderCards }: {
  entries: ChatEntry[]; emptyHint?: string; stickSignal?: number;
  renderCards?: (cards: InlineCard[], entryId: string) => ReactNode;
}) {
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
        <div key={e.id}>
          {(e.content || e.pending || !e.cards?.length) && (
            <div className={`chat-bubble ${e.role}`}>
              {e.content || (e.pending ? <span className="chat-typing">…</span> : '')}
            </div>
          )}
          {e.cards?.length ? (
            <div className="chat-cards">{renderCards?.(e.cards, e.id)}</div>
          ) : null}
        </div>
      ))}
    </div>
  );
}

// 자동화 제안 인라인 카드(§2-1·§11-6 ④) — dumb/controlled. 수락·거절 의도만 방출, REST 는 앱이 소유.
// resolved=처리 완료(수락/거절 후 비활성·결과 표기). busy=요청 진행 중.
export function SuggestionCard({ text, onAccept, onReject, busy, resolved }: {
  text: string; onAccept: () => void; onReject: () => void; busy?: boolean; resolved?: 'accepted' | 'rejected';
}) {
  return (
    <div className={`sug-card${resolved ? ' resolved' : ''}`}>
      <div className="sug-card-icon">💡</div>
      <div className="sug-card-body">
        <p className="sug-card-text">{text}</p>
        {resolved ? (
          <span className="sug-card-result">{resolved === 'accepted' ? '✓ 자동화 규칙을 추가했습니다' : '거절됨'}</span>
        ) : (
          <div className="sug-card-actions">
            <button className="sug-accept" onClick={onAccept} disabled={busy}>수락</button>
            <button className="sug-reject" onClick={onReject} disabled={busy}>거절</button>
          </div>
        )}
      </div>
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
