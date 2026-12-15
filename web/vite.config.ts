import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';

// Фронтенд веб-мониторинга (спека: docs/monitor-spec.md, разд. 7).
// Сборка кладёт статику в embed-каталог Go-пакета internal/macproxy/webui/dist.
export default defineConfig({
  base: '/',
  plugins: [react()],
  build: {
    outDir: '../internal/macproxy/webui/dist',
    emptyOutDir: true,
  },
  server: {
    proxy: {
      // в dev-режиме API проксируется на движок (цель можно переопределить)
      '/api': {
        target: process.env.VITE_API_TARGET ?? 'http://127.0.0.1:8766',
        changeOrigin: true,
      },
    },
  },
  test: {
    environment: 'jsdom',
    setupFiles: './src/test/setup.ts',
    globals: false,
  },
});
