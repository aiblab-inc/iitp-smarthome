// frontend/wallpad/src/components/ChatDrawer.tsx
// chat 호출 드로어(§2-1 상태머신) — CLOSED→AUTH(이름+PIN)→ACTIVE. 무활동 3분·닫기·만료 시 클리어+종료.
import { useCallback, useEffect, useRef, useState } from 'react';
import { ChatLog, ChatComposer, type ChatEntry, type WSChatMsg, type WSRouter } from '@omnihub/ui';
import { fetchMembers, openChatSession, PinError, type Member } from '../chatSession';

const IDLE_MS = 3 * 60 * 1000; // 무활동 3분(§2-1 A)

type Phase = 'auth' | 'connecting' | 'active';

export function ChatDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [phase, setPhase] = useState<Phase>('auth');
  const [members, setMembers] = useState<Member[]>([]);
  const [selected, setSelected] = useState<Member | null>(null);
  const [pin, setPin] = useState('');
  const [authError, setAuthError] = useState<string | null>(null);
  const [entries, setEntries] = useState<ChatEntry[]>([]);
  const [busy, setBusy] = useState(false);
  const [stickSignal, setStickSignal] = useState(0);
  const routerRef = useRef<WSRouter | null>(null);
  const sessionIdRef = useRef<string>('');
  const pendingId = useRef<string | null>(null);
  const idleTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  // --- 종료/클리어 ---
  const teardown = useCallback(() => {
    if (idleTimer.current) { clearTimeout(idleTimer.current); idleTimer.current = null; }
    routerRef.current?.close(); // 재연결 루프 차단(§critical cross-task obligation)
    routerRef.current = null;
    setPhase('auth'); setSelected(null); setPin(''); setAuthError(null);
    setEntries([]); setBusy(false); pendingId.current = null;
  }, []);

  const close = useCallback(() => { teardown(); onClose(); }, [teardown, onClose]);

  const bumpIdle = useCallback(() => {
    if (idleTimer.current) clearTimeout(idleTimer.current);
    idleTimer.current = setTimeout(() => close(), IDLE_MS); // 무활동 3분 → 자동 닫힘
  }, [close]);

  // unmount 시 idle 타이머·WS 누수 방지(teardown은 stable useCallback)
  useEffect(() => () => teardown(), [teardown]);

  // 열릴 때 이름 로스터 로드. 닫힐 때 teardown.
  useEffect(() => {
    if (!open) { teardown(); return; }
    fetchMembers().then(setMembers).catch(() => setAuthError('구성원 목록을 불러오지 못했습니다'));
  }, [open, teardown]);

  // --- 인증 ---
  const submitPin = async () => {
    if (!selected || pin.length < 4) return;
    setPhase('connecting'); setAuthError(null);
    try {
      const { router, sessionId } = await openChatSession({
        userId: selected.id, pin,
        onChat: (m: WSChatMsg) => {
          const id = pendingId.current;
          if (!id) return;
          if (m.error) {
            setEntries((p) => p.map((e) => e.id === id ? { ...e, content: m.error!, pending: false } : e));
            setBusy(false); pendingId.current = null;
            return;
          }
          if (m.token) setEntries((p) => p.map((e) => e.id === id ? { ...e, content: e.content + m.token } : e));
          if (m.done) {
            setEntries((p) => p.map((e) => e.id === id ? { ...e, pending: false } : e));
            setBusy(false); pendingId.current = null;
          }
        },
        onClosed: () => {
          // 만료/끊김=종료(§2-1 C). teardown이 router.close()를 이미 호출했더라도 idempotent.
          // teardown 먼저 → 마지막 setAuthError 가 이기도록(React 배치 마지막 쓰기 우선)
          teardown();
          setAuthError('세션 만료 — 다시 인증해 주세요');
        },
      });
      routerRef.current = router;
      sessionIdRef.current = sessionId;
      setPhase('active'); setPin('');
      bumpIdle();
    } catch (e) {
      if (e instanceof PinError) {
        setAuthError(e.code === 'pin_locked' ? '잠금 상태 — 잠시 후 다시 시도' : 'PIN이 일치하지 않습니다');
      } else {
        setAuthError('인증에 실패했습니다');
      }
      setPhase('auth'); setPin(''); // 재시도 허용(lockout 보호 — 자동 재시도 금지)
    }
  };

  const send = (text: string) => {
    const uid = `u-${Date.now()}`, aid = `a-${Date.now()}`;
    setEntries((p) => [...p, { id: uid, role: 'user', content: text }, { id: aid, role: 'assistant', content: '', pending: true }]);
    pendingId.current = aid; setBusy(true);
    routerRef.current?.sendChat(text, sessionIdRef.current);
    setStickSignal((s) => s + 1); // 전송 시 강제 하단 스크롤
    bumpIdle();
  };

  if (!open) return null;
  return (
    <>
      <div className="wp-drawer-scrim" onClick={close} />
      <aside className="wp-drawer" onClick={bumpIdle}>
        <div className="wp-drawer-head">
          <span>{phase === 'active' && selected ? `${selected.name} 님` : '대화하기'}</span>
          <button className="wp-drawer-close" onClick={close}>✕</button>
        </div>

        {phase !== 'active' ? (
          <div className="wp-auth">
            <div className="wp-auth-label">이름을 선택하세요</div>
            <div className="wp-member-list">
              {members.map((m) => (
                <button
                  key={m.id}
                  className={`wp-member${selected?.id === m.id ? ' active' : ''}`}
                  onClick={() => { setSelected(m); setAuthError(null); }}
                >
                  {m.name}
                </button>
              ))}
            </div>
            {selected && (
              <>
                <div className="wp-auth-label">PIN 입력 (4~6자리)</div>
                <input
                  className="wp-pin"
                  type="password"
                  inputMode="numeric"
                  autoFocus
                  value={pin}
                  maxLength={6}
                  onChange={(e) => setPin(e.target.value.replace(/\D/g, ''))}
                  onKeyDown={(e) => { if (e.key === 'Enter') void submitPin(); }}
                  disabled={phase === 'connecting'}
                />
                <button
                  className="wp-pin-submit"
                  onClick={() => void submitPin()}
                  disabled={phase === 'connecting' || pin.length < 4}
                >
                  {phase === 'connecting' ? '확인 중…' : '확인'}
                </button>
              </>
            )}
            {authError && <div className="wp-auth-error">{authError}</div>}
          </div>
        ) : (
          <>
            <ChatLog entries={entries} emptyHint="무엇이든 물어보거나 명령해 보세요." stickSignal={stickSignal} />
            <ChatComposer disabled={busy} placeholder="메시지 입력…" onSend={send} />
          </>
        )}
      </aside>
    </>
  );
}
