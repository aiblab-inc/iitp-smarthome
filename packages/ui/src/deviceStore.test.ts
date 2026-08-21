import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { createDeviceStore } from './deviceStore';

// createDeviceStore 는 §8 낙관·롤백·타임아웃 머신. 훅(useDeviceStore)은 제외 — 순수 스토어만.
describe('createDeviceStore', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  const K = (s: ReturnType<typeof createDeviceStore>) => s.key('n1', 1, 6, 'onOff');

  it('optimistic 은 즉시 값을 반영하고 rollbackMs 후 이전 값으로 복원한다', () => {
    const store = createDeviceStore();
    const k = K(store);
    // 서버 확정 baseline = false
    store.applyServer('n1', 1, 6, 'onOff', false);
    expect(store.getSnapshot()[k]).toBe(false);

    store.optimistic('n1', 1, 6, 'onOff', true, 2000);
    expect(store.getSnapshot()[k]).toBe(true); // 즉시 반영

    vi.advanceTimersByTime(1999);
    expect(store.getSnapshot()[k]).toBe(true); // 아직 롤백 전
    vi.advanceTimersByTime(1);
    expect(store.getSnapshot()[k]).toBe(false); // 이전 값 복원
  });

  it('applyServer 는 pending 롤백 타이머를 취소하고 서버값을 확정한다', () => {
    const store = createDeviceStore();
    const k = K(store);
    store.applyServer('n1', 1, 6, 'onOff', false);

    store.optimistic('n1', 1, 6, 'onOff', true, 2000);
    expect(store.getSnapshot()[k]).toBe(true);

    // 서버 확정 도착 → 롤백 취소
    store.applyServer('n1', 1, 6, 'onOff', true);
    expect(store.getSnapshot()[k]).toBe(true);

    // 롤백 타이머가 발화해도 값이 뒤집히면 안 됨
    vi.advanceTimersByTime(5000);
    expect(store.getSnapshot()[k]).toBe(true);
  });

  // F6 회귀(핵심): 서버확정 off 상태에서 optimistic(on)→pending 중 다시 optimistic(off) 연타.
  // 롤백 발화 시 최초 서버값(false)로 복원돼야 한다 — 직전 낙관값(on)으로 오염되면 안 됨.
  // `existing ? existing.prev : state[k]` 로직이 이를 막는다(수정 전 `state[k]` 무조건 캡처면 실패).
  it('F6: 낙관 연타 시 롤백 기준값이 최초 서버확정값을 승계한다(직전 낙관값 오염 방지)', () => {
    const store = createDeviceStore();
    const k = K(store);
    store.applyServer('n1', 1, 6, 'onOff', false); // 최초 서버확정 = false

    store.optimistic('n1', 1, 6, 'onOff', true, 2000); // 1차 낙관: false→true (pending.prev=false)
    expect(store.getSnapshot()[k]).toBe(true);

    vi.advanceTimersByTime(500);
    // 2차 낙관(연타): 현재 state[k]=true 이지만 롤백 기준은 최초 pending.prev(false)를 승계해야 함
    store.optimistic('n1', 1, 6, 'onOff', false, 2000);
    expect(store.getSnapshot()[k]).toBe(false);

    // 롤백 발화 → 최초 서버값 false 로 복원(직전 낙관값 true 로 오염되면 안 됨)
    vi.advanceTimersByTime(2000);
    expect(store.getSnapshot()[k]).toBe(false);
  });

  it('onRollback 콜백은 롤백 발화 시 호출된다', () => {
    const store = createDeviceStore();
    const cb = vi.fn();
    store.applyServer('n1', 1, 6, 'onOff', false);
    store.optimistic('n1', 1, 6, 'onOff', true, 1000, cb);
    expect(cb).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1000);
    expect(cb).toHaveBeenCalledTimes(1);
  });

  it('applyServer 로 확정되면 onRollback 은 호출되지 않는다', () => {
    const store = createDeviceStore();
    const cb = vi.fn();
    store.optimistic('n1', 1, 6, 'onOff', true, 1000, cb);
    store.applyServer('n1', 1, 6, 'onOff', true);
    vi.advanceTimersByTime(2000);
    expect(cb).not.toHaveBeenCalled();
  });
});

describe('PENDING 스냅샷 — §8 조작 잠금의 관측 지점', () => {
  it('pending 없으면 항상 같은 빈 집합(identity 안정 — useSyncExternalStore 무한 리렌더 방지)', () => {
    const s = createDeviceStore();
    const a = s.getPending();
    s.applyServer('n', 1, 6, 'onOff', true);      // pending 과 무관한 확정
    expect(s.getPending()).toBe(a);
    expect(a.size).toBe(0);
  });

  it('optimistic 이 키를 pending 에 넣고, 서버 확정이 뺀다', () => {
    const s = createDeviceStore();
    s.optimistic('n', 1, 8, 'currentLevel', 128, 2000);
    expect(s.getPending().has('n:1:8:currentLevel')).toBe(true);
    s.applyServer('n', 1, 8, 'currentLevel', 128);
    expect(s.getPending().has('n:1:8:currentLevel')).toBe(false);
  });

  it('롤백 타임아웃도 pending 을 비운다', () => {
    vi.useFakeTimers();
    const s = createDeviceStore();
    s.optimistic('n', 1, 8, 'currentLevel', 128, 2000);
    expect(s.getPending().size).toBe(1);
    vi.advanceTimersByTime(2000);
    expect(s.getPending().size).toBe(0);
    vi.useRealTimers();
  });

  it('pending 이 바뀌면 구독자가 통지받는다(잠금 UI 갱신)', () => {
    const s = createDeviceStore();
    let hits = 0;
    s.subscribe(() => { hits += 1; });
    s.optimistic('n', 1, 8, 'currentLevel', 128, 2000);
    expect(hits).toBeGreaterThan(0);
    expect(s.getPending().size).toBe(1);
  });
});
