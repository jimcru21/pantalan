import { createHmac } from "node:crypto";
import { readFile } from "node:fs/promises";
import type { Notification } from "../src/api/generated/domain";
import { freshEnrollmentCode } from "./authenticator";
import { expect, test } from "./fixtures";
import { serverFromEnv } from "./server";
import { authenticatorCode, authenticatorStep } from "./test-totp";

test("enrolls and recovers two-factor sign-in under the production CSP", async ({
  page,
  context,
  api,
}, info) => {
  const { url, username, password, adminToken } = serverFromEnv();
  const enrollmentMessage = "Authenticator enrolled.";
  // Other smoke tests enroll the Admin on this same server.
  const notifications = await api.get("/api/v1/notifications");
  await expect(notifications).toBeOK();
  const ids = ((await notifications.json()) as Notification[])
    .filter(({ message }) => message === enrollmentMessage)
    .map(({ id }) => id);
  if (ids.length > 0) {
    await expect(await api.post("/api/v1/notifications/clear", { data: { ids } })).toBeOK();
  }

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
  expect(
    await code.evaluate(
      (el) =>
        parseFloat(getComputedStyle(el).fontSize) /
        parseFloat(getComputedStyle(el.parentElement!).fontSize),
    ),
  ).toBeCloseTo(0.92);
  const enrollmentStep = authenticatorStep();
  await code.fill(authenticatorCode(secret, enrollmentStep));
  await code.press("Enter");
  await expect(qr).toHaveCount(0);
  const codes = page.getByRole("list", { name: "Sign-in recovery codes" });
  await expect(codes.getByRole("listitem")).toHaveCount(10);
  const contents = (await codes.getByRole("listitem").allTextContents()).join("\n") + "\n";
  const confirm = page.getByRole("button", { name: "Confirm safekeeping" });
  await expect(confirm).toBeDisabled();
  expect((await page.request.get("/api/v1/sessions/current")).status()).toBe(401);
  await page.getByRole("button", { name: "Copy sign-in recovery codes" }).press("Enter");
  await expect
    .poll(async () => (await page.evaluate(() => navigator.clipboard.readText())) === contents)
    .toBe(true);
  await page.evaluate(() => navigator.clipboard.writeText(""));
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download codes" }).press("Enter");
  const file = await download;
  expect(file.suggestedFilename()).toBe("pantalan-sign-in-recovery-codes.txt");
  expect((await readFile(await file.path(), "utf8")) === contents).toBe(true);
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
  expect(page.url().includes(secret)).toBe(false);
  expect(
    (await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).includes(secret),
  ).toBe(false);

  await submitPassword();
  await code.fill(authenticatorCode(secret, authenticatorStep(enrollmentStep)));
  await code.press("Enter");
  await expect(page).toHaveURL("/settings/account");
  const twoFactor = page.getByRole("region", { name: "Two-factor sign-in" });
  const passwordPanel = page.getByRole("region", { name: "Password", exact: true });
  await expect(twoFactor).toBeVisible();
  await expect(passwordPanel).toBeVisible();
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
  const jump = page.getByRole("link", { name: "Jump to two-factor sign-in" });
  await expect(jump).toBeVisible();
  await jump.press("Enter");
  await expect(page).toHaveURL("/settings/account#authenticator");
  await expect(twoFactor.getByRole("heading", { name: "Two-factor sign-in" })).toBeFocused();
  await expect(
    twoFactor.getByRole("link", { name: "Authenticator recovery instructions" }),
  ).toBeVisible();
  await jump.scrollIntoViewIfNeeded();
  await page.screenshot({
    path: info.outputPath("account-phone.png"),
    fullPage: true,
    animations: "disabled",
  });
  await page.setViewportSize({ width: 1200, height: 900 });
  await expect(jump).toBeHidden();
  const currentPassword = passwordPanel.getByLabel("Current password", { exact: true });
  await passwordPanel.getByRole("button", { name: "Show current password" }).press("Space");
  await expect(currentPassword).toHaveAttribute("type", "text");
  await passwordPanel.getByRole("button", { name: "Hide current password" }).press("Space");
  await expect(currentPassword).toHaveAttribute("type", "password");
  await page.screenshot({
    path: info.outputPath("account-desktop.png"),
    fullPage: true,
    animations: "disabled",
  });
  await page.getByRole("button", { name: /Notifications/ }).click();
  const panel = page.getByRole("dialog", { name: "Notifications" });
  const enrollmentNotice = panel.getByRole("listitem").filter({ hasText: enrollmentMessage });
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

  const session = (await context.cookies(url)).find(({ name }) => name.startsWith("__Host-"));
  if (!session) throw new Error("Sign-in did not set a host-only session cookie");
  expect(session.secure && session.httpOnly && session.sameSite === "Lax").toBe(true);
  await context.clearCookies();
  await page.goto("/settings/account");
  await expect(page).toHaveURL(/\/login\?next=/);
  const automation = { Authorization: `Bearer ${adminToken}` };
  expect((await page.request.get("/api/v1/apps", { headers: automation })).status()).toBe(200);
  expect((await page.request.get("/settings/account", { headers: automation })).status()).toBe(401);

  const ping = '{"zen":"acceptance fixture"}';
  const signature = createHmac("sha256", process.env.PANTALAN_SMOKE_WEBHOOK_SECRET!)
    .update(ping)
    .digest("hex");
  const deliver = (data: string) =>
    page.request.post("/webhooks/github", {
      data,
      headers: { "X-GitHub-Event": "ping", "X-Hub-Signature-256": `sha256=${signature}` },
    });
  expect((await deliver(ping)).status()).toBe(204);
  expect((await deliver('{"zen":"changed"}')).status()).toBe(401);

  const spentCode = contents.trim().split("\n")[0];
  if (!spentCode) throw new Error("Enrollment did not return a recovery code");
  await submitPassword();
  await page.getByRole("button", { name: "Use a sign-in recovery code" }).click();
  const recoveryCode = page.getByLabel("Sign-in recovery code", { exact: true });
  await recoveryCode.fill(spentCode);
  await recoveryCode.press("Enter");
  await expect(qr).toBeVisible();
  expect((await page.request.get("/api/v1/apps")).status()).toBe(401);
  // A code is spent even if the browser leaves before finishing replacement.
  const replacement = (await manual.textContent())!;
  const replay = await context.newPage();
  try {
    await replay.goto(`${url}/login`);
    await replay.getByLabel("Username").fill(username);
    await replay.getByLabel("Password", { exact: true }).fill(password);
    await replay.getByRole("button", { name: "Sign in", exact: true }).click();
    await replay.getByRole("button", { name: "Use a sign-in recovery code" }).click();
    const spent = replay.getByLabel("Sign-in recovery code", { exact: true });
    await spent.fill(spentCode);
    const refused = replay.waitForResponse(
      (res) => new URL(res.url()).pathname === "/api/v1/sessions/authorize",
    );
    await spent.press("Enter");
    expect((await refused).status()).toBe(400);
  } finally {
    await replay.close();
  }

  const replacementStep = authenticatorStep();
  await code.fill(authenticatorCode(replacement, replacementStep));
  await code.press("Enter");
  await expect(codes.getByRole("listitem")).toHaveCount(10);
  await page.getByRole("checkbox", { name: /I saved/ }).press("Space");
  await confirm.press("Enter");
  await expect(codes).toHaveCount(0);
  await expect(page.getByRole("status")).toHaveText(/sign in with your password and a fresh/i);

  const stale = { Cookie: `${session.name}=${session.value}` };
  expect((await page.request.get("/api/v1/apps", { headers: stale })).status()).toBe(401);
  expect(
    (await page.request.get("/settings/account", { headers: stale, maxRedirects: 0 })).status(),
  ).toBe(303);
  await submitPassword();
  await code.fill(authenticatorCode(replacement, authenticatorStep(replacementStep)));
  await code.press("Enter");
  await expect(page).toHaveURL("/settings/account");
  await page.getByLabel("Current password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page).toHaveURL("/login");
  expect((await page.request.get("/api/v1/sessions/current")).status()).toBe(401);
  expect(outside).toEqual([]);
});
