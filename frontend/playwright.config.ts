import { defineConfig, devices } from "@playwright/test";

// End-to-end config -- separate from vitest.config.ts (component/unit
// tests) the same way vite.config.ts documents its own split from that
// file: this drives a REAL browser against a REAL backend + Postgres, not
// jsdom against mocked modules. See RUNBOOK.md's "Local (host processes)"
// section for the exact DATABASE_URL/ports these two webServer entries
// mirror -- `docker compose up -d postgres` must already be running before
// this config's webServers can start (Playwright starts the app
// processes, not the database).
export default defineConfig({
  testDir: "../tests/e2e",
  fullyParallel: false,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? "github" : "list",
  use: {
    baseURL: "http://localhost:8080",
    trace: "retain-on-failure",
  },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"] } }],
  webServer: [
    {
      command: "go run ./cmd/api",
      cwd: "../backend",
      url: "http://localhost:3000/health",
      reuseExistingServer: !process.env.CI,
      timeout: 60_000,
      env: {
        DATABASE_URL:
          "postgres://flowtrade:flowtrade_dev_only@localhost:5433/flowtrade?sslmode=disable",
        ENVIRONMENT: "development",
        // JWT_SECRET has an insecure dev default if left unset (see
        // config.LoadConfig), but CREDENTIAL_ENCRYPTION_KEY has none --
        // any spec that connects a broker needs this set, so it's provided
        // here even though today's one spec doesn't touch that path yet.
        JWT_SECRET: "e2e-test-jwt-secret-not-for-production-use-only-32chars",
        // A real, validly-decoding (base64 -> 32 bytes) dev-only key --
        // see internal/crypto/aesgcm.go's decodeKey, which fails loudly on
        // anything that doesn't decode to exactly 32 bytes.
        CREDENTIAL_ENCRYPTION_KEY: "ZTJlLXRlc3QtY3JlZGVudGlhbC1rZXktMzItYnl0ZXM=",
      },
    },
    {
      command: "npm run dev",
      cwd: ".",
      url: "http://localhost:8080",
      reuseExistingServer: !process.env.CI,
      timeout: 60_000,
    },
  ],
});
