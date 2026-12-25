import { defineConfig } from "@playwright/test";

const url = "http://127.0.0.1:48090";

export default defineConfig({
  testDir: "e2e",
  timeout: 40_000,
  retries: 0,
  use: { baseURL: url, viewport: { width: 1440, height: 1000 }, channel: "chrome", screenshot: "only-on-failure" },
  webServer: { command: `../bin/rulebreaker serve -listen 127.0.0.1:48090 -solver ${process.env.Z3 || "z3"}`, url: `${url}/healthz` },
});
