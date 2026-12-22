import { SSHProtectionUnverified, type SSHProtection } from "../src/api/generated/domain";
import { expect, test } from "./fixtures";

test("shares the fresh-login controls for a password restriction change", async ({
  page,
  admin,
}) => {
  // The smoke Dashboard must not change the OpenSSH policy of the test runner.
  let pending = false;
  const deadline = new Date(Date.now() + 300_000).toISOString();
  await page.route("**/api/v1/nodes/node/ssh", (route) =>
    route.fulfill({
      json: {
        state: "available",
        ports: [2222],
        password: pending ? "disabled" : "allowed",
        password_managed: pending,
        root: "key_only",
        root_managed: false,
        change: pending ? { id: "pending", state: "pending", deadline } : undefined,
      },
    }),
  );
  const applying = Promise.withResolvers<void>();
  await page.route("**/api/v1/nodes/node/ssh/apply", async (route) => {
    expect(route.request().postDataJSON()).toEqual({ password: "disable" });
    await applying.promise;
    pending = true;
    return route.fulfill({ status: 204 });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/security/ssh");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page).toHaveURL("/security/ssh");
  const ssh = page.getByRole("region", { name: "SSH sign-in settings" });
  await expect(ssh.getByText("2222")).toBeVisible();
  const apply = ssh.getByRole("button", { name: "Disable password sign-in" });
  await apply.press("Enter");
  const review = page.getByRole("dialog", { name: "Disable password sign-in?" });
  await expect(review).toHaveAccessibleDescription(/without a password.*five minutes/);
  await expect(review.getByRole("button", { name: "Start temporary change" })).toBeInViewport();
  await expect(review.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(apply).toBeFocused();
  await apply.press("Enter");
  await review.getByRole("button", { name: "Start temporary change" }).press("Enter");
  await expect(apply).toBeDisabled();
  await expect(apply.getByRole("img", { name: "In progress" })).toBeVisible();
  applying.resolve();
  await expect(ssh.getByRole("status")).toContainText(
    /test a fresh SSH login using your usual client/i,
  );
  await expect(ssh.getByRole("button", { name: "I tested a fresh login — confirm" })).toBeVisible();
  await expect(ssh.getByRole("button", { name: "Revert now" })).toBeVisible();
  await expect(ssh.getByText(/\d:\d{2} left/)).toBeVisible();
  await expect(ssh.getByText(/temporary, unconfirmed change/)).toBeInViewport();

  await page.getByRole("link", { name: "Firewall", exact: true }).click();
  await expect(ssh).toHaveCount(0);
  await page.getByRole("link", { name: /SSH change needs confirmation/ }).press("Enter");
  await expect(page).toHaveURL("/security/ssh");
  await expect(ssh.getByRole("button", { name: "I tested a fresh login — confirm" })).toBeVisible();
});

test("lifts an SSH ban with the keyboard while listener coverage is unverified", async ({
  page,
  admin,
}) => {
  const ip = "2001:db8::9";
  const path = "**/api/v1/nodes/node/ssh/protection";
  const problem = "Pantalan couldn't verify that bans cover all active SSH ports.";
  let report: SSHProtection = {
    state: SSHProtectionUnverified,
    managed: true,
    active_bans: [ip],
    problem,
  };
  await page.route(path, (route) => route.fulfill({ json: report }));
  const unbanning = Promise.withResolvers<void>();
  await page.route(`${path}/unban/${encodeURIComponent(ip)}`, async (route) => {
    expect(route.request().method()).toBe("POST");
    await unbanning.promise;
    report = { ...report, active_bans: [] };
    return route.fulfill({ json: { ...report, problem: undefined } satisfies SSHProtection });
  });
  await page.goto("/security/ssh");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page).toHaveURL("/security/ssh");
  const panel = page.getByRole("region", { name: "SSH brute-force protection" });
  await expect(panel.getByText("Could not verify")).toBeVisible();
  await expect(panel.getByText(problem)).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  const button = panel.getByRole("button", { name: `Unban ${ip}` });
  await button.press("Enter");
  await expect(button).toBeDisabled();
  await expect(button.getByRole("img", { name: "In progress" })).toBeVisible();
  unbanning.resolve();
  await expect(panel.getByText(`Ban lifted for ${ip}.`)).toBeVisible();
  await expect(panel.getByText("No active bans.")).toBeVisible();
  await expect(panel.getByText(problem)).toBeVisible();
});

test("explains an MFA refusal without reporting that passwords were disabled", async ({
  page,
  admin,
}) => {
  const reason = "This Node uses keyboard-interactive SSH sign-in, which may be part of MFA.";
  await page.route("**/api/v1/nodes/node/ssh", (route) =>
    route.fulfill({
      json: {
        state: "available",
        ports: [22],
        password: "conditional",
        password_managed: false,
        root: "key_only",
        root_managed: false,
      },
    }),
  );
  await page.route("**/api/v1/nodes/node/ssh/apply", (route) => {
    expect(route.request().postDataJSON()).toEqual({ password: "disable" });
    return route.fulfill({ status: 409, json: { error: reason } });
  });
  await page.goto("/security/ssh");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page).toHaveURL("/security/ssh");
  const ssh = page.getByRole("region", { name: "SSH sign-in settings" });
  await ssh.getByRole("button", { name: "Disable password sign-in" }).press("Enter");
  await page
    .getByRole("dialog", { name: "Disable password sign-in?" })
    .getByRole("button", { name: "Start temporary change" })
    .press("Enter");
  await expect(ssh.getByRole("alert")).toHaveText(reason);
  await expect(ssh.getByText("Varies or depends on sign-in method")).toBeVisible();
  await expect(ssh.getByRole("button", { name: "I tested a fresh login — confirm" })).toHaveCount(
    0,
  );
});
