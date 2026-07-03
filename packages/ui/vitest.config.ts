import { defineConfig } from 'vitest/config';

// @omnihub/ui 순수 로직 테스트(node 환경). deviceStore/deviceMapping/wsRouter 는 DOM 불요 —
// wsRouter 는 테스트가 globalThis.WebSocket 에 가짜 클래스를 주입해 실 연결 없이 라우팅만 검증한다.
export default defineConfig({
  test: {
    environment: 'node',
    include: ['src/**/*.test.ts'],
  },
});
