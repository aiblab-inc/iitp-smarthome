// web-admin project — admin:* 세션(auth.setup storageState)으로 /admin/* 화면을 시드 데이터에 대해 검증.
// ⚠️ 시드 스택 전제(home-seed 후) — household/세대원이 채워져 있어야 함.
import { test, expect } from '../authedTest'; // 테스트별 API 로그인 세션(RTR 1회용 refresh 쿠키 대응) — authedTest.ts

test.describe('admin 화면 (시드 스택 전제)', () => {
  test('관리 인덱스 진입', async ({ page }) => {
    await page.goto('/admin');
    await expect(page.getByRole('heading', { name: '관리', exact: true })).toBeVisible();
  });

  test('세대 설정(M2) — 시드 household prefill', async ({ page }) => {
    await page.goto('/admin/household');
    await expect(page.getByRole('heading', { name: '세대 설정' })).toBeVisible();
    // GET /api/household 로 prefill 된 input value = home-seed household.* 값.
    // placeholder 로 input 을 집고 toHaveValue 로 시드값 단언(placeholder ≠ value).
    await expect(page.getByPlaceholder('우리집')).toHaveValue('테스트 세대');
    await expect(page.getByPlaceholder('서울시 강남구 …')).toHaveValue('서울특별시 강남구 테헤란로 123');
  });

  test('구성원(M6) 로스터 — 시드 세대원(아빠·엄마)', async ({ page }) => {
    await page.goto('/admin/members');
    await expect(page.getByRole('heading', { name: '구성원' })).toBeVisible();
    // 로스터 항목은 button(roster-row). getByText('아빠')는 셸 계정명(.shell-user)과도 매칭돼 strict 위반 →
    // button role 로 로스터에 스코프(셸 계정명은 span 이라 button 매칭 안 됨).
    await expect(page.getByRole('button', { name: /아빠/ })).toBeVisible();   // 대표거주자(admin·자기 자신)
    await expect(page.getByRole('button', { name: /엄마/ })).toBeVisible();   // resident
  });
});
