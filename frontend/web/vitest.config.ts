import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';

// 컴포넌트 테스트(jsdom + @testing-library/react). Playwright E2E(e2e/) 와 분리 —
// include 를 test/ 로 한정해 e2e 스펙을 vitest 가 집어가지 않게 한다. vite.config.ts 의
// floorplan-templates 스테이징 플러그인은 로드하지 않는다(전용 config → vite.config 미상속).
export default defineConfig({
  plugins: [react()],
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./test/setup.ts'],
    include: ['test/**/*.test.{ts,tsx}'],
  },
});
