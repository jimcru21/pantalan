// Invoked by deploy/installtest, against the restored binary. No route mocks.
import { readFileSync } from "node:fs";
import { chromium, expect } from "@playwright/test";

const input = JSON.parse(readFileSync(0, "utf8"));
const browser = await chromium.launch();
try {
  // The Go driver pins and compares the original and restored certificates.
  const page = await browser.newPage({ ignoreHTTPSErrors: true });
  page.setDefaultTimeout(10_000);
  await page.goto(input.origin);
  await page.getByLabel("Username").fill("alice");
  await page.getByLabel("Password").fill(input.password);
  const button = (name, scope = page) => scope.getByRole("button", { name, exact: true });
  await button("Sign in").click();
  await page.getByRole("link", { name: "Open recovery checklist" }).click();
  await expect(page.getByRole("heading", { name: "Recovery checklist" })).toBeVisible();

  // Wait for the real server to accept each action, not merely for the click.
  async function decide(name, scope = page) {
    const action = button(name, scope);
    await expect(action).toBeEnabled();
    const [response] = await Promise.all([
      page.waitForResponse(
        (r) => r.url().endsWith("/api/v1/recovery/actions") && r.request().method() === "POST",
        { timeout: 30_000 },
      ),
      action.click(),
    ]);
    expect(response.status(), name).toBe(204);
  }
  const review = () => button(`Review ${input.domain}`).click();
  switch (input.phase) {
    case "activate":
      await expect(button("Activate resolved resources")).toBeDisabled();
      await decide("Mark access reviewed");
      await decide("Acknowledge original Node is fenced");
      await page.getByLabel("Replacement Public IPv4").fill(input.publicIP);
      await decide("Confirm Public IP");
      await decide("Authorize stateless Deployment");
      await decide(`Acknowledge Database ${input.cache}`);
      await decide("Activate resolved resources");
      await decide("Adopt observed Database");
      break;
    case "dns-mismatch":
      await review();
      await expect(page.getByText(/^DNS action required:/)).toBeVisible();
      await expect(button(`Approve matching DNS for ${input.domain}`)).toHaveCount(0);
      break;
    case "partial":
      await review();
      await decide(`Approve matching DNS for ${input.domain}`);
      await decide("Check completion");
      await expect(page.getByText("Partial completion saved.", { exact: true })).toBeVisible();
      break;
    case "complete": {
      await expect(page.getByText("Partial completion saved.", { exact: true })).toBeVisible();
      await button(`Review starting Database ${input.cache}`).click();
      const dialog = page.getByRole("dialog", { name: "Recreate ephemeral Database?" });
      await decide("Recreate ephemeral Database", dialog);
      await decide("Adopt observed Database");
      await decide("Check completion");
      await expect(page.getByText("Recovery complete.", { exact: true })).toBeVisible();
      break;
    }
    default:
      throw new Error("unknown recovery drill phase");
  }
} finally {
  await browser.close();
}
