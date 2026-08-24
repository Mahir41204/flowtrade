import { test, expect } from "@playwright/test";

// The one true "does the whole app actually work" check: register a new
// account, verify it, log in, verify a phone number (required before any
// trade -- see handlers.phoneNotVerified), add paper cash, deploy a real
// seeded marketplace strategy in paper mode, and confirm it shows up
// running in Automations. Everything through the same UI a real user
// clicks through -- no direct API calls, no seeded fixtures beyond what
// database.SeedStrategies()/backfillBeginnerFriendlyStrategies already put
// there on backend boot.
//
// Deliberately stops at "the automation is running", not "a position
// appears": CLAUDE.md's real-prices-only rule means a fill can only ever
// come from an actual SimulationRuntime tick evaluating real, fresh
// models.MarketBar data against the strategy's rule -- neither of which
// this test can produce or force deterministically (a fresh local/CI
// Postgres has no recent real market data, and even with some, whether
// Momentum Rotation's rule fires today is a real trading decision, not
// something a test should assert on). "Deployed and running" is the last
// step this test can verify without depending on real market conditions.
test("register, verify, log in, fund, deploy a strategy, and see it running", async ({ page }) => {
  const email = `e2e-${Date.now()}-${Math.random().toString(36).slice(2)}@example.com`;
  const password = "correct-horse-battery-staple";

  await page.goto("/auth?mode=signup");
  await page.locator("#name").fill("E2E Test User");
  await page.locator("#phone").fill("9876543210");
  await page.locator("#email").fill(email);
  await page.locator("#password").fill(password);
  await page.getByRole("button", { name: "Create account" }).click();

  await expect(page.getByRole("heading", { name: "Check your email" })).toBeVisible();
  await page.getByRole("button", { name: "Dev only: verify now" }).click();

  // verify-email signs the user straight in and redirects into the app --
  // no separate login step needed for a brand-new account (see
  // handlers.AuthHandler.VerifyEmail).
  await expect(page).toHaveURL(/\/app\/?$/);

  // Phone verification -- self-attested (VerifyPhone flips it straight to
  // true, see Settings' own doc comment), but still a real required gate
  // both the manual trade form and the deploy button enforce.
  await page.goto("/app/settings");
  await expect(page.getByPlaceholder("98765 43210")).toHaveValue("9876543210");
  await page.getByRole("button", { name: "Verify" }).click();
  await expect(page.getByText("Verified -- required before paper or live trades.")).toBeVisible();

  // Fund the paper book. Both the trigger button and the dialog's own
  // submit button share the accessible name "Add funds" -- the second
  // click is scoped to the dialog specifically so it can't match the
  // (still-present-in-the-DOM) trigger behind the overlay instead.
  await page.goto("/app");
  await page.getByRole("button", { name: "Add funds" }).click();
  const depositDialog = page.getByRole("dialog");
  await depositDialog.getByPlaceholder("Amount (Rs.)").fill("500000");
  await depositDialog.getByRole("button", { name: "Add funds" }).click();
  await expect(depositDialog).not.toBeVisible();

  // Deploy a real seeded strategy in paper mode. "Momentum Rotation" (h3,
  // the main marketplace grid) is targeted specifically rather than
  // page.getByRole("link", {name: "Deploy"}).first() -- the curated
  // "New to trading? Start here" section renders its OWN Deploy buttons
  // for five DIFFERENT strategies above this grid regardless of search, so
  // an unscoped "first match" would silently deploy the wrong strategy.
  await page.goto("/app/marketplace");
  const strategyCard = page
    .getByRole("heading", { level: 3, name: "Momentum Rotation" })
    .locator("xpath=ancestor::div[contains(@class,'rounded-xl')][1]");
  await strategyCard.getByRole("link", { name: /deploy/i }).click();

  await expect(page).toHaveURL(/\/app\/deploy\//);
  await expect(page.getByRole("heading", { name: "Momentum Rotation" })).toBeVisible();
  // Paper is the default mode and 200000 is the default capital (well
  // above this strategy's Rs.5,000 minimum) -- nothing to change before
  // deploying.
  await page.getByRole("button", { name: "Deploy automation" }).click();

  await expect(page).toHaveURL(/\/app\/automations/);
  await expect(page.getByText("Momentum Rotation")).toBeVisible();
  await expect(page.getByText("running", { exact: true }).first()).toBeVisible();
});
