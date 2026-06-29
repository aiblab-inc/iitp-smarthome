// critical 승격(step-up) 컨트롤러 — aib-auth SDK onStepUp(비-React) ↔ StepUpModal(React) 브리지.
// SDK 가 403 insufficient_scope(또는 401 assurance)를 가로채면 onStepUp(ctx)=stepUp.request(ctx) 호출 →
// 모달이 자격(비밀번호/MFA/패스키)을 받아 resolve → SDK 가 elevate→원요청 재시도. null=취소.
import type { StepUpContext, StepUpResolution } from '@aiblab/auth-browser-sdk';

type Pending = { ctx: StepUpContext; resolve: (r: StepUpResolution | null) => void };

let pending: Pending | null = null;
const listeners = new Set<() => void>();
const emit = () => listeners.forEach((l) => l());

export const stepUp = {
  /** SDK onStepUp 핸들러 — 모달이 자격을 줄 때까지 대기. 중복 챌린지는 이전 것 취소. */
  request(ctx: StepUpContext): Promise<StepUpResolution | null> {
    if (pending) { const p = pending; pending = null; p.resolve(null); }
    return new Promise((resolve) => { pending = { ctx, resolve }; emit(); });
  },
  /** 현재 대기 중인 챌린지(없으면 null) — useSyncExternalStore snapshot. */
  getSnapshot: (): Pending | null => pending,
  /** 모달이 자격(또는 취소 null)을 확정. */
  resolve(r: StepUpResolution | null) {
    const p = pending;
    pending = null;
    emit();
    p?.resolve(r);
  },
  subscribe(l: () => void) {
    listeners.add(l);
    return () => { listeners.delete(l); };
  },
};
