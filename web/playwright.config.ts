import { defineConfig, devices } from '@playwright/test'

// Every test file starts its own server from ../bin/starter; see e2e/server.ts.
export default defineConfig({
  testDir: 'e2e',
  workers: process.env.CI ? 2 : 4,
  timeout: 40_000,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'line',
  use: { contextOptions: { reducedMotion: 'reduce' }, actionTimeout: 5_000, navigationTimeout: 10_000, trace: 'retain-on-failure', timezoneId: 'UTC', locale: 'en-GB' },
  projects: [
    { name: 'desktop', use: { ...devices['Desktop Chrome'], viewport: { width: 1280, height: 860 } } },
    { name: 'phone', use: { ...devices['iPhone 14'], browserName: 'chromium', defaultBrowserType: 'chromium' }, testMatch: /pages/ },
  ],
})
