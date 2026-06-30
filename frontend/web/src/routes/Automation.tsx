// /automation — 자동화 규칙 폼 관리 (U4 보기 + U5 편집, frontend.md §11-2). 액션 3종(control/notify/
// direct_control) 생성·전체 편집 + 트리거 빌더(cron/rrule 통합 "반복" · datetime · event · absence).
// 자연어 단건 등록은 일반 chat 창이 담당 — 여기는 폼 경로. 작성자 표시·감사(created_by/updated_by)는
// 권한 분리가 아니다(단일세대 동등권 — 누구나 모든 룰을 편집·토글·삭제). resident 게이팅(서버 이중).
import { useEffect, useMemo, useState } from 'react';
import { apiGet, apiPost, apiPut, apiPatch, apiDelete } from '../api';
import { useToasts } from '../components/toast';
import { useWS } from '../WSContext';

// ── 서버 계약 (AutomationRuleMsg json, proto omitempty → 빈 값은 생략될 수 있어 전부 optional) ──
interface AutomationRule {
  rule_id: string; name: string; trigger_events?: string; action?: string;
  enabled?: boolean; source?: string; created_at?: string; updated_at?: string;
  action_type?: string; severity?: string; audience?: string;
  dedup_field?: string; dedup_window?: number; template?: string; seed_key?: string;
  created_by?: string; updated_by?: string;
}
type Member = { id: string; name: string };
type ActionType = 'control' | 'notify' | 'direct_control';

const ACTION_LABEL: Record<string, string> = { control: '제어', notify: '알림', direct_control: '직접제어' };
const SOURCE_LABEL: Record<string, string> = { user: '사용자', predicted: '예측', suggestion: '제안' };
const DOW_LABEL = ['일', '월', '화', '수', '목', '금', '토'];
const BYDAY_CODE = ['SU', 'MO', 'TU', 'WE', 'TH', 'FR', 'SA'];
const COMPARISONS = ['EQUAL', 'GREATER_OR_EQUAL', 'LESS_OR_EQUAL', 'RANGE'];

// ── 트리거 에디터 상태(폼 표현). emit→DSL, parse←DSL. 미인식 트리거는 'raw'(무손실 보존) ──
type EdTrigger =
  | { kind: 'recurring'; time: string; dows: number[]; interval: number; start: string; endMode: 'none' | 'count' | 'until'; count: number; until: string }
  | { kind: 'datetime'; at: string; grace: number }
  | { kind: 'event'; source: string; entity_id: string; attribute: string; comparison: string; value: string }
  | { kind: 'absence'; source: string; entity_id: string; window_minutes: number }
  | { kind: 'raw'; json: string };

const pad = (n: number) => String(n).padStart(2, '0');
const todayISO = () => { const d = new Date(); return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`; };

const newRecurring = (): EdTrigger => ({ kind: 'recurring', time: '08:00', dows: [], interval: 1, start: '', endMode: 'none', count: 3, until: '' });

// 값 강제 변환: "true"/"false"→bool, 숫자→number, 그 외 문자열. RANGE 는 "a,b"→[a,b].
function coerce(s: string): unknown {
  const t = s.trim();
  if (t === 'true') return true;
  if (t === 'false') return false;
  if (t !== '' && !isNaN(Number(t))) return Number(t);
  return t;
}

// EdTrigger → DSL 객체. recurring: 간격·기간 없으면 cron, 있으면 rrule(DTSTART;TZID + RRULE 대문자).
function emitTrigger(t: EdTrigger): Record<string, unknown> {
  switch (t.kind) {
    case 'recurring': {
      const [h, m] = t.time.split(':').map((x) => parseInt(x, 10));
      const dows = [...t.dows].sort((a, b) => a - b);
      const bounded = t.interval > 1 || !!t.start || t.endMode !== 'none';
      if (!bounded) {
        const dowField = dows.length === 0 || dows.length === 7 ? '*' : dows.join(',');
        return { type: 'cron', expression: `${m} ${h} * * ${dowField}` };
      }
      const weekly = dows.length > 0 && dows.length < 7;
      const start = (t.start || todayISO()).replace(/-/g, '');
      const dt = `${start}T${pad(h)}${pad(m)}00`;
      let rule = `FREQ=${weekly ? 'WEEKLY' : 'DAILY'};INTERVAL=${Math.max(1, t.interval)}`;
      if (weekly) rule += `;BYDAY=${dows.map((d) => BYDAY_CODE[d]).join(',')}`;
      if (t.endMode === 'count') rule += `;COUNT=${Math.max(1, t.count)}`;
      else if (t.endMode === 'until' && t.until) rule += `;UNTIL=${t.until.replace(/-/g, '')}T${pad(h)}${pad(m)}00`;
      return { type: 'rrule', rrule: `DTSTART;TZID=Asia/Seoul:${dt}\nRRULE:${rule}` };
    }
    case 'datetime':
      return { type: 'datetime', at: t.at, grace_period_minutes: t.grace };
    case 'event': {
      const evt: Record<string, unknown> = { type: 'event', source: t.source, entity_id: t.entity_id, attribute: t.attribute };
      if (!t.attribute.startsWith('evt:')) {
        evt.comparison = t.comparison;
        evt.value = t.comparison === 'RANGE' ? t.value.split(',').map((v) => coerce(v)) : coerce(t.value);
      }
      return evt;
    }
    case 'absence':
      return { type: 'absence', source: t.source, entity_id: t.entity_id, window_minutes: t.window_minutes };
    case 'raw':
      try { return JSON.parse(t.json); } catch { return { type: 'raw_invalid', _raw: t.json }; }
  }
}

// DSL 객체 → EdTrigger. cron(단순 m h * * dow)·datetime·event·absence 는 구조화, 그 외(rrule 등)는 raw 보존.
function parseTrigger(d: Record<string, unknown>): EdTrigger {
  const type = d.type;
  if (type === 'cron' && typeof d.expression === 'string') {
    const f = d.expression.trim().split(/\s+/);
    // 단순 반복형만 구조화 hydrate — 분/시는 단일 정수, dow 는 '*' 또는 콤마목록(0-6)만.
    // 범위(1-5)·스텝(*/2)·이름(MON) 등은 손실 변환 위험(예: parseInt("1-5")→1=월요일만)이라
    // raw 행으로 무손실 폴백한다(advisor 2026-06-30).
    const dowOk = f[4] === '*' || /^[0-6](,[0-6])*$/.test(f[4]);
    if (f.length === 5 && f[2] === '*' && f[3] === '*' && /^\d+$/.test(f[0]) && /^\d+$/.test(f[1]) && dowOk) {
      const dows = f[4] === '*' ? [] : f[4].split(',').map((x) => parseInt(x, 10));
      return { kind: 'recurring', time: `${pad(+f[1])}:${pad(+f[0])}`, dows, interval: 1, start: '', endMode: 'none', count: 3, until: '' };
    }
  }
  if (type === 'datetime' && typeof d.at === 'string') {
    return { kind: 'datetime', at: d.at, grace: typeof d.grace_period_minutes === 'number' ? d.grace_period_minutes : 0 };
  }
  if (type === 'event') {
    const v = d.value;
    return {
      kind: 'event', source: String(d.source ?? 'device'), entity_id: String(d.entity_id ?? ''),
      attribute: String(d.attribute ?? ''), comparison: String(d.comparison ?? 'EQUAL'),
      value: Array.isArray(v) ? v.join(',') : v == null ? '' : String(v),
    };
  }
  if (type === 'absence') {
    return { kind: 'absence', source: String(d.source ?? 'device'), entity_id: String(d.entity_id ?? ''), window_minutes: typeof d.window_minutes === 'number' ? d.window_minutes : 60 };
  }
  return { kind: 'raw', json: JSON.stringify(d, null, 0) };
}

// ── direct_control 명령 에디터 상태 ──
type EdCommand = { op: 'invoke' | 'write'; node_id: string; ep: number; cl: number; command: string; attribute: string; value: string };
const newCommand = (): EdCommand => ({ op: 'invoke', node_id: '', ep: 1, cl: 6, command: 'on', attribute: '', value: '' });
function emitCommand(c: EdCommand): Record<string, unknown> {
  const base: Record<string, unknown> = { op: c.op, node_id: c.node_id, ep: c.ep, cl: c.cl };
  if (c.op === 'invoke') base.command = c.command;
  else { base.attribute = c.attribute; base.value = coerce(c.value); }
  return base;
}
function parseCommand(d: Record<string, unknown>): EdCommand {
  return {
    op: d.op === 'write' ? 'write' : 'invoke', node_id: String(d.node_id ?? ''),
    ep: typeof d.ep === 'number' ? d.ep : 1, cl: typeof d.cl === 'number' ? d.cl : 6,
    command: String(d.command ?? ''), attribute: String(d.attribute ?? ''),
    value: d.value == null ? '' : String(d.value),
  };
}

// ── 요약(목록 표시) ──
function summarizeTriggers(json?: string): string {
  if (!json) return '—';
  try {
    const arr = JSON.parse(json) as Record<string, unknown>[];
    if (!Array.isArray(arr) || arr.length === 0) return '—';
    return arr.map((t) => String(t.type ?? '?')).join(' 또는 ');
  } catch { return '?'; }
}
function summarizeAction(r: AutomationRule): string {
  if (r.action_type === 'notify') return `알림: ${r.template || '(템플릿 없음)'}`;
  if (r.action_type === 'direct_control') {
    try { const c = JSON.parse(r.action || '[]'); return `직접제어 명령 ${Array.isArray(c) ? c.length : 0}개`; } catch { return '직접제어'; }
  }
  return r.action || '—';
}

// ════════════════════════════════════════════════════════════════════════════
export function Automation() {
  const [rules, setRules] = useState<AutomationRule[] | null>(null);
  const [members, setMembers] = useState<Member[]>([]);
  const [editing, setEditing] = useState<AutomationRule | 'new' | null>(null);
  const { push } = useToasts();
  const { onRules } = useWS();

  const nameOf = useMemo(() => {
    const map = new Map(members.map((m) => [m.id, m.name]));
    return (id?: string) => (id ? map.get(id) || id : '—');
  }, [members]);

  const load = async () => {
    try {
      const list = await apiGet<AutomationRule[]>('/api/automation/rules');
      setRules(Array.isArray(list) ? list : []);
    } catch { push('err', '자동화 규칙을 불러오지 못했습니다'); setRules([]); }
  };

  useEffect(() => {
    void load();
    apiGet<{ members: Member[] }>('/api/wallpad/members').then((d) => setMembers(d.members || [])).catch(() => setMembers([]));
  }, []);

  // 여러 화면 실시간 동기화(§11-2): 누군가(다른 탭·월패드·세대원·chat·시드)가 규칙을 바꾸면 목록 refetch.
  useEffect(() => onRules(() => { void load(); }), [onRules]);

  const onToggle = async (r: AutomationRule) => {
    try { await apiPatch(`/api/automation/rules/${r.rule_id}`, { enabled: !(r.enabled ?? false) }); await load(); }
    catch { push('err', '규칙 상태 변경에 실패했습니다'); }
  };
  const onDelete = async (r: AutomationRule) => {
    if (!window.confirm(`'${r.name}' 규칙을 삭제할까요? 되돌릴 수 없습니다.`)) return;
    try { await apiDelete(`/api/automation/rules/${r.rule_id}`); push('info', '규칙이 삭제되었습니다'); await load(); }
    catch { push('err', '규칙 삭제에 실패했습니다'); }
  };

  return (
    <section className="admin-screen automation-screen">
      <header className="auto-header">
        <div>
          <h2>자동화</h2>
          <p className="admin-note">트리거 발생 시 자동 실행되는 규칙. 자연어로 즉석 등록은 채팅 창을 이용하세요.</p>
        </div>
        <button type="button" className="auto-add" onClick={() => setEditing('new')}>+ 규칙 추가</button>
      </header>

      {rules === null ? (
        <p className="admin-note">불러오는 중…</p>
      ) : rules.length === 0 ? (
        <p className="admin-note">등록된 자동화 규칙이 없습니다. ‘규칙 추가’로 시작하세요.</p>
      ) : (
        <ul className="auto-list">
          {rules.map((r) => (
            <li key={r.rule_id} className={`auto-row${r.enabled ? '' : ' off'}`}>
              <div className="auto-row-main">
                <div className="auto-row-title">
                  <span className="auto-name">{r.name}</span>
                  <span className={`auto-badge t-${r.action_type || 'control'}`}>{ACTION_LABEL[r.action_type || 'control'] || r.action_type}</span>
                  {r.source && r.source !== 'user' && <span className="auto-badge src">{SOURCE_LABEL[r.source] || r.source}</span>}
                  {r.seed_key && <span className="auto-badge seed">시드</span>}
                </div>
                <div className="auto-row-sub">
                  <span>트리거: {summarizeTriggers(r.trigger_events)}</span>
                  <span>· {summarizeAction(r)}</span>
                </div>
                <div className="auto-row-meta">
                  작성: {nameOf(r.created_by)}
                  {r.updated_by && r.updated_by !== r.created_by && <> · 마지막 변경: {nameOf(r.updated_by)}</>}
                </div>
              </div>
              <div className="auto-row-actions">
                <label className="auto-switch" title={r.enabled ? '사용 중' : '꺼짐'}>
                  <input type="checkbox" checked={!!r.enabled} onChange={() => void onToggle(r)} />
                  <span>{r.enabled ? '켜짐' : '꺼짐'}</span>
                </label>
                <button type="button" className="btn-link" onClick={() => setEditing(r)}>편집</button>
                <button type="button" className="btn-link danger" onClick={() => void onDelete(r)}>삭제</button>
              </div>
            </li>
          ))}
        </ul>
      )}

      {editing && (
        <RuleForm
          rule={editing === 'new' ? null : editing}
          onClose={() => setEditing(null)}
          onSaved={async () => { setEditing(null); await load(); }}
        />
      )}
    </section>
  );
}

// ════════════════════════ 규칙 폼(생성/편집 모달) ════════════════════════════
function RuleForm({ rule, onClose, onSaved }: { rule: AutomationRule | null; onClose: () => void; onSaved: () => void }) {
  const isEdit = !!rule;
  const [name, setName] = useState(rule?.name ?? '');
  const [actionType, setActionType] = useState<ActionType>((rule?.action_type as ActionType) || 'control');
  const [triggers, setTriggers] = useState<EdTrigger[]>(() => {
    if (rule?.trigger_events) { try { return (JSON.parse(rule.trigger_events) as Record<string, unknown>[]).map(parseTrigger); } catch { /* fallthrough */ } }
    return [newRecurring()];
  });
  // control
  const [actionText, setActionText] = useState(rule?.action_type === 'control' ? (rule.action ?? '') : '');
  // notify
  const [severity, setSeverity] = useState(rule?.severity || 'normal');
  const [audience, setAudience] = useState(rule?.audience || 'household');
  const [template, setTemplate] = useState(rule?.template ?? '');
  const [dedupField, setDedupField] = useState(rule?.dedup_field ?? '');
  const [dedupWindow, setDedupWindow] = useState(rule?.dedup_window ?? 0);
  // direct_control
  const [commands, setCommands] = useState<EdCommand[]>(() => {
    if (rule?.action_type === 'direct_control' && rule.action) { try { return (JSON.parse(rule.action) as Record<string, unknown>[]).map(parseCommand); } catch { /* fallthrough */ } }
    return [newCommand()];
  });
  const [saving, setSaving] = useState(false);
  const [formErr, setFormErr] = useState<string | null>(null);

  const setTrig = (i: number, t: EdTrigger) => setTriggers((ts) => ts.map((x, j) => (j === i ? t : x)));
  const setCmd = (i: number, c: EdCommand) => setCommands((cs) => cs.map((x, j) => (j === i ? c : x)));

  const submit = async () => {
    if (!name.trim()) { setFormErr('규칙 이름을 입력하세요.'); return; }
    if (triggers.length === 0) { setFormErr('트리거를 1개 이상 추가하세요.'); return; }
    const triggerEvents = JSON.stringify(triggers.map(emitTrigger));
    setSaving(true); setFormErr(null);
    try {
      if (isEdit) {
        // 부분 편집(PUT) — action_type 불변. 클래스별 필드만 전송.
        const body: Record<string, unknown> = { name, trigger_events: triggerEvents };
        if (actionType === 'control') body.action = actionText;
        else if (actionType === 'notify') { body.severity = severity; body.audience = audience; body.template = template; body.dedup_field = dedupField; body.dedup_window = dedupWindow; }
        else { body.action = JSON.stringify(commands.map(emitCommand)); }
        await apiPut(`/api/automation/rules/${rule!.rule_id}`, body);
      } else {
        const body: Record<string, unknown> = { name, trigger_events: triggerEvents, action_type: actionType };
        if (actionType === 'control') body.action = actionText;
        else if (actionType === 'notify') { body.severity = severity; body.audience = audience; body.template = template; body.dedup_field = dedupField; body.dedup_window = dedupWindow; }
        else { body.action = JSON.stringify(commands.map(emitCommand)); }
        await apiPost('/api/automation/rules', body);
      }
      onSaved();
    } catch (e) {
      setFormErr(String(e).includes('400') ? '입력값을 확인하세요 (트리거·기기·명령이 유효해야 합니다).' : String(e));
      setSaving(false);
    }
  };

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal-card auto-form" onClick={(e) => e.stopPropagation()}>
        <h3 className="modal-title">{isEdit ? '규칙 편집' : '규칙 추가'}</h3>

        <label className="pf">규칙 이름
          <input className="modal-input" value={name} onChange={(e) => setName(e.target.value)} placeholder="예: 평일 아침 거실 조명" autoFocus />
        </label>

        <label className="pf">동작 유형
          <select value={actionType} onChange={(e) => setActionType(e.target.value as ActionType)} disabled={isEdit}>
            <option value="control">제어 — 트리거 시 자연어 지시를 해석해 기기 제어</option>
            <option value="notify">알림 — 트리거 시 메시지 발송(기기 제어 없음)</option>
            <option value="direct_control">직접제어 — 트리거 시 정해진 명령을 즉시 실행</option>
          </select>
          {isEdit && <span className="pf-hint">동작 유형은 변경할 수 없습니다 (변경하려면 삭제 후 재생성).</span>}
        </label>

        {/* ── 트리거 빌더 ── */}
        <fieldset className="auto-fs">
          <legend>트리거 <span className="pf-hint">(여러 개면 그 중 하나라도 발생 시 실행)</span></legend>
          {triggers.map((t, i) => (
            <TriggerEditor key={i} t={t} onChange={(nt) => setTrig(i, nt)} onRemove={() => setTriggers((ts) => ts.filter((_, j) => j !== i))} removable={triggers.length > 1} />
          ))}
          <button type="button" className="btn-link" onClick={() => setTriggers((ts) => [...ts, newRecurring()])}>+ 트리거 추가</button>
        </fieldset>

        {/* ── 동작 ── */}
        <fieldset className="auto-fs">
          <legend>동작</legend>
          {actionType === 'control' && (
            <label className="pf pf-wide">실행할 동작(자연어)
              <textarea className="modal-input" rows={2} value={actionText} onChange={(e) => setActionText(e.target.value)} placeholder="예: 거실 조명을 켜고 밝기를 50%로 맞춰줘" />
            </label>
          )}
          {actionType === 'notify' && (
            <div className="field-grid">
              <label className="pf">중요도
                <select value={severity} onChange={(e) => setSeverity(e.target.value)}>
                  <option value="normal">일반 (방해금지·재실 라우팅 존중)</option>
                  <option value="critical">긴급 (전 채널 강제)</option>
                </select>
              </label>
              <label className="pf">대상
                <select value={audience} onChange={(e) => setAudience(e.target.value)}>
                  <option value="household">세대 전체</option>
                  {/* 개인 대상은 user:{id} — 상세 지정은 후속(현재 전체) */}
                </select>
              </label>
              <label className="pf pf-wide">메시지 템플릿
                <input className="modal-input" value={template} onChange={(e) => setTemplate(e.target.value)} placeholder="예: 현관문이 열렸습니다" />
              </label>
              <label className="pf">중복 억제 기준 필드(선택)
                <input className="modal-input" value={dedupField} onChange={(e) => setDedupField(e.target.value)} placeholder="payload 필드명" />
              </label>
              <label className="pf">중복 억제 시간(초, 선택)
                <input className="modal-input" type="number" value={dedupWindow || ''} onChange={(e) => setDedupWindow(parseInt(e.target.value || '0', 10))} placeholder="기본 60" />
              </label>
            </div>
          )}
          {actionType === 'direct_control' && (
            <CommandsEditor commands={commands} setCmd={setCmd} add={() => setCommands((cs) => [...cs, newCommand()])} remove={(i) => setCommands((cs) => cs.filter((_, j) => j !== i))} />
          )}
        </fieldset>

        {formErr && <p className="admin-error">{formErr}</p>}
        <div className="modal-actions">
          <button type="button" className="btn-link" onClick={onClose} disabled={saving}>취소</button>
          <button type="button" className="auto-add" onClick={() => void submit()} disabled={saving}>{saving ? '저장 중…' : '저장'}</button>
        </div>
      </div>
    </div>
  );
}

// ──────────────────────── 단일 트리거 에디터 ────────────────────────────────
function TriggerEditor({ t, onChange, onRemove, removable }: { t: EdTrigger; onChange: (t: EdTrigger) => void; onRemove: () => void; removable: boolean }) {
  const changeKind = (kind: EdTrigger['kind']) => {
    if (kind === t.kind) return;
    if (kind === 'recurring') onChange(newRecurring());
    else if (kind === 'datetime') onChange({ kind: 'datetime', at: '', grace: 0 });
    else if (kind === 'event') onChange({ kind: 'event', source: 'device', entity_id: '', attribute: '', comparison: 'EQUAL', value: '' });
    else if (kind === 'absence') onChange({ kind: 'absence', source: 'device', entity_id: '', window_minutes: 120 });
    else onChange({ kind: 'raw', json: '{}' });
  };
  return (
    <div className="trig-row">
      <div className="trig-head">
        <select value={t.kind} onChange={(e) => changeKind(e.target.value as EdTrigger['kind'])}>
          <option value="recurring">반복 (요일·시각)</option>
          <option value="datetime">특정 일시 (1회)</option>
          <option value="event">상태 이벤트</option>
          <option value="absence">부재 (일정 시간 활동 없음)</option>
          <option value="raw">고급 (JSON 직접)</option>
        </select>
        {removable && <button type="button" className="btn-link danger" onClick={onRemove}>제거</button>}
      </div>

      {t.kind === 'recurring' && (
        <div className="trig-body">
          <div className="dow-pick">
            {DOW_LABEL.map((d, idx) => (
              <button key={idx} type="button" className={`dow${t.dows.includes(idx) ? ' on' : ''}`}
                onClick={() => onChange({ ...t, dows: t.dows.includes(idx) ? t.dows.filter((x) => x !== idx) : [...t.dows, idx] })}>{d}</button>
            ))}
            <span className="pf-hint">{t.dows.length === 0 ? '매일' : ''}</span>
          </div>
          <label className="pf">시각<input className="modal-input" type="time" value={t.time} onChange={(e) => onChange({ ...t, time: e.target.value })} /></label>
          <label className="pf">간격(매 N회)<input className="modal-input" type="number" min={1} value={t.interval} onChange={(e) => onChange({ ...t, interval: Math.max(1, parseInt(e.target.value || '1', 10)) })} /></label>
          <label className="pf">시작일(선택)<input className="modal-input" type="date" value={t.start} onChange={(e) => onChange({ ...t, start: e.target.value })} /></label>
          <label className="pf">종료
            <select value={t.endMode} onChange={(e) => onChange({ ...t, endMode: e.target.value as 'none' | 'count' | 'until' })}>
              <option value="none">없음 (계속 반복)</option>
              <option value="count">N회 후 종료</option>
              <option value="until">날짜까지</option>
            </select>
          </label>
          {t.endMode === 'count' && <label className="pf">반복 횟수<input className="modal-input" type="number" min={1} value={t.count} onChange={(e) => onChange({ ...t, count: Math.max(1, parseInt(e.target.value || '1', 10)) })} /></label>}
          {t.endMode === 'until' && <label className="pf">종료일<input className="modal-input" type="date" value={t.until} onChange={(e) => onChange({ ...t, until: e.target.value })} /></label>}
          <span className="pf-hint">간격·기간이 없으면 단순 반복(cron), 있으면 반복 규칙(rrule)으로 등록됩니다.</span>
        </div>
      )}

      {t.kind === 'datetime' && (
        <div className="trig-body">
          <label className="pf">일시<input className="modal-input" type="datetime-local" value={t.at} onChange={(e) => onChange({ ...t, at: e.target.value })} /></label>
          <label className="pf">유예(분)<input className="modal-input" type="number" min={0} value={t.grace} onChange={(e) => onChange({ ...t, grace: parseInt(e.target.value || '0', 10) })} /></label>
        </div>
      )}

      {t.kind === 'event' && (
        <div className="trig-body">
          <label className="pf">대상<select value={t.source} onChange={(e) => onChange({ ...t, source: e.target.value })}><option value="device">기기</option><option value="home">홈 상태</option></select></label>
          <label className="pf">엔티티 ID<input className="modal-input" value={t.entity_id} onChange={(e) => onChange({ ...t, entity_id: e.target.value })} placeholder={t.source === 'device' ? 'node-0001:1' : 'household'} /></label>
          <label className="pf">속성<input className="modal-input" value={t.attribute} onChange={(e) => onChange({ ...t, attribute: e.target.value })} placeholder="onOff / present / evt:…" /></label>
          {!t.attribute.startsWith('evt:') && <>
            <label className="pf">비교<select value={t.comparison} onChange={(e) => onChange({ ...t, comparison: e.target.value })}>{COMPARISONS.map((c) => <option key={c} value={c}>{c}</option>)}</select></label>
            <label className="pf">값{t.comparison === 'RANGE' ? '(min,max)' : ''}<input className="modal-input" value={t.value} onChange={(e) => onChange({ ...t, value: e.target.value })} placeholder={t.comparison === 'RANGE' ? '18,26' : 'true / 25 / open'} /></label>
          </>}
          <span className="pf-hint">속성이 evt: 로 시작하면(Matter 이벤트) 발생 자체가 트리거 — 비교 생략.</span>
        </div>
      )}

      {t.kind === 'absence' && (
        <div className="trig-body">
          <label className="pf">대상<select value={t.source} onChange={(e) => onChange({ ...t, source: e.target.value })}><option value="device">기기</option><option value="home">홈 상태</option></select></label>
          <label className="pf">엔티티 ID<input className="modal-input" value={t.entity_id} onChange={(e) => onChange({ ...t, entity_id: e.target.value })} placeholder="node-0009:1" /></label>
          <label className="pf">활동 없음 지속(분)<input className="modal-input" type="number" min={1} value={t.window_minutes} onChange={(e) => onChange({ ...t, window_minutes: Math.max(1, parseInt(e.target.value || '1', 10)) })} /></label>
        </div>
      )}

      {t.kind === 'raw' && (
        <div className="trig-body">
          <label className="pf pf-wide">트리거 JSON<textarea className="modal-input" rows={2} value={t.json} onChange={(e) => onChange({ ...t, json: e.target.value })} placeholder='{"type":"rrule","rrule":"DTSTART;TZID=Asia/Seoul:…\nRRULE:FREQ=DAILY;COUNT=3"}' /></label>
        </div>
      )}
    </div>
  );
}

// ──────────────────────── direct_control 명령 에디터 ────────────────────────
function CommandsEditor({ commands, setCmd, add, remove }: { commands: EdCommand[]; setCmd: (i: number, c: EdCommand) => void; add: () => void; remove: (i: number) => void }) {
  return (
    <div className="cmds">
      <p className="pf-hint">트리거 발생 시 위에서 아래 순서로 즉시 실행됩니다(무LLM). 기기·클러스터는 등록 시점에 검증됩니다.</p>
      {commands.map((c, i) => (
        <div key={i} className="cmd-row">
          <select value={c.op} onChange={(e) => setCmd(i, { ...c, op: e.target.value as 'invoke' | 'write' })}>
            <option value="invoke">명령(invoke)</option>
            <option value="write">속성쓰기(write)</option>
          </select>
          <input className="modal-input" value={c.node_id} onChange={(e) => setCmd(i, { ...c, node_id: e.target.value })} placeholder="node-id" />
          <input className="modal-input ep" type="number" value={c.ep} onChange={(e) => setCmd(i, { ...c, ep: parseInt(e.target.value || '0', 10) })} title="endpoint" />
          <input className="modal-input ep" type="number" value={c.cl} onChange={(e) => setCmd(i, { ...c, cl: parseInt(e.target.value || '0', 10) })} title="cluster" />
          {c.op === 'invoke' ? (
            <input className="modal-input" value={c.command} onChange={(e) => setCmd(i, { ...c, command: e.target.value })} placeholder="command (on/off…)" />
          ) : (
            <>
              <input className="modal-input" value={c.attribute} onChange={(e) => setCmd(i, { ...c, attribute: e.target.value })} placeholder="attribute" />
              <input className="modal-input" value={c.value} onChange={(e) => setCmd(i, { ...c, value: e.target.value })} placeholder="value" />
            </>
          )}
          {commands.length > 1 && <button type="button" className="btn-link danger" onClick={() => remove(i)}>×</button>}
        </div>
      ))}
      <button type="button" className="btn-link" onClick={add}>+ 명령 추가</button>
    </div>
  );
}
