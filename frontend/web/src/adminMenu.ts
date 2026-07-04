// 관리(admin:*) 하위 메뉴 정본 — 셸 `관리▾` 드롭다운(Shell.tsx)과 /admin 인덱스(placeholders.tsx)가
// 공유해 두 곳이 어긋나지 않게 한다(frontend.md §11-7 상단 내비 · §11-10 admin 화면군).
export const ADMIN_MENU = [
  { to: '/admin/household', label: '세대 설정', desc: '이름 · 주소 · 시간대 · 언어', icon: '🏠' },
  { to: '/admin/spaces', label: '공간', desc: '공간 목록 · 평면도 편집', icon: '📐' },
  { to: '/admin/members', label: '구성원', desc: '세대원 프로필 · 온보딩 · 계정 생명주기', icon: '👪' },
  { to: '/admin/extensions', label: '확장 서비스', desc: '설정 · 라이프사이클 · 매니페스트', icon: '🧩' },
  { to: '/admin/system', label: '시스템 상태', desc: '서비스 헬스 · 컨테이너 재시작 · S2S', icon: '🖥️' },
] as const;
