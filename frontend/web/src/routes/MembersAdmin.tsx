// M6/M7 구성원 (`/admin/members`, admin:*) — 전 세대원 프로필 관리 + 온보딩/생명주기(설계 §11-10).
// SDK 경로 정렬(2026-06-29). 프로필 데이터·계정은 aib-auth 에 위임하고 자체 폼을 발명하지 않는다.
//
//   읽기(로스터+프로필)  : authClient.admin.getUsers()      — AdminUser[] {id,email,name,roles,groups,status,profileData}
//   프로필 편집(타/본인) : PUT /api/member-profiles/{id}    — Gateway scope-gate(admin:*/self)→aib-auth /internal B3
//                                                              + state:home:profiles write-through(Agent 미러)
//   신원 편집(이름·이메일): admin.updateUserName·updateUserEmail (SDK 직접, aib-auth v0.16.0 /admin/users/{id}/{name,email})
//                          — name·email 은 top-level User 필드라 미러(profileData-only) 무영향. 로스터·이름 피커는
//                            라이브(getUsers/ListMembers) 라 별도 미러 동기 불요. email 은 서버가 형식·중복 검증.
//                          로그인 아이디(username, v0.17.0 식별자)는 가입 시 확정·불변 — 편집 API 없음(표시만).
//                          email 은 로그인 ID 가 아니라 연락·복구 앵커.
//   PIN 초기화           : admin.resetUserPin (SDK 직접, DELETE /admin/users/{id}/pin) — PIN·잠금(fail_count) 제거뿐,
//                          관리자는 값을 설정 못 함(본인만 /profile setPin). 분실·연속실패 잠김 복구용.
//                          상태(set/locked)는 admin.getUserPinStatus 로 조회(값 비노출).
//   온보딩(M7)          : admin.createUser()(SDK)           — status=ACTIVE 면 resident role/group 자동배정
//                                                              (seed assign_on_activation:true)→omnihub:resident 자동전파.
//                                                              그 뒤 PUT 으로 미러 시드(getUsers 는 라이브라
//                                                              로스터엔 즉시 보이지만 Agent 미러는 PUT 전까지 비어있음).
//   생명주기(M7)        : resetUserPassword·updateUserStatus·deleteUser (전부 SDK 직접 — /admin/* 는 service 토큰 거부)
//                          delete 만 그 뒤 DELETE /api/member-profiles/{id} 로 Gateway 미러 고아 정리(멱등).
//
// ⚠️ 프로필 키 = aib-auth 정본 스키마(`deploy/auth/config/profile-definitions.json`, PROFILE_DEFINITIONS_PATH)와
//   1:1 정합해야 한다 — aib-auth 가 enabled 정의의 regex 를 검증하고, 소비자가 바로 그 키를 읽는다:
//   Agent(core.py)=role_in_family·age_group·dependency_level·mobility·cognitive_level·chronic_conditions·
//   medications·preferred_temp_min/max·preferred_lux·wake_time·sleep_time, Gateway→messenger 투영=
//   quiet_start·quiet_end·account_telegram·account_discord. aib-auth 는 미지 키를 거부하지 않으므로 키가 틀리면 에러 없이
//   조용히 잘못 저장→소비자 미독. member-profiles.md §2 는 seed 와 불일치했고(2026-06-29 발견) seed 를
//   정본으로 정렬, 스키마 외 키(work_schedule 등) 제거, quiet 는 notification_quiet_*→quiet_* 로 개명(소비자 키).
//   미소비 dead 필드 birthdate·gender·emergency_contacts 제거(2026-06-29). primary_space 는 세대원↔방
//   핵심 관계라 유지(현재 미소비, 추후 자동화 배선 갭).
//   메신저=평탄 스칼라 account_telegram·account_discord(profile definition 정의 필드, 다른 필드와 동일 처리)
//   → Gateway projectMessengerRouting 이 nested accounts{telegram,discord} 로 조립해 messenger 에 투영.
//   이름(name)·이메일(email)은 top-level User 필드라 B3(profile_data)·미러 비경유 — admin 대리변경은 aib-auth v0.16.0
//   전용 /admin/users/{id}/{name,email} (updateUserName/updateUserEmail)로 처리한다. 본인도 /profile updateMe 로 변경 가능.
//
// 웹 가드(load-bearing): aib-auth status 전환엔 last-admin 가드가 없으므로(delete 만 409 보호) 웹이 1차 방어선 —
//   본인·마지막 admin 의 INACTIVE/SUSPENDED·삭제·멤버십해제를 사전 비활성(세대 lockout 방지). 로스터는
//   status ∈ {ACTIVE,INACTIVE,SUSPENDED} 만(DELETED 익명화 고스트·PENDING 제외).
import { useEffect, useMemo, useState } from 'react';
import type { AdminUser, UserPinStatus } from '@aiblab/auth-browser-sdk';
import { authClient } from '../auth';
import { apiGet, apiPut } from '../api';
import { useAuth } from '../AuthContext';
import { useToasts } from '../components/toast';
import { ProfileFields, hydrate, buildProfile, labelOf, type Space } from '../components/profileForm';

// aib-auth 예약 admin role(seeder SystemRoleAdmin) — 로스터 멤버십 표기·last-admin 카운트의 기준.
const ADMIN_ROLE = '__admin__';
// 거주자 멤버십(seed) — 멤버십 해제(M7) 시 role/group 양쪽에서 제외.
const RESIDENT_ROLE = 'resident';
const RESIDENT_GROUP = 'omnihub-residents';
const ROSTER_STATUSES = new Set(['ACTIVE', 'INACTIVE', 'SUSPENDED']);

// v0.17.0: 로그인 아이디 = username(가입 시 확정·불변 — 관리자 편집 API 없음), email = 연락·복구용.
// 서버 로스터/생성 응답엔 username 이 실리지만 SDK AdminUser 타입에 아직 미노출(타입 갭) → 로컬 보강.
type MemberUser = AdminUser & { username?: string };

// 프로필 폼 스키마(LAYERS)·직렬화(hydrate/buildProfile)·필드 렌더(ProfileFields)·요약 라벨(labelOf)·
// Space 타입은 공유 모듈 `components/profileForm` 로 추출(2026-06-30) — M6·/profile(U6/U7) 공용, 중복 0.

export function MembersAdmin() {
  const { user } = useAuth();
  const selfId = user?.id ?? '';
  const { push } = useToasts();

  const [members, setMembers] = useState<MemberUser[]>([]);
  const [spaces, setSpaces] = useState<Space[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState(false);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [showAdd, setShowAdd] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState<MemberUser | null>(null);

  const isAdminUser = (u: AdminUser) => u.roles?.includes(ADMIN_ROLE);
  const adminCount = useMemo(() => members.filter(isAdminUser).length, [members]);
  const spaceName = (id?: string) => spaces.find((s) => s.id === id)?.name ?? (id ? `(${id})` : '—');

  const load = () => {
    setLoading(true);
    return Promise.all([
      authClient.admin.getUsers(),
      apiGet<Space[]>('/api/spaces').catch(() => [] as Space[]),
    ])
      .then(([users, sp]) => {
        setMembers(users.filter((u) => ROSTER_STATUSES.has(u.status)));
        setSpaces(sp ?? []);
        setLoadError(false);
      })
      .catch(() => setLoadError(true))
      .finally(() => setLoading(false));
  };
  useEffect(() => { void load(); }, []);

  const selected = members.find((m) => m.id === selectedId) ?? null;

  return (
    <div className="admin-screen members-screen">
      <div className="admin-head">
        <h2>구성원</h2>
        <button className="btn-cta" onClick={() => setShowAdd(true)} disabled={loading}>+ 세대원 추가</button>
      </div>

      {loading ? (
        <p className="admin-note">불러오는 중…</p>
      ) : loadError ? (
        <div className="admin-banner err">구성원을 불러오지 못했습니다. <button className="btn-link" onClick={() => void load()}>다시 시도</button></div>
      ) : (
        <div className="members-layout">
          <ul className="members-roster">
            {members.map((m) => (
              <li key={m.id}>
                <button className={`roster-row${m.id === selectedId ? ' sel' : ''}`} onClick={() => setSelectedId(m.id)}>
                  <span className="roster-name">{m.name || m.username || m.email}{m.id === selfId && <em className="roster-self"> (나)</em>}</span>
                  <span className="roster-meta">
                    <span className={`roster-badge role-${isAdminUser(m) ? 'admin' : 'resident'}`}>{isAdminUser(m) ? '관리자' : '거주자'}</span>
                    <span className={`roster-badge status-${m.status.toLowerCase()}`}>{m.status}</span>
                  </span>
                  <span className="roster-sub">
                    {labelOf('role_in_family', m.profileData?.role_in_family)} · {labelOf('age_group', m.profileData?.age_group)} · {spaceName(m.profileData?.primary_space)}
                  </span>
                </button>
              </li>
            ))}
            {members.length === 0 && <li className="admin-note">등록된 세대원이 없습니다.</li>}
          </ul>

          {selected ? (
            <MemberDetail
              key={selected.id}
              member={selected}
              spaces={spaces}
              isSelf={selected.id === selfId}
              isLastAdmin={isAdminUser(selected) && adminCount <= 1}
              push={push}
              onChanged={load}
              onDeleteIntent={() => setConfirmDelete(selected)}
            />
          ) : (
            <div className="member-detail empty"><p className="admin-note">세대원을 선택하면 프로필과 계정 관리가 표시됩니다.</p></div>
          )}
        </div>
      )}

      {showAdd && <AddMemberModal spaces={spaces} push={push} onClose={() => setShowAdd(false)} onDone={() => { setShowAdd(false); void load(); }} />}
      {confirmDelete && (
        <DeleteMemberModal
          member={confirmDelete}
          push={push}
          onClose={() => setConfirmDelete(null)}
          onDone={() => { setConfirmDelete(null); setSelectedId(null); void load(); }}
        />
      )}
    </div>
  );
}

type Push = (kind: 'info' | 'err', msg: string) => void;

// ── 프로필 편집 + 생명주기 상세 ─────────────────────────────────────────────
function MemberDetail({ member, spaces, isSelf, isLastAdmin, push, onChanged, onDeleteIntent }: {
  member: MemberUser; spaces: Space[]; isSelf: boolean; isLastAdmin: boolean; push: Push; onChanged: () => void; onDeleteIntent: () => void;
}) {
  const pd = member.profileData ?? {};
  // draft = 폼이 관리하는 전 키의 문자열 표현(스키마 정본 키와 1:1). 모든 필드 flat.
  const [draft, setDraft] = useState<Record<string, string>>(() => hydrate(pd));
  const [saving, setSaving] = useState(false);

  // 신원(이름·이메일) 편집 — top-level User 필드(미러 profileData-only 무영향, aib-auth v0.16.0 admin 직접).
  const [name, setName] = useState(member.name ?? '');
  const [email, setEmail] = useState(member.email ?? '');

  // 계정 액션 상태
  const [newStatus, setNewStatus] = useState(member.status);
  const [resetPw, setResetPw] = useState('');
  const [pin, setPin] = useState<UserPinStatus | null>(null);
  const [busy, setBusy] = useState(false);

  // 위임 PIN 상태(set/locked) 조회 — 값은 비노출(getUserPinStatus). MemberDetail 은 member.id 로 remount 되므로 1회.
  useEffect(() => {
    let live = true;
    authClient.admin.getUserPinStatus(member.id)
      .then((s) => { if (live) setPin(s); })
      .catch(() => { if (live) setPin(null); });
    return () => { live = false; };
  }, [member.id]);

  const set = (k: string, v: string) => setDraft((d) => ({ ...d, [k]: v }));

  const save = async () => {
    setSaving(true);
    try {
      await apiPut(`/api/member-profiles/${member.id}`, { profile_data: buildProfile(draft) });
      push('info', '프로필 저장됨');
      onChanged();
    } catch {
      push('err', '프로필 저장 실패');
    } finally {
      setSaving(false);
    }
  };

  const changeStatus = async () => {
    if (newStatus === member.status) return;
    setBusy(true);
    try {
      await authClient.admin.updateUserStatus(member.id, newStatus as 'ACTIVE' | 'INACTIVE' | 'SUSPENDED');
      push('info', `상태 → ${newStatus}`);
      onChanged();
    } catch (e: any) {
      push('err', `상태 변경 실패: ${e?.message ?? ''}`);
    } finally {
      setBusy(false);
    }
  };

  const doReset = async () => {
    if (resetPw.length < 8) { push('err', '임시 비밀번호는 8자 이상'); return; }
    setBusy(true);
    try {
      await authClient.admin.resetUserPassword(member.id, resetPw);
      setResetPw('');
      push('info', '비밀번호 재설정됨 — 대상자 전 세션 폐기(재로그인 필요)');
    } catch (e: any) {
      push('err', `재설정 실패: ${e?.message ?? ''}`);
    } finally {
      setBusy(false);
    }
  };

  const saveName = async () => {
    const v = name.trim();
    if (!v || v === member.name) return;
    setBusy(true);
    try {
      await authClient.admin.updateUserName(member.id, v);
      push('info', '이름 변경됨');
      onChanged();
    } catch (e: any) {
      push('err', `이름 변경 실패: ${e?.message ?? ''}`);
    } finally {
      setBusy(false);
    }
  };

  const saveEmail = async () => {
    const v = email.trim();
    if (!v || v === member.email) return;
    setBusy(true);
    try {
      await authClient.admin.updateUserEmail(member.id, v);
      push('info', '이메일 변경됨(연락·복구용 — 로그인 아이디는 불변)');
      onChanged();
    } catch (e: any) {
      push('err', `이메일 변경 실패: ${e?.message ?? '형식·중복 확인'}`);
    } finally {
      setBusy(false);
    }
  };

  // PIN 초기화 = 값/잠금 제거뿐(admin 은 값 설정 불가 — 본인만 /profile setPin). 분실·연속실패 잠김 복구용.
  const resetPinNow = async () => {
    setBusy(true);
    try {
      await authClient.admin.resetUserPin(member.id);
      const s = await authClient.admin.getUserPinStatus(member.id).catch(() => null);
      setPin(s);
      push('info', 'PIN 초기화됨 — 본인이 /프로필에서 재설정');
    } catch (e: any) {
      push('err', `PIN 초기화 실패: ${e?.message ?? ''}`);
    } finally {
      setBusy(false);
    }
  };

  const removeMembership = async () => {
    setBusy(true);
    try {
      const [roles, groups] = await Promise.all([authClient.admin.getRoles(), authClient.admin.getGroups()]);
      const roleId = roles.find((r) => r.name === RESIDENT_ROLE)?.id;
      const groupId = groups.find((g) => g.name === RESIDENT_GROUP)?.id;
      if (roleId) await authClient.admin.removeRoleMember(roleId, member.id).catch(() => {});
      if (groupId) await authClient.admin.removeGroupMember(groupId, member.id).catch(() => {});
      push('info', '거주자 멤버십 해제됨(계정 유지)');
      onChanged();
    } catch (e: any) {
      push('err', `멤버십 해제 실패: ${e?.message ?? ''}`);
    } finally {
      setBusy(false);
    }
  };

  const lockoutGuard = isSelf || isLastAdmin; // 본인·마지막 admin lockout 방지

  return (
    <div className="member-detail">
      <header className="member-detail-head">
        <h3>{member.name || member.username || member.email}</h3>
        <span className="member-email">{member.username ? `아이디 ${member.username} · ` : ''}{member.email}</span>
        <button className="btn-cta" onClick={() => void save()} disabled={saving}>{saving ? '저장 중…' : '프로필 저장'}</button>
      </header>
      <p className="field-hint member-name-note">로그인 아이디(username)는 가입 시 확정된 불변 값입니다. 이름·이메일(연락·복구용)은 아래 <b>계정 관리</b>에서 변경합니다(이메일은 서버가 형식·중복 검증). 비밀번호·위임 PIN 도 같은 곳에서 재설정합니다.</p>

      {/* M6 caregiver = 민감 레이어 reveal 게이트(autoReveal 미지정). 공유 폼(components/profileForm). */}
      <ProfileFields draft={draft} set={set} spaces={spaces} />

      {/* ── 계정 관리(M7) ── */}
      <section className="account-actions">
        <h4>계정 관리</h4>

        <div className="acct-row">
          <span className="acct-label">이름</span>
          <input type="text" value={name} placeholder="홍길동" onChange={(e) => setName(e.target.value)} disabled={busy} />
          <button className="btn-sec" onClick={() => void saveName()} disabled={busy || !name.trim() || name.trim() === member.name}>변경</button>
        </div>

        <div className="acct-row">
          <span className="acct-label">이메일(연락·복구용)</span>
          <input type="email" value={email} placeholder="member@family.local" onChange={(e) => setEmail(e.target.value)} disabled={busy} />
          <button className="btn-sec" onClick={() => void saveEmail()} disabled={busy || !email.trim() || email.trim() === member.email}>변경</button>
          <span className="field-hint">로그인 아이디와 무관(비밀번호 복구 채널)</span>
        </div>

        <div className="acct-row">
          <span className="acct-label">계정 상태</span>
          <select value={newStatus} onChange={(e) => setNewStatus(e.target.value as AdminUser['status'])} disabled={busy}>
            <option value="ACTIVE">ACTIVE (정상)</option>
            <option value="INACTIVE" disabled={lockoutGuard}>INACTIVE (비활성·가역)</option>
            <option value="SUSPENDED" disabled={lockoutGuard}>SUSPENDED (정지)</option>
          </select>
          <button className="btn-sec" onClick={() => void changeStatus()} disabled={busy || newStatus === member.status}>적용</button>
          {lockoutGuard && <span className="field-hint">본인·마지막 관리자는 비활성/정지 불가(lockout 방지)</span>}
        </div>

        {!isSelf && (
          <div className="acct-row">
            <span className="acct-label">비밀번호 재설정</span>
            <input type="text" value={resetPw} placeholder="임시 비밀번호(8자+)" onChange={(e) => setResetPw(e.target.value)} disabled={busy} />
            <button className="btn-sec" onClick={() => void doReset()} disabled={busy || resetPw.length < 8}>재설정</button>
            <span className="field-hint">대상자 전 세션 폐기 → 가족에 직접 전달, 본인이 /프로필에서 변경</span>
          </div>
        )}

        <div className="acct-row">
          <span className="acct-label">위임 PIN</span>
          <span className="pin-status">{pin == null ? '상태 확인 중…' : pin.set ? (pin.locked ? '설정됨 · 🔒 잠김' : '설정됨') : '미설정'}</span>
          <button className="btn-sec" onClick={() => void resetPinNow()} disabled={busy || (pin != null && !pin.set && !pin.locked)}>초기화</button>
          <span className="field-hint">PIN·잠금 제거(값은 본인만 /프로필에서 설정) — 분실·연속실패 잠김 복구용</span>
        </div>

        <div className="acct-row">
          <span className="acct-label">거주자 멤버십</span>
          <button className="btn-sec" onClick={() => void removeMembership()} disabled={busy || lockoutGuard}>해제(계정 유지)</button>
          <span className="field-hint">resident role/group 제외 — 계정·로그인은 유지</span>
        </div>

        <div className="acct-row danger">
          <span className="acct-label">계정 삭제</span>
          <button className="btn-danger" onClick={onDeleteIntent} disabled={busy || isSelf || isLastAdmin}>영구 삭제…</button>
          <span className="field-hint">비가역(익명화). {isSelf ? '본인 계정은 삭제 불가' : isLastAdmin ? '마지막 관리자는 삭제 불가' : '확인 단계 필요'}</span>
        </div>
      </section>
    </div>
  );
}

// ── 세대원 추가(M7 온보딩) ───────────────────────────────────────────────
function AddMemberModal({ spaces, push, onClose, onDone }: { spaces: Space[]; push: Push; onClose: () => void; onDone: () => void }) {
  const [username, setUsername] = useState('');
  const [email, setEmail] = useState('');
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [primarySpace, setPrimarySpace] = useState('');
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    const uname = username.trim().toLowerCase();
    if (!uname || !name.trim() || password.length < 8) { push('err', '로그인 아이디·이름·임시 비밀번호(8자+) 필요'); return; }
    setBusy(true);
    try {
      // (1) SDK 직접 생성 — status 기본 ACTIVE → resident role/group 자동배정(omnihub:resident 자동전파).
      //     username = 로그인 아이디(불변, 서버가 형식·중복 검증). 이메일은 연락·복구용 — 미입력 시 가상 생성.
      const profileData: Record<string, any> = primarySpace ? { primary_space: primarySpace } : {};
      const created = await authClient.admin.createUser({ username: uname, email: email.trim() || `${uname}@family.local`, name: name.trim(), password, profileData });
      // (2) Gateway 미러 시드 — getUsers 는 라이브라 로스터엔 즉시 보이지만 Agent 미러(state:home:profiles)는
      //     PUT write-through 전까지 비어있다. 최초 1회 PUT 으로 미러 엔트리를 만든다(best-effort).
      try { await apiPut(`/api/member-profiles/${created.id}`, { profile_data: profileData }); }
      catch { push('err', '계정은 생성됐으나 프로필 미러 시드 실패(추후 프로필 저장 시 정합)'); }
      push('info', `${name.trim()} 등록됨 — 로그인 아이디·임시 비밀번호를 가족에 전달`);
      onDone();
    } catch (e: any) {
      push('err', `세대원 추가 실패: ${e?.message ?? ''}`);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal-card" onClick={(e) => e.stopPropagation()}>
        <h3 className="modal-title">세대원 추가</h3>
        <p className="modal-note">관리자가 계정을 직접 생성합니다(메일 미발송·즉시 ACTIVE·거주자 자동). 로그인 아이디·임시 비밀번호는 가족에 직접 전달하고, 본인이 /프로필에서 비밀번호를 변경합니다. 아이디는 이후 변경할 수 없습니다.</p>
        <label className="pf">로그인 아이디<input value={username} onChange={(e) => setUsername(e.target.value)} placeholder="gildong (3–30자, 소문자·숫자·._-)" autoComplete="off" /></label>
        <label className="pf">이름<input value={name} onChange={(e) => setName(e.target.value)} placeholder="홍길동" /></label>
        <label className="pf">이메일 (연락·복구용, 미입력 시 가상 생성)<input type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="member@family.local" /></label>
        <label className="pf">임시 비밀번호<input type="text" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="8자 이상" /></label>
        <label className="pf">주 거주 공간(선택)
          <select value={primarySpace} onChange={(e) => setPrimarySpace(e.target.value)}>
            <option value="">—</option>
            {spaces.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
          </select>
        </label>
        <div className="modal-actions">
          <button className="btn-sec" onClick={onClose} disabled={busy}>취소</button>
          <button className="btn-cta" onClick={() => void submit()} disabled={busy}>{busy ? '생성 중…' : '추가'}</button>
        </div>
      </div>
    </div>
  );
}

// ── 계정 삭제(M7) — 명시적 타이핑 확인 + 2-call(SDK deleteUser → Gateway 미러 purge) ──────────
// step-up: delete 는 browser→aib-auth /admin/* 직접이라 Gateway critical 게이트(§2.5)를 안 거친다 →
// fetchWithStepUp 승격 경로 대상 아님(advisory, 사용자 확정 이연). 실 서버 보장 = aib-auth 마지막 __admin__
// 409 거부 + 웹 self/last-admin 사전 비활성(상위) + 본 이름-타이핑 명시 확인.
function DeleteMemberModal({ member, push, onClose, onDone }: { member: AdminUser; push: Push; onClose: () => void; onDone: () => void }) {
  const [typed, setTyped] = useState('');
  const [busy, setBusy] = useState(false);
  const match = typed.trim() === (member.name || member.email);

  const doDelete = async () => {
    if (!match) return;
    setBusy(true);
    try {
      await authClient.admin.deleteUser(member.id);                  // (1) aib-auth 익명화(정본)
      // (2) Gateway 미러 고아 정리(멱등·204). apiDelete 는 json() 기대라 204 본문 없음 → 직접 호출.
      try { await authClient.fetchWithStepUp(`/api/member-profiles/${member.id}`, { method: 'DELETE' }); }
      catch { /* 미러 정리는 backstop(재미러 status 게이트)이 자가치유 — 삭제 자체는 성공 */ }
      push('info', `${member.name || member.email} 삭제됨`);
      onDone();
    } catch (e: any) {
      push('err', `삭제 실패: ${e?.message ?? '마지막 관리자는 삭제 불가'}`);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal-card danger" onClick={(e) => e.stopPropagation()}>
        <h3 className="modal-title">계정 영구 삭제</h3>
        <p className="modal-note"><b>{member.name || member.email}</b> 계정을 영구 삭제(익명화)합니다. <b>비가역</b>입니다. 확인하려면 아래에 <code>{member.name || member.email}</code> 를 입력하세요.</p>
        <input className="modal-input" value={typed} onChange={(e) => setTyped(e.target.value)} placeholder={member.name || member.email} autoFocus />
        <div className="modal-actions">
          <button className="btn-sec" onClick={onClose} disabled={busy}>취소</button>
          <button className="btn-danger" onClick={() => void doDelete()} disabled={busy || !match}>{busy ? '삭제 중…' : '영구 삭제'}</button>
        </div>
      </div>
    </div>
  );
}

