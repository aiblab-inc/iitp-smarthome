// web-admin project — admin:* 세션(auth.setup storageState)으로 /admin/* 화면을 시드 데이터에 대해 검증.
// ⚠️ 시드 스택 전제(home-seed 후) — household/세대원이 채워져 있어야 함.
import { test, expect } from '@playwright/test';

test.describe('admin 화면 (시드 스택 전제)', () => {
  test('관리 인덱스 진입', async ({ page }) => {
    await page.goto('/admin');
    await expect(page.getByRole('heading', { name: '관리', exact: true })).toBeVisible();
  });

  test('세대 설정(M2) — 시드 household prefill', async ({ page }) => {
    await page.goto('/admin/household');
    await expect(page.getByRole('heading', { name: '세대 설정' })).toBeVisible();
    // GET /api/household 로 prefill 된 input value = home-seed household.* 값.
    await expect(page.getByDisplayValue('테스트 세대')).toBeVisible();
    await expect(page.getByDisplayValue('서울특별시 강남구 테헤란로 123')).toBeVisible();
  });

  test('구성원(M6) 로스터 — 시드 세대원(아빠·엄마)', async ({ page }) => {
    await page.goto('/admin/members');
    await expect(page.getByRole('heading', { name: '구성원' })).toBeVisible();
    await expect(page.getByText('아빠')).toBeVisible();   // 대표거주자(admin)
    await expect(page.getByText('엄마')).toBeVisible();   // resident
  });
});
