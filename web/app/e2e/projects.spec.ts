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
    await newApp.getByRole("tab", { name: "Git URL" }).click();
    await newApp.getByLabel("Name", { exact: true }).fill("web");
    await newApp.getByLabel("Repository").fill("https://example.test/acme/web.git");
    await newApp.getByRole("button", { name: "Create App" }).click();

    await expect(page.getByRole("heading", { level: 1, name: "web" })).toBeVisible();
    appId = new URL(page.url()).pathname.split("/").pop()!;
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
