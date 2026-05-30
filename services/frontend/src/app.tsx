import { StrictMode, useEffect, useRef, useState, useCallback } from 'react';
import { createRoot } from 'react-dom/client';
import { ChatConsole } from './components/ChatConsole';
import { HomeControl } from './components/HomeControl';
import { FamilyState } from './components/FamilyState';
import type { DeviceStateMap, Space, Device, WSIncoming, WSChatMsg } from './types';
import './app.css';

const GW_HTTP = (import.meta.env.VITE_GATEWAY_HTTP as string | undefined) ?? 'http://localhost:8080';
const GW_WS   = (import.meta.env.VITE_GATEWAY_WS   as string | undefined) ?? 'ws://localhost:8080/ws';

function App() {
  const [spaces, setSpaces]       = useState<Space[]>([]);
  const [devices, setDevices]     = useState<Device[]>([]);
  const [states, setStates]       = useState<DeviceStateMap>({});
  const [connected, setConnected] = useState(false);
  const [now, setNow]             = useState(() => new Date());

  const wsRef          = useRef<WebSocket | null>(null);
  const chatHandlerRef = useRef<((msg: WSChatMsg) => void) | null>(null);
  const statesRef      = useRef<DeviceStateMap>({});
  statesRef.current    = states;
  const pendingRef     = useRef(new Map<string, { prev: DeviceStateMap[string] | undefined; timer: ReturnType<typeof setTimeout> }>());
  const [controlError, setControlError] = useState<string | null>(null);

  useEffect(() => {
    const t = setInterval(() => setNow(new Date()), 1000);
    return () => clearInterval(t);
  }, []);

  useEffect(() => {
    fetch(`${GW_HTTP}/api/spaces`)
      .then(r => r.json())
      .then((data: Space[]) => setSpaces(data))
      .catch(console.error);

    fetch(`${GW_HTTP}/api/devices`)
      .then(r => r.json())
      .then((data: { assigned: Device[] }) => setDevices(data.assigned ?? []))
      .catch(console.error);
  }, []);

  useEffect(() => {
    let cancelled = false;
    function connect() {
      if (cancelled) return;
      const ws = new WebSocket(GW_WS);
      wsRef.current = ws;
      ws.onopen  = () => {
        setConnected(true);
        ws.send(JSON.stringify({ type: 'sync' }));
      };
      ws.onclose = () => { setConnected(false); if (!cancelled) setTimeout(connect, 3000); };
      ws.onerror = () => ws.close();
      ws.onmessage = (e: MessageEvent) => {
        const msg = JSON.parse(e.data as string) as WSIncoming;
        if ('type' in msg && msg.type === 'device_state') {
          const key = `${msg.node_id}:${msg.ep}:${msg.attribute}`;
          const pending = pendingRef.current.get(key);
          if (pending) {
            clearTimeout(pending.timer);
            pendingRef.current.delete(key);
          }
          setStates(prev => ({ ...prev, [key]: msg.value }));
        } else {
          chatHandlerRef.current?.(msg as WSChatMsg);
        }
      };
    }
    connect();
    return () => { cancelled = true; wsRef.current?.close(); };
  }, []);

  const sendWS = useCallback((payload: object) => {
    if (wsRef.current?.readyState === WebSocket.OPEN) {
      wsRef.current.send(JSON.stringify(payload));
    }
  }, []);

  const handleToggle = useCallback((device: Device, on: boolean) => {
    const key = `${device.node_id}:${device.endpoint_id}:onOff`;
    const existing = pendingRef.current.get(key);
    if (existing) {
      clearTimeout(existing.timer);
      pendingRef.current.delete(key);
    }
    const prev = statesRef.current[key];
    setStates(s => ({ ...s, [key]: on ? 1 : 0 }));
    const timer = setTimeout(() => {
      setStates(s => ({ ...s, [key]: prev }));
      setControlError(`${device.label} 응답 없음 — 이전 상태로 복원`);
      pendingRef.current.delete(key);
      setTimeout(() => setControlError(null), 3000);
    }, 2000);
    pendingRef.current.set(key, { prev, timer });
    sendWS({ type: 'control', node_id: device.node_id, ep: device.endpoint_id, cl: 6, command: on ? 'on' : 'off', value: {} });
  }, [sendWS]);

  const timeStr = now.toLocaleString('ko-KR', {
    month: 'numeric', day: 'numeric',
    hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false,
  });

  return (
    <div className="app-shell">
      <header className="top-bar">
        <span className="logo">OmniHub</span>
        <span className="top-time">{timeStr}</span>
        <span className={`ws-status ${connected ? 'on' : 'off'}`}>
          {connected ? '● 연결됨' : '○ 끊김'}
        </span>
      </header>
      {controlError && <div className="control-toast">{controlError}</div>}
      <main className="canvas">
        <ChatConsole sendWS={sendWS} chatHandlerRef={chatHandlerRef} />
        <HomeControl spaces={spaces} devices={devices} states={states} onToggle={handleToggle} />
        <FamilyState devices={devices} spaces={spaces} />
      </main>
    </div>
  );
}

createRoot(document.getElementById('root')!).render(
  <StrictMode><App /></StrictMode>
);
