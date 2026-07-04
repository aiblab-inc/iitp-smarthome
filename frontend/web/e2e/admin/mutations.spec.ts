// web-admin mutation E2E — 쓰기·critical 승격(step-up). ⚠️ 시드 스택·단방향(재실행 전 재시드 권장).
// 읽기 spec(admin.spec.ts)보다 알파벳 뒤라 읽기 먼저 실행됨. create→delete 는 append-only/자기정리라
// 재시드 없이도 재실행 가능(공간 중복이름 허용). 이름변경류만 원복으로 멱등 유지.
import { test, expect } from '../authedTest'; // 테스트별 API 로그인 세션(RTR 1회용 refresh 쿠키 대응) — authedTest.ts

// ⚠️ 이 경로는 repo 밖(aib-auth 승격 정책)에 성패가 달림 — 비밀번호 승격이 omnihub:critical 토큰을
// 발급하지 못하면 모달이 비밀번호를 받고도 DELETE 가 재차 403(루프). 그 경우 = 실 auth-config 갭(테스트 버그 아님).
test.describe('critical 승격 (step-up) — 시드 스택·단방향', () => {
  test('빈 공간 삭제 → StepUpModal 비밀번호 승격 → 삭제 완료', async ({ page }) => {
    page.on('dialog', (d) => void d.accept()); // deleteSpace 의 window.confirm 자동 수락(클릭 전 등록)
    await page.goto('/admin/spaces/list');
    await expect(page.getByRole('heading', { name: '공간', exact: true })).toBeVisible(); // M3 화면 헤딩(구 '공간·기기')

    // 빈 공간 생성(삭제 대상) — 시드 공간은 기기 배정돼 클라가 삭제 선차단. 빈 공간만 DELETE 도달.
    const NAME = 'E2E임시공간';
    await page.getByPlaceholder('새 공간 이름…').fill(NAME);
    await page.getByRole('button', { name: '＋ 추가' }).click();
    // 행 스코프: 이름은 input value(텍스트 아님) → input[value] 보유 행으로 한정.
    const row = page.locator('.list-row').filter({ has: page.locator(`input[value="${NAME}"]`) });
    await expect(row).toBeVisible();

    // 삭제 → critical 403 → SDK onStepUp → StepUpModal.
    await row.getByRole('button', { name: '삭제' }).click();
    await expect(page.getByRole('heading', { name: '보안 확인' })).toBeVisible();

    // 비밀번호 재입력 → elevate → 원 DELETE 자동 재시도.
    await page.getByPlaceholder('비밀번호').fill('Passw0rd!'); // home-seed admin(아빠) 비밀번호
    await page.getByRole('button', { name: '확인' }).click();

    // durable outcome: 행이 사라짐(토스트는 auto-dismiss 라 비의존). 승격→재시도→삭제 성공의 증거.
    await expect(row).toHaveCount(0, { timeout: 15_000 });
  });

  test('세대 설정 저장 → 토스트 + 영속(재조회) — 원복', async ({ page }) => {
    await page.goto('/admin/household');
    const nameInput = page.getByPlaceholder('우리집');
    await expect(nameInput).toHaveValue('테스트 세대'); // 시드 baseline

    // 쓰기: 이름 변경 → 저장 → 토스트(info, auto-dismiss 라 즉시 확인) + 영속 검증.
    await nameInput.fill('E2E세대수정');
    await page.getByRole('button', { name: '저장', exact: true }).click();
    await expect(page.getByText('세대 설정 저장됨')).toBeVisible();
    // durable: 페이지 재진입 → GET /api/household 가 변경값 반환(왕복 영속 증거).
    await page.reload();
    await expect(page.getByPlaceholder('우리집')).toHaveValue('E2E세대수정');

    // 원복(멱등 유지) — 재시드 없이 재실행 가능하도록 baseline 복구.
    await page.getByPlaceholder('우리집').fill('테스트 세대');
    await page.getByRole('button', { name: '저장', exact: true }).click();
    await expect(page.getByText('세대 설정 저장됨')).toBeVisible();
  });
});
