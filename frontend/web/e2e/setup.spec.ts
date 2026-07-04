// setup project — 실제 /setup 마법사 first-run 전 흐름을 브라우저로 구동(home-seed REST 쌍둥이가
// 못 보는 마법사 코드: SDK bootstrap·keystone login·스텝 게이팅·PIN 안내·완료 경계).
// ⚠️ 클린(미부트스트랩) 스택 전제 — 시드 스택에선 부트스트랩 409 로 실패. e2e/README.md 참조.
import { test, expect } from '@playwright/test';

// 클린 스택이면 어떤 아이디든 첫 admin(부트스트랩 1회성) — 고정값 OK(재실행은 스택 리셋 전제).
const ADMIN = { username: 'e2e-admin', email: 'e2e-admin@omnihub.test', name: 'E2E관리자', password: 'Passw0rd!' };
const MEMBER = { name: 'E2E세대원', username: 'e2e-member', email: 'e2e-member@omnihub.test' };

test.describe('초기 설정 마법사 (first-run · 클린 스택 전제)', () => {
  test('부트스트랩 → 세션 인증 → 세대 → 평면도 → 세대원 → 완료(PIN 안내)', async ({ page }) => {
    await page.goto('/setup');
    await expect(page.getByText('스마트홈 초기 설정 마법사')).toBeVisible();

    // ── 스텝1: 관리자 계정 생성 (부트스트랩) — 로그인 아이디(username)·표시이름(name) 분리(v0.17.0)
    await expect(page.getByText('관리자 계정 생성')).toBeVisible();
    await page.getByPlaceholder('gildong (3–30자, 소문자·숫자·._-)').fill(ADMIN.username);
    await page.getByPlaceholder('관리자').fill(ADMIN.name);
    await page.locator('input[type="email"]').fill(ADMIN.email);
    const pw = page.locator('input[type="password"]');
    await pw.nth(0).fill(ADMIN.password); // 비밀번호
    await pw.nth(1).fill(ADMIN.password); // 비밀번호 확인
    await page.getByRole('button', { name: '다음 단계' }).click();

    // ── 스텝2: 세션 인증 (keystone 자동 로그인 성공 시 authed, 실패 시 로그인 폼 폴백)
    await expect(page.getByText('인증 완료 및 로그인')).toBeVisible();
    const loginBtn = page.getByRole('button', { name: '로그인 및 세션 인증' });
    if (await loginBtn.isVisible({ timeout: 3_000 }).catch(() => false)) {
      await page.getByPlaceholder('gildong', { exact: true }).fill(ADMIN.username);
      await page.locator('input[type="password"]').fill(ADMIN.password);
      await loginBtn.click();
    }
    await expect(page.getByText('관리자 인증 세션이 보존')).toBeVisible();
    await page.getByRole('button', { name: '다음 단계' }).click();

    // ── 스텝3: 세대 정보 구성 (PUT /api/household)
    await expect(page.getByText('세대 정보 구성')).toBeVisible();
    await page.getByPlaceholder('우리집').fill('E2E 세대');
    await page.getByPlaceholder('서울특별시 강남구 테헤란로 123').fill('서울특별시 강남구 테헤란로 123');
    await page.getByRole('button', { name: '다음 단계' }).click();

    // ── 스텝4: 평면도 (기본 프리셋 로드됨 → 그대로 저장. POST /api/spaces + PUT /api/floorplan)
    await expect(page.getByText('2D 도면 구성')).toBeVisible();
    await page.getByRole('button', { name: '다음 단계' }).click();

    // ── 스텝5: 세대원 (admin.createUser — 1명 추가 후 진행, username 필수 v0.17.0)
    await expect(page.getByText('세대원 초기 구성')).toBeVisible();
    await page.getByPlaceholder('이름').fill(MEMBER.name);
    await page.getByPlaceholder('로그인 아이디').fill(MEMBER.username);
    await page.getByPlaceholder('이메일 (미입력 시 가상 생성)').fill(MEMBER.email);
    await page.getByRole('button', { name: '등록' }).click();
    await expect(page.getByText(MEMBER.name)).toBeVisible(); // 목록 반영
    await page.getByRole('button', { name: '다음 단계' }).click();

    // ── 스텝6: 완료 + PIN 등록 안내(전원 self-register, §450)
    await expect(page.getByText('스마트홈 초기 구성 완료')).toBeVisible();
    await expect(page.getByText('PIN 등록 안내')).toBeVisible();
    await expect(page.getByText(MEMBER.username)).toBeVisible(); // 임시 자격(아이디·비밀번호) 핸드오프 표시
    await expect(page.getByRole('button', { name: '스마트홈 시작하기' })).toBeVisible();
  });
});
