// placeholder 화면들(후속 단계 구현):
//  - Automation: U-자동화 규칙 — 후속
//  - Profile: U12 계정·보안(SDK setPin/passkey/MFA) — 후속
//  - Admin: M2~M9 (/admin/{household,spaces,devices,members,extensions,system}) — 후속
// (홈 2-pane 은 Stage 2 에서 routes/Home.tsx 로 구현됨.)
function Placeholder({ title, note }: { title: string; note: string }) {
  return (
    <section className="placeholder">
      <h2>{title}</h2>
      <p>{note}</p>
    </section>
  );
}

export const Automation = () => (
  <Placeholder title="자동화" note="자동화 규칙 화면은 후속 단계에서 구현됩니다." />
);
export const Profile = () => (
  <Placeholder title="프로필" note="계정·보안(비밀번호·MFA·패스키·PIN)은 후속 단계에서 SDK로 구현됩니다 (U12)." />
);
// 관리 인덱스 — admin 화면 진입(관리▾ 드롭다운 골격). 구현된 화면은 링크, 미구현은 회색.
export const AdminHome = () => (
  <section className="placeholder">
    <h2>관리</h2>
    <p>세대 구성·기기·구성원·확장·시스템 관리.</p>
    <ul className="admin-index">
      <li><a href="/admin/household">세대 설정</a> — 이름 · 주소 · 시간대 · 언어 (M2)</li>
      <li><a href="/admin/spaces">공간·기기</a> — 기기 배치 · 목록 · 평면도 편집 (M3+M4)</li>
      <li><a href="/admin/members">구성원</a> — 세대원 프로필 · 온보딩 · 계정 생명주기 (M6+M7)</li>
      <li><a href="/admin/extensions">확장 서비스</a> — 설정 · 라이프사이클 · 매니페스트 (M9)</li>
      <li><a href="/admin/system">시스템 상태</a> — 서비스 헬스 · 컨테이너 재시작 · S2S (M8)</li>
    </ul>
  </section>
);
