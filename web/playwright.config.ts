import { defineConfig } from '@playwright/test';

export default defineConfig({
  testDir: './e2e',
  timeout: 30_000,
  use: {
    baseURL: 'http://127.0.0.1:4173',
    channel: process.env.CI ? undefined : 'chrome',
    headless: true,
    acceptDownloads: true,
  },
  webServer: {
    // Bind to IPv4 explicitly. `vite preview` defaults to host `localhost`, which resolves
    // IPv6-first on Linux CI runners, so Vite listens on [::1] while Playwright probes the IPv4
    // literal below and times out.
    command: 'npm run preview -- --host 127.0.0.1 --port 4173 --strictPort',
    url: 'http://127.0.0.1:4173',
    reuseExistingServer: !process.env.CI,
    timeout: 30_000,
  },
});
