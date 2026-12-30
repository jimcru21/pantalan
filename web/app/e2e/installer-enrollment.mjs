// Invoked by deploy/installtest against an actual installed Release.
import { readFileSync } from "node:fs";
import { chromium, expect } from "@playwright/test";
import { authenticatorCode, authenticatorStep } from "./test-totp.ts";

const input = JSON.parse(readFileSync(0, "utf8"));
let stage = "launching Chromium";
let browser;
try {
  browser = await chromium.launch();
  // The Go driver verified the installed Dashboard certificate out of band.
  const page = await browser.newPage({ baseURL: input.origin, ignoreHTTPSErrors: true });
  page.setDefaultTimeout(10_000);
  const violations = [];
  page.on("console", (message) => {
    if (/Content Security Policy/i.test(message.text())) violations.push(true);
  });
  const submitPassword = async () => {
    await page.getByLabel("Username", { exact: true }).fill(input.username);
    const password = page.getByLabel("Password", { exact: true });
    await password.fill(input.password);
    await password.press("Enter");
  };
  const stillSignedOut = async () => {
    expect((await page.request.get("/api/v1/sessions/current")).status()).toBe(401);
  };
  stage = "checking the protected page and password challenge";
  const before = await page.goto("/settings/account");
  expect(before.headers()["content-security-policy"]).toContain(
    "script-src 'self'; style-src 'self'",
  );
  await expect(page).toHaveURL(/\/login\?next=/);
  await submitPassword();
  const enrollment = page.getByLabel("Enrollment code", { exact: true });
  await expect(enrollment).toBeVisible();
  await stillSignedOut();
  const qr = page.getByRole("img", { name: "Authenticator setup QR code" });
  await expect(qr).toHaveCount(0);

  stage = "setting up the authenticator";
  await enrollment.fill(input.code);
  await enrollment.press("Enter");
  await expect(qr.locator("path")).toHaveAttribute("d", /^M.+z$/);
  const manual = page.locator("code").filter({ hasText: /^[A-Z2-7]{32}$/ });
  await expect(manual).toBeVisible();
  const secret = await manual.textContent();
  const totp = page.getByLabel("Authenticator code", { exact: true });
  const enrollmentStep = authenticatorStep();
  await totp.fill(authenticatorCode(secret, enrollmentStep));
  await totp.press("Enter");

  stage = "confirming safekeeping";
  const list = page.getByRole("list", { name: "Sign-in recovery codes" });
  const items = list.getByRole("listitem");
  await expect(items).toHaveCount(10);
  const codes = await items.allTextContents();
  const confirm = page.getByRole("button", { name: "Confirm safekeeping" });
  await expect(confirm).toBeDisabled();
  await stillSignedOut();
  await page.getByRole("checkbox", { name: /I saved/ }).press("Space");
  await confirm.press("Enter");
  await expect(list).toHaveCount(0);
  await expect(page.getByRole("status")).toHaveText(/sign in with your password and a fresh/i);
  await stillSignedOut();

  stage = "signing in with the new authenticator";
  await submitPassword();
  const step = authenticatorStep(enrollmentStep);
  await totp.fill(authenticatorCode(secret, step));
  await totp.press("Enter");
  await expect(page).toHaveURL(/\/settings\/account$/);
  const { recovery_mode } = await (await page.request.get("/api/v1/recovery")).json();
  if (recovery_mode) {
    await page.getByRole("link", { name: "Open recovery checklist" }).click();
    await expect(page.getByRole("heading", { name: "Recovery checklist" })).toBeVisible();
  }
  const session = (await page.context().cookies(input.origin)).find(({ name }) =>
    name.startsWith("__Host-"),
  );
  expect(session?.secure && session.httpOnly && session.sameSite === "Lax").toBe(true);
  expect(violations).toHaveLength(0);
  // Private subprocess pipe; the caller must never log this result.
  process.stdout.write(
    JSON.stringify({ secret, step, codes, name: session.name, value: session.value }),
  );
} catch {
  // Playwright errors and call logs can contain credentials. Report only the stage.
  process.stderr.write(`Installed Dashboard enrollment failed while ${stage}.\n`);
  process.exitCode = 1;
} finally {
  await browser?.close();
}
