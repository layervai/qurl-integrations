import { defineConfig } from 'vite';

export default defineConfig({
  root: 'site',
  server: {
    host: '127.0.0.1',
    port: 5173,
    strictPort: true,
    allowedHosts: ['.qurl.site'],
    proxy: {
      '/api/': { target: 'http://127.0.0.1:8000', changeOrigin: true },
    },
  },
});
