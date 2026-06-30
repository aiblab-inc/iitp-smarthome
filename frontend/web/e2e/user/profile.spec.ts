// web-user project — resident 본인 /profile 자기관리 화면 검증(U6/U12). 시드 데이터(엄마) 대조.
// ⚠️ 시드 스택 전제(home-seed 후).
import { test, expect } from '@playwright/test';

test.describe('resident 프로필 (시드 스택 전제)', () => {
  test('프로필 화면 — 본인 신원·계정 보안 섹션', async ({ page }) => {
    await page.goto('/profile');
    await expect(page.getByRole('heading', { name: '프로필', exact: true })).toBeVisible();
    // ① 신원: 이메일(로그인 ID)은 read-only input — 본인 시드 값. /profile 의 유일한 type=email.
    await expect(page.locator('input[type="email"]')).toHaveValue('mom@omnihub.test');
    // ④ 계정·보안: 본인 self-service 섹션(SDK 위임) 노출.
    await expect(page.getByRole('heading', { name: '계정 · 보안' })).toBeVisible();
    await expect(page.getByRole('heading', { name: '위임 PIN' })).toBeVisible();
  });
});
