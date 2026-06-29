// critical 승격 모달(§11-1) — SDK onStepUp 챌린지를 받아 자격(비밀번호/MFA)을 수집한다.
// 전역 1개 마운트(app.tsx). 자격 확정 시 stepUp.resolve → SDK 가 elevate→원요청 자동 재시도.
// 패스키 승격(elevatePasskeyInitiate + WebAuthn)은 후속 — 현재는 PASSWORD/MFA.
import { useEffect, useState, useSyncExternalStore } from 'react';
import { stepUp } from '../stepUp';

export function StepUpModal() {
  const pending = useSyncExternalStore(stepUp.subscribe, stepUp.getSnapshot);
  const [cred, setCred] = useState('');
  useEffect(() => { setCred(''); }, [pending]);
  if (!pending) return null;

  const methods = pending.ctx.methods ?? [];
  const password = methods.includes('PASSWORD');
  const mfa = !password && methods.includes('MFA');
  const credInput = password || mfa;
  const authType: 'PASSWORD' | 'MFA' = password ? 'PASSWORD' : 'MFA';

  const submit = () => { if (cred.trim()) stepUp.resolve({ authType, credential: cred.trim() }); };
  const cancel = () => stepUp.resolve(null);

  return (
    <div className="modal-backdrop" onClick={cancel}>
      <div className="modal-card" onClick={(e) => e.stopPropagation()}>
        <h3 className="modal-title">보안 확인</h3>
        {credInput ? (
          <>
            <p className="modal-note">
              파괴적 작업(공간·기기 삭제 등)은 본인 확인이 필요합니다. {password ? '비밀번호를' : 'OTP 인증 코드를'} 다시 입력해 주세요.
            </p>
            <input
              type={password ? 'password' : 'text'}
              className="modal-input"
              value={cred}
              onChange={(e) => setCred(e.target.value)}
              placeholder={password ? '비밀번호' : '인증 코드'}
              autoFocus
              onKeyDown={(e) => e.key === 'Enter' && submit()}
            />
            <div className="modal-actions">
              <button className="auth-secondary" onClick={cancel}>취소</button>
              <button className="auth-primary" disabled={!cred.trim()} onClick={submit}>확인</button>
            </div>
          </>
        ) : (
          <>
            <p className="modal-note">이 계정은 패스키 인증이 필요합니다(승격 패스키는 후속 지원). 비밀번호 또는 MFA를 설정해 주세요.</p>
            <div className="modal-actions"><button className="auth-secondary" onClick={cancel}>닫기</button></div>
          </>
        )}
      </div>
    </div>
  );
}
