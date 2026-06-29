import { defineConfig, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';
import { resolve } from 'path';
import fs from 'node:fs';

// 평면도 템플릿(packages/floorplan-templates)을 web 정적 자산으로 스테이징한다(frontend.md §13-7).
// 소스는 모노레포 패키지 1곳에 두고, dev·build 모두 buildStart 에서 public/assets 로 복사 →
// dev 서버가 /assets/floorplan-templates/* 로 서빙하고 build 가 dist 로 함께 복사한다.
// `.json` 만 복사(README 등 제외). 스테이징 산출물은 생성물이라 .gitignore 대상.
function stageFloorplanTemplates(): Plugin {
  const src = resolve(__dirname, '../../packages/floorplan-templates');
  const dest = resolve(__dirname, 'public/assets/floorplan-templates');
  return {
    name: 'stage-floorplan-templates',
    buildStart() {
      fs.rmSync(dest, { recursive: true, force: true });
      fs.cpSync(src, dest, {
        recursive: true,
        filter: (s) => fs.statSync(s).isDirectory() || s.endsWith('.json'),
      });
    },
  };
}

export default defineConfig({
  plugins: [react(), stageFloorplanTemplates()],
  server: {
    proxy: {
      '/api': {
        target: 'http://localhost:8080',
        changeOrigin: true
      },
      '/idp': {
        target: 'http://localhost:8080',
        changeOrigin: true
      },
      '/ws': {
        target: 'ws://localhost:8080',
        ws: true,
        changeOrigin: true
      }
    }
  },
  build: {
    rollupOptions: {
      input: {
        main: resolve(__dirname, 'index.html'),    // SPA (React Router) — /login·/setup·/·/admin/* 등
        debug: resolve(__dirname, 'debug.html'),    // 개발 전용 WS/chat 콘솔(흐름 밖)
      },
    },
  },
});
