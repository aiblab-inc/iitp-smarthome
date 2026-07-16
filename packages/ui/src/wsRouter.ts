// 공유 WS 라우팅 코어(§3·§2-C) — auth 부트스트랩 주입형. 메시지 분배·device_state→store·재연결만 공유.
import type { DeviceStore } from './deviceStore';
import type { WSChatMsg, WSFloorplanChangedMsg } from './types';

export interface WSExtensionsChangedMsg { type: 'extensions_changed'; name: string; removed?: boolean; extension?: unknown }

// 자동화 규칙 변경 신호(여러 화면 실시간 동기화, §11-2). signal-only — 수신 클라가 목록 refetch.
export interface WSAutomationRulesChangedMsg { type: 'automation_rules_changed' }

// 확장 상태 데이터 갱신 신호(확장 전용 UI, §11-5-ui D32). signal-only — 수신 클라가
// GET /api/extensions/{name}/ui refetch(/ext/{name}·홈 위젯, 토스트 아님).
export interface WSExtStateChangedMsg { type: 'ext_state_changed'; name: string }

// 기기 레지스트리 변경 신호(공간배정·라벨·신규등록, §13-6). signal-only — 수신 클라가 /api/devices refetch.
export interface WSDeviceRegistryChangedMsg { type: 'device_registry_changed' }

// 알림성 이벤트(셸 전역 토스트 레인, §11-7). 현재 = 커미셔닝 결과. 향후 추가 시 union 확장.
export interface WSCommissioningResultMsg { type: 'commissioning_result'; success: boolean; node_id?: string; reason?: string }
export type WSNotifyMsg = WSCommissioningResultMsg;
const NOTIFY_TYPES = new Set(['commissioning_result']);

export interface WSRouterOpts {
  url: string;
  store: DeviceStore;
  /** 연결 오픈 직후 1회. 반환 문자열(들)을 {type:auth,token} 으로 전송. throw 시 닫고 재연결. */
  authenticate: (ws: WebSocket) => Promise<void>;
  onConnectedChange?: (connected: boolean) => void;
  reauthMs?: number;            // 주기 재인증 간격(없으면 미실행)
  onReauth?: (ws: WebSocket) => Promise<void>;
}

export interface WSRouter {
  sendChat: (message: string, sessionId: string) => void;
  sendControl: (p: { node_id: string; ep: number; cl: number; command: string; value?: Record<string, unknown> }) => void;
  onChat: (h: (m: WSChatMsg) => void) => () => void;
  onFloorplan: (h: (m: WSFloorplanChangedMsg) => void) => () => void;
  onExtensions: (h: (m: WSExtensionsChangedMsg) => void) => () => void;
  /** 확장 상태 데이터 갱신 구독(§11-5-ui D32). 수신 시 해당 확장 ui refetch. */
  onExtState: (h: (m: WSExtStateChangedMsg) => void) => () => void;
  /** 자동화 규칙 변경 구독(여러 화면 실시간 동기화, §11-2). 수신 시 목록 refetch. */
  onRules: (h: (m: WSAutomationRulesChangedMsg) => void) => () => void;
  /** 기기 레지스트리 변경 구독(공간배정·라벨·신규등록). 수신 시 /api/devices refetch. */
  onDeviceRegistry: (h: (m: WSDeviceRegistryChangedMsg) => void) => () => void;
  /** 알림성 이벤트 구독(셸 전역 토스트, §11-7). commissioning_result 등. */
  onNotify: (h: (m: WSNotifyMsg) => void) => () => void;
  close: () => void;
}

export function createWSRouter(opts: WSRouterOpts): WSRouter {
  const chatHandlers = new Set<(m: WSChatMsg) => void>();
  const floorplanHandlers = new Set<(m: WSFloorplanChangedMsg) => void>();
  const extensionsHandlers = new Set<(m: WSExtensionsChangedMsg) => void>();
  const extStateHandlers = new Set<(m: WSExtStateChangedMsg) => void>();
  const rulesHandlers = new Set<(m: WSAutomationRulesChangedMsg) => void>();
  const deviceRegistryHandlers = new Set<(m: WSDeviceRegistryChangedMsg) => void>();
  const notifyHandlers = new Set<(m: WSNotifyMsg) => void>();
  let ws: WebSocket | null = null;
  let cancelled = false;
  let reauthTimer: ReturnType<typeof setInterval> | null = null;

  const connect = () => {
    if (cancelled) return;
    const sock = new WebSocket(opts.url);
    ws = sock;
    sock.onopen = async () => {
      try {
        await opts.authenticate(sock);
        if (sock.readyState === WebSocket.OPEN) sock.send(JSON.stringify({ type: 'sync' }));
        opts.onConnectedChange?.(true);
        if (opts.reauthMs && opts.onReauth) {
          reauthTimer = setInterval(() => { opts.onReauth!(sock).catch(() => {}); }, opts.reauthMs);
        }
      } catch {
        sock.close();
      }
    };
    sock.onclose = () => {
      opts.onConnectedChange?.(false);
      if (reauthTimer) { clearInterval(reauthTimer); reauthTimer = null; }
      if (!cancelled) setTimeout(connect, 3000);
    };
    sock.onerror = () => sock.close();
    sock.onmessage = (e: MessageEvent) => {
      let msg: any;
      try { msg = JSON.parse(e.data as string); } catch { return; }
      if (msg.type === 'device_state') {
        opts.store.applyServer(msg.node_id, msg.ep, msg.cl, msg.attribute, msg.value);
      } else if (msg.type === 'floorplan_changed') {
        floorplanHandlers.forEach((h) => h(msg as WSFloorplanChangedMsg));
      } else if (msg.type === 'extensions_changed') {
        extensionsHandlers.forEach((h) => h(msg as WSExtensionsChangedMsg));
      } else if (msg.type === 'ext_state_changed') {
        extStateHandlers.forEach((h) => h(msg as WSExtStateChangedMsg));
      } else if (msg.type === 'automation_rules_changed') {
        rulesHandlers.forEach((h) => h(msg as WSAutomationRulesChangedMsg));
      } else if (msg.type === 'device_registry_changed') {
        deviceRegistryHandlers.forEach((h) => h(msg as WSDeviceRegistryChangedMsg));
      } else if (NOTIFY_TYPES.has(msg.type)) {
        notifyHandlers.forEach((h) => h(msg as WSNotifyMsg));
      } else {
        chatHandlers.forEach((h) => h(msg as WSChatMsg));
      }
    };
  };
  connect();

  const send = (payload: object) => {
    if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify(payload));
  };
  return {
    sendChat: (message, sessionId) => send({ type: 'chat', message, session_id: sessionId }),
    sendControl: (p) => send({ type: 'control', value: {}, ...p }),
    onChat: (h) => { chatHandlers.add(h); return () => chatHandlers.delete(h); },
    onFloorplan: (h) => { floorplanHandlers.add(h); return () => floorplanHandlers.delete(h); },
    onExtensions: (h) => { extensionsHandlers.add(h); return () => extensionsHandlers.delete(h); },
    onExtState: (h) => { extStateHandlers.add(h); return () => extStateHandlers.delete(h); },
    onRules: (h) => { rulesHandlers.add(h); return () => rulesHandlers.delete(h); },
    onDeviceRegistry: (h) => { deviceRegistryHandlers.add(h); return () => deviceRegistryHandlers.delete(h); },
    onNotify: (h) => { notifyHandlers.add(h); return () => notifyHandlers.delete(h); },
    close: () => { cancelled = true; if (reauthTimer) clearInterval(reauthTimer); ws?.close(); },
  };
}
