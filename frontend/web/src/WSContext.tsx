// 셸 단일 /ws 소유(§11-7). auth=browser SDK OTT(web 전용), 라우팅=@omnihub/ui createWSRouter(§2-C 공유).
import { createContext, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { createDeviceStore, createWSRouter, type DeviceStore, type WSChatMsg, type WSFloorplanChangedMsg, type WSExtensionsChangedMsg, type WSExtStateChangedMsg, type WSAutomationRulesChangedMsg, type WSDeviceRegistryChangedMsg, type WSNotifyMsg, type WSRouter } from '@omnihub/ui';
import { authClient } from './auth';

export interface WSApi {
  store: DeviceStore;
  connected: boolean;
  sendChat: (message: string, sessionId: string) => void;
  sendControl: (p: { node_id: string; ep: number; cl: number; command: string; value?: Record<string, unknown> }) => void;
  onChat: (h: (m: WSChatMsg) => void) => () => void;
  /** 평면도 live-bound 신호 구독(§13-6). 수신 클라가 scope-aware refetch. */
  onFloorplan: (h: (m: WSFloorplanChangedMsg) => void) => () => void;
  /** 확장 라이프사이클 변경 구독(§11-5). M9 확장 화면이 목록·상태 동기. */
  onExtensions: (h: (m: WSExtensionsChangedMsg) => void) => () => void;
  /** 확장 상태 데이터 갱신 구독(§11-5-ui D32). ExtUIProvider 가 해당 확장 ui refetch. */
  onExtState: (h: (m: WSExtStateChangedMsg) => void) => () => void;
  /** 자동화 규칙 변경 구독(§11-2). /automation 화면이 목록 refetch(여러 화면 실시간 동기화). */
  onRules: (h: (m: WSAutomationRulesChangedMsg) => void) => () => void;
  /** 기기 레지스트리 변경 구독. 수신 클라가 /api/devices refetch(grid 재그룹·핀 라벨·신규 핀). */
  onDeviceRegistry: (h: (m: WSDeviceRegistryChangedMsg) => void) => () => void;
  /** 알림성 이벤트 구독(§11-7). 셸 ToastProvider 가 전역 토스트로 흡수. */
  onNotify: (h: (m: WSNotifyMsg) => void) => () => void;
}

const Ctx = createContext<WSApi | null>(null);
const WS_URL = `${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}/ws`;
const REAUTH_MS = 14 * 60 * 1000; // ~15분 OTT 재인증 창보다 살짝 짧게

// 로그인 직후 토큰 정착 레이스 흡수 — OTT 발급 실패 시 짧게 재시도(게이트웨이 5s 핸드셰이크 데드라인 내).
async function issueAndAuth(ws: WebSocket) {
  let lastErr: unknown;
  for (let i = 0; i < 3; i++) {
    try {
      const { token } = await authClient.issueOneTimeToken({ scope: 'tmp:auth:ws:execute', tokenType: 'UUID', ttlSeconds: 900 });
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'auth', token }));
      return;
    } catch (e) { lastErr = e; await new Promise((r) => setTimeout(r, 400 * (i + 1))); }
  }
  throw lastErr;
}

export function WSProvider({ children }: { children: ReactNode }) {
  const store = useMemo(() => createDeviceStore(), []);
  const [connected, setConnected] = useState(false);
  const routerRef = useRef<WSRouter | null>(null);

  useEffect(() => {
    const router = createWSRouter({
      url: WS_URL,
      store,
      authenticate: issueAndAuth,
      onConnectedChange: setConnected,
      reauthMs: REAUTH_MS,
      onReauth: issueAndAuth,
    });
    routerRef.current = router;
    return () => router.close();
  }, [store]);

  const api = useMemo<WSApi>(() => ({
    store,
    connected,
    sendChat: (m, s) => routerRef.current?.sendChat(m, s),
    sendControl: (p) => routerRef.current?.sendControl(p),
    onChat: (h) => routerRef.current?.onChat(h) ?? (() => {}),
    onFloorplan: (h) => routerRef.current?.onFloorplan(h) ?? (() => {}),
    onExtensions: (h) => routerRef.current?.onExtensions(h) ?? (() => {}),
    onExtState: (h) => routerRef.current?.onExtState(h) ?? (() => {}),
    onRules: (h) => routerRef.current?.onRules(h) ?? (() => {}),
    onDeviceRegistry: (h) => routerRef.current?.onDeviceRegistry(h) ?? (() => {}),
    onNotify: (h) => routerRef.current?.onNotify(h) ?? (() => {}),
  }), [store, connected]);

  return <Ctx.Provider value={api}>{children}</Ctx.Provider>;
}

export function useWS(): WSApi {
  const v = useContext(Ctx);
  if (!v) throw new Error('useWS must be used within <WSProvider>');
  return v;
}
