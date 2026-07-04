// storageState × RTR(refresh token 회전) 비호환 해소 — aib-auth v0.17.0 refresh httpOnly 쿠키는
// **1회용**(재사용 = 403 + 세션 가족 전체 폐기)이고, 앱 부팅(restoreSession)이 매번 쿠키를 회전시킨다.
// 정적 storageState 파일 재사용은 첫 부팅이 쿠키를 소비하는 순간 깨지고, "테스트 종료 시 회전분을
// 파일에 되쓰기" 승계도 teardown 캡처가 회전 직전 쿠키를 잡는 경합에서 가족 폐기를 유발한다(실증 2026-07-04).
//
// 해소: **테스트마다 API 로그인으로 독립 세션(별도 refresh 가족)을 발급**하고, Set-Cookie 의
// refresh_token 만 storageState 로 주입한다. 앱은 부팅 restoreSession 이 쿠키로 세션을 복원하므로
// localStorage 사전 주입이 불필요하고, 테스트 간 승계·순서·병렬 제약이 없다(재사용 자체가 없음).
// project 이름 → 시드 계정 매핑(deploy/seeds/home.json). 실 /login UI 커버리지는 auth-admin/auth-user
// setup project 가 별도로 유지한다.
import { test as base, expect } from '@playwright/test';

const CREDS: Record<string, { username: string; password: string }> = {
  'web-admin': { username: 'dad', password: 'Passw0rd!' }, // 대표거주자(admin:*) — 'admin' 은 aib-auth 예약어
  'web-user': { username: 'mom', password: 'Passw0rd!' },  // 일반 거주자
};

export const test = base.extend({
  storageState: async ({ baseURL }, use, testInfo) => {
    const creds = CREDS[testInfo.project.name];
    if (!creds || !baseURL) {
      await use(undefined); // 매핑 없는 project(setup·wallpad 등)는 무세션
      return;
    }
    const res = await fetch(`${baseURL}/idp/auth/login`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username: creds.username, password: creds.password }),
    });
    if (!res.ok) throw new Error(`e2e API login failed [${res.status}] for ${creds.username}`);
    const setCookie = res.headers.get('set-cookie') ?? '';
    const m = setCookie.match(/refresh_token=([^;]+)/);
    if (!m) throw new Error('e2e API login: Set-Cookie refresh_token 부재 — v0.17.0 쿠키 계약 위반');
    const { hostname } = new URL(baseURL);
    await use({
      cookies: [{
        name: 'refresh_token',
        value: m[1],
        domain: hostname,
        path: '/idp',            // 서버 REFRESH_COOKIE_PATH 와 일치(docker-compose.yml)
        expires: -1,             // 세션 쿠키(REFRESH_COOKIE_PERSISTENT=false 동형)
        httpOnly: true,
        secure: false,           // dev http(REFRESH_COOKIE_SECURE=false)
        sameSite: 'Lax',
      }],
      origins: [],
    });
  },
});

export { expect };
