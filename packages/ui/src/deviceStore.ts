// 헤드리스 디바이스 상태 스토어 (frontend.md §11-6 항목3 R1 — 로직 공유 / 인스턴스 앱 소유).
// §8 ICD 낙관·롤백·타임아웃 머신. 키 = `node_id:ep:cl:attribute` (cluster 포함 — measuredValue 처럼
// 여러 클러스터가 같은 속성명을 쓰는 충돌 방지). 위젯은 dumb(state in / intent out).
import { useSyncExternalStore } from 'react';
import type { DeviceStateMap } from './types';

type Listener = () => void;
type StateVal = boolean | number | null;

export interface DeviceStore {
  getSnapshot: () => DeviceStateMap;
  subscribe: (l: Listener) => () => void;
  /** 서버 확정 상태(WS device_state). 해당 키의 pending 롤백을 취소하고 값을 확정한다. */
  applyServer: (nodeId: string, ep: number, cl: number, attribute: string, value: StateVal) => void;
  /** 사용자 직접조작(낙관). 즉시 반영 + rollbackMs 내 서버 확정 없으면 이전 값 복원. */
  optimistic: (
    nodeId: string,
    ep: number,
    cl: number,
    attribute: string,
    value: StateVal,
    rollbackMs: number,
    onRollback?: () => void
  ) => void;
  /** 다건 일괄 반영(이미 키가 만들어진 맵). */
  setMany: (entries: DeviceStateMap) => void;
  key: (nodeId: string, ep: number, cl: number, attribute: string) => string;
  /**
   * 서버 확정 대기 중(PENDING)인 키 집합 — §8 "PENDING 동안 조작 영역 잠금"의 관측 지점.
   * 반환값은 **캐시된 불변 스냅샷**이라 pending 이 실제로 바뀔 때만 identity 가 바뀐다
   * (useSyncExternalStore 는 매 호출 새 객체를 받으면 무한 리렌더로 터진다).
   */
  getPending: () => ReadonlySet<string>;
}

export function createDeviceStore(): DeviceStore {
  let state: DeviceStateMap = {};
  const pending = new Map<string, { prev: StateVal | undefined; timer: ReturnType<typeof setTimeout> }>();
  const listeners = new Set<Listener>();
  const emit = () => listeners.forEach((l) => l());
  const key = (nodeId: string, ep: number, cl: number, attribute: string) => `${nodeId}:${ep}:${cl}:${attribute}`;

  // pending 의 관측용 사본. 빈 집합은 상수 하나를 재사용해, "pending 없음"이 계속되는 동안
  // identity 가 흔들리지 않게 한다(구독자 무의미 리렌더 방지).
  const EMPTY: ReadonlySet<string> = new Set();
  let pendingSnap: ReadonlySet<string> = EMPTY;
  const syncPending = () => {
    pendingSnap = pending.size ? new Set(pending.keys()) : EMPTY;
  };

  return {
    key,
    getSnapshot: () => state,
    getPending: () => pendingSnap,
    subscribe: (l) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    applyServer(nodeId, ep, cl, attribute, value) {
      const k = key(nodeId, ep, cl, attribute);
      const p = pending.get(k);
      if (p) {
        clearTimeout(p.timer);
        pending.delete(k);
        syncPending();
      }
      state = { ...state, [k]: value };
      emit();
    },
    optimistic(nodeId, ep, cl, attribute, value, rollbackMs, onRollback) {
      const k = key(nodeId, ep, cl, attribute);
      const existing = pending.get(k);
      if (existing) clearTimeout(existing.timer);
      // 연타(pending 중 재호출) 시 롤백 기준은 최초 서버확정값 — 직전 낙관값이 아니라 기존 pending.prev 승계.
      const prev = existing ? existing.prev : state[k];
      state = { ...state, [k]: value };
      const timer = setTimeout(() => {
        state = { ...state, [k]: prev ?? null };
        pending.delete(k);
        syncPending();
        emit();
        onRollback?.();
      }, rollbackMs);
      pending.set(k, { prev, timer });
      syncPending();
      emit();
    },
    setMany(entries) {
      state = { ...state, ...entries };
      emit();
    },
  };
}

// React 바인딩 — useSyncExternalStore 로 스토어 구독(인스턴스는 앱이 소유, 훅만 공유).
export function useDeviceStore(store: DeviceStore): DeviceStateMap {
  return useSyncExternalStore(store.subscribe, store.getSnapshot);
}

/** PENDING 키 구독 — §8 조작 잠금용. 구독은 상태와 같은 리스너를 타므로 추가 배선이 없다. */
export function useDevicePending(store: DeviceStore): ReadonlySet<string> {
  return useSyncExternalStore(store.subscribe, store.getPending);
}
