// wallpad project — chat PIN 드로어 검증. 월패드 2-WS 중 chat 경로는 발화자 식별을 위해
// 이름 선택 → PIN 입력(위임)으로 진입한다(공용기기 전제). 시드 세대원(아빠·엄마) 노출 확인.
// ⚠️ 시드 스택 + 부트스트랩 게이트 전제. PIN 제출(실제 인증)은 본인 PIN 필요 → 여기선 드로어 UI 까지만 검증.
import { test, expect } from '@playwright/test';

test.describe('월패드 chat PIN 드로어 (시드 스택 전제)', () => {
  test('대화 버튼 → 이름 선택 → PIN 입력 노출', async ({ page }) => {
    await page.goto('./');
    await page.getByRole('button', { name: '💬 대화' }).click();
    // 드로어 진입(active 이전 phase) — 이름 선택 단계.
    await expect(page.getByText('이름을 선택하세요')).toBeVisible();
    // 시드 세대원 = 아빠·엄마(GET 멤버 목록). 발화자 선택지.
    await expect(page.getByRole('button', { name: '아빠', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: '엄마', exact: true })).toBeVisible();
    // 이름 선택 → PIN 입력 단계 노출(위임 PIN, 4~6자리).
    await page.getByRole('button', { name: '엄마', exact: true }).click();
    await expect(page.getByText('PIN 입력 (4~6자리)')).toBeVisible();
  });
});
