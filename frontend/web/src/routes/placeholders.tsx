// placeholder/인덱스 화면:
//  - Admin: M2~M9 (/admin/{household,spaces,members,extensions,system}) — 구현 완료(AdminHome=인덱스)
// (홈 2-pane=routes/Home.tsx · /profile=routes/Profile.tsx · /automation=routes/Automation.tsx 로 구현됨.)
// 관리 인덱스 — admin 화면 진입(관리▾ 드롭다운 골격). 구현된 화면은 링크, 미구현은 회색.
export const AdminHome = () => (
  <section className="placeholder">
    <h2>관리</h2>
    <p>세대 구성·공간·구성원·확장·시스템 관리. (기기 배정/배치는 상단 <strong>기기</strong> 탭 — 거주자 누구나.)</p>
    <ul className="admin-index">
      <li><a href="/admin/household">세대 설정</a> — 이름 · 주소 · 시간대 · 언어 (M2)</li>
      <li><a href="/admin/spaces">공간</a> — 공간 목록 · 평면도 편집 (M3)</li>
      <li><a href="/admin/members">구성원</a> — 세대원 프로필 · 온보딩 · 계정 생명주기 (M6+M7)</li>
      <li><a href="/admin/extensions">확장 서비스</a> — 설정 · 라이프사이클 · 매니페스트 (M9)</li>
      <li><a href="/admin/system">시스템 상태</a> — 서비스 헬스 · 컨테이너 재시작 · S2S (M8)</li>
    </ul>
  </section>
);
