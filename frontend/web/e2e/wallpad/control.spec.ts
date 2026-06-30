// wallpad project — 월패드 기기 제어 WS 왕복. 월패드 device 세션(client 토큰)은 sync+control 허용(chat 만 PIN).
// onControl 은 낙관적 갱신(2000ms 미확정 시 롤백+wp-toast) 후 baseline WS sendControl → matter-sim device_state 확정.
// 롤백창 경과 후에도 상태 유지 = WS 왕복 도착 증거(낙관적 단독과 구분). ⚠️ 시드 스택 + 부트스트랩 게이트 전제.
import { test, expect } from '@playwright/test';

test.describe('월패드 기기 제어 WS 왕복 (시드 스택 전제)', () => {
  test('그리드 토글 → WS 왕복 확정(낙관적 롤백 없음) — 원복', async ({ page }) => {
    await page.goto('./');
    // 평면도 1차뷰(시드에 평면도 있음) → 그리드로 전환. 거실(첫 공간)이 기본 탭 → 거실등 노출.
    await page.getByRole('button', { name: '그리드', exact: true }).click();
    // 월패드 그리드도 공유 DeviceCardView 사용 → web 과 동일 선택자(.dev-card · 토글 켜짐/꺼짐).
    const toggle = page.locator('.dev-card').filter({ hasText: '거실등' }).getByRole('button');
    await expect(toggle).toBeVisible();
    const before = (await toggle.innerText()).trim();        // '켜짐' | '꺼짐'
    const after = before === '켜짐' ? '꺼짐' : '켜짐';

    await toggle.click();
    await expect(toggle).toHaveText(after);                  // 낙관적 즉시 반영
    await page.waitForTimeout(2500);                         // 낙관적 롤백창(2000ms) 경과
    await expect(toggle).toHaveText(after);                  // 유지 = baseline WS device_state 확정(WS 왕복)
    await expect(page.getByText('응답 없음')).toHaveCount(0); // wp-toast 롤백 부재(성공 경로)

    // 원복(멱등) — 동일 왕복으로 baseline 복귀.
    await toggle.click();
    await expect(toggle).toHaveText(before);
    await page.waitForTimeout(2500);
    await expect(toggle).toHaveText(before);
  });
});
