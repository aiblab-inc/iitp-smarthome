import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// 월패드는 web 컨테이너의 /wallpad/ 에 호스팅(svc-gateway.md). dev proxy 는 web 과 동일 게이트웨이.
export default defineConfig({
  base: '/wallpad/',
  plugins: [react()],
  server: {
    proxy: {
      '/api': { target: 'http://localhost:8080', changeOrigin: true },
      '/idp': { target: 'http://localhost:8080', changeOrigin: true },
      '/ws': { target: 'ws://localhost:8080', ws: true, changeOrigin: true },
    },
  },
});
