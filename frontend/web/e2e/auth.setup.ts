// auth setup — web-admin/web-user project의 의존(Playwright auth 패턴): 실 /login UI 로 로그인하고
// SDK 세션(localStorage access token + refresh httpOnly 쿠키, v0.17.0)을 storageState 로 저장
// → 각 admin 테스트가 재로그인 없이 재사용(storageState 는 쿠키·localStorage 둘 다 포착).
// ⚠️ 시드 스택 전제(home-seed 후) — admin 계정(username=dad = 대표거주자 아빠, admin:*)이 존재해야 함.
// ('admin' 은 aib-auth 예약어 denylist 라 사용 불가 — helpers.go reservedUsernames)
import { test as setup, expect } from '@playwright/test';

const ADMIN = { username: 'dad', password: 'Passw0rd!' }; // home-seed deploy/seeds/home.json
const adminFile = 'e2e/.auth/admin.json';

setup('admin 로그인 → storageState 저장', async ({ page }) => {
  await page.goto('/login');
  await page.getByLabel('아이디').fill(ADMIN.username);
  await page.getByLabel('비밀번호').fill(ADMIN.password);
  await page.getByRole('button', { name: '로그인', exact: true }).click();
  // 성공 → '/' 리다이렉트 + admin:* scope 로 셸 '관리' 내비 노출(= 인증·권한 확인).
  await expect(page.getByRole('link', { name: '관리', exact: true })).toBeVisible();
  await page.context().storageState({ path: adminFile });
});
