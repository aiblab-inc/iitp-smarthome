// 인증 상태 컨텍스트 — 토큰의 단일 소유자는 SDK(authClient). 컨텍스트는 SDK 상태를 비추기만 하고
// 별도 localStorage 키를 두지 않는다(floorplan space_id 때 겪은 dual-owner desync 회피).
import { createContext, useContext, useEffect, useState, useCallback, type ReactNode } from 'react';
import type { UserProfile } from '@aiblab/auth-browser-sdk';
import { authClient, decodeScopes, hasAdminScope, isResident } from './auth';

interface AuthState {
  loading: boolean;            // 초기 부트스트랩(토큰 복원) 진행 중
  token: string | null;
  user: UserProfile | null;
  scopes: string[];
  isAuthed: boolean;
  isAdmin: boolean;
  isResident: boolean;
  refresh: () => Promise<void>; // 로그인/로그아웃 직후 SDK 상태 재동기화
  logout: () => Promise<void>;
}

const Ctx = createContext<AuthState | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [loading, setLoading] = useState(true);
  const [token, setToken] = useState<string | null>(null);
  const [user, setUser] = useState<UserProfile | null>(null);

  const refresh = useCallback(async () => {
    const t = await authClient.getAccessToken().catch(() => null);
    let u = await authClient.getCachedUser().catch(() => null);
    // 캐시에 프로필이 없으면(로그인 직후 등) 서버에서 1회 조회 — 상단 내비 사용자명이 "사용자"로 폴백되는 것 방지.
    if (!u && t) u = await authClient.fetchMe().catch(() => null);
    setToken(t);
    setUser(u);
  }, []);

  useEffect(() => {
    // 부팅 1회는 restoreSession() — refresh token 이 httpOnly 쿠키라 스토리지로 로그인 여부를 판정할 수
    // 없고, 캐시된 access token 이 신선해도 쿠키(세션)가 죽었을 수 있어 반드시 서버 왕복으로 복원한다.
    (async () => {
      const u = await authClient.restoreSession().catch(() => null);
      setUser(u);
      setToken(u ? await authClient.getAccessToken().catch(() => null) : null);
    })().finally(() => setLoading(false));
  }, []);

  const logout = useCallback(async () => {
    try {
      await authClient.logout();
    } finally {
      setToken(null);
      setUser(null);
    }
  }, []);

  const scopes = decodeScopes(token);
  const value: AuthState = {
    loading,
    token,
    user,
    scopes,
    isAuthed: !!token,
    isAdmin: hasAdminScope(scopes),
    isResident: isResident(scopes),
    refresh,
    logout,
  };
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useAuth(): AuthState {
  const v = useContext(Ctx);
  if (!v) throw new Error('useAuth must be used within <AuthProvider>');
  return v;
}
