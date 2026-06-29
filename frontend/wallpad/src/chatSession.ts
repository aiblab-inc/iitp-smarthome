// frontend/wallpad/src/chatSession.ts
// chat 호출 세션(§2-1·auth.md §2.9) — 이름+PIN → /api/wallpad/chat-auth → OTT → 새 user WS first-auth.
// PIN 토큰 refresh 없음 → 만료=세션 종료(재인증 불가). device WS 와 분리된 두 번째 소켓.
import { createWSRouter, createDeviceStore, type WSRouter, type WSChatMsg } from '@omnihub/ui';
import { apiGet, getClientToken } from './wallpadAuth';

const WS_URL = `${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}/ws`;

export interface Member { id: string; name: string; }

export class PinError extends Error {
  code: string; status: number;
  constructor(code: string, status: number, message: string) { super(message); this.code = code; this.status = status; }
}

export async function fetchMembers(): Promise<Member[]> {
  const r = await apiGet<{ members: Member[] }>('/api/wallpad/members');
  return r.members ?? [];
}

async function chatAuth(userId: string, pin: string): Promise<string> {
  const token = await getClientToken();
  const res = await fetch('/api/wallpad/chat-auth', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
    body: JSON.stringify({ user_id: userId, pin }),
  });
  if (res.ok) return ((await res.json()) as { token: string }).token;
  let code = 'chat_auth_failed', message = `chat-auth → ${res.status}`;
  try { const b = (await res.json()) as { error?: string; message?: string }; code = b.error ?? code; message = b.message ?? message; } catch { /* non-JSON */ }
  throw new PinError(code, res.status, message);
}

export async function openChatSession(opts: {
  userId: string; pin: string;
  onChat: (m: WSChatMsg) => void;
  onClosed: () => void;
}): Promise<{ router: WSRouter; sessionId: string }> {
  const ott = await chatAuth(opts.userId, opts.pin);   // throws PinError on PIN failure
  const sessionId = `wp-${crypto.randomUUID()}`;
  const store = createDeviceStore(); // user WS device_state 미사용(드로어=chat 전용)이나 라우터 계약상 필요
  const router = createWSRouter({
    url: WS_URL,
    store,
    authenticate: async (ws) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'auth', token: ott })); // OTT(0-dot) → user 세션
    },
    onConnectedChange: (c) => { if (!c) opts.onClosed(); }, // 만료/끊김 → 종료(재인증 불가)
    // reauthMs 미설정 — PIN 토큰 refresh 없음 → 만료 시 onClosed.
  });
  router.onChat(opts.onChat);
  return { router, sessionId };
}
