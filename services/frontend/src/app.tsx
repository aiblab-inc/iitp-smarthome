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
      <main className="canvas">
        <ChatConsole sendWS={sendWS} chatHandlerRef={chatHandlerRef} />
        <HomeControl spaces={spaces} devices={devices} states={states} sendWS={sendWS} />
        <FamilyState devices={devices} spaces={spaces} />
      </main>
    </div>
  );
}

createRoot(document.getElementById('root')!).render(
  <StrictMode><App /></StrictMode>
);
