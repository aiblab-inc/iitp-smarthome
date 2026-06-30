// 공유 세대원 프로필 폼(M6 `/admin/members` ↔ U6/U7 `/profile` 공용, frontend.md §11-6-b). 폼 스키마·
// 직렬화·필드 렌더를 한곳에 두어 두 화면의 중복을 없앤다(2026-06-30 추출). 쓰기 경로(타 세대원=PUT
// /api/member-profiles/{id} / 본인=/me)·계정관리는 각 소비 화면이 소유 — 본 모듈은 profileData 폼만.
//
// ⚠️ 프로필 키 = aib-auth 정본 스키마(`deploy/auth/config/profile-definitions.json`, PROFILE_DEFINITIONS_PATH)와
//   1:1 정합해야 한다 — Agent(core.py)·Gateway→messenger 투영이 바로 이 키를 읽는다(키 추가·삭제는
//   profile-definitions.json + 소비부 + 본 폼을 동시 갱신, member-profiles.md §2).
import { useState } from 'react';

export interface Space { id: string; name: string }

// 모든 필드 flat(NUMBER/STRING/enum/time/date) — 복합 키 없음. 5레이어 그룹핑은 표시용(member-profiles.md §2).
export type FieldKind = 'num' | 'text' | 'time' | 'date' | 'enum' | 'textarea' | 'space';
export interface FieldDef { key: string; label: string; kind: FieldKind; unit?: string; step?: string; options?: { v: string; l: string }[] }
export interface Layer { title: string; sensitive?: boolean; fields: FieldDef[] }

const opt = (...pairs: [string, string][]) => pairs.map(([v, l]) => ({ v, l }));

export const LAYERS: Layer[] = [
  {
    title: '① 신체 특성',
    fields: [
      { key: 'mobility', label: '신체 이동성', kind: 'enum', options: opt(['normal', '정상'], ['limited', '제한적'], ['wheelchair', '휠체어']) },
    ],
  },
  {
    title: '② 가족 관계',
    fields: [
      { key: 'role_in_family', label: '가족 역할', kind: 'enum', options: opt(['parent', '부모'], ['child', '자녀'], ['grandparent', '조부모'], ['other', '기타']) },
      { key: 'age_group', label: '연령대', kind: 'enum', options: opt(['infant', '영아'], ['child', '아동'], ['teen', '청소년'], ['adult', '성인'], ['senior', '고령']) },
      { key: 'dependency_level', label: '의존도 수준', kind: 'enum', options: opt(['independent', '독립'], ['assisted', '보조 필요'], ['dependent', '의존']) },
      { key: 'primary_space', label: '주거 공간', kind: 'space' },
    ],
  },
  {
    title: '③ 생활 패턴',
    fields: [
      { key: 'wake_time', label: '기상 시각', kind: 'time' },
      { key: 'sleep_time', label: '취침 시각', kind: 'time' },
    ],
  },
  {
    title: '④ 개인 선호',
    fields: [
      { key: 'preferred_temp_min', label: '최소 선호 온도', kind: 'num', unit: '°C', step: '0.5' },
      { key: 'preferred_temp_max', label: '최대 선호 온도', kind: 'num', unit: '°C', step: '0.5' },
      { key: 'preferred_lux', label: '선호 작업 조도', kind: 'num', unit: 'lux' },
      { key: 'quiet_start', label: '방해금지 시작', kind: 'time' },
      { key: 'quiet_end', label: '방해금지 종료', kind: 'time' },
    ],
  },
  {
    title: '⑤ 건강 및 안전',
    sensitive: true,
    fields: [
      { key: 'cognitive_level', label: '인지 수준', kind: 'enum', options: opt(['normal', '정상'], ['mild', '경도'], ['moderate', '중등도']) },
      { key: 'chronic_conditions', label: '만성 질환', kind: 'textarea' },
      { key: 'medications', label: '복약 스케줄', kind: 'textarea' },
    ],
  },
  {
    // 메신저 계정 = aib-auth profile definition 의 평탄 스칼라 키(다른 필드와 동일 처리). Gateway 가
    // messenger_routing 투영 시 nested accounts{telegram,discord} 로 조립한다(auth_s2s.projectMessengerRouting).
    title: '⑥ 메신저 연동',
    fields: [
      { key: 'account_telegram', label: 'Telegram ID', kind: 'text' },
      { key: 'account_discord', label: 'Discord ID', kind: 'text' },
    ],
  },
];

// 폼이 관리하는 전 키(hydrate/serialize 공통 소스 — 스키마 정본과 동일 순서).
export const ALL_FIELDS: FieldDef[] = LAYERS.flatMap((l) => l.fields);
const NUM_KEYS = new Set(ALL_FIELDS.filter((f) => f.kind === 'num').map((f) => f.key));

// 빈값 직렬화: 폼이 관리하는 키는 authoritative — 비우면 null 로 보내 미러에서 삭제(coarse merge 미지정=유지 회피).
const numOrNull = (s: string) => { const t = s.trim(); if (t === '') return null; const n = Number(t); return Number.isFinite(n) ? n : null; };
const orNull = (s: string) => (s.trim() === '' ? null : s.trim());

// profileData(서버) → draft(폼 문자열). 전 키 문자열화(미설정=빈문자열). 메신저 account_* 도 평탄 스칼라.
export function hydrate(pd: Record<string, any>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of ALL_FIELDS) out[f.key] = pd[f.key] == null ? '' : String(pd[f.key]);
  return out;
}

// draft → profile_data 페이로드. 폼이 관리하는 키는 authoritative(빈값=null=삭제). NUMBER 키만 수치 변환.
export function buildProfile(draft: Record<string, string>): Record<string, any> {
  const out: Record<string, any> = {};
  for (const f of ALL_FIELDS) {
    const raw = draft[f.key] ?? '';
    out[f.key] = NUM_KEYS.has(f.key) ? numOrNull(raw) : orNull(raw);
  }
  return out;
}

// enum 코드 → 한글 라벨(요약 표시용). 미설정·미매칭은 '—'.
export function labelOf(key: string, v: unknown): string {
  if (v == null || v === '') return '—';
  const def = ALL_FIELDS.find((f) => f.key === key);
  return def?.options?.find((o) => o.v === v)?.l ?? String(v);
}

// 단일 프로필 필드 — enum/num/date/time/text/textarea/space(동적 공간 옵션).
export function ProfileField({ def, spaces, value, onChange }: { def: FieldDef; spaces: Space[]; value: string; onChange: (v: string) => void }) {
  return (
    <label className={`pf${def.kind === 'textarea' ? ' pf-wide' : ''}`}>
      {def.label}{def.unit && <span className="unit"> ({def.unit})</span>}
      {def.kind === 'enum' ? (
        <select value={value} onChange={(e) => onChange(e.target.value)}>
          <option value="">—</option>
          {def.options!.map((o) => <option key={o.v} value={o.v}>{o.l}</option>)}
        </select>
      ) : def.kind === 'space' ? (
        <select value={value} onChange={(e) => onChange(e.target.value)}>
          <option value="">—</option>
          {spaces.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
        </select>
      ) : def.kind === 'textarea' ? (
        <textarea value={value} rows={2} onChange={(e) => onChange(e.target.value)} />
      ) : (
        <input
          type={def.kind === 'num' ? 'number' : def.kind === 'time' ? 'time' : def.kind === 'date' ? 'date' : 'text'}
          step={def.step}
          value={value}
          onChange={(e) => onChange(e.target.value)}
        />
      )}
    </label>
  );
}

// 5레이어 프로필 폼 본문(controlled). 제출 버튼·저장 로직은 소비 화면 소유(form 중첩 회피 — div 컨테이너).
// 민감 레이어(🔴 ⑤): autoReveal=true(본인 /profile §9-B)면 즉시 표시, false(M6 caregiver)면 reveal 게이트.
export function ProfileFields({ draft, set, spaces, autoReveal }: {
  draft: Record<string, string>; set: (k: string, v: string) => void; spaces: Space[]; autoReveal?: boolean;
}) {
  const [reveal, setReveal] = useState(!!autoReveal);
  return (
    <div className="profile-form">
      {LAYERS.map((layer) => (
        <fieldset key={layer.title} className={`profile-layer${layer.sensitive ? ' sensitive' : ''}`}>
          <legend>{layer.title}{layer.sensitive && <span className="sensitive-tag"> 🔴 민감</span>}</legend>
          {layer.sensitive && !reveal ? (
            <button type="button" className="btn-link reveal" onClick={() => setReveal(true)}>민감 정보 표시·편집</button>
          ) : (
            <div className="field-grid">
              {layer.fields.map((f) => (
                <ProfileField key={f.key} def={f} spaces={spaces} value={draft[f.key] ?? ''} onChange={(v) => set(f.key, v)} />
              ))}
            </div>
          )}
        </fieldset>
      ))}
    </div>
  );
}
