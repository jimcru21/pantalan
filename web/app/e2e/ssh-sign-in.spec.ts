import { expect, test } from "./fixtures";

test("shows fresh-login guidance and controls in Security", async ({ page, admin }) => {
  // The smoke Dashboard must not change the OpenSSH policy of the test runner.
  let pending = false;
  await page.route("**/api/v1/nodes/node/ssh", (route) =>
    route.fulfill({
      json: {
        state: "available",
        ports: [2222],
        root: pending ? "disabled" : "key_only",
        root_managed: pending,
        change: pending
          ? { id: "pending", state: "pending", deadline: "2050-01-01T10:00:00Z" }
          : undefined,
      },
    }),
  );
  await page.route("**/api/v1/nodes/node/ssh/apply", (route) => {
    pending = true;
    return route.fulfill({ status: 204 });
  });
  await page.goto("/security");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await page.getByRole("link", { name: "Security" }).click();
  const ssh = page.getByRole("region", { name: "SSH sign-in settings" });
  await expect(ssh.getByText("2222")).toBeVisible();
  await ssh.getByRole("button", { name: "Disable direct root login" }).press("Enter");
  await expect(ssh.getByRole("status")).toContainText(
    /test a fresh SSH login using your usual client/i,
  );
  await expect(ssh.getByRole("button", { name: "I tested a fresh login — confirm" })).toBeVisible();
  await expect(ssh.getByRole("button", { name: "Revert now" })).toBeVisible();
});
