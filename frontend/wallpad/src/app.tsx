import { StrictMode, useEffect, useRef, useState, useCallback } from 'react';
import { createRoot } from 'react-dom/client';
import { ChatConsole } from './components/ChatConsole';
import { HomeControl } from './components/HomeControl';
import { FamilyState } from './components/FamilyState';
import type { DeviceStateMap, Space, Device, WSIncoming, WSChatMsg, AutomationRule } from '@omnihub/ui';
import './app.css';

const GW_HTTP = (import.meta.env.VITE_GATEWAY_HTTP as string | undefined) ?? 'http://localhost:8080';
const GW_WS   = (import.meta.env.VITE_GATEWAY_WS   as string | undefined) ?? 'ws://localhost:8080/ws';

function App() {
  const [spaces, setSpaces]       = useState<Space[]>([]);
  const [devices, setDevices]     = useState<Device[]>([]);
  const [states, setStates]       = useState<DeviceStateMap>({});
  const [rules, setRules]         = useState<AutomationRule[]>([]);
  const [connected, setConnected] = useState(false);
  const [now, setNow]             = useState(() => new Date());

  const wsRef          = useRef<WebSocket | null>(null);
  const chatHandlerRef = useRef<((msg: WSChatMsg) => void) | null>(null);
  const statesRef      = useRef<DeviceStateMap>({});
  statesRef.current    = states;
  const pendingRef     = useRef(new Map<string, { prev: DeviceStateMap[string] | undefined; timer: ReturnType<typeof setTimeout> }>());
  const [controlError, setControlError] = useState<string | null>(null);

  // 평면도 geometry 보관(§13-6 live-bound 소비). post-MVP FloorplanView(§2 풀 캔버스)가 이 데이터를
  // 렌더하며, floorplan_changed WS 신호 수신 시 refetch 로 타 단말 재오서링이 라이브 반영된다.
  const floorplanRef = useRef<{ data: unknown; version: number } | null>(null);
  const loadFloorplan = useCallback(() => {
    fetch(`${GW_HTTP}/api/floorplan`)
      .then(r => (r.ok ? r.json() : null)) // 404 = 미작성 → 그리드 폴백(null)
      .then((fp: { data: unknown; version: number } | null) => { floorplanRef.current = fp; })
      .catch(() => {});
  }, []);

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

    fetch(`${GW_HTTP}/api/automation/rules`)
      .then(r => r.json())
      .then((data: AutomationRule[]) => setRules(data ?? []))
      .catch(console.error);

    loadFloorplan(); // 초기 로드(§13-6)
  }, [loadFloorplan]);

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
        } else if ('type' in msg && msg.type === 'floorplan_changed') {
          // §13-6 live-bound: 타 단말 재오서링/핀이동 신호 → geometry refetch(다음 FloorplanView 가 반영).
          loadFloorplan();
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
    // legacy mapping since Device type uses node_id or id based on matter spec
    const deviceNodeId = (device as any).node_id || device.id;
    const deviceEndpointId = (device as any).endpoint_id || 1;
    const key = `${deviceNodeId}:${deviceEndpointId}:onOff`;
    
    const existing = pendingRef.current.get(key);
    if (existing) {
      clearTimeout(existing.timer);
      pendingRef.current.delete(key);
    }
    const prev = statesRef.current[key];
    setStates(s => ({ ...s, [key]: on ? 1 : 0 }));
    const timer = setTimeout(() => {
      setStates(s => ({ ...s, [key]: prev }));
      setControlError(`${device.name} 응답 없음 — 이전 상태로 복원`);
      pendingRef.current.delete(key);
      setTimeout(() => setControlError(null), 3000);
    }, 2000);
    pendingRef.current.set(key, { prev, timer });
    sendWS({ type: 'control', node_id: deviceNodeId, ep: deviceEndpointId, cl: 6, command: on ? 'on' : 'off', value: {} });
  }, [sendWS]);

  const handleToggleRule = useCallback(async (ruleId: string, enabled: boolean) => {
    const res = await fetch(`${GW_HTTP}/api/automation/rules/${ruleId}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ enabled }),
    });
    if (res.ok) {
      const updated = await res.json() as AutomationRule;
      setRules(prev => prev.map(r => r.rule_id === ruleId ? updated : r));
    }
  }, []);

  const handleDeleteRule = useCallback(async (ruleId: string) => {
    const res = await fetch(`${GW_HTTP}/api/automation/rules/${ruleId}`, { method: 'DELETE' });
    if (res.ok) setRules(prev => prev.filter(r => r.rule_id !== ruleId));
  }, []);

  const handleCreateRule = useCallback(async (name: string, action: string, triggerEvents: string) => {
    const res = await fetch(`${GW_HTTP}/api/automation/rules`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name, action, trigger_events: triggerEvents }),
    });
    if (res.ok) {
      const created = await res.json() as AutomationRule;
      setRules(prev => [created, ...prev]);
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
      {controlError && <div className="control-toast">{controlError}</div>}
      <main className="canvas">
        <ChatConsole sendWS={sendWS} chatHandlerRef={chatHandlerRef} />
        <HomeControl spaces={spaces} devices={devices} states={states} onToggle={handleToggle} />
        <FamilyState
          devices={devices}
          spaces={spaces}
          rules={rules}
          onToggleRule={handleToggleRule}
          onDeleteRule={handleDeleteRule}
          onCreateRule={handleCreateRule}
        />
      </main>
    </div>
  );
}

const rootEl = document.getElementById('root');
if (rootEl) {
  createRoot(rootEl).render(
    <StrictMode><App /></StrictMode>
  );
}
