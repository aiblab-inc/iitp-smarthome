// frontend/wallpad/src/app.tsx (전체 교체 — prototype 폐기)
import { StrictMode, useEffect, useMemo, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { createDeviceStore, useDeviceStore, type WSRouter } from '@omnihub/ui';
import { createBaselineWS } from './wallpadWS';
import { apiGet } from './wallpadAuth';
import { Header } from './components/Header';
import { ControlCanvas } from './components/ControlCanvas';   // Task 7
import { ChatDrawer } from './components/ChatDrawer';         // Task 9
import './app.css';

interface Space { id: string; name: string; }
interface WallpadDevice { node_id: string; endpoint_id: number; label: string; space_id: string; device_type: number; }

function App() {
  const store = useMemo(() => createDeviceStore(), []);
  const states = useDeviceStore(store);
  const [connected, setConnected] = useState(false);
  const [spaces, setSpaces] = useState<Space[]>([]);
  const [devices, setDevices] = useState<WallpadDevice[]>([]);
  const [weather, setWeather] = useState<string | null>(null);
  const [unassignedCount, setUnassignedCount] = useState(0);
  const [toast, setToast] = useState<string | null>(null);
  const [chatOpen, setChatOpen] = useState(false);
  const wsRef = useRef<WSRouter | null>(null);

  useEffect(() => {
    const ws = createBaselineWS(store, setConnected);
    wsRef.current = ws;
    // baseline WS 엔 chat 없음 → onChat 싱크를 시스템 이벤트(미할당·커미셔닝)에 전용.
    const off = ws.onChat((m: any) => {
      if (m?.type === 'unassigned_changed') setUnassignedCount(m.unassigned_count ?? 0);
      else if (m?.type === 'commissioning_result') {
        setToast(m.ok ? `새 기기 추가됨: ${m.name ?? ''}` : `커미셔닝 실패`);
        setTimeout(() => setToast(null), 4000);
      }
    });
    return () => { off(); ws.close(); };
  }, [store]);

  useEffect(() => {
    apiGet<Space[]>('/api/spaces').then((d) => setSpaces(d ?? [])).catch(console.error);
    apiGet<{ assigned: WallpadDevice[]; unassigned?: unknown[] }>('/api/devices')
      .then((d) => { setDevices(d.assigned ?? []); setUnassignedCount(d.unassigned?.length ?? 0); })
      .catch(console.error);
    apiGet<{ summary?: string }>('/api/weather').then((w) => setWeather(w.summary ?? null)).catch(() => {});
  }, []);

  const onControl = (d: WallpadDevice, on: boolean) => {
    store.optimistic(d.node_id, d.endpoint_id, 6, 'onOff', on ? 1 : 0, 2000, () => {
      setToast(`${d.label || d.node_id} 응답 없음 — 이전 상태로 복원`);
      setTimeout(() => setToast(null), 3000);
    });
    wsRef.current?.sendControl({ node_id: d.node_id, ep: d.endpoint_id, cl: 6, command: on ? 'on' : 'off' });
  };

  return (
    <div className="wp-shell">
      <Header weather={weather} unassignedCount={unassignedCount} onOpenChat={() => setChatOpen(true)} />
      {!connected && <div className="wp-banner">실시간 연결 중…</div>}
      {toast && <div className="wp-toast">{toast}</div>}
      <main className="wp-canvas">
        <ControlCanvas spaces={spaces} devices={devices} states={states} onToggle={onControl} />
      </main>
      <ChatDrawer open={chatOpen} onClose={() => setChatOpen(false)} />
    </div>
  );
}

const rootEl = document.getElementById('root');
if (rootEl) createRoot(rootEl).render(<StrictMode><App /></StrictMode>);
