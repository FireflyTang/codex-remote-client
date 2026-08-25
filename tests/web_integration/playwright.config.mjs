import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: ".",
  testMatch: "*.spec.mjs",
  timeout: 30_000,
  expect: { timeout: 10_000 },
  workers: 1,
  fullyParallel: false,
  reporter: [["line"]],
  use: {
    browserName: "chromium",
    headless: true,
    launchOptions: process.env.CODEX_REMOTE_INTEGRATION_CHROMIUM
      ? { executablePath: process.env.CODEX_REMOTE_INTEGRATION_CHROMIUM }
      : {},
  },
});
