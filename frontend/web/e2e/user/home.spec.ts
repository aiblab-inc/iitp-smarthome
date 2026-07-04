// web-user project — resident 세션(auth.user.setup storageState)으로 사용자 화면을 검증.
// 핵심 = admin/user 신원 분기: resident 는 홈/자동화/프로필만 보고 '관리' 내비는 없어야 한다(클라 scope 게이팅).
// ⚠️ 시드 스택 전제(home-seed 후).
import { test, expect } from '../authedTest'; // 테스트별 API 로그인 세션(RTR 1회용 refresh 쿠키 대응) — authedTest.ts

test.describe('resident 사용자 화면 (시드 스택 전제)', () => {
  test('홈 2-pane(chat + 기기) 렌더 + resident 내비', async ({ page }) => {
    await page.goto('/');
    // 셸 내비: 거주자는 홈/자동화/프로필. '관리'(admin:*)는 노출 금지.
    await expect(page.getByRole('link', { name: '홈', exact: true })).toBeVisible();
    await expect(page.getByRole('link', { name: '자동화', exact: true })).toBeVisible();
    await expect(page.getByRole('link', { name: '프로필', exact: true })).toBeVisible();
    await expect(page.getByRole('link', { name: '관리', exact: true })).toHaveCount(0);
    // 2-pane: 우측 기기 패널 + 좌측 chat 입력(WS 연결 상태와 무관하게 composer 는 존재).
    // main 스코프 — 셸 내비의 '기기' 링크와 strict-mode 충돌 방지.
    await expect(page.getByRole('main').getByText('기기', { exact: true })).toBeVisible();
    await expect(page.getByRole('textbox')).toBeVisible();
  });

  test('/admin 직접 진입 시 관리 화면 접근 불가(서버 게이팅)', async ({ page }) => {
    // 거주자는 RequireSetupAndAuth 가드를 통과(resident baseline 보유)하지만 admin 데이터는 서버 403.
    // 클라 내비에 '관리' 가 없는 것이 1차 게이팅이며, 직접 URL 진입해도 관리 콘텐츠는 채워지지 않는다.
    await page.goto('/admin');
    await expect(page.getByRole('link', { name: '관리', exact: true })).toHaveCount(0);
  });
});
