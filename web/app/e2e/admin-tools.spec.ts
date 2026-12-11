// Open pgAdmin, with real Docker: a PostgreSQL Database is created and
// runs, and "Open pgAdmin" opens a new tab on the Starting page, which
// switches to pgAdmin, already logged in, through the Dashboard's second
// port. Auto login is the one thing no lower test can prove. Needs
// `docker` (with its socket) where the binary runs, and pulls pgAdmin
// (about 630 MB) on its first run.
import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import { promisify } from "node:util";
import type { Project } from "../src/api/generated/domain";
import type { Database } from "../src/api/generated/httpapi";
import { expect, test } from "./fixtures";

const run = promisify(execFile);

test("Open pgAdmin lands in pgAdmin, logged in to the Database", async ({
  page,
  context,
  admin,
  api,
}) => {
  const docker = await run("docker", ["version"]).then(
    () => true,
    () => false,
  );
  // CI's runner has Docker: there, a missing one is a failure.
  test.skip(!docker && !process.env.CI, "needs docker (try make smoke-docker)");
  // A first pull of PostgreSQL and pgAdmin, then pgAdmin's first start.
  test.setTimeout(10 * 60_000);

  const suffix = randomBytes(4).toString("hex");
  const project = (await (
    await api.post("/api/v1/projects", { data: { name: `pg-${suffix}` } })
  ).json()) as Project;
  let db: Database | undefined;
  try {
    const created = await api.post("/api/v1/databases", {
      data: {
        project_id: project.id,
        name: "smoke-db",
        engine: "postgresql",
        version: "17",
        username: "smoke",
        database_name: "smoke",
        password: randomBytes(12).toString("hex"),
      },
    });
    expect(created.status()).toBe(201);
    db = (await created.json()) as Database;
    // Running before the browser starts: Docker making the Database's
    // networks changes this host's, and Chromium drops what's in flight.
    await expect
      .poll(
        async () =>
          ((await (await api.get(`/api/v1/databases/${db!.id}`)).json()) as Database).state,
        {
          timeout: 5 * 60_000,
        },
      )
      .toBe("running");

    // Docker's network changes can still drop the first load, the
    // Dashboard's first API call or the sign-in itself: load it again, and
    // sign in if it asks, until the Database's page shows.
    const username = page.getByLabel("Username");
    const heading = page.getByRole("heading", { level: 1, name: "smoke-db" });
    await expect(async () => {
      await page.goto(`/databases/${db!.id}`);
      await expect(username.or(heading)).toBeVisible({ timeout: 5_000 });
      if (await username.isVisible()) {
        await username.fill(admin.username);
        await page.getByLabel("Password").fill(admin.password);
        await page.getByRole("button", { name: "Sign in" }).click();
      }
      await expect(heading).toBeVisible({ timeout: 5_000 });
    }).toPass({ timeout: 60_000 });
    await expect(page.getByText("Running", { exact: true })).toBeVisible();

    const opened = context.waitForEvent("page");
    await page.getByRole("link", { name: "Open pgAdmin" }).click();
    const tool = await opened;
    // The Starting page, on the second port, until pgAdmin answers.
    await expect(tool).toHaveTitle(/Starting pgAdmin/);
    expect(new URL(tool.url()).port).not.toBe(new URL(page.url()).port);
    // Starting pgAdmin's container changes this host's network too, and
    // Chromium shows an error page (no title) for the reload it dropped,
    // which an Admin's browser elsewhere never sees: load it again.
    await expect
      .poll(
        async () => {
          const title = await tool.title();
          if (title === "") await tool.reload().catch(() => {});
          return title;
        },
        { timeout: 5 * 60_000, intervals: [2_000] },
      )
      .toMatch(/pgAdmin 4/);

    // No login screen, and the Database connects with no password asked.
    const explorer = tool.getByRole("tabpanel", { name: "Object Explorer" });
    const server = explorer.getByText("smoke-db", { exact: true });
    const databases = explorer.getByText(/^Databases/);
    // pgAdmin's tree sometimes shows a node open with none of its children:
    // toggle it again until they show.
    await expect(async () => {
      if (!(await server.isVisible()))
        await explorer.getByText("Servers", { exact: true }).dblclick();
      if (!(await databases.isVisible())) await server.dblclick();
      await expect(databases).toBeVisible({ timeout: 10_000 });
    }).toPass({ timeout: 90_000 });
    await expect(tool.getByRole("dialog")).toHaveCount(0);

    // The Query Tool runs a query through the proxy.
    await explorer.getByText(/^Databases/).dblclick();
    await explorer.getByText("smoke", { exact: true }).click();
    await tool.getByRole("button", { name: "Query Tool", exact: true }).click();
    const query = tool.frameLocator("iframe:visible").last();
    await query.locator(".cm-content").click();
    await tool.keyboard.type("SELECT 6 * 7 AS answer");
    await tool.keyboard.press("F5");
    await expect(query.getByRole("gridcell", { name: "42" })).toBeVisible({ timeout: 30_000 });

    // The PSQL Tool talks to pgAdmin over a WebSocket, through the proxy too.
    const socket = tool.waitForEvent("websocket", (ws) => ws.url().includes("/socket.io/"));
    await explorer.getByText("smoke", { exact: true }).click();
    await tool.getByRole("button", { name: "PSQL Tool", exact: true }).click();
    expect(new URL((await socket).url()).port).toBe(new URL(tool.url()).port);
    await expect(tool.frameLocator("iframe:visible").last().locator(".xterm-rows")).toContainText(
      "smoke=#",
      { timeout: 30_000 },
    );
  } finally {
    if (db) await api.delete(`/api/v1/databases/${db.id}`);
    await api.delete(`/api/v1/projects/${project.id}`);
  }
});
