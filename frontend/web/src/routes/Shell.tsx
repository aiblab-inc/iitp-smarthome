// 인증 셸 — 얇은 상단 내비(설계 §11-7). 데스크톱 고정. resident 게이팅은 진입 가드(app.tsx)가,
// admin:* 게이팅(관리▾·/admin)은 여기서 scope 로 처리. 셸이 단일 /ws 소유 + 전역 토스트 레인(§11-7):
// WS 알림 이벤트(commissioning_result)를 토스트로 브리지하고, 우상단 뷰포트·내비 종을 렌더한다.
import { useEffect } from 'react';
import { NavLink, Outlet, useNavigate } from 'react-router-dom';
import { useAuth } from '../AuthContext';
import { useWS } from '../WSContext';
import { useExtUI } from '../ExtUIContext';
import { extLabel } from '@omnihub/ui';
import { ADMIN_MENU } from '../adminMenu';
import { ElevationBadge } from '../components/ElevationBadge';
import { ToastViewport, NotificationBell, useToasts } from '../components/toast';

export function Shell() {
  const { user, isAdmin, logout } = useAuth();
  const { onNotify } = useWS();
  // enabled(running)+ui 선언 확장의 동적 내비 진입점(D32 §11-5-ui) — disabled/removed 는 자동 미노출.
  const { entries: extEntries } = useExtUI();
  const { push } = useToasts();
  const navigate = useNavigate();

  // WS 알림 이벤트 → 전역 토스트 브리지(§11-7). 현재 = 커미셔닝 결과(성공/실패).
  useEffect(() => onNotify((m) => {
    if (m.type === 'commissioning_result') {
      const tag = m.node_id ? ` (${m.node_id})` : '';
      // WS 알림 = "놓친 이벤트" → persist=true 로 종 이력 적재(err 은 항상 적재).
      if (m.success) push('success', `기기 등록 완료${tag}`, true);
      else push('err', `기기 등록 실패${tag}${m.reason ? `: ${m.reason}` : ''}`);
    }
  }), [onNotify, push]);

  const onLogout = async () => {
    await logout();
    navigate('/login', { replace: true });
  };

  return (
    <div className="shell">
      <header className="shell-nav">
        <div className="shell-nav-left">
          <span className="shell-brand">OmniHub</span>
          <nav className="shell-links">
            <NavLink to="/" end>홈</NavLink>
            <NavLink to="/automation">자동화</NavLink>
            <NavLink to="/devices">기기</NavLink>
            <NavLink to="/profile">프로필</NavLink>
            {extEntries.map((e) => (
              <NavLink key={e.name} to={`/ext/${encodeURIComponent(e.name)}`}>{extLabel(e.ui.title, e.name)}</NavLink>
            ))}
            {isAdmin && (
              // 관리▾ 드롭다운(frontend.md §11-7) — 어느 admin 하위 화면에서든 동급 메뉴로 즉시 이동.
              // hover/focus-within 개폐(데스크톱 고정 §11-7 전제), '관리' 링크 자체는 /admin 인덱스.
              <div className="nav-dd">
                {/* 캐럿은 aria-hidden — 접근성 이름을 '관리'로 보존(E2E getByRole name 계약 포함) */}
                <NavLink to="/admin" className="nav-dd-root">관리<span className="nav-dd-caret" aria-hidden="true"> ▾</span></NavLink>
                <div className="nav-dd-menu">
                  {ADMIN_MENU.map((m) => (
                    <NavLink key={m.to} to={m.to}>{m.label}</NavLink>
                  ))}
                </div>
              </div>
            )}
          </nav>
        </div>
        <div className="shell-nav-right">
          <ElevationBadge />
          <NotificationBell />
          <div className="shell-account">
            <span className="shell-user">{user?.name || user?.username || '사용자'}</span>
            <button className="shell-logout" onClick={onLogout}>로그아웃</button>
          </div>
        </div>
      </header>
      <main className="shell-main">
        <Outlet />
      </main>
      <ToastViewport />
    </div>
  );
}
