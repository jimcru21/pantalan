import { randomBytes } from "node:crypto";
import type { Project, TemplateSetup } from "../src/api/generated/domain";
import type { AppListItem, NodeListItem } from "../src/api/generated/httpapi";
import { expect, test } from "./fixtures";

test("reviews both App placements and opens each ordinary first Deployment", async ({
  page,
  admin,
  api,
}, info) => {
  const created = await api.post("/api/v1/projects", {
    data: { name: `multi-setup-${randomBytes(4).toString("hex")}` },
  });
  expect(created.status()).toBe(201);
  const { id } = (await created.json()) as Project;
  const path = `/projects/${id}`;
  const appsPath = `/api/v1/apps?project_id=${id}`;
  const nodes = (await (await api.get("/api/v1/nodes")).json()) as NodeListItem[];
  const node = nodes.find((row) => row.can_place_app);
  if (!node) throw new Error("The smoke server's App Node is missing");
  try {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(path);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();
    await page.getByRole("button", { name: "Add" }).press("Enter");
    await page.getByRole("button", { name: "Templates", exact: true }).press("Enter");
    const dialog = page.getByRole("dialog", { name: "Templates" });
    await dialog.getByRole("button", { name: "Deploy Build Room" }).press("Enter");
    await expect(dialog.getByRole("heading", { name: "Review Build Room" })).toBeFocused();
    await expect(dialog.getByRole("combobox", { name: "Cache node" })).toHaveText(node.name);
    await expect(dialog.getByRole("combobox", { name: "Worker node" })).toHaveText(node.name);
    await dialog.getByRole("textbox", { name: "App name for worker" }).fill("Job Runner");
    await expect(dialog.getByText("Job Runner", { exact: true })).toBeVisible();
    await expect(dialog.getByText(`Worker node: ${node.name}`, { exact: true })).toBeVisible();
    await dialog.screenshot({ path: info.outputPath("multi-app-review.png") });
    await dialog.getByRole("button", { name: "Confirm Setup" }).press("Enter");
    await expect(page.getByRole("heading", { name: "Set up Build Room" })).toBeVisible();
    await expect(page.getByRole("status", { name: "Template Setup status" })).toHaveText(
      "Deployments queued",
    );
    const [setup] = (await (
      await api.get(`/api/v1${path}/template-setups`)
    ).json()) as TemplateSetup[];
    expect(setup?.apps.map((app) => app.name)).toEqual(["cache", "Job Runner"]);
    for (const app of setup!.apps) {
      const appPath = `/apps/${app.id}`;
      const deployment = `${appPath}/deployments/${app.deployment_id}`;
      await expect(page.getByRole("link", { name: app.name, exact: true })).toHaveAttribute(
        "href",
        appPath,
      );
      await expect(
        page.getByRole("link", { name: `View first Deployment for ${app.name}` }),
      ).toHaveAttribute("href", deployment);
      expect((await api.get(`/api/v1${deployment}`)).ok()).toBe(true);
    }
    await page.screenshot({ path: info.outputPath("multi-app-progress.png") });
  } finally {
    const apps = (await (await api.get(appsPath)).json()) as AppListItem[];
    for (const app of apps) await api.delete(`/api/v1/apps/${app.id}`);
    await api.delete(`/api/v1/projects/${id}`);
  }
});
