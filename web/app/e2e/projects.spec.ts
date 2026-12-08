// Projects in the browser: an App is moved from its Project to another
// one from its edit form. Moving needs the target Project's network, so
// this needs docker where the binary runs.
import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import { promisify } from "node:util";
import type { App, Project } from "../src/api/generated/domain";
import { expect, test } from "./fixtures";

const run = promisify(execFile);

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
      domain: `mover-${suffix}.test`,
    },
  });
  expect(created.status(), await created.text()).toBe(201);
  const app = (await created.json()) as App;

  try {
    await page.goto(`/apps/${app.id}/edit`);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();

    await page.getByLabel("Project").selectOption({ label: to.name });
    await page.getByRole("button", { name: "Save" }).click();
    await expect(page).toHaveURL(`/apps/${app.id}`);

    const moved = await api.get(`/api/v1/apps/${app.id}`);
    expect(((await moved.json()) as App).project_id).toBe(to.id);
  } finally {
    // Deleting the Projects removes their networks too.
    await api.delete(`/api/v1/apps/${app.id}`);
    await api.delete(`/api/v1/projects/${from.id}`);
    await api.delete(`/api/v1/projects/${to.id}`);
  }
});
