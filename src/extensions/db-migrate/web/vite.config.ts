import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';

// The factory UI. Built into cmd/db-migrate/web/dist, which the Go binary embeds. Relative base and
// relative API URLs, so the page works at the factory's own address and behind Meko at /ext/db-migrate/.
export default defineConfig({
  root: 'src',
  base: './',
  plugins: [react(), tailwindcss()],
  build: { outDir: '../../cmd/db-migrate/web/dist', emptyOutDir: true },
  server: { proxy: { '/api': 'http://127.0.0.1:7790' } },
});
