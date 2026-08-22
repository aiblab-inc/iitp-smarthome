// 발표자료용 화면 캡처(산출물 = presentation/screenshots/).
// 뷰포트 높이를 실제 콘텐츠에 맞춰 좁힌다 — 슬라이드에서 축소될 때 글자가 읽히게 하려면
// 빈 여백을 캡처에 담지 않는 것이 가장 효과적이다(축소 배율이 곧 가독성).
import { test, expect } from '../authedTest';

const OUT = '../../presentation/screenshots';
test.use({ viewport: { width: 1400, height: 600 }, deviceScaleFactor: 2 });

test.describe('발표 캡처 — 웹(거주자)', () => {
  test('홈 · 기기 상세 · 자동화', async ({ page }) => {
    test.setTimeout(180_000);
    await page.goto('/');
    await expect(page.getByRole('main').getByText('기기', { exact: true })).toBeVisible();
    await page.waitForTimeout(3000);
    await page.screenshot({ path: `${OUT}/web-01-home.png` });

    const on = page.locator('.dev-card-slot', { hasText: '거실등' }).locator('.dev-toggle');
    if ((await on.innerText()).includes('꺼짐')) { await on.click(); await page.waitForTimeout(3000); }
    await page.locator('.dev-card-slot', { hasText: '거실등' }).click();
    await expect(page.locator('[role="dialog"]')).toBeVisible();
    await page.waitForTimeout(800);
    await page.screenshot({ path: `${OUT}/web-02-device-detail.png` });
    await page.keyboard.press('Escape');

    await page.getByRole('link', { name: '자동화', exact: true }).click();
    await page.waitForTimeout(2500);
    await page.setViewportSize({ width: 1400, height: 480 });   // 규칙 3건에 맞춰 더 좁게
    await page.waitForTimeout(500);
    await page.screenshot({ path: `${OUT}/web-04-automation.png` });
  });
});
