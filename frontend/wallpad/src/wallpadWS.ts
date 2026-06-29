// frontend/wallpad/src/wallpadWS.ts
// device-baseline WS(§4·auth.md §2.1 ④[B]) — in-band client 토큰. chat 은 별도 user WS(chatSession.ts).
import { createWSRouter, type DeviceStore, type WSRouter } from '@omnihub/ui';
import { getClientToken } from './wallpadAuth';

const WS_URL = `${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}/ws`;
const REAUTH_MS = 14 * 60 * 1000; // baseline 은 silent 재인증 가능(같은 client 신원 갱신)

async function authWithClientToken(ws: WebSocket) {
  const token = await getClientToken(); // 2-dot JWT → Gateway VerifyServiceToken → resident 기기세션
  if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'auth', token }));
}

export function createBaselineWS(store: DeviceStore, onConnectedChange: (c: boolean) => void): WSRouter {
  return createWSRouter({
    url: WS_URL,
    store,
    authenticate: authWithClientToken,
    onConnectedChange,
    reauthMs: REAUTH_MS,
    onReauth: authWithClientToken,
  });
}
