// web-user project — resident 본인 /profile 자기관리 화면 검증(U6/U12). 시드 데이터(엄마) 대조.
// ⚠️ 시드 스택 전제(home-seed 후).
import { test, expect } from '../authedTest'; // 테스트별 API 로그인 세션(RTR 1회용 refresh 쿠키 대응) — authedTest.ts

test.describe('resident 프로필 (시드 스택 전제)', () => {
  test('프로필 화면 — 본인 신원·계정 보안 섹션', async ({ page }) => {
    await page.goto('/profile');
    await expect(page.getByRole('heading', { name: '프로필', exact: true })).toBeVisible();
    // ① 신원: 로그인 아이디(username, 불변)·이메일(연락·복구용) 둘 다 read-only — 본인 시드 값.
    // 이메일 input 은 /profile 의 유일한 type=email(아이디는 type=text).
    await expect(page.locator('input[type="email"]')).toHaveValue('mom@omnihub.test');
    // ④ 계정·보안: 본인 self-service 섹션(SDK 위임) 노출.
    await expect(page.getByRole('heading', { name: '계정 · 보안' })).toBeVisible();
    await expect(page.getByRole('heading', { name: '위임 PIN' })).toBeVisible();
  });
});
