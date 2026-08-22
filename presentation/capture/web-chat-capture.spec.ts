import { test } from '../authedTest';
const OUT = '../../presentation/screenshots';
test.use({ viewport: { width: 1400, height: 600 }, deviceScaleFactor: 2 });

test('발표 캡처 — 자연어 제어', async ({ page }) => {
  test.setTimeout(240_000);
  await page.goto('/');
  await page.waitForTimeout(2500);
  const box = page.getByRole('textbox').first();

  // 선행: 켜져 있으면 끄고 새 대화로 리셋 — "켜줘"의 효과가 화면에 드러나게 한다
  const tog = page.locator('.dev-card-slot', { hasText: '거실등' }).locator('.dev-toggle');
  if ((await tog.innerText()).includes('켜짐')) { await tog.click(); await page.waitForTimeout(3000); }
  await page.getByRole('button', { name: '새 대화' }).click();
  await page.waitForTimeout(1500);

  await box.fill('거실 조명 켜줘');
  await box.press('Enter');
  await page.waitForTimeout(35000);
  await page.screenshot({ path: `${OUT}/web-03-chat-control.png` });
});
