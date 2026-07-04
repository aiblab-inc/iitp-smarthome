// auth setup (resident) — web-user project의 의존(Playwright auth 패턴): 실 /login UI 로 일반 거주자로
// 로그인하고 SDK 세션(localStorage access token + refresh httpOnly 쿠키, v0.17.0)을 storageState 로 저장
// → user 테스트가 재로그인 없이 재사용(storageState 는 쿠키·localStorage 둘 다 포착).
// ⚠️ 시드 스택 전제(home-seed 후) — resident 계정(username=mom = 엄마, admin:* 없음)이 존재해야 함.
import { test as setup, expect } from '@playwright/test';

const USER = { username: 'mom', password: 'Passw0rd!' }; // home-seed deploy/seeds/home.json residents[0]
const userFile = 'e2e/.auth/resident.json';

setup('resident 로그인 → storageState 저장', async ({ page }) => {
  await page.goto('/login');
  await page.getByLabel('아이디').fill(USER.username);
  await page.getByLabel('비밀번호').fill(USER.password);
  await page.getByRole('button', { name: '로그인', exact: true }).click();
  // 성공 → '/' 리다이렉트 + resident 셸(홈 내비). admin:* 가 없으므로 '관리' 내비는 노출되지 않아야 함
  // (= 클라 scope 게이팅 확인 — admin/user 신원 분기의 핵심 불변식).
  await expect(page.getByRole('link', { name: '홈', exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: '관리', exact: true })).toHaveCount(0);
  await page.context().storageState({ path: userFile });
});
