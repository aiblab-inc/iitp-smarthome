// 인증 셸 — 얇은 상단 내비(설계 §11-7). 데스크톱 고정. resident 게이팅은 진입 가드(app.tsx)가,
// admin:* 게이팅(관리▾·/admin)은 여기서 scope 로 처리. Stage 1 = 골격(헬스 pill·WS 인디케이터·
// 2-pane 홈은 Stage 2 placeholder). 셸 단일 /ws 소유·토스트 레인도 Stage 2.
import { NavLink, Outlet, useNavigate } from 'react-router-dom';
import { useAuth } from '../AuthContext';
import { ElevationBadge } from '../components/ElevationBadge';

export function Shell() {
  const { user, isAdmin, logout } = useAuth();
  const navigate = useNavigate();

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
            <NavLink to="/profile">프로필</NavLink>
            {isAdmin && <NavLink to="/admin">관리</NavLink>}
          </nav>
        </div>
        <div className="shell-nav-right">
          <ElevationBadge />
          {/* Stage 2: 헬스 pill · WS 연결 인디케이터 · 토스트 종 (§11-7) */}
          <span className="shell-pill" title="서비스 상태(Stage 2)">●</span>
          <div className="shell-account">
            <span className="shell-user">{user?.name || user?.email || '사용자'}</span>
            <button className="shell-logout" onClick={onLogout}>로그아웃</button>
          </div>
        </div>
      </header>
      <main className="shell-main">
        <Outlet />
      </main>
    </div>
  );
}
