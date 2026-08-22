// 발표자료용 월패드 화면 캡처(산출물 = presentation/screenshots/).
import { test, expect } from '@playwright/test';

const OUT = '../../presentation/screenshots';
test.use({ viewport: { width: 1920, height: 1080 }, deviceScaleFactor: 2 });   // 거치형 와이드 캔버스

test.describe('발표 캡처 — 월패드', () => {
  test('그리드 · 평면도 · 기기 상세 · PIN 키패드', async ({ page }) => {
    test.setTimeout(180_000);
    await page.goto('./');
    await expect(page.getByText('OmniHub', { exact: true })).toBeVisible();
    await page.waitForTimeout(3000);
    await page.screenshot({ path: `${OUT}/wp-01-floorplan.png` });

    await page.getByRole('button', { name: '그리드', exact: true }).click();
    await page.waitForTimeout(1500);
    await page.screenshot({ path: `${OUT}/wp-02-grid.png` });

    // 상세는 켜진 기기로(꺼짐이면 밝기·색온도가 게이팅됨)
    const card = page.locator('.wp-card-slot', { hasText: '거실등' });
    const tog = card.locator('.dev-toggle');
    if ((await tog.count()) && (await tog.innerText()).includes('꺼짐')) {
      await tog.click();
      await page.waitForTimeout(3000);
    }
    await card.click();
    await expect(page.locator('.wp-sheet')).toBeVisible();
    await page.waitForTimeout(800);
    await page.screenshot({ path: `${OUT}/wp-03-device-detail.png` });
    await page.locator('.wp-sheet-close').click();

    // chat 드로어 — 이름 선택 후에야 PIN 키패드가 나온다(위임 인증 2단계)
    await page.getByRole('button', { name: '💬 대화' }).click();
    await page.waitForTimeout(1200);
    await page.getByRole('button', { name: '엄마', exact: true }).click();
    await expect(page.locator('.pinpad')).toBeVisible();
    await page.locator('.pinpad-key', { hasText: /^1$/ }).click();
    await page.locator('.pinpad-key', { hasText: /^2$/ }).click();
    await page.locator('.pinpad-key', { hasText: /^3$/ }).click();
    await page.waitForTimeout(500);
    await page.setViewportSize({ width: 1600, height: 700 });
    await page.waitForTimeout(600);
    await page.screenshot({ path: `${OUT}/wp-04-pinpad.png` });
  });
});
