// wallpad project — 월패드 셸·제어 캔버스 렌더 검증. 웹과 달리 로그인 폼이 없다:
// 앱이 Gateway 네트워크-게이트에서 client 토큰을 자동 부트스트랩하므로(wallpadAuth.ts) storageState/의존 불요.
// ⚠️ 시드 스택 전제 + 부트스트랩 네트워크 게이트 통과 전제(README 참조).
import { test, expect } from '@playwright/test';

test.describe('월패드 셸 (시드 스택 전제)', () => {
  test('헤더·제어 캔버스 렌더', async ({ page }) => {
    await page.goto('./');   // baseURL = .../wallpad/ — 트레일링 슬래시 기준 상대 진입
    // 헤더는 부트스트랩 성패와 무관하게 항상 렌더(데이터 비의존 요소).
    await expect(page.getByText('OmniHub', { exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: '💬 대화' })).toBeVisible();
    // 제어 캔버스: 시드에 평면도가 있으므로 [평면도|그리드] 토글이 노출(부트스트랩 성공 시).
    await expect(page.getByRole('button', { name: '평면도', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: '그리드', exact: true })).toBeVisible();
  });
});
