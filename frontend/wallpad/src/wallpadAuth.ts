// 월패드 baseline 인증(auth.md §2.1) — secret 미보유. Gateway 네트워크-게이트 브로커에서 client 토큰 수령.
// 이 토큰을 WS in-band(④[B])·REST Bearer 공용으로 쓴다. /internal 미접근. PIN 위임은 별도(chatSession.ts).
let cached: { token: string; expMs: number } | null = null;
let inflight: Promise<string> | null = null;

export async function getClientToken(): Promise<string> {
  if (cached && Date.now() < cached.expMs - 60_000) return cached.token;
  if (inflight) return inflight;
  inflight = (async () => {
    const res = await fetch('/api/wallpad/bootstrap-token'); // 키리스·네트워크 게이트(secret 미전송)
    if (!res.ok) throw new Error(`bootstrap-token → ${res.status}`);
    const j = (await res.json()) as { access_token: string; expires_in: number };
    cached = { token: j.access_token, expMs: Date.now() + j.expires_in * 1000 };
    return cached.token;
  })();
  try {
    return await inflight;
  } finally {
    inflight = null;
  }
}

async function authedFetch(path: string, init?: RequestInit): Promise<Response> {
  const token = await getClientToken();
  return fetch(path, { ...init, headers: { ...(init?.headers ?? {}), Authorization: `Bearer ${token}` } });
}

export async function apiGet<T>(path: string): Promise<T> {
  const res = await authedFetch(path);
  if (!res.ok) throw new Error(`GET ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}
export async function apiPost<T>(path: string, body: unknown): Promise<T> {
  const res = await authedFetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  if (!res.ok) throw new Error(`POST ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}
export async function apiPatch<T>(path: string, body: unknown): Promise<T> {
  const res = await authedFetch(path, { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  if (!res.ok) throw new Error(`PATCH ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}
export async function apiDelete(path: string): Promise<void> {
  const res = await authedFetch(path, { method: 'DELETE' });
  if (!res.ok) throw new Error(`DELETE ${path} → ${res.status}`);
}
