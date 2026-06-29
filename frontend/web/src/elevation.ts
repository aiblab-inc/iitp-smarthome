// critical 승격 상태 폴링(§11-1 5분 카운트다운 배지). 승격은 SDK 내부에서 일어나(elevate→스토리지
// 토큰 교체) AuthContext.token 은 로그인 시점 고정이라 stale → 배지는 스토리지 토큰을 직접 폴링한다.
// 승격 마커 = 토큰 scopes 에 omnihub:critical(평시 토큰엔 없음, Gateway 가 challenge 로 요구→elevate 부여).
// 잔여 = JWT exp(= 승격 창 종료). 만료 시각이 지나면 null → 배지 자동 숨김(요청 없이도).
import { useEffect, useState } from 'react';
import { authClient, decodeScopes, decodeExp } from './auth';

const CRITICAL_SCOPE = 'omnihub:critical';

// 현재 스토리지 토큰 기준 승격 잔여 초. 비승격/만료/토큰없음 = null.
export async function readElevationSeconds(): Promise<number | null> {
  const token = await authClient.getAccessToken().catch(() => null);
  if (!token) return null;
  if (!decodeScopes(token).includes(CRITICAL_SCOPE)) return null;
  const exp = decodeExp(token);
  if (exp == null) return null;
  const remaining = exp - Math.floor(Date.now() / 1000);
  return remaining > 0 ? remaining : null;
}

// 승격 잔여 초(없으면 null). 1초 폴링이지만 값이 바뀔 때만 리렌더(비승격 시 무비용).
export function useElevationSeconds(): number | null {
  const [secs, setSecs] = useState<number | null>(null);
  useEffect(() => {
    let alive = true;
    const tick = async () => {
      const r = await readElevationSeconds();
      if (alive) setSecs((prev) => (prev === r ? prev : r));
    };
    tick();
    const id = window.setInterval(tick, 1000);
    const onFocus = () => { void tick(); };
    window.addEventListener('focus', onFocus);
    return () => {
      alive = false;
      window.clearInterval(id);
      window.removeEventListener('focus', onFocus);
    };
  }, []);
  return secs;
}
