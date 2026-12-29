import { readFile } from "node:fs/promises";
import { authenticatorCode, freshEnrollmentCode } from "./authenticator";
import { expect, test } from "./fixtures";
import { serverFromEnv } from "./server";

test.use({ trace: "off" });

test("sets up two-factor sign-in under the production CSP and signs in with a fresh code", async ({
  page,
  context,
}, info) => {
  const { url, username, password } = serverFromEnv();
  const enrollment = await freshEnrollmentCode();
  const outside: string[] = [];
  page.on("request", (request) => {
    if (new URL(request.url()).origin !== url) outside.push(new URL(request.url()).origin);
  });
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.setViewportSize({ width: 320, height: 640 });
  const response = await page.goto("/settings/account");
  expect(response?.headers()["content-security-policy"]).toContain(
    "script-src 'self'; style-src 'self'",
  );
  await expect(page).toHaveURL(/\/login\?next=/);

  const submitPassword = async () => {
    await page.getByLabel("Username").fill(username);
    const field = page.getByLabel("Password", { exact: true });
    await field.fill(password);
    await field.press("Enter");
  };
  await submitPassword();
  const authorization = page.getByLabel("Enrollment code", { exact: true });
  await expect(authorization).toBeFocused();
  await expect(page.getByText("sudo pantalan admin enrollment-code")).toBeVisible();
  const qr = page.getByRole("img", { name: "Authenticator setup QR code" });
  await expect(qr).toHaveCount(0);
  await authorization.fill(enrollment);
  await authorization.press("Enter");
  await expect(qr).toBeVisible();
  await expect(qr.locator("path")).toHaveAttribute("d", /^M.+z$/);
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
  const manual = page.locator("code").filter({ hasText: /^[A-Z2-7]{32}$/ });
  await expect(manual).toBeVisible();
  const secret = (await manual.textContent())!;
  await page.screenshot({
    path: info.outputPath("setup-phone.png"),
    fullPage: true,
    mask: [qr, manual],
  });

  const code = page.getByLabel("Authenticator code", { exact: true });
  await expect(code).toBeFocused();
  await code.fill(authenticatorCode(secret, Math.floor(Date.now() / 30_000) - 1));
  await code.press("Enter");
  await expect(qr).toHaveCount(0);
  const codes = page.getByRole("list", { name: "Sign-in recovery codes" });
  await expect(codes.getByRole("listitem")).toHaveCount(10);
  const contents = (await codes.getByRole("listitem").allTextContents()).join("\n") + "\n";
  const confirm = page.getByRole("button", { name: "Confirm safekeeping" });
  await expect(confirm).toBeDisabled();
  expect((await page.request.get("/api/v1/sessions/current")).status()).toBe(401);
  await page.getByRole("button", { name: "Copy sign-in recovery codes" }).press("Enter");
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(contents);
  await page.evaluate(() => navigator.clipboard.writeText(""));
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download codes" }).press("Enter");
  const file = await download;
  expect(file.suggestedFilename()).toBe("pantalan-sign-in-recovery-codes.txt");
  expect(await readFile(await file.path(), "utf8")).toBe(contents);
  await file.delete();

  await expect(
    page.getByRole("heading", { name: "Save your sign-in recovery codes" }),
  ).toBeVisible();
  await page.getByRole("checkbox", { name: /I saved/ }).press("Space");
  await confirm.press("Enter");
  await expect(codes).toHaveCount(0);
  await expect(page.getByRole("status")).toHaveText(
    /sign in with your password and a fresh authenticator code/i,
  );
  expect((await page.request.get("/api/v1/sessions/current")).status()).toBe(401);
  expect(page.url()).not.toContain(secret);
  expect(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).not.toContain(
    secret,
  );

  await submitPassword();
  await code.fill(authenticatorCode(secret));
  await code.press("Enter");
  await expect(page).toHaveURL("/settings/account");
  await expect(
    page.getByRole("region", { name: "Authenticator and recovery codes" }),
  ).toBeVisible();
  await expect(page.getByRole("region", { name: "Password", exact: true })).toBeVisible();
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
  await page.screenshot({ path: info.outputPath("account-phone.png"), fullPage: true });
  await page.setViewportSize({ width: 1200, height: 900 });
  await page.screenshot({ path: info.outputPath("account-desktop.png"), fullPage: true });
  await page.getByRole("button", { name: /Notifications/ }).click();
  const panel = page.getByRole("dialog", { name: "Notifications" });
  const enrollmentNotice = panel
    .getByRole("listitem")
    .filter({ hasText: "Authenticator enrolled." });
  await expect(enrollmentNotice).toBeVisible();
  await expect(enrollmentNotice.getByRole("heading", { name: "Admin security" })).toBeVisible();
  await expect(
    enrollmentNotice.getByRole("link", { name: "Open Account settings" }),
  ).toHaveAttribute("href", "/settings/account");
  for (const credential of [password, secret, enrollment, ...contents.trim().split("\n")]) {
    expect((await enrollmentNotice.textContent())?.includes(credential)).toBe(false);
  }
  await expect(enrollmentNotice).not.toContainText("otpauth://");
  await page.keyboard.press("Escape");
  await page.getByLabel("Current password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page).toHaveURL("/login");
  expect((await page.request.get("/api/v1/sessions/current")).status()).toBe(401);
  expect(outside).toEqual([]);
});
