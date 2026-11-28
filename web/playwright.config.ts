import { defineConfig, devices } from "@playwright/test";

// End-to-end: the real Go server (serving web/dist) on a dedicated database, driven in Chromium.
// Requires E2E_DATABASE_URL (its public schema is dropped) and a prior `npm run build`.
export default defineConfig({
  testDir: "./e2e",
  timeout: 60_000,
  expect: { timeout: 10_000 },
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: [["list"]],
  globalSetup: "./e2e/global-setup.ts",
  globalTeardown: "./e2e/global-teardown.ts",
  use: {
    baseURL: "http://127.0.0.1:18181",
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [
    {
      name: "chromium",
      use: {
        ...devices["Desktop Chrome"],
        // lan.test reaches the test server like a phone on the Wi-Fi does: plain HTTP on an address
        // that isn't localhost, so the page is not a secure context (see play.spec.ts).
        launchOptions: { args: ["--host-resolver-rules=MAP lan.test 127.0.0.1"] },
      },
    },
  ],
});
