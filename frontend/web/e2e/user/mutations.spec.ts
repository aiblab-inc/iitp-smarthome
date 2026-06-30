// web-user mutation E2E — 거주자 쓰기(프로필 이름) + 자동화 규칙 CRUD. ⚠️ 시드 스택·단방향(재시드 권장).
// 읽기 spec(home/profile)보다 알파벳 뒤 → 읽기 먼저. 이름변경은 원복, 규칙은 create→delete 자기정리 → 재실행 가능.
import { test, expect } from '@playwright/test';

test.describe('거주자 mutation — 시드 스택·단방향', () => {
  test('프로필 이름 변경 → 토스트 + 영속(재조회) — 원복', async ({ page }) => {
    await page.goto('/profile');
    // 신원 행: 이름 input(placeholder 홍길동) + 변경 버튼. 비밀번호 변경에도 '변경'이 있어 행으로 스코프.
    const nameRow = page.locator('.acct-row').filter({ has: page.getByPlaceholder('홍길동') });
    await expect(nameRow.getByPlaceholder('홍길동')).toHaveValue('엄마'); // 시드 baseline

    await nameRow.getByPlaceholder('홍길동').fill('E2E엄마');
    await nameRow.getByRole('button', { name: '변경' }).click();
    await expect(page.getByText('이름이 변경되었습니다')).toBeVisible();
    // durable: 재진입 → useAuth 가 갱신된 user.name 으로 input 초기화(SDK updateMe 왕복 증거).
    await page.reload();
    await expect(page.locator('.acct-row').filter({ has: page.getByPlaceholder('홍길동') }).getByPlaceholder('홍길동')).toHaveValue('E2E엄마');

    // 원복(멱등) — baseline '엄마' 복구(변경 버튼은 현재값과 다를 때만 활성).
    const row2 = page.locator('.acct-row').filter({ has: page.getByPlaceholder('홍길동') });
    await row2.getByPlaceholder('홍길동').fill('엄마');
    await row2.getByRole('button', { name: '변경' }).click();
    await expect(page.getByText('이름이 변경되었습니다')).toBeVisible();
  });

  test('자동화 규칙 CRUD — 생성 → 목록 반영 → 삭제', async ({ page }) => {
    page.on('dialog', (d) => void d.accept()); // onDelete 의 window.confirm 자동 수락
    await page.goto('/automation');
    await expect(page.getByRole('heading', { name: '자동화' })).toBeVisible();

    const RULE = 'E2E자동화규칙';
    // 생성: control 규칙(기본 트리거 recurring 08:00 = 유효 cron `0 8 * * *`).
    await page.getByRole('button', { name: '+ 규칙 추가' }).click();
    await page.getByPlaceholder(/평일 아침/).fill(RULE);            // 규칙 이름
    await page.getByPlaceholder(/거실 조명을 켜고/).fill('거실 조명 켜줘'); // 동작(자연어)
    await page.getByRole('button', { name: '저장', exact: true }).click();

    // 목록 반영(POST 왕복 증거) — auto-name 텍스트 보유 행.
    const ruleRow = page.locator('.auto-row').filter({ hasText: RULE });
    await expect(ruleRow).toBeVisible();

    // 삭제: 해당 행의 삭제 → confirm 수락 → 행 소멸(durable, 토스트 비의존).
    await ruleRow.getByRole('button', { name: '삭제' }).click();
    await expect(ruleRow).toHaveCount(0, { timeout: 15_000 });
  });
});
