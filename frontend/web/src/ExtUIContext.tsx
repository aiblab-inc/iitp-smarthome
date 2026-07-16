// 확장 전용 UI 발견·동기 중앙화(D32, §11-5-ui). 셸 하위 단일 Provider 가 소유:
// 발견 = GET /api/extensions(라이프사이클 목록)에서 actual=running 확장을 골라 확장별
// GET /api/extensions/{name}/ui 프로브(404=UI 미선언 → 제외). 라이브 동기 = WS 두 레인 —
// extensions_changed(라이프사이클 변화 → 재발견)·ext_state_changed(슬롯 데이터 변화 → 해당 확장만 refetch).
// 소비처 = Shell 내비 진입점·홈 glance 위젯·/ext/{name} 풀페이지(전부 이 단일 소스를 읽음).
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import type { ExtUIResponse } from '@omnihub/ui';
import { apiGet } from './api';
import { useWS } from './WSContext';

interface ExtSnapshot { actual?: string }

export interface ExtUIApi {
  /** running + ui 선언 확장(발견 순). 내비·홈 위젯·풀페이지 공용. */
  entries: ExtUIResponse[];
  loading: boolean;
}

const Ctx = createContext<ExtUIApi | null>(null);

async function probeUI(name: string): Promise<ExtUIResponse | null> {
  try {
    return await apiGet<ExtUIResponse>(`/api/extensions/${encodeURIComponent(name)}/ui`);
  } catch {
    return null; // 404(UI 미선언·정지 직후 레이스)·일시 오류 = 진입점 미노출(다음 신호에 재발견)
  }
}

export function ExtUIProvider({ children }: { children: ReactNode }) {
  const [entries, setEntries] = useState<ExtUIResponse[]>([]);
  const [loading, setLoading] = useState(true);
  const { onExtensions, onExtState } = useWS();
  const entriesRef = useRef(entries);
  entriesRef.current = entries;
  // 재발견 경합 가드 — 마지막 요청만 반영(연속 extensions_changed 대비)
  const genRef = useRef(0);

  const discover = async () => {
    const gen = ++genRef.current;
    try {
      const list = await apiGet<Record<string, ExtSnapshot>>('/api/extensions');
      const running = Object.entries(list)
        .filter(([, s]) => s?.actual === 'running')
        .map(([name]) => name)
        .sort();
      const probed = await Promise.all(running.map(probeUI));
      if (genRef.current !== gen) return;
      setEntries(probed.filter((e): e is ExtUIResponse => e !== null));
    } catch {
      if (genRef.current !== gen) return;
      setEntries([]);
    } finally {
      if (genRef.current === gen) setLoading(false);
    }
  };

  useEffect(() => {
    void discover();
    const offLifecycle = onExtensions(() => void discover());
    const offState = onExtState((m) => {
      // 추적 중인 확장 = 그 확장만 refetch(슬롯 데이터 갱신). 미추적 = 재발견(늦게 running 된 확장 흡수).
      if (!entriesRef.current.some((e) => e.name === m.name)) { void discover(); return; }
      void probeUI(m.name).then((fresh) => {
        if (!fresh) return;
        setEntries((prev) => prev.map((e) => (e.name === fresh.name ? fresh : e)));
      });
    });
    return () => { offLifecycle(); offState(); };
    // onExtensions/onExtState 는 WSProvider 수명 동안 안정(useMemo) — 셸 마운트 1회 배선
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [onExtensions, onExtState]);

  return <Ctx.Provider value={{ entries, loading }}>{children}</Ctx.Provider>;
}

export function useExtUI(): ExtUIApi {
  const v = useContext(Ctx);
  if (!v) throw new Error('useExtUI must be used within <ExtUIProvider>');
  return v;
}
