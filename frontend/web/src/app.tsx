// 웹 SPA 루트(설계 §11-7·§11-8) — 단일 진입 + React Router. 진입 가드: setup/status → 미구성이면
// /setup, 구성됐고 미인증이면 /login, 인증인데 resident baseline 결여면 AccessDenied(fail-open·admin 예외),
// 그 외 셸. scope 게이팅은 클라(resident=진입·admin:*=관리▾)와 서버 403(세부 라우트)이 이중으로 강제.
import { StrictMode, Suspense, lazy, useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter, Routes, Route, Navigate, Outlet, useNavigate } from 'react-router-dom';
import { AuthProvider, useAuth } from './AuthContext';
import { WSProvider } from './WSContext';
import { ToastProvider } from './components/toast';
import { Login } from './routes/Login';
import { Shell } from './routes/Shell';
import { Home } from './routes/Home';
import { AdminHome } from './routes/placeholders';
import { Automation } from './routes/Automation';
import { Profile } from './routes/Profile';
import { Devices } from './routes/Devices';
import { SpacesAdmin } from './routes/SpacesAdmin';
import { HouseholdAdmin } from './routes/HouseholdAdmin';
import { SystemAdmin } from './routes/SystemAdmin';
import { ExtensionsAdmin } from './routes/ExtensionsAdmin';
import { ExtensionPage } from './routes/ExtensionPage';
import { ExtUIProvider } from './ExtUIContext';
import { MembersAdmin } from './routes/MembersAdmin';
import { StepUpModal } from './components/StepUpModal';
import './app.css';

// setup 마법사는 code-split(lazy) — setup.css(독립 스타일시트)는 /setup 진입 시에만 별도 청크로
// 로드되어 셸 라우트 문서엔 주입되지 않는다. 두 스타일시트를 물리적으로 분리(+ body.setup-mode 스코핑은 이중 안전장치).
const SetupWizard = lazy(() => import('./setup').then((m) => ({ default: m.SetupWizard })));

type SetupStatus = 'loading' | 'configured' | 'needs-setup' | 'error';

function useSetupStatus(): SetupStatus {
  const [status, setStatus] = useState<SetupStatus>('loading');
  useEffect(() => {
    let alive = true;
    fetch('/api/setup/status') // keyless(Tyk 통과) · 상대경로(Vite 프록시)
      .then((r) => (r.ok ? r.json() : Promise.reject(r.status)))
      .then((d) => { if (alive) setStatus(d?.configured ? 'configured' : 'needs-setup'); })
      .catch(() => { if (alive) setStatus('error'); });
    return () => { alive = false; };
  }, []);
  return status;
}

function Splash({ text }: { text: string }) {
  return <div className="auth-screen"><div className="splash">{text}</div></div>;
}

// resident baseline 결여 안내 화면(escape hatch=로그아웃). 가드가 셸 전체를 막으므로(/login·/setup 외)
// 다른 계정 재로그인 경로가 여기뿐이라 로그아웃 버튼이 필수다(advisor 2026-06-30).
function AccessDenied() {
  const { logout } = useAuth();
  const navigate = useNavigate();
  const onLogout = async () => { await logout(); navigate('/login', { replace: true }); };
  return (
    <div className="auth-screen">
      <div className="auth-card">
        <h1 className="auth-brand">OmniHub</h1>
        <p className="auth-sub">접근 권한이 없습니다</p>
        <div className="auth-error">이 계정에는 거주자 권한이 없어 홈에 접근할 수 없습니다. 관리자에게 문의하거나 다른 계정으로 로그인해 주세요.</div>
        <button type="button" className="auth-primary" onClick={() => void onLogout()}>로그아웃</button>
      </div>
    </div>
  );
}

// 셸 진입 가드. error 는 관용 처리(화이트스크린 금지) — 인증 체크로 흘려보내 /login 도달 가능.
function RequireSetupAndAuth() {
  const setup = useSetupStatus();
  const { loading, isAuthed, isResident, isAdmin, scopes } = useAuth();
  if (setup === 'loading' || loading) return <Splash text="불러오는 중…" />;
  if (setup === 'needs-setup') return <Navigate to="/setup" replace />;
  if (!isAuthed) return <Navigate to="/login" replace />;
  // resident baseline 게이팅(방어심도 — 단일세대 전제상 정상 도달 불가). fail-open: scopes 가 비면(present
  // token 인데 [] = 디코드 실패 의심) 막지 않고 서버 403 에 위임. admin 은 예외(세대주 자기 집 lockout 방지·
  // admin:* 가 서버측 전권). isResident 신뢰성 = 운영 중인 hasAdminScope(isAdmin)와 동일 decode 소스.
  if (scopes.length > 0 && !isResident && !isAdmin) return <AccessDenied />;
  return <Outlet />;
}

// 인증 셸 레이아웃 — 셸이 단일 /ws 를 소유(§11-7)하므로 WSProvider 로 Shell(+하위 라우트)을 감싼다.
// ToastProvider 는 WSProvider 안·Shell 위 — 전역 토스트 레인이 라우트 전환에도 보존되고(§11-7),
// Shell 의 WS 브리지가 commissioning_result 를 push 한다. 하위 라우트는 useToasts() 로 명령형 push.
function AuthedLayout() {
  return (
    <WSProvider>
      <ToastProvider>
        {/* 확장 전용 UI 단일 소스(D32) — 내비 진입점(Shell)·홈 위젯·/ext/{name} 이 공유 */}
        <ExtUIProvider>
          <Shell />
        </ExtUIProvider>
      </ToastProvider>
    </WSProvider>
  );
}

function App() {
  return (
    <AuthProvider>
      <BrowserRouter>
        <Suspense fallback={<Splash text="불러오는 중…" />}>
        <Routes>
          <Route path="/login" element={<Login />} />
          <Route path="/setup" element={<SetupWizard />} />
          <Route element={<RequireSetupAndAuth />}>
            <Route element={<AuthedLayout />}>
              <Route path="/" element={<Home />} />
              <Route path="/automation" element={<Automation />} />
              <Route path="/devices" element={<Devices />} />
              <Route path="/devices/:mode" element={<Devices />} />
              <Route path="/profile" element={<Profile />} />
              <Route path="/ext/:name" element={<ExtensionPage />} />
              <Route path="/admin/household" element={<HouseholdAdmin />} />
              <Route path="/admin/system" element={<SystemAdmin />} />
              <Route path="/admin/extensions" element={<ExtensionsAdmin />} />
              <Route path="/admin/spaces" element={<SpacesAdmin />} />
              <Route path="/admin/spaces/:mode" element={<SpacesAdmin />} />
              <Route path="/admin/members" element={<MembersAdmin />} />
              <Route path="/admin/*" element={<AdminHome />} />
            </Route>
          </Route>
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
        </Suspense>
      </BrowserRouter>
      <StepUpModal />
    </AuthProvider>
  );
}

const rootEl = document.getElementById('root');
if (rootEl) {
  createRoot(rootEl).render(
    <StrictMode>
      <App />
    </StrictMode>
  );
}
