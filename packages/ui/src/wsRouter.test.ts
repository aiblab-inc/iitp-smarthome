import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { createWSRouter } from './wsRouter';
import type { DeviceStore } from './deviceStore';

// 가짜 WebSocket — 실 연결 금지. 생성자에서 인스턴스를 기록하고, onmessage 핸들러로 프레임을 주입한다.
class FakeWebSocket {
  static OPEN = 1;
  static instances: FakeWebSocket[] = [];
  url: string;
  readyState = FakeWebSocket.OPEN;
  onopen: ((e?: unknown) => void) | null = null;
  onmessage: ((e: { data: string }) => void) | null = null;
  onclose: ((e?: unknown) => void) | null = null;
  onerror: ((e?: unknown) => void) | null = null;
  sent: string[] = [];
  constructor(url: string) {
    this.url = url;
    FakeWebSocket.instances.push(this);
  }
  send(d: string) { this.sent.push(d); }
  close() { this.readyState = 3; this.onclose?.(); }
}

// DeviceStore 스텁 — 라우팅 테스트는 applyServer 만 관찰한다.
function makeStore(): DeviceStore {
  return {
    key: (n, ep, cl, a) => `${n}:${ep}:${cl}:${a}`,
    getSnapshot: () => ({}),
    subscribe: () => () => {},
    applyServer: vi.fn(),
    optimistic: vi.fn(),
    setMany: vi.fn(),
  } as unknown as DeviceStore;
}

describe('createWSRouter 라우팅(F3)', () => {
  const origWS = globalThis.WebSocket;

  beforeEach(() => {
    FakeWebSocket.instances = [];
    (globalThis as any).WebSocket = FakeWebSocket;
  });
  afterEach(() => {
    (globalThis as any).WebSocket = origWS;
  });

  function setup() {
    const store = makeStore();
    const router = createWSRouter({ url: 'ws://x', store, authenticate: async () => {} });
    const sock = FakeWebSocket.instances[0];
    const inject = (frame: unknown) => sock.onmessage?.({ data: JSON.stringify(frame) });
    return { store, router, sock, inject };
  }

  // F3 근본: commissioning_result 는 알림 레인(onNotify)으로만 도착한다. onChat 으로 구독하면 절대 안 온다.
  it('commissioning_result → onNotify 수신, onChat 미수신', () => {
    const { router, inject } = setup();
    const notify = vi.fn();
    const chat = vi.fn();
    router.onNotify(notify);
    router.onChat(chat);

    inject({ type: 'commissioning_result', success: true, node_id: 'n9' });

    expect(notify).toHaveBeenCalledTimes(1);
    expect(notify.mock.calls[0][0]).toMatchObject({ type: 'commissioning_result', success: true, node_id: 'n9' });
    expect(chat).not.toHaveBeenCalled();
    router.close();
  });

  it('미지 type 프레임 → onChat 폴백 수신', () => {
    const { router, inject } = setup();
    const notify = vi.fn();
    const chat = vi.fn();
    router.onNotify(notify);
    router.onChat(chat);

    inject({ req_id: 'r1', token: '안녕', done: false }); // type 없음 = chat 스트림 프레임

    expect(chat).toHaveBeenCalledTimes(1);
    expect(notify).not.toHaveBeenCalled();
    router.close();
  });

  it('device_state → store.applyServer 호출', () => {
    const { store, router, inject } = setup();
    inject({ type: 'device_state', node_id: 'nA', ep: 1, cl: 6, attribute: 'onOff', value: true });
    expect(store.applyServer).toHaveBeenCalledWith('nA', 1, 6, 'onOff', true);
    router.close();
  });

  it('floorplan_changed·automation_rules_changed·device_registry_changed 각 전용 핸들러로 라우팅', () => {
    const { router, inject } = setup();
    const fp = vi.fn();
    const rules = vi.fn();
    const reg = vi.fn();
    const chat = vi.fn();
    router.onFloorplan(fp);
    router.onRules(rules);
    router.onDeviceRegistry(reg);
    router.onChat(chat);

    inject({ type: 'floorplan_changed', scope: 'geometry', version: 3 });
    inject({ type: 'automation_rules_changed' });
    inject({ type: 'device_registry_changed' });

    expect(fp).toHaveBeenCalledTimes(1);
    expect(fp.mock.calls[0][0]).toMatchObject({ type: 'floorplan_changed', scope: 'geometry' });
    expect(rules).toHaveBeenCalledTimes(1);
    expect(reg).toHaveBeenCalledTimes(1);
    // 전용 레인으로 갔으므로 chat 폴백엔 하나도 안 옴
    expect(chat).not.toHaveBeenCalled();
    router.close();
  });

  it('extensions_changed → onExtensions 전용 핸들러로 라우팅', () => {
    const { router, inject } = setup();
    const ext = vi.fn();
    router.onExtensions(ext);
    inject({ type: 'extensions_changed', name: 'kma', removed: true });
    expect(ext).toHaveBeenCalledTimes(1);
    expect(ext.mock.calls[0][0]).toMatchObject({ type: 'extensions_changed', name: 'kma', removed: true });
    router.close();
  });

  // D32: 확장 상태 갱신 신호는 전용 레인(onExtState)으로만 — chat 폴백·라이프사이클 레인 미수신.
  it('ext_state_changed → onExtState 전용 핸들러로 라우팅', () => {
    const { router, inject } = setup();
    const extState = vi.fn();
    const ext = vi.fn();
    const chat = vi.fn();
    router.onExtState(extState);
    router.onExtensions(ext);
    router.onChat(chat);
    inject({ type: 'ext_state_changed', name: 'kma' });
    expect(extState).toHaveBeenCalledTimes(1);
    expect(extState.mock.calls[0][0]).toMatchObject({ type: 'ext_state_changed', name: 'kma' });
    expect(ext).not.toHaveBeenCalled();
    expect(chat).not.toHaveBeenCalled();
    router.close();
  });
});
