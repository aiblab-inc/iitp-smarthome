import { test } from '../authedTest';
const RULES = [
  '평일 아침 7시에 거실 조명 켜줘',
  '누수가 감지되면 급수 밸브를 잠가줘',
  '현관문이 열리면 알려줘',
];
test('규칙 시드', async ({ page }) => {
  test.setTimeout(300_000);
  await page.goto('/');
  await page.waitForTimeout(2000);
  for (const r of RULES) {
    const box = page.getByRole('textbox').first();
    await box.fill(r);
    await box.press('Enter');
    await page.waitForTimeout(45000);
  }
});
