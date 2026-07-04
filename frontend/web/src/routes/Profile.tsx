// /profile (U6 본인 profileData + U7 메신저 + U12 계정·보안) — 본인 self-service. 설계 frontend.md §11-6-b.
// 프로필 데이터·계정 자격은 aib-auth 에 위임(자체 폼 발명 안 함). 4섹션:
//   ① 신원      : 이름=authClient.updateMe({name})(top-level, 미러 무관) · 로그인 아이디(username)=read-only
//                 (v0.17.0 식별자, 불변) · 이메일(연락·복구용)=read-only(self 변경 경로 부재)
//   ② 프로필·③ 메신저 : 공유 5레이어 폼(ProfileFields, 본인이라 민감 auto-reveal §9-B) →
//                       PUT /api/member-profiles/me (미러 write-through; SDK updateMe(profileData) 는 미러 미갱신이라 불채택)
//   ④ 계정·보안 : 비밀번호·PIN·MFA·Passkey = Browser SDK 직접(§11-6-b). deletePasskey 는 OTT 선발급.
// self-delete(deleteMe)는 범위 제외(2026-06-30 — 계정 생명주기는 admin M6).
import { useEffect, useState } from 'react';
import { startRegistration } from '@simplewebauthn/browser';
import { authClient } from '../auth';
import { apiGet, apiPut } from '../api';
import { useAuth } from '../AuthContext';
import { useToasts } from '../components/toast';
import { ProfileFields, hydrate, buildProfile, type Space } from '../components/profileForm';

type Push = (kind: 'info' | 'err', msg: string) => void;

export function Profile() {
  const { user, refresh } = useAuth();
  const { push } = useToasts();

  // ① 신원
  const [name, setName] = useState(user?.name ?? '');
  const [savingName, setSavingName] = useState(false);

  // ②③ 프로필·메신저
  const [spaces, setSpaces] = useState<Space[]>([]);
  const [draft, setDraft] = useState<Record<string, string>>({});
  const [loaded, setLoaded] = useState(false);
  const [loadErr, setLoadErr] = useState(false);
  const [savingProfile, setSavingProfile] = useState(false);

  useEffect(() => { setName(user?.name ?? ''); }, [user?.name]);

  useEffect(() => {
    Promise.all([
      apiGet<{ profile_data?: Record<string, any> }>('/api/member-profiles/me'),
      apiGet<Space[]>('/api/spaces').catch(() => [] as Space[]),
    ])
      .then(([p, sp]) => { setDraft(hydrate(p?.profile_data ?? {})); setSpaces(sp ?? []); setLoaded(true); })
      .catch(() => setLoadErr(true));
  }, []);

  const set = (k: string, v: string) => setDraft((d) => ({ ...d, [k]: v }));

  const saveName = async () => {
    const v = name.trim();
    if (!v || v === user?.name) return;
    setSavingName(true);
    try { await authClient.updateMe({ name: v }); await refresh(); push('info', '이름이 변경되었습니다'); }
    catch { push('err', '이름 변경 실패'); }
    finally { setSavingName(false); }
  };

  const saveProfile = async () => {
    setSavingProfile(true);
    try { await apiPut('/api/member-profiles/me', { profile_data: buildProfile(draft) }); push('info', '프로필이 저장되었습니다'); }
    catch { push('err', '프로필 저장 실패'); }
    finally { setSavingProfile(false); }
  };

  return (
    <div className="admin-screen profile-screen">
      <div className="admin-head"><h2>프로필</h2></div>

      {/* ① 신원 */}
      <section className="profile-section">
        <h3>신원</h3>
        <div className="acct-row">
          <span className="acct-label">이름</span>
          <input type="text" value={name} placeholder="홍길동" onChange={(e) => setName(e.target.value)} disabled={savingName} />
          <button className="btn-sec" onClick={() => void saveName()} disabled={savingName || !name.trim() || name.trim() === user?.name}>변경</button>
        </div>
        <div className="acct-row">
          <span className="acct-label">로그인 아이디</span>
          <input type="text" value={user?.username ?? ''} readOnly disabled />
          <span className="field-hint">가입 시 확정된 불변 값입니다(변경 불가)</span>
        </div>
        <div className="acct-row">
          <span className="acct-label">이메일(연락·복구용)</span>
          <input type="email" value={user?.email ?? ''} readOnly disabled />
          <span className="field-hint">이메일 변경은 관리자에게 요청하세요(구성원 관리)</span>
        </div>
      </section>

      {/* ②③ 프로필·메신저 */}
      <section className="profile-section">
        <div className="admin-head">
          <h3>프로필 · 메신저</h3>
          <button className="btn-cta" onClick={() => void saveProfile()} disabled={!loaded || savingProfile}>{savingProfile ? '저장 중…' : '프로필 저장'}</button>
        </div>
        {loadErr ? (
          <div className="admin-banner err">프로필을 불러오지 못했습니다.</div>
        ) : !loaded ? (
          <p className="admin-note">불러오는 중…</p>
        ) : (
          <ProfileFields draft={draft} set={set} spaces={spaces} autoReveal />
        )}
      </section>

      {/* ④ 계정·보안 */}
      <AccountSecurity push={push} />
    </div>
  );
}

// ── ④ 계정·보안(U12) — 전부 Browser SDK 직접(§11-6-b). 비밀번호·PIN·MFA·Passkey. ──────────────
function AccountSecurity({ push }: { push: Push }) {
  return (
    <section className="profile-section">
      <h3>계정 · 보안</h3>
      <PasswordChange push={push} />
      <PinSet push={push} />
      <MFASection push={push} />
      <PasskeySection push={push} />
    </section>
  );
}

function PasswordChange({ push }: { push: Push }) {
  const [cur, setCur] = useState('');
  const [next, setNext] = useState('');
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    if (cur.length < 1 || next.length < 8) { push('err', '새 비밀번호는 8자 이상'); return; }
    setBusy(true);
    try {
      await authClient.changePassword({ currentPassword: cur, newPassword: next });
      setCur(''); setNext('');
      push('info', '비밀번호 변경됨 — 다른 기기는 재로그인 필요');
    } catch (e: any) { push('err', `비밀번호 변경 실패: ${e?.message ?? '현재 비밀번호 확인'}`); }
    finally { setBusy(false); }
  };
  return (
    <div className="sec-block">
      <h4>비밀번호 변경</h4>
      <div className="acct-row">
        <input type="password" value={cur} placeholder="현재 비밀번호" onChange={(e) => setCur(e.target.value)} disabled={busy} />
        <input type="password" value={next} placeholder="새 비밀번호(8자+)" onChange={(e) => setNext(e.target.value)} disabled={busy} />
        <button className="btn-sec" onClick={() => void submit()} disabled={busy || !cur || next.length < 8}>변경</button>
      </div>
    </div>
  );
}

function PinSet({ push }: { push: Push }) {
  const [cur, setCur] = useState('');
  const [pin, setPin] = useState('');
  const [busy, setBusy] = useState(false);
  const valid = /^\d{4,6}$/.test(pin);
  const submit = async () => {
    if (!cur || !valid) { push('err', 'PIN은 4~6자리 숫자'); return; }
    setBusy(true);
    try {
      await authClient.setPin({ currentPassword: cur, newPin: pin });
      setCur(''); setPin('');
      push('info', 'PIN 설정됨 — 월패드 chat·민감정보 잠금해제에 사용');
    } catch (e: any) { push('err', `PIN 설정 실패: ${e?.message ?? '현재 비밀번호 확인'}`); }
    finally { setBusy(false); }
  };
  return (
    <div className="sec-block">
      <h4>위임 PIN</h4>
      <p className="field-hint">월패드 chat 발화자 식별·민감정보 잠금해제용 4~6자리. 로그인·승격엔 쓰이지 않습니다.</p>
      <div className="acct-row">
        <input type="password" value={cur} placeholder="현재 비밀번호" onChange={(e) => setCur(e.target.value)} disabled={busy} />
        <input type="text" inputMode="numeric" value={pin} placeholder="새 PIN(4~6자리)" onChange={(e) => setPin(e.target.value.replace(/\D/g, '').slice(0, 6))} disabled={busy} />
        <button className="btn-sec" onClick={() => void submit()} disabled={busy || !cur || !valid}>설정</button>
      </div>
    </div>
  );
}

function MFASection({ push }: { push: Push }) {
  const [enabled, setEnabled] = useState<boolean | null>(null);
  const [setup, setSetup] = useState<{ secret: string; otpauthUrl: string } | null>(null);
  const [code, setCode] = useState('');
  const [busy, setBusy] = useState(false);

  const loadStatus = () => authClient.getMFAStatus().then((s) => setEnabled(s.mfaEnabled)).catch(() => setEnabled(null));
  useEffect(() => { void loadStatus(); }, []);

  const begin = async () => {
    setBusy(true);
    try { setSetup(await authClient.setupMFAInitiate()); }
    catch (e: any) { push('err', `MFA 설정 시작 실패: ${e?.message ?? ''}`); }
    finally { setBusy(false); }
  };
  const verify = async () => {
    if (!/^\d{6}$/.test(code)) { push('err', '6자리 코드를 입력하세요'); return; }
    setBusy(true);
    try {
      // aib-auth 는 self-service 백업 코드를 발급하지 않는다(복구=관리자 경로) — 응답은 {message}뿐(v0.17.0 타입 정정).
      await authClient.setupMFAVerify({ code });
      setSetup(null); setCode(''); setEnabled(true);
      push('info', 'MFA(TOTP) 활성화됨');
    } catch (e: any) { push('err', `MFA 인증 실패: ${e?.message ?? '코드 확인'}`); }
    finally { setBusy(false); }
  };
  const disable = async () => {
    setBusy(true);
    try { await authClient.disableMFA(code ? { code } : undefined); setEnabled(false); setCode(''); push('info', 'MFA 비활성화됨'); }
    catch (e: any) { push('err', `MFA 해제 실패: ${e?.message ?? 'TOTP 코드 필요'}`); }
    finally { setBusy(false); }
  };

  return (
    <div className="sec-block">
      <h4>2단계 인증(TOTP) {enabled != null && <span className={`sec-badge ${enabled ? 'on' : ''}`}>{enabled ? '활성' : '비활성'}</span>}</h4>
      {enabled ? (
        <div className="acct-row">
          <input type="text" inputMode="numeric" value={code} placeholder="현재 TOTP 코드" onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))} disabled={busy} />
          <button className="btn-danger-sm" onClick={() => void disable()} disabled={busy}>비활성화</button>
        </div>
      ) : setup ? (
        <div className="sec-setup">
          <p className="field-hint">인증 앱에 아래 키를 등록한 뒤 6자리 코드를 입력하세요.</p>
          <code className="sec-secret">{setup.secret}</code>
          <a className="btn-link" href={setup.otpauthUrl}>인증 앱으로 열기</a>
          <div className="acct-row">
            <input type="text" inputMode="numeric" value={code} placeholder="6자리 코드" onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))} disabled={busy} />
            <button className="btn-sec" onClick={() => void verify()} disabled={busy || code.length !== 6}>확인·활성화</button>
            <button className="btn-link" onClick={() => { setSetup(null); setCode(''); }} disabled={busy}>취소</button>
          </div>
        </div>
      ) : (
        <button className="btn-sec" onClick={() => void begin()} disabled={busy || enabled == null}>활성화</button>
      )}
    </div>
  );
}

function PasskeySection({ push }: { push: Push }) {
  const [passkeys, setPasskeys] = useState<any[] | null>(null);
  const [busy, setBusy] = useState(false);

  const load = () => authClient.getMFAStatus().then((s) => setPasskeys(s.passkeys ?? [])).catch(() => setPasskeys([]));
  useEffect(() => { void load(); }, []);

  const register = async () => {
    setBusy(true);
    try {
      const { options, challengeToken } = await authClient.passkeyRegisterInitiate();
      const registrationResponse = await startRegistration({ optionsJSON: options });
      await authClient.passkeyRegisterVerify({ registrationResponse, challengeToken });
      await load();
      push('info', '패스키 등록됨');
    } catch (e: any) {
      // 사용자 취소(NotAllowedError)는 조용히 무시
      if (e?.name !== 'NotAllowedError') push('err', `패스키 등록 실패: ${e?.message ?? ''}`);
    } finally { setBusy(false); }
  };

  const remove = async (pk: any) => {
    setBusy(true);
    try {
      // deletePasskey 는 OTT(tmp:auth:account:execute) 필수 — 선발급 후 삭제(§11-6-b).
      const { token } = await authClient.issueOneTimeToken({ scope: 'tmp:auth:account:execute', tokenType: 'UUID', ttlSeconds: 60 });
      await authClient.deletePasskey(pk.id, token);
      await load();
      push('info', '패스키 삭제됨');
    } catch (e: any) { push('err', `패스키 삭제 실패: ${e?.message ?? ''}`); }
    finally { setBusy(false); }
  };

  return (
    <div className="sec-block">
      <h4>패스키(생체인증)</h4>
      {passkeys == null ? <p className="admin-note">불러오는 중…</p> : (
        <>
          {passkeys.length === 0 ? <p className="field-hint">등록된 패스키가 없습니다.</p> : (
            <ul className="sec-passkeys">
              {passkeys.map((pk) => (
                <li key={pk.id} className="acct-row">
                  <span className="acct-label">{pk.name || pk.deviceType || pk.id}</span>
                  {pk.createdAt && <span className="field-hint">{new Date(pk.createdAt).toLocaleDateString()}</span>}
                  <button className="btn-danger-sm" onClick={() => void remove(pk)} disabled={busy}>삭제</button>
                </li>
              ))}
            </ul>
          )}
          <button className="btn-sec" onClick={() => void register()} disabled={busy}>+ 패스키 등록</button>
        </>
      )}
    </div>
  );
}
