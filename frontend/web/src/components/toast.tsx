// 셸 전역 토스트 레인(§11-7·§11-8). 단일 ToastProvider 가 셸(WSProvider 안)에 마운트되어 라우트 전환에도
// 알림이 보존된다. 출처 = (a) WS 알림 이벤트(commissioning_result — Shell 의 WS 브리지가 push) +
// (b) 명령형 API(각 화면이 작업 실패·확인을 push). err=sticky(수동 닫기)·info/success=자동 소멸.
// 종(🔔)에 전부 누적(이력 cap 50, 열면 read). ToastProvider 는 WS 비의존(순수) — 브리지는 Shell 소유.
import { createContext, useCallback, useContext, useRef, useState, type ReactNode } from 'react';

export type ToastKind = 'err' | 'info' | 'success';
export interface ToastItem { id: number; kind: ToastKind; text: string; ts: number; sticky: boolean; read: boolean }

interface ToastCtx {
  active: ToastItem[];
  history: ToastItem[];
  unread: number;
  // persist=true 면 종 이력·unread 에 적재("놓친 이벤트"). err 은 항상 적재. 그 외(info/success
  // 자기 작업 확인)는 기본 viewport 한정(이력 미적재) — 종은 err + WS 알림(commissioning)만 누적.
  push: (kind: ToastKind, text: string, persist?: boolean) => void;
  dismiss: (id: number) => void;
  markAllRead: () => void;
}

const Ctx = createContext<ToastCtx | null>(null);
const HISTORY_CAP = 50;
const AUTO_MS: Record<ToastKind, number> = { info: 3000, success: 4000, err: 0 }; // 0=sticky

export function ToastProvider({ children }: { children: ReactNode }) {
  const [active, setActive] = useState<ToastItem[]>([]);
  const [history, setHistory] = useState<ToastItem[]>([]);
  const [unread, setUnread] = useState(0);
  const seq = useRef(0);

  const dismiss = useCallback((id: number) => setActive((p) => p.filter((t) => t.id !== id)), []);

  const push = useCallback((kind: ToastKind, text: string, persist = false) => {
    const id = ++seq.current;
    const sticky = AUTO_MS[kind] === 0;
    const item: ToastItem = { id, kind, text, ts: Date.now(), sticky, read: false };
    setActive((p) => [...p, item]);
    // 종 이력·unread = "놓친 이벤트"만: err(항상) + persist(WS 알림). 일시 info/success 는 viewport 한정.
    if (kind === 'err' || persist) {
      setHistory((p) => [item, ...p].slice(0, HISTORY_CAP));
      setUnread((u) => u + 1);
    }
    if (!sticky) setTimeout(() => dismiss(id), AUTO_MS[kind]);
  }, [dismiss]);

  const markAllRead = useCallback(() => {
    setUnread(0);
    setHistory((p) => p.map((t) => (t.read ? t : { ...t, read: true })));
  }, []);

  return <Ctx.Provider value={{ active, history, unread, push, dismiss, markAllRead }}>{children}</Ctx.Provider>;
}

export function useToasts(): ToastCtx {
  const v = useContext(Ctx);
  if (!v) throw new Error('useToasts must be used within <ToastProvider>');
  return v;
}

const ICON: Record<ToastKind, string> = { err: '⚠️', info: 'ℹ️', success: '✅' };

// 우상단 활성 토스트 스택(셸이 1회 렌더). err 은 sticky → 수동 닫기.
export function ToastViewport() {
  const { active, dismiss } = useToasts();
  if (!active.length) return null;
  return (
    <div className="toast-viewport">
      {active.map((t) => (
        <div key={t.id} className={`toast ${t.kind}`} role="status">
          <span className="toast-ico">{ICON[t.kind]}</span>
          <span className="toast-text">{t.text}</span>
          <button type="button" className="toast-x" aria-label="닫기" onClick={() => dismiss(t.id)}>×</button>
        </div>
      ))}
    </div>
  );
}

const hhmm = (ts: number) => { const d = new Date(ts); return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`; };

// 셸 내비의 알림 종 — unread 배지 + 클릭 시 이력 드롭다운(열면 read).
export function NotificationBell() {
  const { history, unread, markAllRead } = useToasts();
  const [open, setOpen] = useState(false);
  const toggle = () => { if (!open) markAllRead(); setOpen((o) => !o); };
  return (
    <div className="bell-wrap">
      <button type="button" className="bell-btn" onClick={toggle} aria-label="알림" title="알림">
        🔔{unread > 0 && <span className="bell-badge">{unread > 9 ? '9+' : unread}</span>}
      </button>
      {open && (
        <>
          <div className="bell-scrim" onClick={() => setOpen(false)} />
          <div className="bell-panel" role="menu">
            <div className="bell-head">알림</div>
            {history.length === 0 ? (
              <div className="bell-empty">알림이 없습니다.</div>
            ) : (
              <ul className="bell-list">
                {history.map((t) => (
                  <li key={t.id} className={`bell-item ${t.kind}`}>
                    <span className="toast-ico">{ICON[t.kind]}</span>
                    <span className="bell-item-text">{t.text}</span>
                    <span className="bell-item-time">{hhmm(t.ts)}</span>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </>
      )}
    </div>
  );
}
