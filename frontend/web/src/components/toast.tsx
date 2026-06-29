// 공유 토스트 — 오버레이 알림 스택(도면/목록 등). useToasts() 로 push, <ToastRail/> 로 렌더.
import { useRef, useState } from 'react';

export type Toast = { id: number; type: 'err' | 'info'; text: string };

export function useToasts() {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const seq = useRef(0);
  const push = (type: 'err' | 'info', text: string) => {
    const id = ++seq.current;
    setToasts((p) => [...p, { id, type, text }]);
    setTimeout(() => setToasts((p) => p.filter((t) => t.id !== id)), type === 'err' ? 4000 : 2500);
  };
  return { toasts, push };
}

// fixed=뷰포트 우하단 고정(목록처럼 positioned 컨테이너가 없을 때). 기본은 가장 가까운 positioned 조상.
export function ToastRail({ toasts, fixed }: { toasts: Toast[]; fixed?: boolean }) {
  if (!toasts.length) return null;
  return (
    <div className={`toast-rail${fixed ? ' toast-rail-fixed' : ''}`}>
      {toasts.map((t) => (
        <div key={t.id} className={`toast ${t.type}`}>{t.text}</div>
      ))}
    </div>
  );
}
