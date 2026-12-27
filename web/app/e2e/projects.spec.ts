// Projects in the browser: a Project is created and an App made in it,
// and an App is moved from its Project to another one on its Settings tab.
// Moving needs the target Project's network, so that test needs docker
// where the binary runs.
import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import { promisify } from "node:util";
import type { App, Project } from "../src/api/generated/domain";
import { expect, test } from "./fixtures";

const run = promisify(execFile);

test("creates a Project, then an App in it", async ({ page, admin, api }) => {
  const suffix = randomBytes(4).toString("hex");
  await page.goto("/projects");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();

  await page.getByRole("button", { name: "New Project" }).click();
  const dialog = page.getByRole("dialog", { name: "New Project" });
  await expect(dialog.getByLabel("App Node")).toHaveCount(0);
  await dialog.getByLabel("Name").fill(`shop-${suffix}`);
  await dialog.getByRole("button", { name: "Create Project" }).click();
  await expect(page.getByRole("heading", { level: 1, name: `shop-${suffix}` })).toBeVisible();
  const projectId = new URL(page.url()).pathname.split("/").pop()!;

  let appId = "";
  try {
    await page.getByRole("button", { name: "Add" }).click();
    await page.getByRole("button", { name: "Database", exact: true }).click();
    const newDatabase = page.getByRole("dialog", { name: "New Database" });
    await expect(newDatabase.getByLabel("App Node")).toHaveValue("node");
    await newDatabase.getByRole("button", { name: "Cancel" }).click();

    await page.getByRole("button", { name: "Add" }).click();
    await page.getByRole("button", { name: "GitHub repository" }).click();
    const newApp = page.getByRole("dialog", { name: "New App" });
    await expect(page).toHaveURL(`/projects/${projectId}`);
    await expect(newApp.getByLabel("App Node")).toHaveValue("node");
    await expect(
      newApp.getByRole("status").filter({ hasText: /CPU.*memory.*committed/ }),
    ).toBeVisible();
    await newApp.getByRole("tab", { name: "Git URL" }).click();
    await newApp.getByLabel("Name", { exact: true }).fill("web");
    await newApp.getByLabel("Repository").fill("https://example.test/acme/web.git");
    await newApp.getByRole("button", { name: "Create App" }).click();

    await expect(page.getByRole("heading", { level: 1, name: "web" })).toBeVisible();
    appId = new URL(page.url()).pathname.split("/").pop()!;
    // The smoke binary has one real Node. Supply a second read-only
    // capacity so this browser can exercise the destination picker.
    await page.route("**/api/v1/nodes", async (route) => {
      const response = await route.fetch();
      const nodes = await response.json();
      await route.fulfill({
        response,
        json: [...nodes, { ...nodes[0], id: "smoke-target", name: "Destination" }],
      });
    });
    await page.route("**/api/v1/nodes/smoke-target/capacity", (route) =>
      route.fulfill({ json: { cpus: 4, memory: 8 * 2 ** 30, committed_memory: 3 * 2 ** 30 } }),
    );
    await page
      .getByRole("navigation", { name: "App" })
      .getByRole("link", { name: "Settings" })
      .click();
    const placement = page.getByRole("region", { name: "App Node" });
    await placement.getByLabel("Destination App Node").press("Enter");
    await page.getByRole("option", { name: "Destination" }).click();
    await expect(placement.getByRole("status")).toHaveText(
      "4 CPU · 8.0 GiB of memory · 3.0 GiB committed",
    );
    // Its Domains tab adds a Domain.
    await page.getByRole("link", { name: /^Domains/ }).click();
    const domains = page.getByRole("region", { name: "Domains" });
    await domains.getByLabel("Hostname").fill(`web-${suffix}.test`);
    await domains.getByRole("button", { name: "Add Domain" }).click();
    await expect(domains.getByRole("link", { name: `web-${suffix}.test` })).toBeVisible();
    // Up to its Project, which lists it.
    await page.getByRole("link", { name: `shop-${suffix}` }).click();
    await expect(page).toHaveURL(`/projects/${projectId}`);
    await expect(page.getByRole("list", { name: "Apps" })).toContainText(`web-${suffix}.test`);
  } finally {
    if (appId) await api.delete(`/api/v1/apps/${appId}`);
    await api.delete(`/api/v1/projects/${projectId}`);
  }
});

test("configures and resets an App health check without deploying", async ({
  page,
  admin,
  api,
}) => {
  const name = `health-${randomBytes(4).toString("hex")}`;
  const project = await api.post("/api/v1/projects", { data: { name } });
  expect(project.status(), await project.text()).toBe(201);
  const { id: projectId } = (await project.json()) as Project;

  await page.goto(`/projects/${projectId}`);
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await page.getByRole("button", { name: "Add" }).click();
  await page.getByRole("button", { name: "GitHub repository" }).click();
  const dialog = page.getByRole("dialog", { name: "New App" });
  await dialog.getByRole("tab", { name: "Git URL" }).click();
  await dialog.getByLabel("Name", { exact: true }).fill("web");
  await dialog.getByLabel("Repository").fill("https://example.test/acme/web.git");
  await expect(dialog.getByLabel("Readiness path")).toBeHidden();
  await dialog.getByText("Health check", { exact: true }).click();
  await expect(dialog.getByText(/timing settings are saved but inactive/i)).toBeVisible();
  await expect(dialog.getByLabel("Timeout (seconds)")).toHaveAttribute("placeholder", "60");
  await dialog.getByLabel("Readiness path").fill("/ready");
  await dialog.getByLabel("Timeout (seconds)").fill("25");
  await dialog.getByLabel("Startup grace period (seconds)").fill("10");
  await dialog.getByRole("button", { name: "Create App" }).click();

  await expect(page.getByRole("heading", { level: 1, name: "web", exact: true })).toBeVisible();
  await expect(page).toHaveURL(/\/apps\/[^/]+$/);
  const appId = new URL(page.url()).pathname.split("/").pop()!;
  await page
    .getByRole("navigation", { name: "App" })
    .getByRole("link", { name: "Settings" })
    .click();
  const settings = page.getByRole("region", { name: "Health check" });
  await settings.getByText("Configure health check", { exact: true }).click();
  await expect(settings.getByLabel("Readiness path")).toHaveValue("/ready");
  await expect(settings.getByLabel("Timeout (seconds)")).toHaveValue("25");
  await expect(settings.getByLabel("Startup grace period (seconds)")).toHaveValue("10");
  await settings.getByLabel("Readiness path").clear();
  await settings.getByLabel("Timeout (seconds)").clear();
  await settings.getByLabel("Startup grace period (seconds)").clear();
  await settings.getByRole("button", { name: "Save Health check" }).click();
  await expect(settings.getByRole("status")).toContainText("Saved");

  const response = await api.get(`/api/v1/apps/${appId}`);
  expect(response.status(), await response.text()).toBe(200);
  const app = (await response.json()) as App;
  expect(app.http_health_path ?? "").toBe("");
  expect(app.http_health_timeout_seconds ?? 60).toBe(60);
  expect(app.http_health_grace_seconds ?? 0).toBe(0);
  expect(await (await api.get(`/api/v1/apps/${appId}/deployments`)).json()).toEqual([]);
});

test("saves and disables an App's public rate limit without deploying", async ({
  page,
  admin,
  api,
}) => {
  const name = `rate-limit-${randomBytes(4).toString("hex")}`;
  const project = await api.post("/api/v1/projects", { data: { name } });
  expect(project.status(), await project.text()).toBe(201);
  const { id: projectId } = (await project.json()) as Project;
  let appId = "";
  try {
    const created = await api.post("/api/v1/apps", {
      data: { project_id: projectId, name, repo_url: "https://example.test/acme/web.git" },
    });
    expect(created.status(), await created.text()).toBe(201);
    appId = ((await created.json()) as App).id;

    await page.goto(`/apps/${appId}/settings#rate-limit`);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();
    const settings = page.getByRole("region", { name: "Rate limit" });
    const enabled = settings.getByRole("checkbox", { name: "Enable rate limiting" });
    const rate = settings.getByLabel("Requests per second");
    const burst = settings.getByLabel("Burst");
    const save = settings.getByRole("button", { name: "Save Rate limit" });
    const saved = settings.getByRole("status");

    await expect(enabled).not.toBeChecked();
    await expect(rate).toBeHidden();
    await enabled.press("Space");
    await expect(rate).toHaveValue("20");
    await expect(burst).toHaveValue("60");
    await rate.fill("0");
    await save.click();
    await expect(rate).toBeFocused();
    await expect(rate).toHaveAccessibleDescription(/Enter a positive whole number/);
    await rate.fill("30");
    await burst.fill("90");
    await save.click();
    await expect(saved).toHaveText("Saved. No redeploy needed.");

    await page.reload();
    await expect(enabled).toBeChecked();
    await expect(rate).toHaveValue("30");
    await expect(burst).toHaveValue("90");
    await page.setViewportSize({ width: 390, height: 844 });
    await enabled.scrollIntoViewIfNeeded();
    await expect(burst).toBeVisible();

    await enabled.uncheck();
    await save.click();
    await expect(saved).toHaveText("Saved. No redeploy needed.");
    await page.reload();
    await expect(enabled).not.toBeChecked();
    await expect(burst).toBeHidden();
    const app = (await (await api.get(`/api/v1/apps/${appId}`)).json()) as App;
    expect(app.rate_limit).toBeUndefined();
    const deployments = await api.get(`/api/v1/apps/${appId}/deployments`);
    expect(await deployments.json()).toEqual([]);
  } finally {
    if (appId) await api.delete(`/api/v1/apps/${appId}`);
    await api.delete(`/api/v1/projects/${projectId}`);
  }
});

test("switches Apps from the breadcrumb row without bypassing Settings drafts", async ({
  page,
  admin,
  api,
}, testInfo) => {
  const name = `Sample-${randomBytes(4).toString("hex")}`;
  const project = await api.post("/api/v1/projects", { data: { name } });
  expect(project.status()).toBe(201);
  const { id } = (await project.json()) as Project;
  const apps: App[] = [];

  const createApp = async (appName: string) => {
    const result = await api.post("/api/v1/apps", {
      data: { project_id: id, name: appName, repo_url: "https://example.test/acme/web.git" },
    });
    expect(result.status()).toBe(201);
    const app = (await result.json()) as App;
    apps.push(app);
    return app;
  };

  try {
    const nginx = await createApp("sample-nginx");
    const worker = await createApp("sample-worker");
    await page.goto(`/apps/${nginx.id}/settings`);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();

    const breadcrumb = page.getByRole("navigation", { name: "Breadcrumb" });
    await expect(breadcrumb.getByRole("link", { name })).toHaveAttribute("href", `/projects/${id}`);

    const switcher = page.getByRole("button", { name: "Switch App" });
    const picker = page.getByRole("dialog", { name: "Apps in this Project" });
    const next = picker.getByRole("link", { name: worker.name });
    await switcher.press("Enter");
    await expect(next).toBeVisible();
    await page.screenshot({
      path: testInfo.outputPath("desktop-navigation.png"),
      animations: "disabled",
    });
    await page.keyboard.press("Escape");
    await expect(picker).toBeHidden();
    await expect(switcher).toBeFocused();

    await page.setViewportSize({ width: 360, height: 800 });
    await page.reload();
    await expect(breadcrumb.getByRole("link", { name })).toBeVisible();
    await expect(breadcrumb).toBeInViewport({ ratio: 1 });
    await switcher.click();
    await expect(next).toBeInViewport({ ratio: 1 });
    await page.screenshot({
      path: testInfo.outputPath("phone-navigation.png"),
      animations: "disabled",
    });
    await page.keyboard.press("Escape");
    const port = page.getByRole("textbox", { name: "Port", exact: true });
    await port.fill("4000");
    await switcher.click();
    await next.click();
    const guard = page.getByRole("dialog", { name: "Leave App Settings?" });
    await guard.getByRole("button", { name: "Keep editing" }).click();
    await expect(port).toHaveValue("4000");
    await switcher.click();
    await next.click();
    await guard.getByRole("button", { name: "Discard and leave" }).click();
    await expect(page).toHaveURL(`/apps/${worker.id}`);

    await breadcrumb.getByRole("link", { name }).click();
    await expect(page.getByRole("heading", { name, level: 1 })).toBeVisible();
  } finally {
    for (const app of apps) await api.delete(`/api/v1/apps/${app.id}`);
    await api.delete(`/api/v1/projects/${id}`);
  }
});

test("moves an App to another Project", async ({ page, admin, api }) => {
  const docker = await run("docker", ["version"]).then(
    () => true,
    () => false,
  );
  // CI's runner has Docker: there, a missing one is a failure.
  test.skip(!docker && !process.env.CI, "needs docker (try make smoke-docker)");

  const suffix = randomBytes(4).toString("hex");
  const project = async (name: string) => {
    const res = await api.post("/api/v1/projects", { data: { name: `${name}-${suffix}` } });
    expect(res.status(), await res.text()).toBe(201);
    return (await res.json()) as Project;
  };
  const from = await project("from");
  const to = await project("to");
  const created = await api.post("/api/v1/apps", {
    data: {
      project_id: from.id,
      name: "mover",
      repo_url: "https://example.test/acme/mover.git",
    },
  });
  expect(created.status(), await created.text()).toBe(201);
  const app = (await created.json()) as App;

  try {
    // The move would make to's network during the save, and a new bridge on
    // this host makes Chromium drop its in-flight requests
    // (ERR_NETWORK_CHANGED): make it before the page sends any.
    await run("docker", [
      "network",
      "create",
      "--label",
      `pantalan.project=${to.id}`,
      `pantalan-${to.id}`,
    ]);
    await page.goto(`/apps/${app.id}/settings`);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();

    const general = page.getByRole("region", { name: "General" });
    await general.getByLabel("Project").selectOption({ label: to.name });
    await general.getByRole("button", { name: "Save General" }).click();
    await expect(general.getByRole("status")).toHaveText("Saved.");

    const moved = await api.get(`/api/v1/apps/${app.id}`);
    expect(((await moved.json()) as App).project_id).toBe(to.id);
  } finally {
    // Deleting the Projects removes their networks too.
    await api.delete(`/api/v1/apps/${app.id}`);
    await api.delete(`/api/v1/projects/${from.id}`);
    await api.delete(`/api/v1/projects/${to.id}`);
  }
});
