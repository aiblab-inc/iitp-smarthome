// 셸 단일 /ws 소유(설계 §11-7) — 인증 셸 전 라우트가 공유. in-band OTT 핸드셰이크(svc-gateway §WebSocket):
//   연결 → {type:auth, token:OTT(tmp:auth:ws:execute)} → {type:sync} → 이후 device_state/chat 수신.
//   ~15분 재인증(새 OTT 재전송). device_state → 디바이스 스토어, chat 스트림 → 등록 핸들러 분배.
import { createContext, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { createDeviceStore, type DeviceStore, type WSChatMsg, type WSFloorplanChangedMsg } from '@omnihub/ui';
import { authClient } from './auth';

type ChatHandler = (msg: WSChatMsg) => void;
type FloorplanHandler = (msg: WSFloorplanChangedMsg) => void;

// 확장 라이프사이클 라이브 신호(§11-5) — Supervisor 발행분을 Gateway 가 스냅샷 동봉해 푸시(extensions.go).
//   removed:true → 목록에서 제거. extension = sys:extensions[name] 스냅샷(catalog/desired/actual/status/config_version).
export interface WSExtensionsChangedMsg { type: 'extensions_changed'; name: string; removed?: boolean; extension?: unknown }
type ExtensionsHandler = (msg: WSExtensionsChangedMsg) => void;

export interface WSApi {
  store: DeviceStore;
  connected: boolean;
  sendChat: (message: string, sessionId: string) => void;
  sendControl: (p: { node_id: string; ep: number; cl: number; command: string; value?: Record<string, unknown> }) => void;
  onChat: (h: ChatHandler) => () => void;
  /** 평면도 live-bound 신호 구독(§13-6). 수신 클라가 scope-aware refetch. */
  onFloorplan: (h: FloorplanHandler) => () => void;
  /** 확장 라이프사이클 변경 구독(§11-5). M9 확장 화면이 목록·상태 동기. */
  onExtensions: (h: ExtensionsHandler) => () => void;
}

const Ctx = createContext<WSApi | null>(null);
const WS_URL = `${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}/ws`;
const REAUTH_MS = 14 * 60 * 1000; // ~15분 OTT 재인증 창보다 살짝 짧게

export function WSProvider({ children }: { children: ReactNode }) {
  const store = useMemo(() => createDeviceStore(), []);
  const wsRef = useRef<WebSocket | null>(null);
  const chatHandlers = useRef(new Set<ChatHandler>());
  const floorplanHandlers = useRef(new Set<FloorplanHandler>());
  const extensionsHandlers = useRef(new Set<ExtensionsHandler>());
  const [connected, setConnected] = useState(false);

  useEffect(() => {
    let cancelled = false;
    let reauthTimer: ReturnType<typeof setInterval> | null = null;

    // 로그인 직후 토큰 정착 레이스 흡수 — OTT 발급 실패 시 짧게 재시도(게이트웨이 5s 핸드셰이크 데드라인 내).
    const issueAndAuth = async (ws: WebSocket) => {
      let lastErr: unknown;
      for (let i = 0; i < 3; i++) {
        try {
          const { token } = await authClient.issueOneTimeToken({
            scope: 'tmp:auth:ws:execute',
            tokenType: 'UUID',
            ttlSeconds: 900,
          });
          if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'auth', token }));
          return;
        } catch (e) {
          lastErr = e;
          await new Promise((r) => setTimeout(r, 400 * (i + 1)));
        }
      }
      throw lastErr;
    };

    const connect = () => {
      if (cancelled) return;
      const ws = new WebSocket(WS_URL);
      wsRef.current = ws;

      ws.onopen = async () => {
        try {
          await issueAndAuth(ws);
          if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'sync' }));
          setConnected(true);
          reauthTimer = setInterval(() => { issueAndAuth(ws).catch(() => {}); }, REAUTH_MS);
        } catch {
          ws.close(); // OTT 발급 실패 → 닫고 재연결
        }
      };
      ws.onclose = () => {
        setConnected(false);
        if (reauthTimer) { clearInterval(reauthTimer); reauthTimer = null; }
        if (!cancelled) setTimeout(connect, 3000);
      };
      ws.onerror = () => ws.close();
      ws.onmessage = (e: MessageEvent) => {
        let msg: any;
        try { msg = JSON.parse(e.data as string); } catch { return; }
        if (msg.type === 'device_state') {
          store.applyServer(msg.node_id, msg.ep, msg.cl, msg.attribute, msg.value);
        } else if (msg.type === 'floorplan_changed') {
          floorplanHandlers.current.forEach((h) => h(msg as WSFloorplanChangedMsg)); // §13-6 scope-aware refetch
        } else if (msg.type === 'extensions_changed') {
          extensionsHandlers.current.forEach((h) => h(msg as WSExtensionsChangedMsg)); // §11-5 확장 화면 동기
        } else {
          // chat 스트림(type:'chat' 또는 무type) → 등록 핸들러로 분배
          chatHandlers.current.forEach((h) => h(msg as WSChatMsg));
        }
      };
    };

    connect();
    return () => {
      cancelled = true;
      if (reauthTimer) clearInterval(reauthTimer);
      wsRef.current?.close();
    };
  }, [store]);

  const api = useMemo<WSApi>(() => ({
    store,
    connected,
    sendChat: (message, sessionId) => {
      const ws = wsRef.current;
      if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'chat', message, session_id: sessionId }));
    },
    sendControl: (p) => {
      const ws = wsRef.current;
      if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'control', value: {}, ...p }));
    },
    onChat: (h) => {
      chatHandlers.current.add(h);
      return () => { chatHandlers.current.delete(h); };
    },
    onFloorplan: (h) => {
      floorplanHandlers.current.add(h);
      return () => { floorplanHandlers.current.delete(h); };
    },
    onExtensions: (h) => {
      extensionsHandlers.current.add(h);
      return () => { extensionsHandlers.current.delete(h); };
    },
  }), [store, connected]);

  return <Ctx.Provider value={api}>{children}</Ctx.Provider>;
}

export function useWS(): WSApi {
  const v = useContext(Ctx);
  if (!v) throw new Error('useWS must be used within <WSProvider>');
  return v;
}
