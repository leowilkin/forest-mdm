import { defineConfig, devices } from "@playwright/test";

// The tests drive the console in a real browser against a real Forest server:
// e2e/server.sh builds the server from this checkout and starts it on an empty
// database, and Vite serves the console in front of it. Both listen on this
// machine only. The specs run in file order and build on each other, the way
// an administrator's first hour does.
const SERVER_PORT = 18206;
const WEB_PORT = 5183;

export default defineConfig({
  testDir: "e2e",
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 30_000,
  expect: { timeout: 7_000 },
  reporter: [["list"]],
  outputDir: "test-results",
  use: {
    baseURL: `http://127.0.0.1:${WEB_PORT}`,
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"], viewport: { width: 1280, height: 900 } } }],
  webServer: [
    {
      command: "sh e2e/server.sh",
      url: `http://127.0.0.1:${SERVER_PORT}/api/v1/setup/status`,
      env: { E2E_SERVER_PORT: String(SERVER_PORT) },
      reuseExistingServer: false,
      timeout: 180_000,
      stdout: "pipe",
      stderr: "pipe",
    },
    {
      // --bypass-lock lets the tests run while your own `pnpm dev` is open.
      command: "pnpm exec vite --bypass-lock",
      url: `http://127.0.0.1:${WEB_PORT}/`,
      env: { FOREST_URL: `http://127.0.0.1:${SERVER_PORT}`, FOREST_WEB_PORT: String(WEB_PORT) },
      reuseExistingServer: false,
      timeout: 60_000,
    },
  ],
});
