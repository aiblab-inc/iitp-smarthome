// M8 system (`/admin/system`) — 시스템 상태·진단 화면(§11-10 M8, admin 상세). **read-only(쓰기 0)**.
// 5섹션: ① 코어 서비스 헬스(resident) · ② 컨테이너 재시작 텔레메트리(admin:*, crash-loop) ·
// ③ 확장 actual/config_version(resident) · ④ S2S 클라이언트 정적 목록(secret 비노출 §11-4) ·
// ⑤ 내 WS 연결상태. 섹션별 독립 fetch — 실패는 해당 섹션만 degrade(admin:* 결여 시 ②만 403).
// 확장 섹션 ③은 WS extensions_changed 를 silent 구독해 라이브 갱신(M9 동형). 헬스①·컨테이너②는
// WS 이벤트가 없어 마운트 + 수동 새로고침으로만 갱신한다.
import { useCallback, useEffect, useState } from 'react';
import { apiGet } from '../api';
import { useWS } from '../WSContext';

type Overall = 'healthy' | 'degraded' | 'down' | 'unknown';
interface Health { services: Record<string, boolean>; overall: Overall }
interface Container { name: string; restart_count: number; last_exit_code: number; last_failed_at: string; state: string; crash_loop: boolean }
interface Containers { supervisor_reachable: boolean; containers: Container[] }
interface ExtSnapshot { status?: string; desired?: string; actual?: string; config_version?: number }
type Extensions = Record<string, ExtSnapshot>;

// S2S 클라이언트 = 세대 고정 집합(§11-4 — SEED_FILE bootstrap 전담, 세대주 미변경). secret 비노출 ·
// liveness 미측정 → "configured" 표시일 뿐 상태 인디케이터 없음(측정 안 하는 상태를 암시하지 않음).
const S2S_CLIENTS: { id: string; role: string }[] = [
  { id: 'gateway-s2s', role: 'Gateway 코어 (impersonation ceiling)' },
  { id: 'wallpad-s2s', role: '월패드 단말 (1대)' },
];

const OVERALL_KO: Record<Overall, string> = { healthy: '정상', degraded: '일부 저하', down: '다운', unknown: '알 수 없음' };

// last_failed_at = RFC3339 string. 미종료는 zero-time("0001-…") 또는 빈 문자열 → "—".
function fmtFailedAt(s: string): string {
  if (!s || s.startsWith('0001')) return '—';
  const t = Date.parse(s);
  return Number.isNaN(t) ? s : new Date(t).toLocaleString();
}

// 섹션 상태 — 로딩/에러를 데이터와 함께 추적(섹션별 독립 degrade).
type Sec<T> = { data: T | null; loading: boolean; error: boolean };
const initSec = <T,>(): Sec<T> => ({ data: null, loading: true, error: false });

export function SystemAdmin() {
  const ws = useWS();
  const [health, setHealth] = useState<Sec<Health>>(initSec);
  const [containers, setContainers] = useState<Sec<Containers>>(initSec);
  const [extensions, setExtensions] = useState<Sec<Extensions>>(initSec);

  // 확장 섹션 refetch. silent=true(WS 트리거) 는 로딩 플래시·에러 degrade 없이 표만 in-place 갱신
  // (전이 실패 시 직전 데이터 보존). silent=false(마운트·수동 새로고침) 는 로딩/에러 표시.
  const loadExtensions = useCallback((silent = false) => {
    if (!silent) setExtensions({ data: null, loading: true, error: false });
    apiGet<Extensions>('/api/extensions')
      .then((d) => setExtensions({ data: d, loading: false, error: false }))
      .catch(() => { if (!silent) setExtensions({ data: null, loading: false, error: true }); });
  }, []);

  const loadAll = useCallback(() => {
    const fetchInto = <T,>(path: string, set: (s: Sec<T>) => void) => {
      set({ data: null, loading: true, error: false });
      apiGet<T>(path)
        .then((d) => set({ data: d, loading: false, error: false }))
        .catch(() => set({ data: null, loading: false, error: true }));
    };
    fetchInto<Health>('/api/health/services', setHealth);
    fetchInto<Containers>('/api/admin/system/containers', setContainers);
    loadExtensions();
  }, [loadExtensions]);

  useEffect(() => { loadAll(); }, [loadAll]);

  // WS extensions_changed → 확장 섹션만 silent refetch(라이브 진단, M9 동형·read-only). 컨테이너·헬스는
  // WS 이벤트가 없어 수동 새로고침 유지. 구독 해제는 onExtensions 반환 cleanup.
  useEffect(() => ws.onExtensions(() => loadExtensions(true)), [ws, loadExtensions]);

  const extEntries = extensions.data ? Object.entries(extensions.data) : [];

  return (
    <div className="admin-screen">
      <div className="admin-head">
        <h2>시스템 상태</h2>
        <button className="btn-cta" onClick={loadAll}>새로고침</button>
      </div>
      <p className="admin-note">읽기 전용 진단 — 코어/확장 서비스 헬스, 컨테이너 재시작, S2S 클라이언트.</p>

      {/* ① 코어 서비스 헬스 */}
      <section className="sys-section">
        <div className="sys-section-head">
          <h3>코어 서비스</h3>
          {health.data && <span className={`sys-badge sys-overall-${health.data.overall}`}>{OVERALL_KO[health.data.overall]}</span>}
        </div>
        {health.loading ? <p className="list-dim">불러오는 중…</p>
          : health.error || !health.data ? <p className="sys-degrade">헬스를 불러오지 못했습니다.</p>
          : (
            <div className="sys-chips">
              {Object.entries(health.data.services).sort(([a], [b]) => a.localeCompare(b)).map(([name, up]) => (
                <span key={name} className={`sys-chip ${up ? 'up' : 'down'}`}>
                  <span className="sys-dot" /> {name}
                </span>
              ))}
            </div>
          )}
      </section>

      {/* ② 컨테이너 재시작 텔레메트리 (admin:*) */}
      <section className="sys-section">
        <div className="sys-section-head"><h3>컨테이너 재시작</h3></div>
        {containers.loading ? <p className="list-dim">불러오는 중…</p>
          : containers.error || !containers.data ? <p className="sys-degrade">컨테이너 상태를 불러오지 못했습니다 (admin:* 권한 필요).</p>
          : !containers.data.supervisor_reachable ? <p className="sys-degrade err">Supervisor 다운 — 컨테이너 텔레메트리를 읽을 수 없습니다.</p>
          : containers.data.containers.length === 0 ? <p className="list-dim">표시할 컨테이너가 없습니다.</p>
          : (
            <table className="sys-table">
              <thead><tr><th>이름</th><th>상태</th><th>재시작</th><th>마지막 종료코드</th><th>마지막 실패</th></tr></thead>
              <tbody>
                {containers.data.containers.map((c) => (
                  <tr key={c.name} className={c.crash_loop ? 'sys-row-alert' : ''}>
                    <td>{c.name}</td>
                    <td>{c.state}{c.crash_loop && <span className="sys-badge sys-badge-alert">crash-loop</span>}</td>
                    <td className="sys-num">{c.restart_count}</td>
                    <td className="sys-num">{c.last_exit_code === 0 ? '—' : c.last_exit_code}</td>
                    <td>{fmtFailedAt(c.last_failed_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
      </section>

      {/* ③ 확장 상태 */}
      <section className="sys-section">
        <div className="sys-section-head"><h3>확장 서비스</h3></div>
        {extensions.loading ? <p className="list-dim">불러오는 중…</p>
          : extensions.error || !extensions.data ? <p className="sys-degrade">확장 상태를 불러오지 못했습니다.</p>
          : extEntries.length === 0 ? <p className="list-dim">등록된 확장이 없습니다.</p>
          : (
            <table className="sys-table">
              <thead><tr><th>이름</th><th>상태</th><th>희망</th><th>실제</th><th>config_ver</th></tr></thead>
              <tbody>
                {extEntries.sort(([a], [b]) => a.localeCompare(b)).map(([name, e]) => (
                  <tr key={name}>
                    <td>{name}</td>
                    <td><span className={`sys-badge sys-ext-${e.status ?? 'unknown'}`}>{e.status ?? '—'}</span></td>
                    <td>{e.desired ?? '—'}</td>
                    <td>{e.actual ?? '—'}</td>
                    <td className="sys-num">{e.config_version ?? '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
      </section>

      {/* ④ S2S 클라이언트 (정적·secret 비노출) */}
      <section className="sys-section">
        <div className="sys-section-head"><h3>S2S 클라이언트</h3></div>
        <table className="sys-table">
          <thead><tr><th>client_id</th><th>역할</th><th>secret</th></tr></thead>
          <tbody>
            {S2S_CLIENTS.map((c) => (
              <tr key={c.id}><td>{c.id}</td><td>{c.role}</td><td className="list-dim">비노출 (SEED_FILE 고정)</td></tr>
            ))}
          </tbody>
        </table>
      </section>

      {/* ⑤ 내 WS 연결상태 */}
      <section className="sys-section">
        <div className="sys-section-head"><h3>내 WebSocket</h3></div>
        <span className={`sys-chip ${ws.connected ? 'up' : 'down'}`}>
          <span className="sys-dot" /> {ws.connected ? '연결됨' : '끊김'}
        </span>
      </section>
    </div>
  );
}
