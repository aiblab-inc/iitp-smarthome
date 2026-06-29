// 웹 SPA 루트(설계 §11-7·§11-8) — 단일 진입 + React Router. 진입 가드: setup/status → 미구성이면
// /setup, 구성됐고 미인증이면 /login, 인증이면 셸. resident 결여는 셸 API 호출에서 서버가 403 강제
// (Stage 1 = 토큰 존재로 셸 진입, scope 디코드 기반 정밀 게이팅은 admin▾에만; 후속 정련).
import { StrictMode, Suspense, lazy, useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter, Routes, Route, Navigate, Outlet } from 'react-router-dom';
import { AuthProvider, useAuth } from './AuthContext';
import { WSProvider } from './WSContext';
import { Login } from './routes/Login';
import { Shell } from './routes/Shell';
import { Home } from './routes/Home';
import { Automation, Profile, AdminHome } from './routes/placeholders';
import { SpacesAdmin } from './routes/SpacesAdmin';
import { HouseholdAdmin } from './routes/HouseholdAdmin';
import { SystemAdmin } from './routes/SystemAdmin';
import { ExtensionsAdmin } from './routes/ExtensionsAdmin';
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

// 셸 진입 가드. error 는 관용 처리(화이트스크린 금지) — 인증 체크로 흘려보내 /login 도달 가능.
function RequireSetupAndAuth() {
  const setup = useSetupStatus();
  const { loading, isAuthed } = useAuth();
  if (setup === 'loading' || loading) return <Splash text="불러오는 중…" />;
  if (setup === 'needs-setup') return <Navigate to="/setup" replace />;
  if (!isAuthed) return <Navigate to="/login" replace />;
  return <Outlet />;
}

// 인증 셸 레이아웃 — 셸이 단일 /ws 를 소유(§11-7)하므로 WSProvider 로 Shell(+하위 라우트)을 감싼다.
function AuthedLayout() {
  return (
    <WSProvider>
      <Shell />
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
              <Route path="/profile" element={<Profile />} />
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
