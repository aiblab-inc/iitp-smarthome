// /admin 인덱스 — `관리▾` 드롭다운과 동일한 하위 메뉴(adminMenu.ts 정본 공유)를 설명과 함께 렌더.
// (홈 2-pane=routes/Home.tsx · /profile=routes/Profile.tsx · /automation=routes/Automation.tsx 로 구현됨.)
import { Link } from 'react-router-dom';
import { ADMIN_MENU } from '../adminMenu';

export const AdminHome = () => (
  <section className="placeholder">
    <h2>관리</h2>
    <p>세대 구성·공간·구성원·확장·시스템 관리. (기기 배정/배치는 상단 <strong>기기</strong> 탭 — 거주자 누구나.)</p>
    <div className="admin-tiles">
      {ADMIN_MENU.map((m) => (
        <Link key={m.to} to={m.to} className="admin-tile">
          <span className="admin-tile-icon" aria-hidden="true">{m.icon}</span>
          <span className="admin-tile-label">{m.label}</span>
          <span className="admin-tile-desc">{m.desc}</span>
        </Link>
      ))}
    </div>
  </section>
);
