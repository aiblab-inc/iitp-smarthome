// wallpad project — chat PIN 위임 인증 전체 흐름. ⚠️ 시드 스택 + 부트스트랩 게이트 전제.
// 흐름: 대화→이름 선택→PIN 입력→submitPin(POST /api/wallpad/chat-auth: Gateway gateway-s2s →
// aib-auth IssuePinToken → OTT 발급 → chat WS OTT 핸드셰이크) → phase 'active' → ChatComposer 노출.
// ⚠️ PIN 검증은 repo 밖(aib-auth) 의존 — 인증 실패 시 테스트 버그 아닌 auth-config/시드 PIN 갭일 수 있음.
// 발화(send)는 LLM(gemma4) 의존이라 범위 제외 — 인증 성공(composer 노출)까지만 검증.
import { test, expect } from '@playwright/test';

test.describe('월패드 chat PIN 위임 인증 (시드 스택 전제)', () => {
  test('이름 선택 → PIN 입력 → 인증 성공 → chat composer 노출', async ({ page }) => {
    await page.goto('./');
    await page.getByRole('button', { name: '💬 대화' }).click();

    // 이름 선택(엄마) → PIN 단계 노출.
    await page.getByRole('button', { name: '엄마', exact: true }).click();
    await expect(page.getByText('PIN 입력 (4~6자리)')).toBeVisible();

    // PIN 입력(home-seed 엄마=1234) → 확인 → chat-auth → OTT → chat WS 핸드셰이크.
    await page.locator('input.wp-pin').fill('1234');
    await page.getByRole('button', { name: '확인' }).click();

    // phase 'active' 도달 = PIN 위임 + chat WS 인증 성공. 드로어 head '{name} 님' + composer 노출.
    await expect(page.getByText('엄마 님')).toBeVisible({ timeout: 15_000 });
    await expect(page.getByPlaceholder('메시지 입력…')).toBeVisible();
  });
});
