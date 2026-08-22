import { test, expect } from '@playwright/test';
const OUT = '../../presentation/screenshots';
test.use({ viewport: { width: 1500, height: 400 }, deviceScaleFactor: 2 });

test('발표 캡처 — 월패드 그리드', async ({ page }) => {
  test.setTimeout(120_000);
  await page.goto('./');
  await expect(page.getByText('OmniHub', { exact: true })).toBeVisible();
  await page.waitForTimeout(3000);
  await page.getByRole('button', { name: '그리드', exact: true }).click();
  await page.waitForTimeout(1500);
  await page.getByRole('button', { name: '안방', exact: true }).click();   // 기기 4종(등·센서·에어컨·블라인드)
  await page.waitForTimeout(1500);
  await page.screenshot({ path: `${OUT}/wp-02-grid.png` });
});
