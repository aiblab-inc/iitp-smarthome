// frontend/wallpad/src/app.tsx (전체 교체 — prototype 폐기)
import { StrictMode, useEffect, useMemo, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { createDeviceStore, useDeviceStore, type ControlIntent, type WSRouter, type CartesianData } from '@omnihub/ui';
import { createBaselineWS } from './wallpadWS';
import { apiGet } from './wallpadAuth';
import { Header } from './components/Header';
import { ControlCanvas } from './components/ControlCanvas';   // Task 7
import { ChatDrawer } from './components/ChatDrawer';         // Task 9
import './app.css';

interface Space { id: string; name: string; }
interface WallpadDevice { node_id: string; endpoint_id: number; label: string; space_id: string; device_type: number; }
interface Placement { node_id: string; x: number; y: number; }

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
  const [floorplan, setFloorplan] = useState<CartesianData | null>(null);
  const [placements, setPlacements] = useState<Placement[]>([]);
  const wsRef = useRef<WSRouter | null>(null);

  // 평면도 geometry/placements 로드(없으면 null/[] → 그리드 폴백). scope-aware live-bound 재fetch.
  const loadFloorplan = () =>
    apiGet<{ data: CartesianData }>('/api/floorplan').then((r) => setFloorplan(r.data)).catch(() => setFloorplan(null));
  const loadPlacements = () =>
    apiGet<{ placements: Placement[] }>('/api/placements').then((r) => setPlacements(r.placements ?? [])).catch(() => setPlacements([]));
  const loadSpaces = () => apiGet<Space[]>('/api/spaces').then((d) => setSpaces(d ?? [])).catch(console.error);
  const loadDevices = () =>
    apiGet<{ assigned: WallpadDevice[]; unassigned?: unknown[] }>('/api/devices')
      .then((d) => { setDevices(d.assigned ?? []); setUnassignedCount(d.unassigned?.length ?? 0); })
      .catch(console.error);

  useEffect(() => {
    const ws = createBaselineWS(store, setConnected);
    wsRef.current = ws;
    // baseline WS 엔 chat 없음 → onChat 싱크를 미할당 신호(NOTIFY_TYPES 밖 → chat 레인 폴백)에 전용.
    const off = ws.onChat((m: any) => {
      if (m?.type === 'unassigned_changed') setUnassignedCount(m.unassigned_count ?? 0);
    });
    // 커미셔닝 결과는 알림 레인(wsRouter NOTIFY_TYPES) → onNotify 로 구독하고 실제 필드(success/node_id/reason)로 정합.
    const offNotify = ws.onNotify((m) => {
      if (m.type === 'commissioning_result') {
        setToast(m.success ? `새 기기 추가됨: ${m.node_id ?? ''}` : `커미셔닝 실패${m.reason ? `: ${m.reason}` : ''}`);
        setTimeout(() => setToast(null), 4000);
      }
    });
    // 평면도 live-bound(§13-6): 오서링 변경을 실시간 반영. scope=geometry→도면, 그 외→placement.
    const offFp = ws.onFloorplan((m) => { if (m.scope === 'geometry') loadFloorplan(); else loadPlacements(); });
    const offReg = ws.onDeviceRegistry(() => loadDevices());
    return () => { off(); offNotify(); offFp(); offReg(); ws.close(); };
  }, [store]);

  useEffect(() => {
    loadSpaces();
    loadDevices();
    apiGet<{ summary?: string }>('/api/weather').then((w) => setWeather(w.summary ?? null)).catch(() => {});
    loadFloorplan();
    loadPlacements();
  }, []);

  const onControl = (d: WallpadDevice, on: boolean) => {
    store.optimistic(d.node_id, d.endpoint_id, 6, 'onOff', on ? 1 : 0, 2000, () => {
      setToast(`${d.label || d.node_id} 응답 없음 — 이전 상태로 복원`);
      setTimeout(() => setToast(null), 3000);
    });
    wsRef.current?.sendControl({ node_id: d.node_id, ep: d.endpoint_id, cl: 6, command: on ? 'on' : 'off' });
  };

  // 상세 컨트롤 발사 — 낙관 투영(공유 intent 가 실어 온다) 후 전송. 투영이 비면 전송만 한다
  // (setpointRaiseLower 처럼 현재값을 모르면 낙관을 만들 수 없는 상대 명령).
  const onDetailControl = (d: WallpadDevice, intent: ControlIntent) => {
    for (const o of intent.optimistic) {
      store.optimistic(d.node_id, d.endpoint_id, o.cl, o.attribute, o.value, 2000, () => {
        setToast(`${d.label || d.node_id} 응답 없음 — 이전 상태로 복원`);
        setTimeout(() => setToast(null), 3000);
      });
    }
    wsRef.current?.sendControl({ node_id: d.node_id, ep: d.endpoint_id, cl: intent.cl, command: intent.command, value: intent.value });
  };

  return (
    <div className="wp-shell">
      <Header weather={weather} unassignedCount={unassignedCount} onOpenChat={() => setChatOpen(true)} />
      {!connected && <div className="wp-banner">실시간 연결 중…</div>}
      {toast && <div className="wp-toast">{toast}</div>}
      <main className="wp-canvas">
        <ControlCanvas spaces={spaces} devices={devices} states={states} store={store} floorplan={floorplan} placements={placements} onToggle={onControl} onControl={onDetailControl} />
      </main>
      <ChatDrawer open={chatOpen} onClose={() => setChatOpen(false)} />
    </div>
  );
}

const rootEl = document.getElementById('root');
if (rootEl) createRoot(rootEl).render(<StrictMode><App /></StrictMode>);
