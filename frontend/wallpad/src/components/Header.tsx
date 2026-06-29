// frontend/wallpad/src/components/Header.tsx
// 월패드 헤더(§2-1) — 미할당 배지=정보성 only(액션 없음), [💬 대화]=chat 드로어 호출.
import { useEffect, useState } from 'react';

export function Header({
  weather, unassignedCount, onOpenChat,
}: {
  weather: string | null;
  unassignedCount: number;
  onOpenChat: () => void;
}) {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => { const t = setInterval(() => setNow(new Date()), 1000); return () => clearInterval(t); }, []);
  const timeStr = now.toLocaleString('ko-KR', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false });
  return (
    <header className="wp-header">
      <span className="wp-logo">OmniHub</span>
      <span className="wp-time">{timeStr}</span>
      {weather && <span className="wp-weather">{weather}</span>}
      <span className="wp-spacer" />
      {unassignedCount > 0 && (
        <span className="wp-unassigned" title="새 기기 — 폰/웹에서 배정">새 기기 {unassignedCount}</span>
      )}
      <button className="wp-chat-btn" onClick={onOpenChat}>💬 대화</button>
    </header>
  );
}
