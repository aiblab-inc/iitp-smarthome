// /login — aib-auth Browser SDK OAuth(ID/PW) + MFA + 패스키(설계 §11-3·§11-7). 인증 SDK 위임.
import { useState } from 'react';
import { Navigate, useNavigate } from 'react-router-dom';
import { startAuthentication } from '@simplewebauthn/browser';
import { authClient } from '../auth';
import { useAuth } from '../AuthContext';

export function Login() {
  const { isAuthed, loading, refresh } = useAuth();
  const navigate = useNavigate();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [mode, setMode] = useState<'password' | 'mfa'>('password');
  const [mfaToken, setMfaToken] = useState('');
  const [code, setCode] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  if (!loading && isAuthed) return <Navigate to="/" replace />;

  const succeed = async () => {
    await refresh();
    navigate('/', { replace: true });
  };

  const onPassword = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      const result = await authClient.login({ username, passwordHash: password });
      if ('mfaRequired' in result && result.mfaRequired) {
        if (result.mfaSetupRequired) {
          setError('MFA 등록이 필요한 계정입니다. 모바일/설정에서 MFA를 먼저 등록해 주세요.');
        } else {
          setMfaToken(result.mfaToken);
          setMode('mfa');
        }
      } else {
        await succeed();
      }
    } catch (err: any) {
      setError(err?.message || '로그인에 실패했습니다. 아이디와 비밀번호를 확인해 주세요.');
    } finally {
      setBusy(false);
    }
  };

  const onMfa = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      await authClient.loginVerifyMFA({ mfaToken, code });
      await succeed();
    } catch (err: any) {
      setError(err?.message || 'MFA 코드 확인에 실패했습니다.');
    } finally {
      setBusy(false);
    }
  };

  const onPasskey = async () => {
    setError(null);
    if (!username) {
      setError('패스키 로그인을 위해 아이디를 먼저 입력해 주세요.');
      return;
    }
    setBusy(true);
    try {
      const { hasPasskey } = await authClient.getPasskeyUserStatus(username);
      if (!hasPasskey) {
        setError('이 아이디에 등록된 패스키가 없습니다. 비밀번호로 로그인해 주세요.');
        return;
      }
      const { options, challengeToken } = await authClient.passkeyLoginInitiate(username);
      const authenticationResponse = await startAuthentication({ optionsJSON: options });
      await authClient.passkeyLoginVerify({ authenticationResponse, challengeToken });
      await succeed();
    } catch (err: any) {
      setError(err?.message || '패스키 인증에 실패했습니다.');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="auth-screen">
      <div className="auth-card">
        <h1 className="auth-brand">OmniHub</h1>
        <p className="auth-sub">세대 스마트홈 관리</p>

        {error && <div className="auth-error">{error}</div>}

        {mode === 'password' ? (
          <form onSubmit={onPassword} className="auth-form">
            <label>아이디
              <input type="text" autoComplete="username" value={username}
                onChange={(e) => setUsername(e.target.value)} required autoFocus />
            </label>
            <label>비밀번호
              <input type="password" autoComplete="current-password" value={password}
                onChange={(e) => setPassword(e.target.value)} required />
            </label>
            <button type="submit" className="auth-primary" disabled={busy}>
              {busy ? '로그인 중…' : '로그인'}
            </button>
            <button type="button" className="auth-secondary" onClick={onPasskey} disabled={busy}>
              패스키로 로그인
            </button>
          </form>
        ) : (
          <form onSubmit={onMfa} className="auth-form">
            <p className="auth-hint">인증 앱의 6자리 코드를 입력해 주세요.</p>
            <label>MFA 코드
              <input inputMode="numeric" pattern="[0-9]*" maxLength={6} value={code}
                onChange={(e) => setCode(e.target.value)} required autoFocus />
            </label>
            <button type="submit" className="auth-primary" disabled={busy}>
              {busy ? '확인 중…' : '확인'}
            </button>
            <button type="button" className="auth-secondary"
              onClick={() => { setMode('password'); setCode(''); setError(null); }} disabled={busy}>
              뒤로
            </button>
          </form>
        )}
      </div>
    </div>
  );
}
