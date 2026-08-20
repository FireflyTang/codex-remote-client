import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: ".",
  testMatch: "*.spec.mjs",
  timeout: 20_000,
  expect: { timeout: 5_000 },
  workers: 1,
  fullyParallel: false,
  reporter: [["line"]],
  use: {
    browserName: "chromium",
    headless: true,
    launchOptions: process.env.WEB_BLACKBOX_CHROMIUM
      ? { executablePath: process.env.WEB_BLACKBOX_CHROMIUM }
      : {},
  },
});
