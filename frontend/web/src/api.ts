// 인증 REST 헬퍼 — authClient.fetchWithStepUp 으로 호출한다(§11-1). SDK 가 현재 access 토큰을 주입하고,
// 403 insufficient_scope(critical) 시 onStepUp→elevate→1회 재시도를 자동 처리한다(앱은 호출만).
import { authClient } from './auth';

const JSON_HEADERS = { 'Content-Type': 'application/json' };

export async function apiGet<T>(path: string): Promise<T> {
  const res = await authClient.fetchWithStepUp(path);
  if (!res.ok) throw new Error(`GET ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}

export async function apiPost<T>(path: string, body: unknown): Promise<T> {
  const res = await authClient.fetchWithStepUp(path, { method: 'POST', headers: JSON_HEADERS, body: JSON.stringify(body) });
  if (!res.ok) throw new Error(`POST ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}

export async function apiPut<T>(path: string, body: unknown): Promise<T> {
  const res = await authClient.fetchWithStepUp(path, { method: 'PUT', headers: JSON_HEADERS, body: JSON.stringify(body) });
  if (!res.ok) throw new Error(`PUT ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}

export async function apiPatch<T>(path: string, body: unknown): Promise<T> {
  const res = await authClient.fetchWithStepUp(path, { method: 'PATCH', headers: JSON_HEADERS, body: JSON.stringify(body) });
  if (!res.ok) throw new Error(`PATCH ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}

export async function apiDelete<T>(path: string): Promise<T> {
  const res = await authClient.fetchWithStepUp(path, { method: 'DELETE' });
  if (!res.ok) throw new Error(`DELETE ${path} → ${res.status}`);
  return res.json() as Promise<T>;
}
