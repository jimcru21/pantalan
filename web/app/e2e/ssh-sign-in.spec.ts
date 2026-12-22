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

test("lists and lifts only the local SSH ban selected with the keyboard", async ({
  page,
  admin,
  api,
}) => {
  const ip = "2001:db8::9";
  const path = "/api/v1/nodes/node/ssh/protection";
  const unban = `${path}/unban/${encodeURIComponent(ip)}`;
  const problem = "Pantalan couldn't verify that bans cover all active SSH ports.";
  const ban = { ip, scope: "ssh", reason: "Repeated failed SSH sign-ins", local_only: true };
  const origin = {
    node_id: "node",
    node_name: "Origin App Node",
    state: SSHProtectionUnverified,
    problem,
    bans: [ban],
  };
  const other = { node_id: "build", node_name: "Build Node", state: "on", bans: [ban] };
  const offline = { node_id: "offline", node_name: "Offline App Node", state: "unavailable" };
  const operator = { node_id: "operator", node_name: "Operator App Node", state: "operator" };

  expect((await page.request.get("/api/v1/bans")).status()).toBe(401);
  expect((await api.get("/api/v1/bans")).status()).toBe(200);
  expect((await api.post(unban)).status()).toBe(401);
  // Never run Fail2Ban operations on the browser runner.
  await page.route(`**${path}`, (route) =>
    route.fulfill({
      json: {
        state: origin.state,
        managed: true,
        active_bans: origin.bans.map(({ ip }) => ip),
        problem,
      } satisfies SSHProtection,
    }),
  );
  await page.route("**/api/v1/bans", (route) =>
    route.fulfill({ json: [origin, other, offline, operator] }),
  );
  await page.route("**/api/v1/nodes/node/bans", (route) => route.fulfill({ json: [origin] }));
  const unbanning = Promise.withResolvers<void>();
  let requests = 0;
  await page.route(`**${unban}`, async (route) => {
    expect(route.request().method()).toBe("POST");
    requests++;
    await unbanning.promise;
    origin.bans = [];
    return route.fulfill({
      json: { state: origin.state, managed: true, active_bans: [] } satisfies SSHProtection,
    });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/security/ssh");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page).toHaveURL("/security/ssh");
  await expect(page.getByRole("button", { name: "Disable protection" })).toBeVisible();
  await expect(page.getByText(ip, { exact: true })).toHaveCount(0);

  await page
    .getByRole("navigation", { name: "Security" })
    .getByRole("link", { name: "Bans" })
    .press("Enter");
  await expect(page).toHaveURL("/security/bans");
  const fleet = page.getByRole("region", { name: "Active bans" });
  await expect(fleet.getByText(ip, { exact: true })).toHaveCount(2);
  await expect(fleet.getByText("SSH · Repeated failed SSH sign-ins · Local only")).toHaveCount(2);
  await expect(fleet.getByText(problem)).toBeVisible();
  await expect(fleet.getByText("Active bans are unavailable.")).toBeVisible();
  await expect(fleet.getByText("Operator-managed SSH jail; not listed by Pantalan.")).toBeVisible();
  await expect(fleet.getByText("No active bans.")).toHaveCount(0);
  await fleet.getByRole("link", { name: "Origin App Node" }).press("Enter");

  await expect(page).toHaveURL("/nodes/node/bans");
  const panel = page.getByRole("region", { name: "Active bans" });
  await expect(panel.getByText(ip, { exact: true })).toHaveCount(1);
  await expect(panel.getByText("Build Node", { exact: true })).toHaveCount(0);
  const button = panel.getByRole("button", { name: `Unban ${ip} on Origin App Node` });
  await button.press("Enter");
  const confirm = page.getByRole("dialog", { name: "Lift SSH ban?" });
  await expect(confirm).toHaveAccessibleDescription(
    `Lift the SSH ban for ${ip} on Origin App Node only.`,
  );
  await expect(confirm.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(button).toBeFocused();
  expect(requests).toBe(0);
  await button.press("Space");
  await confirm.getByRole("button", { name: "Lift ban" }).press("Enter");
  await expect(button).toBeDisabled();
  await expect(button.getByRole("img", { name: "In progress" })).toBeVisible();
  unbanning.resolve();
  await expect(panel.getByText(`Ban lifted for ${ip} on Origin App Node.`)).toBeVisible();
  await expect(panel.getByText("No active bans.")).toBeVisible();
  await expect(panel.getByText(problem)).toBeVisible();
  expect(requests).toBe(1);

  await page.goBack();
  await expect(page).toHaveURL("/security/bans");
  await expect(fleet.getByRole("button", { name: `Unban ${ip} on Build Node` })).toBeVisible();
  await expect(fleet.getByRole("button", { name: `Unban ${ip} on Origin App Node` })).toHaveCount(
    0,
  );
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
