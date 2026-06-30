// 브라우저 E2E 하네스(설계 §11-7 "UI 레벨 검증" 갭 — home-seed REST 쌍둥이가 못 보는 마법사/화면/WS 구동을 커버).
// 단일 하네스 · project 분리(빌드/baseURL × 스택상태 × auth 신원).
// 구현: setup(클린) · web-admin·web-user(시드, storageState) · wallpad(시드, /wallpad/·자동 부트스트랩). e2e/README.md 참조.
import { defineConfig, devices } from '@playwright/test';

// 실 스택 진입점(Tyk ingress, web 은 `/`). 기본=로컬 compose Tyk. CI/원격은 E2E_BASE_URL 로 오버라이드.
const BASE_URL = process.env.E2E_BASE_URL ?? 'http://localhost:8080';

export default defineConfig({
  testDir: './e2e',
  fullyParallel: false,          // setup 마법사는 단일 first-run 상태머신 — 병렬 금지
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  workers: 1,                    // 클린 스택 1개를 직렬 점유(부트스트랩 1회성)
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: [['list'], ['html', { open: 'never' }]],
  use: {
    baseURL: BASE_URL,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    video: 'retain-on-failure',
    ignoreHTTPSErrors: true,     // 자가서명 dev TLS 허용
  },
  projects: [
    {
      // ⚠️ 클린(미부트스트랩) 스택 전제 — 시드 스택과 공존 불가(seed 가 이미 configured 로 만듦).
      // 실행 전 `docker compose down -v && docker compose up -d`(또는 ephemeral). e2e/README.md.
      name: 'setup',
      testMatch: /setup\.spec\.ts/,
      use: { ...devices['Desktop Chrome'] }, // 데스크톱 고정(≥1024px, §11-7 — 모바일 리플로우 미지원)
    },
    // ── 시드 스택 전제 project (home-seed 후) ─────────────────────────────────
    // auth-admin: 실 /login 으로 admin 로그인 → storageState 저장(web-admin 의존). setup 과 별개 스택(시드됨).
    {
      name: 'auth-admin',
      testMatch: /auth\.setup\.ts/,
      use: { ...devices['Desktop Chrome'] },
    },
    {
      name: 'web-admin',
      testMatch: /admin\/.*\.spec\.ts/,
      dependencies: ['auth-admin'],            // 먼저 admin 로그인 storageState 생성
      use: { ...devices['Desktop Chrome'], storageState: 'e2e/.auth/admin.json' },
    },
    // auth-user: 실 /login 으로 resident(엄마) 로그인 → storageState 저장(web-user 의존). admin:* 없음.
    {
      name: 'auth-user',
      testMatch: /auth\.user\.setup\.ts/,
      use: { ...devices['Desktop Chrome'] },
    },
    {
      name: 'web-user',
      testMatch: /user\/.*\.spec\.ts/,
      dependencies: ['auth-user'],             // 먼저 resident 로그인 storageState 생성
      use: { ...devices['Desktop Chrome'], storageState: 'e2e/.auth/resident.json' },
    },
    // wallpad: 별도 빌드(/wallpad/ 진입)·로그인 폼 없음 — 앱이 Gateway 네트워크-게이트에서 client 토큰을
    // 자동 부트스트랩(wallpadAuth.ts)하므로 storageState/의존 project 불요. baseURL 만 /wallpad/ 로 분기.
    {
      name: 'wallpad',
      testMatch: /wallpad\/.*\.spec\.ts/,
      use: {
        ...devices['Desktop Chrome'],
        baseURL: process.env.E2E_WALLPAD_URL ?? `${BASE_URL}/wallpad/`,
      },
    },
  ],
});
