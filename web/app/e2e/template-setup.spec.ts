import { randomBytes } from "node:crypto";
import type { Project, TemplateSetup } from "../src/api/generated/domain";
import type { App, AppListItem } from "../src/api/generated/httpapi";
import { expect, test } from "./fixtures";

test("corrects conflicting names, reopens a lost confirmation and shows public Domain status separately", async ({
  page,
  admin,
  api,
}, info) => {
  const created = await api.post("/api/v1/projects", {
    data: { name: `setup-${randomBytes(4).toString("hex")}` },
  });
  expect(created.status()).toBe(201);
  const { id } = (await created.json()) as Project;
  const path = `/projects/${id}`;
  const appsPath = `/api/v1/apps?project_id=${id}`;
  try {
    const neighbor = await api.post("/api/v1/apps", {
      data: {
        name: "Workbench",
        project_id: id,
        build_type: "image",
        image: "localhost:1/pantalan/neighbor:1.0.0",
      },
    });
    expect(neighbor.status(), await neighbor.text()).toBe(201);
    const { id: neighborId } = (await neighbor.json()) as App;
    const hostnameTaken = `taken-${randomBytes(4).toString("hex")}.invalid`;
    const hostnameFree = `workbench-${randomBytes(4).toString("hex")}.invalid`;
    const existing = await api.post(`/api/v1/apps/${neighborId}/domains`, {
      data: { hostname: hostnameTaken, certificate_authority: "none" },
    });
    expect(existing.status(), await existing.text()).toBe(201);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(path);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();
    await page.getByRole("button", { name: "Add" }).press("Enter");
    await page.getByRole("button", { name: "Templates", exact: true }).press("Enter");
    const dialog = page.getByRole("dialog", { name: "Templates" });
    await dialog.getByRole("button", { name: "Deploy Workbench" }).press("Enter");
    await expect(dialog.getByRole("heading", { name: "Review Workbench" })).toBeFocused();
    const name = dialog.getByRole("textbox", { name: "App name" });
    const hostname = dialog.getByRole("textbox", { name: "Public hostname" });
    await hostname.fill(hostnameTaken);
    const confirm = dialog.getByRole("button", { name: "Confirm Setup" });
    await expect(name).toHaveValue("workbench");
    await expect(dialog.getByRole("combobox", { name: "App Node" })).toBeVisible();
    await confirm.press("Enter");
    await expect(name).toHaveAccessibleDescription(/Internal name workbench/);
    await name.fill("My Workbench");
    await expect(name).not.toHaveAttribute("aria-invalid", "true");
    await confirm.press("Enter");
    await expect(hostname).toHaveAccessibleDescription(/used by app Workbench/i);
    await expect(hostname).toBeFocused();
    await hostname.fill(hostnameFree);
    await expect(dialog.getByText(`https://${hostnameFree}`)).toBeVisible();
    await confirm.scrollIntoViewIfNeeded();
    await dialog.screenshot({ path: info.outputPath("template-setup-review-phone.png") });

    const attempts: string[] = [];
    await page.route(`**/api/v1${path}/template-setups/*`, async (route) => {
      if (route.request().method() !== "PUT") return route.continue();
      attempts.push(new URL(route.request().url()).pathname);
      if (attempts.length !== 1) return route.continue();
      const accepted = await route.fetch();
      expect(accepted.status(), await accepted.text()).toBe(202);
      await route.abort();
    });
    await confirm.press("Enter");
    await expect(dialog.getByText(/result may be unknown/)).toBeVisible();
    const stored = JSON.stringify(await page.evaluate(() => Object.entries(sessionStorage)));
    expect(stored).toContain(attempts[0]!.split("/").at(-1));
    expect(stored).not.toContain("My Workbench");
    expect(stored).not.toContain(hostnameFree);
    await page.reload();
    await expect(page.getByRole("heading", { name: "Set up My Workbench" })).toBeVisible();
    expect(new URL(page.url()).pathname).toBe(attempts[0]!.slice("/api/v1".length));
    await expect(page.getByRole("status", { name: "Template Setup status" })).toHaveText(
      "Deployment queued",
    );
    expect(attempts).toHaveLength(1);
    expect(JSON.stringify(await page.evaluate(() => Object.entries(sessionStorage)))).not.toContain(
      attempts[0]!.split("/").at(-1),
    );
    const setups = (await (
      await api.get(`/api/v1${path}/template-setups`)
    ).json()) as TemplateSetup[];
    expect(setups).toHaveLength(1);
    const resource = setups[0]!.apps[0]!;
    const app = `/apps/${resource.id}`;
    const deployment = `${app}/deployments/${resource.deployment_id}`;
    await expect(page.getByRole("link", { name: "View first Deployment" })).toHaveAttribute(
      "href",
      deployment,
    );
    await expect(page.getByRole("link", { name: "/data" })).toHaveAttribute(
      "href",
      `${app}/volumes`,
    );
    expect((await api.get(`/api/v1${deployment}`)).ok()).toBe(true);
    await expect(page.getByText(hostnameFree, { exact: true })).toBeVisible();
    await expect(page.getByText("DNS set by hand")).toBeVisible();
    await expect(page.getByRole("link", { name: `Open ${hostnameFree}` })).toHaveCount(0);
    await expect(page.getByRole("link", { name: "Manage Domain" })).toHaveAttribute(
      "href",
      `${app}/domains#dns-target`,
    );
    await page.screenshot({ path: info.outputPath("template-setup-progress-phone.png") });

    await page.goto(path);
    await page
      .getByRole("region", { name: "Template Setups" })
      .getByRole("link", { name: "My Workbench" })
      .click();
    await expect(page.getByRole("status", { name: "Template Setup status" })).toHaveText(
      "Deployment queued",
    );
    await expect(page.getByRole("link", { name: "View first Deployment" })).toHaveAttribute(
      "href",
      deployment,
    );
  } finally {
    const apps = (await (await api.get(appsPath)).json()) as AppListItem[];
    for (const app of apps) await api.delete(`/api/v1/apps/${app.id}`);
    await api.delete(`/api/v1/projects/${id}`);
  }
});
