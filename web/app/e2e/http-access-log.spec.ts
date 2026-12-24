import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import { request } from "@playwright/test";
import type { Deployment, Node, Project } from "../src/api/generated/domain";
import type { App } from "../src/api/generated/httpapi";
import { expect, test } from "./fixtures";

const run = promisify(execFile);

test("the Admin follows, pauses and clears a local HTTP Access Log", async ({
  page,
  admin,
  api,
}) => {
  test.setTimeout(60_000);
  if (!process.env.CI) {
    const docker = await run("docker", ["version"]).then(
      () => true,
      () => false,
    );
    test.skip(!docker, "needs Docker for the fixture App");
  }
  const name = `http-log-${randomBytes(4).toString("hex")}`;
  const host = `${name}.test`;
  const repo = await mkdtemp(join(tmpdir(), "pantalan-http-log-"));
  const proxy = await request.newContext({ baseURL: process.env.PANTALAN_SMOKE_PROXY_URL });
  let projectID = "";
  let appID = "";
  try {
    await writeFile(
      join(repo, "Dockerfile"),
      `FROM busybox:latest
RUN echo fixture > /tmp/index.html
CMD ["httpd", "-f", "-p", "8080", "-h", "/tmp"]
`,
    );
    await run("git", ["init", "-q", "-b", "main", repo]);
    const git = (...args: string[]) => run("git", ["-C", repo, ...args]);
    await git("add", "Dockerfile");
    await git(
      "-c",
      "user.name=Pantalan smoke",
      "-c",
      "user.email=smoke@pantalan.invalid",
      "commit",
      "-qm",
      "HTTP fixture",
    );
    const project = await api.post("/api/v1/projects", { data: { name } });
    expect(project.status(), await project.text()).toBe(201);
    projectID = ((await project.json()) as Project).id;
    const app = await api.post("/api/v1/apps", {
      data: { project_id: projectID, name, repo_url: repo, branch: "main", port: 8080 },
    });
    expect(app.status(), await app.text()).toBe(201);
    appID = ((await app.json()) as App).id;
    const appPath = `/api/v1/apps/${appID}`;
    const domain = await api.post(`${appPath}/domains`, {
      data: { hostname: host, certificate_authority: "none" },
    });
    expect(domain.status(), await domain.text()).toBe(201);
    const { name: nodeName } = (await (await api.get("/api/v1/nodes/node")).json()) as Node;
    const logsURL = `/apps/${appID}/logs`;
    const httpURL = `${logsURL}/http`;
    const requests: string[] = [];
    page.on("request", (r) => {
      if (new URL(r.url()).pathname === `${appPath}/http-access-log`) requests.push(r.method());
    });
    await page.goto(logsURL);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).press("Enter");
    const tabs = page.getByRole("navigation", { name: "Logs" });
    const appLog = tabs.getByRole("link", { name: "App Log", exact: true });
    const httpLog = tabs.getByRole("link", { name: "HTTP Access Log", exact: true });
    await expect(appLog).toHaveAttribute("aria-current", "page");
    await expect(page.getByRole("region", { name: "App Log", exact: true })).toBeVisible();
    expect(requests).toEqual([]);
    await appLog.focus();
    await page.keyboard.press("Tab");
    await expect(httpLog).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(httpURL);
    await page.reload();
    await expect(httpLog).toHaveAttribute("aria-current", "page");
    await expect(
      page
        .getByRole("navigation", { name: "App", exact: true })
        .getByRole("link", { name: "Logs" }),
    ).toHaveAttribute("aria-current", "page");

    const recent = page.getByRole("region", { name: "Recent HTTP Access Log" });
    await expect(recent.getByText(nodeName, { exact: true })).toBeVisible();
    await expect(recent.getByText("Capture is disabled.")).toBeVisible();
    await expect(
      recent.getByText(/paths can contain secrets even without query strings/i),
    ).toBeVisible();
    await recent.getByRole("button", { name: "Enable capture" }).press("Enter");
    await expect(recent.getByText("No HTTP responses captured yet.")).toBeVisible();
    const queued = await api.post(`${appPath}/deployments`);
    expect(queued.status(), await queued.text()).toBe(202);
    const { id } = (await queued.json()) as Deployment;
    await expect
      .poll(
        async () => {
          const dep = (await (await api.get(`${appPath}/deployments/${id}`)).json()) as Deployment;
          if (dep.status === "failed") throw new Error(JSON.stringify(dep));
          return dep.status;
        },
        { timeout: 30_000 },
      )
      .toBe("live");

    const send = (path: string) => proxy.get(path, { headers: { Host: host } });
    expect((await send("/?name=excluded-query")).status()).toBe(200);
    const log = recent.getByRole("log", { name: "Captured HTTP responses" });
    const first = log
      .getByRole("row")
      .filter({ has: page.getByRole("cell", { name: "/", exact: true }) });
    await expect(first.getByRole("cell", { name: "GET", exact: true })).toBeVisible();
    await expect(first.getByRole("cell", { name: host, exact: true })).toBeVisible();
    await expect(first.getByRole("cell", { name: "200", exact: true })).toBeVisible();
    await expect(first.getByRole("cell", { name: /ms$/ })).toBeVisible();
    await expect(log.getByText("excluded-query", { exact: false })).toHaveCount(0);
    for (let i = 0; i < 40; i++) await send(`/fixture-${i}`);
    await expect(log.getByText("/fixture-39", { exact: true })).toBeVisible();
    await expect
      .poll(() => log.evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop))
      .toBeLessThan(2);
    await log.press("Home");
    const jump = recent.getByRole("button", { name: "Jump to latest" });
    await expect(jump).toBeVisible();
    await send("/literal%3Cb%3E?secret=hidden");
    await expect(log.getByText("/literal<b>", { exact: true })).toHaveCount(0);
    await jump.press("Enter");
    await expect(log.getByText("/literal<b>", { exact: true })).toBeVisible();
    await expect(log).toBeFocused();
    await expect(jump).toHaveCount(0);
    await test.info().attach("Local HTTP Access Log", {
      body: await recent.screenshot(),
      contentType: "image/png",
    });

    await page.setViewportSize({ width: 390, height: 844 });
    await expect
      .poll(() =>
        log.evaluate(
          (el) =>
            el.scrollWidth <= el.clientWidth &&
            el.scrollHeight - el.clientHeight - el.scrollTop < 2,
        ),
      )
      .toBe(true);
    await expect(jump).toHaveCount(0);
    await test.info().attach("HTTP Access Log at phone width", {
      body: await recent.screenshot(),
      contentType: "image/png",
    });
    await log.press("Home");
    await expect(jump).toBeVisible();
    const update = page.waitForResponse(
      async (res) =>
        new URL(res.url()).pathname === `${appPath}/http-access-log` &&
        res.ok() &&
        (await res.text()).includes("/while-paused"),
    );
    await send("/while-paused");
    await update;
    await expect(log.getByText("/while-paused", { exact: true })).toHaveCount(0);
    await recent.getByRole("button", { name: "Disable capture" }).press("Enter");
    await expect(recent.getByText("Capture is disabled.")).toBeVisible();
    await expect(jump).toHaveCount(0);
    await send("/while-disabled");
    await recent.getByRole("button", { name: "Enable capture" }).press("Enter");
    await expect(recent.getByText("No HTTP responses captured yet.")).toBeVisible();
    await expect(log.getByText("/fixture-39", { exact: true })).toHaveCount(0);

    await send("/before-unconfirmed-disable");
    await expect(log.getByText("/before-unconfirmed-disable", { exact: true })).toBeVisible();
    const logURL = `**${appPath}/http-access-log`;
    let enabled = true;
    await page.route(logURL, async (route) => {
      if (route.request().method() === "PUT") {
        expect(route.request().postDataJSON()).toEqual({ enabled: false });
        enabled = false;
        await route.fulfill({ status: 202, json: { confirmed: false } });
      } else {
        await route.fulfill({
          json: { available: false, enabled, node_name: "Added Node", entries: [] },
        });
      }
    });
    const pending = recent.getByText(
      "Not all relevant Nodes have confirmed the capture state or purge.",
    );
    await expect(pending).toBeVisible();
    await expect(log).toHaveCount(0);
    const disable = recent.getByRole("button", { name: "Disable capture" });
    await disable.press("Enter");
    await expect(disable).toHaveCount(0);
    await expect(pending).toBeVisible();
    await expect(recent.getByRole("button", { name: "Enable capture" })).toHaveCount(0);
    await expect(recent.getByText("Added Node", { exact: true })).toBeVisible();
    await expect(recent.getByText("Capture is disabled.")).toHaveCount(0);
    await expect(log).toHaveCount(0);
    expect(
      (await api.put(`${appPath}/http-access-log`, { data: { enabled: false } })).status(),
    ).toBe(204);
    await page.unroute(logURL);
    await expect(recent.getByText("Capture is disabled.")).toBeVisible();

    await page.route(logURL, (route) => route.abort());
    await expect(recent.getByText("HTTP Access Log is unavailable.")).toBeVisible();
    await expect(recent.getByRole("button", { name: /capture/i })).toHaveCount(0);
    await appLog.press("Enter");
    await expect(page).toHaveURL(logsURL);
    await expect(recent).toHaveCount(0);
    await expect(
      page.waitForRequest(`**${appPath}/http-access-log`, { timeout: 1_500 }),
    ).rejects.toThrow(/Timeout/);
  } finally {
    await proxy.dispose();
    if (appID) {
      await api.delete(`/api/v1/apps/${appID}`);
      const { stdout } = await run("docker", [
        "image",
        "ls",
        "--format",
        "{{.Repository}}:{{.Tag}}",
        "--filter",
        `reference=pantalan/${appID}:*`,
      ]);
      const images = stdout.trim().split("\n").filter(Boolean);
      if (images.length) await run("docker", ["image", "rm", ...images]);
    }
    if (projectID) await api.delete(`/api/v1/projects/${projectID}`);
    await rm(repo, { recursive: true, force: true });
  }
});
