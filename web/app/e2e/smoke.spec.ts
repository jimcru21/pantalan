// Smoke tests against the built binary, with its embedded frontend: the
// only tests where the embedding, the session cookie, the cross-origin
// check and the CSP work together. Every test fails on a CSP violation in
// the console (see fixtures.ts).
import { hostname } from "node:os";
import { expect, test } from "./fixtures";

test("signs in on a narrow phone and keeps the selected theme", async ({ page, admin }, info) => {
  await page.goto("/");
  await expect(page).toHaveURL("/login");
  const username = page.getByLabel("Username");
  const password = page.getByLabel("Password");
  await expect(username).toBeFocused();
  await page.screenshot({ path: info.outputPath("sign-in-desktop.png") });

  await page.setViewportSize({ width: 320, height: 568 });
  const switchToLight = page.getByRole("button", { name: "Switch to light theme" });
  await expect(switchToLight).toBeInViewport({ ratio: 1 });
  await switchToLight.press("Enter");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
  await expect(page.getByText("sudo pantalan tls fingerprint")).toBeInViewport({ ratio: 1 });
  await expect(page.getByText("sudo pantalan admin reset-password")).toBeInViewport({ ratio: 1 });
  await username.focus();
  await page.screenshot({ path: info.outputPath("sign-in-phone.png") });

  await username.fill(admin.username);
  await password.fill(admin.password);
  await password.press("Enter");

  await expect(page).toHaveURL("/");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
  // The overview shows the Node's hostname, read by the binary from the
  // same machine the browser runs on.
  await expect(page.getByRole("region", { name: "Node", exact: true })).toContainText(hostname());
  await expect(page.getByRole("region", { name: "Node health" })).toBeVisible();
});

test("reviews and resumes suspended automatic Upgrades by keyboard", async ({ page, admin }) => {
  const reason = "local-recovery: 20261229T000000.000000000Z-v1.2.0";
  let suspended = true;
  await page.route("**/api/v1/upgrade", (route) =>
    route.fulfill({
      json: {
        running: "v1.2.0",
        latest: "",
        newer: false,
        state: "idle",
        can_upgrade: true,
        automatic: true,
        suspended_reason: suspended ? reason : undefined,
      },
    }),
  );
  await page.route("**/api/v1/upgrade/automatic/resume", async (route) => {
    expect(route.request().postDataJSON()).toEqual({ reason });
    suspended = false;
    await route.fulfill({
      status: 202,
      json: {
        running: "v1.2.0",
        latest: "",
        newer: false,
        state: "idle",
        can_upgrade: true,
        automatic: true,
      },
    });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/settings#upgrades");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page).not.toHaveURL(/\/login/);
  await page.goto("/settings#upgrades");

  const panel = page.getByRole("region", { name: "Upgrades" });
  await expect(panel.getByText(reason)).toBeVisible();
  const automatic = panel.getByRole("switch", { name: "Automatic Upgrades" });
  await expect(automatic).toBeDisabled();
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await panel.getByRole("button", { name: "Resume automatic Upgrades" }).press("Enter");
  await expect(panel.getByText(reason)).toHaveCount(0);
  await expect(automatic).toBeEnabled();
  await expect(automatic).toBeChecked();
});

test("shows SSH protection separately from the Firewall", async ({ page, admin }) => {
  await page.goto("/security");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  const tabs = page.getByRole("navigation", { name: "Security" });
  const firewall = tabs.getByRole("link", { name: "Firewall" });
  const ssh = tabs.getByRole("link", { name: "SSH" });
  await expect(firewall).toHaveAttribute("aria-current", "page");
  await expect(page.getByRole("region", { name: "Firewall", exact: true })).toBeVisible();

  await page.setViewportSize({ width: 390, height: 844 });
  await expect(firewall).toBeInViewport({ ratio: 1 });
  await expect(ssh).toBeInViewport({ ratio: 1 });
  await ssh.press("Enter");
  await expect(page).toHaveURL("/security/ssh");
  await expect(ssh).toBeFocused();
  await expect(ssh).toHaveAttribute("aria-current", "page");
  await expect(page.getByRole("link", { name: "Security", exact: true })).toHaveAttribute(
    "aria-current",
    "page",
  );
  await expect(page.getByRole("region", { name: "Firewall", exact: true })).toHaveCount(0);

  const signIn = page.getByRole("region", { name: "SSH sign-in settings" });
  await expect(signIn.getByRole("status")).toHaveText("Couldn't read SSH sign-in settings.");
  const protection = page.getByRole("region", { name: "SSH brute-force protection" });
  await expect(protection.getByRole("status")).toHaveText("Unavailable");
  await expect(protection.getByText(/five matching ssh failures/i)).toBeVisible();
  await expect(protection.getByRole("button", { name: "Check protection now" })).toBeVisible();
  await expect(protection.getByRole("button", { name: "Enable protection" })).toHaveCount(0);
  await page.reload();
  await expect(protection).toBeVisible();
  await firewall.click();
  await page.goBack();
  await expect(protection).toBeVisible();
});

test("opens Security and completes a Firewall switch by keyboard", async ({ page, admin }) => {
  await page.goto("/security");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await page.getByRole("link", { name: "Security" }).click();
  await expect(page.getByRole("heading", { name: "Security", level: 1 })).toBeVisible();
  await expect(
    page.getByText("The Firewall isn't available here:", { exact: false }),
  ).toBeVisible();

  // Exercise switching without connecting the smoke server to the workstation's firewall.
  let finish!: () => void;
  const pending = new Promise<void>((resolve) => (finish = resolve));
  let state = "not_installed";
  await page.route("**/api/v1/nodes/node/firewall", async (route) => {
    if (route.request().method() === "PUT") {
      await pending;
      state = "on";
      await route.fulfill({ status: 204 });
      return;
    }
    await route.fulfill({
      json: {
        state,
        rules: [],
        required_ports: [],
        ssh_ports: [],
        ssh_to_open: [],
        default_allows: false,
        published_containers: [],
        turning_on: false,
      },
    });
  });
  await page.reload();
  const control = page.getByRole("switch", { name: "Firewall" });
  await control.press("Space");
  await page
    .getByRole("dialog", { name: "Turn the Firewall on?" })
    .getByRole("button", { name: "Turn on" })
    .press("Enter");
  await expect(
    page.getByRole("status").filter({ hasText: "The Firewall is being turned on" }),
  ).toBeVisible();
  await expect(control).toBeDisabled();
  finish();
  await expect(control).toBeChecked();
  await expect(control).toBeEnabled();
});

test("operates Docker published port protection separately from UFW", async ({ page, admin }) => {
  const binding = { address: "2001:db8::51", port: 18080, protocol: "tcp", container_port: 80 };
  let enabled = false;
  await page.route("**/api/v1/nodes/node/firewall", (route) =>
    route.fulfill({
      json: {
        state: "off",
        rules: [],
        required_ports: [{ port: 443, for: "domains", open: false, by_rule: false }],
        ssh_ports: [],
        ssh_to_open: [],
        default_allows: false,
        published_containers: [{ id: "fixture-web", name: "web", ports: [binding] }],
        docker_protection: { enabled, state: enabled ? "active" : "off", exceptions: [] },
        turning_on: false,
      },
    }),
  );
  await page.route("**/api/v1/nodes/node/firewall/docker-protection", async (route) => {
    expect(route.request().postDataJSON()).toEqual({ enabled: true });
    enabled = true;
    await route.fulfill({ status: 204 });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/security");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await page.getByRole("link", { name: "Security" }).click();
  const panel = page.getByRole("region", { name: "Ports Docker publishes" });
  const control = panel.getByRole("switch", {
    name: "Block direct access to Docker-published ports",
  });
  await expect(control).not.toBeChecked();
  await control.press("Space");
  await expect(panel.getByRole("status")).toHaveText("Active");
  const allowBinding = panel.getByRole("button", { name: /Allow direct access to web/ });
  await allowBinding.press("Enter");
  const bindingReview = page.getByRole("dialog", { name: "Allow direct access to this binding?" });
  await expect(bindingReview).toHaveAccessibleDescription(/web.*\[2001:db8::51\]:18080\/tcp → 80/);
  await expect(
    bindingReview.getByRole("button", { name: "Grant binding exception" }),
  ).toBeInViewport();
  await page.keyboard.press("Escape");
  await expect(bindingReview).not.toBeVisible();
  await expect(allowBinding).toBeFocused();
  await expect(page.getByRole("switch", { name: "Firewall", exact: true })).not.toBeChecked();

  const allowPort = page.getByRole("button", { name: "Allow TCP from anyone for port 443" });
  await allowPort.press("Enter");
  const portReview = page.getByRole("dialog", { name: "Add a Firewall rule for port 443?" });
  await expect(portReview).toHaveAccessibleDescription(/allows TCP to port 443 from any source/);
  await expect(portReview.getByRole("button", { name: "Add TCP allow rule" })).toBeInViewport();
  await expect(portReview.getByRole("button", { name: "Cancel" })).toBeFocused();
  await portReview.getByRole("button", { name: "Cancel" }).press("Enter");
  await expect(portReview).not.toBeVisible();
  await expect(allowPort).toBeFocused();
});

// Both typefaces come from the Dashboard's own files (the CSP's default-src
// 'self' would refuse any other), and text shows in the fallback font while
// they load.
test("sets the Dashboard in its own fonts", async ({ page, baseURL }) => {
  const fontRequests: string[] = [];
  page.on("request", (request) => {
    if (request.resourceType() === "font") fontRequests.push(request.url());
  });
  await page.goto("/login");

  const faces = await page.evaluate(async () => {
    const loaded = [
      ...(await document.fonts.load('400 14px "Instrument Sans"')),
      ...(await document.fonts.load('400 14px "JetBrains Mono"')),
    ];
    return loaded.map((face) => ({
      family: face.family.replaceAll('"', ""),
      status: face.status,
      display: face.display,
    }));
  });

  expect(faces).toEqual([
    { family: "Instrument Sans", status: "loaded", display: "swap" },
    { family: "JetBrains Mono", status: "loaded", display: "swap" },
  ]);
  expect(fontRequests.length).toBeGreaterThan(0);
  for (const url of fontRequests) expect(url).toMatch(new RegExp(`^${baseURL}/assets/`));
});

// The guard every test relies on: the binary's CSP refuses an inline
// <style> and the refusal reaches cspViolations, which fails a test.
test("a CSP violation in the console is caught", async ({ page, cspViolations }) => {
  await page.goto("/login");
  await page.evaluate(() => {
    const style = document.createElement("style");
    style.textContent = "body { color: red }";
    document.head.append(style);
  });

  await expect.poll(() => cspViolations).toEqual([expect.stringMatching(/style-src 'self'/)]);
  // Caught: clear it so this test itself passes.
  cspViolations.length = 0;
});
