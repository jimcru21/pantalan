import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import { promisify } from "node:util";
import type { Project, TemplateSetup } from "../src/api/generated/domain";
import type { AppListItem, Database, NodeListItem } from "../src/api/generated/httpapi";
import { expect, test } from "./fixtures";

test("corrects a Database name in review and opens the ordinary running Database", async ({
  page,
  admin,
  api,
}, info) => {
  const docker = await promisify(execFile)("docker", ["version"]).then(
    () => true,
    () => false,
  );
  test.skip(!docker && !process.env.CI, "needs Docker to start the Database");
  test.setTimeout(150_000);
  const suffix = randomBytes(4).toString("hex");
  const created = await api.post("/api/v1/projects", { data: { name: `db-setup-${suffix}` } });
  expect(created.status()).toBe(201);
  const { id } = (await created.json()) as Project;
  const projectPath = `/projects/${id}`;
  const appsPath = `/api/v1/apps?project_id=${id}`;
  const databasesPath = `/api/v1/databases?project_id=${id}`;
  const nodes = (await (await api.get("/api/v1/nodes")).json()) as NodeListItem[];
  const node = nodes.find((row) => row.can_place_app);
  if (!node) throw new Error("The smoke server's App Node is missing");
  const password = randomBytes(12).toString("hex");
  const url = `postgresql://worker:${password}@jobs-store:5432/jobs`;
  try {
    const rival = await api.post("/api/v1/apps", {
      data: {
        project_id: id,
        node_id: node.id,
        name: "queue",
        build_type: "image",
        image: "localhost:1/pantalan/rival:1.0.0",
      },
    });
    expect(rival.status(), await rival.text()).toBe(201);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(projectPath);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();
    await page.getByRole("button", { name: "Add" }).press("Enter");
    await page.getByRole("button", { name: "Templates", exact: true }).press("Enter");
    const dialog = page.getByRole("dialog", { name: "Templates" });
    await dialog.getByRole("button", { name: "Deploy Database Room" }).press("Enter");
    await expect(dialog.getByRole("heading", { name: "Review Database Room" })).toBeFocused();
    await expect(dialog.getByRole("combobox", { name: "Database node" })).toHaveText(node.name);
    const name = dialog.getByRole("textbox", { name: "Database name for queue" });
    const secret = dialog.getByLabel("Database URL");
    await expect(secret).toHaveAttribute("type", "password");
    await dialog.getByLabel("Database password").fill(password);
    await secret.fill(`postgresql://worker:${password}@queue:5432/jobs`);
    const confirm = dialog.getByRole("button", { name: "Confirm Setup" });
    await confirm.press("Enter");
    await expect(name).toHaveAccessibleDescription(/Internal name queue/);
    const older = Promise.withResolvers<void>();
    const release = Promise.withResolvers<void>();
    const finished = Promise.withResolvers<void>();
    await page.route("**/api/v1/internal-name-preview", async (route) => {
      if (route.request().postDataJSON().name !== "Obsolete name") return route.continue();
      const response = await route.fetch();
      older.resolve();
      await release.promise;
      await route.fulfill({ response }).catch(() => undefined); // Superseded request may be aborted.
      finished.resolve();
    });
    try {
      await name.fill("Obsolete name");
      await older.promise;
      await name.fill("Jobs Store K");
      await expect(dialog.getByText("jobs-store-k", { exact: true })).toBeVisible();
    } finally {
      release.resolve();
    }
    await finished.promise;
    await expect(dialog.getByText("jobs-store-k", { exact: true })).toBeVisible();
    await expect(dialog.getByText("obsolete-name", { exact: true })).toHaveCount(0);
    await name.fill("Jobs Store");
    await expect(dialog.getByText("jobs-store", { exact: true })).toBeVisible();
    await secret.fill(url);
    await dialog.screenshot({ path: info.outputPath("database-review.png") });
    await confirm.press("Enter");
    await expect(page.getByRole("heading", { name: "Set up db-worker" })).toBeVisible();
    const link = page.getByRole("link", { name: "Jobs Store", exact: true });
    await expect(link).toBeVisible();
    const status = page.getByRole("status", { name: "Template Setup status" });
    await expect(status).toHaveText(/Deployment queued|Blocked/, { timeout: 125_000 });
    const [setup] = (await (
      await api.get(`/api/v1${projectPath}/template-setups`)
    ).json()) as TemplateSetup[];
    const [db] = (await (await api.get(databasesPath)).json()) as Database[];
    expect(db?.state, db?.error ?? setup?.blocker).toBe("running");
    await expect(status).toHaveText("Deployment queued");
    expect(db).toMatchObject({
      id: setup?.databases?.[0]?.id,
      name: "Jobs Store",
      internal_name: "jobs-store",
      node_id: node.id,
      engine: "postgresql",
      username: "worker",
      database_name: "jobs",
    });
    await expect(link).toHaveAttribute("href", `/databases/${db!.id}`);
    await expect(page.getByRole("link", { name: "View first Deployment" })).toBeVisible();
    await page.screenshot({ path: info.outputPath("database-setup.png") });
    await link.click();
    await expect(page.getByRole("heading", { name: "Jobs Store" })).toBeVisible();
  } finally {
    const apps = (await (await api.get(appsPath)).json()) as AppListItem[];
    for (const app of apps) await api.delete(`/api/v1/apps/${app.id}`);
    const databases = (await (await api.get(databasesPath)).json()) as Database[];
    for (const db of databases) await api.delete(`/api/v1/databases/${db.id}`);
    await api.delete(`/api/v1/projects/${id}`);
  }
});
