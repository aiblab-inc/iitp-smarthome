// M9 extensions (`/admin/extensions`) — master-detail 상세 패널(§11-10 M9, 공통패턴 ① 예외).
// 좌 마스터 목록(상태배지·config_version) + 우 상세(정보·env_schema 구동 config 폼·라이프사이클).
// 실시간 = WS extensions_changed 구독(§11-5, removed:true→제거). remove=critical(전역 인터셉터 승격).
// "확장 추가" = 수동 entry JSON 입력(① §11-5, POST /api/extensions→Supervisor.AddCatalogEntry,
//   구현 완료 2026-06-29). 외부 카탈로그 URL fetch(②)만 forward-spec(post-MVP).
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { apiGet, apiPost, apiPut, apiDelete } from '../api';
import { useWS } from '../WSContext';
import { useToasts } from '../components/toast';

// 목록 스냅샷(sys:extensions 1-hop): status 배지 + config_version.
interface ExtSnapshot { status?: string; desired?: string; actual?: string; config_version?: number }
type ExtList = Record<string, ExtSnapshot>;

// env_schema 항목 — 검증분(required/type/enum) + 표시분(label/description, 검증 비관여·선택).
interface EnvField { required?: boolean; type?: string; enum?: string[]; label?: string; description?: string }
interface Catalog {
  description?: string;
  env_schema?: Record<string, EnvField>;
  version?: string;
  image_url?: string;
}
// 정적 manifest(비-게이팅 정보 표시 — tools/events/context). display-only.
interface Manifest {
  tools?: { name?: string }[];
  events?: { type?: string }[];
  context_contributions?: { section_title?: string }[];
}
interface ExtDetail {
  name: string;
  catalog?: Catalog;
  env_values?: Record<string, string>;
  state?: string;
  config_version?: number;
  manifest?: Manifest;
}

// 카탈로그 엔트리(추가 입력 단위) — seed *.json 의 entry 객체. name/image_url/env_schema/manifest top-level.
interface CatalogEntry {
  name?: string;
  version?: string;
  image_url?: string;
  description?: string;
  env_schema?: Record<string, EnvField>;
  manifest?: Manifest;
}

const ENABLED_STATES = new Set(['enabled', 'running']);
// supervisor Enable(manager.Enable)이 기동 허용하는 상태 = validated·disabled·failed.
// failed 는 아래 별도 재시도 분기라, 활성화 버튼 enable 조건은 validated·disabled.
// (disabled 는 env 가 이미 provision 된 상태 → 재저장 없이 바로 켜짐. 'validated'만 허용하면 불필요 재저장 강제.)
const ENABLE_OK = new Set(['validated', 'disabled']);

export function ExtensionsAdmin() {
  const ws = useWS();
  const [list, setList] = useState<ExtList | null>(null);
  const [listError, setListError] = useState(false);
  const [selected, setSelected] = useState<string | null>(null);
  const [detail, setDetail] = useState<ExtDetail | null>(null);
  const [envForm, setEnvForm] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [showAdd, setShowAdd] = useState(false);
  const [addJson, setAddJson] = useState('');
  const [addError, setAddError] = useState<string | null>(null);
  const { push } = useToasts();
  // 선택 추적 ref — loadDetail 응답 도착 시 현재 선택과 대조(A→B 빠른 전환 시 늦게 온 A 응답이
  // B 선택 상태의 detail/envForm 을 오염시켜 A env 를 B config 로 저장하는 레이스 차단).
  const selectedRef = useRef<string | null>(null);
  useEffect(() => { selectedRef.current = selected; }, [selected]);

  // 붙여넣은 entry JSON 파싱 프리뷰(name·image_url·env_schema·manifest 요약). 실패=null(프리뷰 없음).
  const addPreview = useMemo<CatalogEntry | null>(() => {
    if (!addJson.trim()) return null;
    try {
      const e = JSON.parse(addJson);
      return e && typeof e === 'object' && !Array.isArray(e) ? e : null;
    } catch { return null; }
  }, [addJson]);

  const loadList = useCallback(() =>
    apiGet<ExtList>('/api/extensions')
      .then((d) => { setList(d ?? {}); setListError(false); })
      .catch(() => setListError(true)), []);

  const loadDetail = useCallback((name: string) =>
    apiGet<ExtDetail>(`/api/extensions/${name}`)
      .then((d) => { if (name !== selectedRef.current) return; setDetail(d); setEnvForm({ ...(d.env_values ?? {}) }); })
      .catch(() => { if (name !== selectedRef.current) return; setDetail(null); push('err', '상세를 불러오지 못했습니다'); }), [push]);

  useEffect(() => { loadList(); }, [loadList]);

  // WS extensions_changed — 목록 동기 + 선택된 확장이면 상세 갱신. removed → 선택 해제.
  useEffect(() => ws.onExtensions((m) => {
    loadList();
    if (m.name === selected) {
      if (m.removed) { setSelected(null); setDetail(null); }
      else loadDetail(m.name);
    }
  }), [ws, selected, loadList, loadDetail]);

  const select = (name: string) => { setSelected(name); setDetail(null); loadDetail(name); };

  // 라이프사이클 — 호출만(SDK fetchWithStepUp 이 critical 자동 승격). 성공 후 WS 가 동기하지만 즉시성 위해 refetch 도.
  const lifecycle = async (verb: 'enable' | 'disable') => {
    if (!selected) return;
    setBusy(true);
    try { await apiPost(`/api/extensions/${selected}/${verb}`, {}); push('info', `${verb === 'enable' ? '활성화' : '비활성화'} 요청됨`); }
    catch { push('err', `${verb} 실패`); }
    finally { setBusy(false); }
  };

  const remove = async () => {
    if (!selected) return;
    if (!window.confirm(`확장 '${selected}' 을(를) 영구 삭제(deprovision — env·관리볼륨 영구 삭제)합니다. 계속할까요?`)) return;
    setBusy(true);
    try { await apiDelete(`/api/extensions/${selected}`); push('info', '삭제됨'); setSelected(null); setDetail(null); loadList(); }
    catch { push('err', '삭제 실패'); }
    finally { setBusy(false); }
  };

  // config 저장 = env 전체 셋 PUT(빈값=미적용). 응답 state/validation_msg 로 검증 결과 피드백.
  const saveConfig = async () => {
    if (!selected) return;
    setBusy(true);
    try {
      const r = await apiPut<{ state?: string; validation_msg?: string }>(`/api/extensions/${selected}/config`, { env: envForm });
      if (r.state === 'validation_failed') push('err', `검증 실패: ${r.validation_msg || '입력 확인'}`);
      else push('info', '설정 저장됨');
      loadDetail(selected);
    } catch { push('err', '설정 저장 실패'); }
    finally { setBusy(false); }
  };

  // 카탈로그 엔트리 추가 — body=entry JSON pass-through(POST /api/extensions). 클라 파싱 1차 검증,
  // 구조·중복 검증은 supervisor(400/409). 성공 후 명시적 loadList(WS 발행에 의존 안 함).
  const submitAdd = async () => {
    let entry: unknown;
    try { entry = JSON.parse(addJson); } catch { setAddError('JSON 파싱 실패 — 형식을 확인하세요.'); return; }
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) { setAddError('entry 는 JSON 객체여야 합니다.'); return; }
    setBusy(true); setAddError(null);
    try {
      await apiPost('/api/extensions', entry);
      push('info', `'${(entry as CatalogEntry).name ?? '확장'}' 추가됨`);
      setShowAdd(false); setAddJson('');
      loadList();
    } catch (e) {
      const msg = String(e);
      setAddError(msg.includes('409') ? '이미 같은 이름의 확장이 있습니다 (중복명).' : msg.includes('400') ? '엔트리 구조 위반 — name·version·image_url·manifest 를 확인하세요.' : '추가 실패.');
    } finally { setBusy(false); }
  };

  const entries = list ? Object.entries(list).sort(([a], [b]) => a.localeCompare(b)) : [];
  const schema = detail?.catalog?.env_schema ?? {};
  const state = detail?.state ?? '';

  return (
    <div className="admin-screen">
      <div className="admin-head">
        <h2>확장 서비스</h2>
        <button className="btn-cta" onClick={() => { setShowAdd((v) => !v); setAddError(null); }}>{showAdd ? '닫기' : '+ 확장 추가'}</button>
      </div>

      {/* 카탈로그 엔트리 추가 — 수동 JSON 입력(§11-5 ①). 외부 카탈로그 URL fetch 는 forward-spec. */}
      {showAdd && (
        <div className="ext-add">
          <p className="ext-add-warn">⚠️ 수동 추가는 검증된 카탈로그 출처를 거치지 않습니다 — <b>검증되지 않은 컨테이너 이미지를 실행할 수 있으니</b> 신뢰하는 entry 만 추가하세요.</p>
          <label className="ext-field">
            <span className="ext-field-label">카탈로그 entry JSON (seed <code>*.json</code> 의 <code>entry</code> 객체)</span>
            <textarea className="ext-add-json" rows={8} value={addJson} onChange={(e) => setAddJson(e.target.value)} placeholder='{"name":"kma","version":"1.0.0","image_url":"omnihub-ext-kma:dev","env_schema":{"KMA_API_KEY":{"required":true}},"manifest":{...}}' spellCheck={false} />
          </label>
          {addPreview && (
            <div className="ext-add-preview">
              <div className="ext-mani-row"><span className="ext-mani-key">이름</span><span>{addPreview.name ?? <em className="list-dim">(없음 — 필수)</em>}{addPreview.version ? ` · v${addPreview.version}` : ''}</span></div>
              <div className="ext-mani-row"><span className="ext-mani-key">이미지</span><span className="ext-img">{addPreview.image_url ?? <em className="list-dim">(없음 — 필수)</em>}</span></div>
              {addPreview.env_schema && <div className="ext-mani-row"><span className="ext-mani-key">env</span><span>{Object.keys(addPreview.env_schema).join(', ') || '—'}</span></div>}
              {addPreview.manifest && <ManifestInfo m={addPreview.manifest} />}
            </div>
          )}
          {addError && <p className="sys-degrade err">{addError}</p>}
          <div className="ext-actions">
            <button className="btn-cta" disabled={busy || !addJson.trim()} onClick={() => void submitAdd()}>추가</button>
            <button className="btn-danger-sm" disabled={busy} onClick={() => { setShowAdd(false); setAddJson(''); setAddError(null); }}>취소</button>
          </div>
        </div>
      )}

      {listError ? <div className="admin-banner err">확장 목록을 불러오지 못했습니다.</div> : (
        <div className="ext-layout">
          {/* 마스터 목록 */}
          <aside className="ext-master">
            {list === null ? <p className="list-dim">불러오는 중…</p>
              : entries.length === 0 ? <p className="list-dim">등록된 확장이 없습니다.</p>
              : entries.map(([name, e]) => (
                <button key={name} className={`ext-row ${selected === name ? 'active' : ''}`} onClick={() => select(name)}>
                  <span className="ext-row-name">{name}</span>
                  <span className={`sys-badge sys-ext-${e.status ?? 'unknown'}`}>{e.status ?? '—'}</span>
                  <span className="ext-row-cv">v{e.config_version ?? 0}</span>
                </button>
              ))}
          </aside>

          {/* 상세 패널 */}
          <section className="ext-detail">
            {!selected ? <p className="list-dim">확장을 선택하세요.</p>
              : !detail ? <p className="list-dim">불러오는 중…</p>
              : (
                <>
                  <div className="ext-detail-head">
                    <div>
                      <h3>{detail.name}</h3>
                      <span className={`sys-badge sys-ext-${state}`}>{state || '—'}</span>
                      {detail.catalog?.version && <span className="list-dim"> · v{detail.catalog.version}</span>}
                    </div>
                    <div className="ext-actions">
                      {/* failed = 실행 실패/unhealthy → 재시도(enable)·비활성화 둘 다 도달 가능(설계 §8.4 line 198). */}
                      {state === 'failed' ? (
                        <>
                          <button className="btn-cta" disabled={busy} onClick={() => lifecycle('enable')}>재시도</button>
                          <button className="btn-cta" disabled={busy} onClick={() => lifecycle('disable')}>비활성화</button>
                        </>
                      ) : ENABLED_STATES.has(state)
                        ? <button className="btn-cta" disabled={busy} onClick={() => lifecycle('disable')}>비활성화</button>
                        : <button className="btn-cta" disabled={busy || !ENABLE_OK.has(state)} title={!ENABLE_OK.has(state) ? 'validated 또는 disabled 상태에서만 활성화 가능(provision/검증 먼저)' : ''} onClick={() => lifecycle('enable')}>활성화</button>}
                      <button className="btn-danger-sm" disabled={busy} onClick={remove}>삭제</button>
                    </div>
                  </div>

                  {detail.catalog?.description && <p className="ext-desc">{detail.catalog.description}</p>}

                  {/* 권한 매니페스트 — 비-게이팅 정보 표시(lifecycle §4·§6) */}
                  {detail.manifest && <ManifestInfo m={detail.manifest} />}

                  {/* config 폼 — env_schema 구동(전체 셋·빈값=미적용·마스킹 없음) */}
                  <div className="ext-config">
                    <h4>설정 (env)</h4>
                    {Object.keys(schema).length === 0 ? <p className="list-dim">입력할 설정이 없습니다.</p> : (
                      <form onSubmit={(e) => { e.preventDefault(); void saveConfig(); }}>
                        {Object.entries(schema).map(([key, f]) => (
                          <label key={key} className="ext-field">
                            <span className="ext-field-label">{f.label || key}{f.required && <span className="ext-req"> *</span>}</span>
                            {f.enum && f.enum.length > 0
                              ? <select value={envForm[key] ?? ''} onChange={(e) => setEnvForm((p) => ({ ...p, [key]: e.target.value }))}>
                                  <option value="">(미설정)</option>
                                  {f.enum.map((opt) => <option key={opt} value={opt}>{opt}</option>)}
                                </select>
                              : <input value={envForm[key] ?? ''} onChange={(e) => setEnvForm((p) => ({ ...p, [key]: e.target.value }))} placeholder={f.type || 'string'} />}
                            {f.description && <span className="field-hint">{f.description}</span>}
                          </label>
                        ))}
                        <button type="submit" className="btn-cta" disabled={busy}>저장</button>
                      </form>
                    )}
                  </div>
                </>
              )}
          </section>
        </div>
      )}
    </div>
  );
}

// manifest 비-게이팅 정보 — "이 확장이 제공/실행하는 것"(도구·이벤트·컨텍스트 기여). consent 아님.
// ⚠️ 추가 프리뷰는 임의 paste JSON 을 먹이므로 방어적 coerce 필수(배열 아님·null 항목 → 렌더 throw=white-screen).
function ManifestInfo({ m }: { m: Manifest }) {
  const objArr = (v: unknown): Record<string, unknown>[] =>
    Array.isArray(v) ? (v.filter((x) => x && typeof x === 'object') as Record<string, unknown>[]) : [];
  const tools = objArr(m.tools);
  const events = objArr(m.events);
  const ctx = objArr(m.context_contributions);
  if (!tools.length && !events.length && !ctx.length) return null;
  const str = (v: unknown, fallback: string): string => (typeof v === 'string' && v ? v : fallback);
  return (
    <div className="ext-manifest">
      <h4>권한 매니페스트 <span className="list-dim">(정보성)</span></h4>
      {tools.length > 0 && <div className="ext-mani-row"><span className="ext-mani-key">도구</span><span>{tools.map((t, i) => str(t.name, `tool-${i}`)).join(', ')}</span></div>}
      {events.length > 0 && <div className="ext-mani-row"><span className="ext-mani-key">이벤트</span><span>{events.map((e, i) => str(e.type, `event-${i}`)).join(', ')}</span></div>}
      {ctx.length > 0 && <div className="ext-mani-row"><span className="ext-mani-key">컨텍스트</span><span>{ctx.map((c, i) => str(c.section_title, `section-${i}`)).join(', ')}</span></div>}
    </div>
  );
}
