// A real Deployment through the binary: git, docker build, the container's
// health check and go-live on this machine's Docker, watched in the
// browser as its Deployment Log streams to done; then the live container's
// App Log, read through the Engine API. Needs `git` and `docker`
// (with its socket) where the binary runs; make smoke-docker hands the
// container both.
import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import type { APIRequestContext, Locator, Page } from "@playwright/test";
import type { Deployment, Node, Project } from "../src/api/generated/domain";
import type { App } from "../src/api/generated/httpapi";
import { expect, test } from "./fixtures";

const run = promisify(execFile);

// The smoke App: a web server that answers on its port, so it goes live,
// after a line on stdout and one on stderr for its App Log.
const dockerfile = (scope: string) => `FROM busybox:latest
RUN echo "building the smoke App ${scope}" && echo smoke > /tmp/index.html && od -An -tx1 -N16 /dev/urandom | tr -cd '0-9a-f' > /tmp/build-marker
RUN for i in $(seq 80); do echo "smoke build line $i"; done
CMD ["sh", "-c", "if [ \\"$SMOKE_HOLD_START\\" = 1 ]; then until [ -f /tmp/release-smoke ]; do sleep 0.1; done; fi; echo 'the smoke App on stdout'; echo 'the smoke App on stderr' >&2; exec httpd -f -p 8080 -h /tmp"]
`;

/** A git repository with the smoke App's Dockerfile committed on main. */
async function smokeRepo(): Promise<string> {
  const dir = await mkdtemp(join(tmpdir(), "pantalan-smoke-repo-"));
  // Isolate this run's layer from older smoke runs without invalidating the repeat.
  await writeFile(join(dir, "Dockerfile"), dockerfile(randomBytes(8).toString("hex")));
  const git = (...args: string[]) => run("git", ["-C", dir, ...args]);
  await git("init", "--quiet", "--initial-branch=main");
  await git("add", "Dockerfile");
  await git(
    "-c",
    "user.name=Pantalan smoke",
    "-c",
    "user.email=smoke@pantalan.invalid",
    "commit",
    "--quiet",
    "--message",
    "the smoke App",
  );
  return dir;
}

async function openDeploymentPage(page: Page, path: string) {
  try {
    await page.goto(path);
  } catch (error) {
    // Docker can change the host's network while Chromium is navigating.
    if (!(error instanceof Error) || !error.message.includes("net::ERR_NETWORK_CHANGED")) {
      throw error;
    }
    await page.goto(path);
  }
}

/**
 * Signs in on the sign-in page. A Deployment changes this host's network
 * (a bridge, a container's link), and Chromium drops a request in flight
 * when it does (ERR_NETWORK_CHANGED): a sign-in dropped that way never
 * reached the server, so it is sent once more.
 */
async function signIn(page: Page, admin: { username: string; password: string }) {
  const sessions = (url: string) => new URL(url).pathname === "/api/v1/sessions";
  for (let attempt = 1; ; attempt++) {
    const dropped = Promise.race([
      page.waitForEvent("requestfailed", (r) => sessions(r.url())).then(() => true),
      page.waitForResponse((r) => sessions(r.url())).then(() => false),
    ]);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();
    if (!(await dropped) || attempt === 2) return;
  }
}

async function buildMarker(api: APIRequestContext, hostname: string) {
  const marker = await api.get(`${process.env.PANTALAN_SMOKE_PROXY_URL}/build-marker`, {
    headers: { Host: hostname },
  });
  const value = await marker.text();
  expect(marker.status(), value).toBe(200);
  expect(value).toMatch(/^[a-f0-9]{32}$/);
  return value;
}

async function deployFromDashboard(page: Page, app: string, name: string) {
  const queued = page.waitForResponse(
    (r) =>
      new URL(r.url()).pathname === `/api/v1/apps/${app}/deployments` &&
      r.request().method() === "POST",
  );
  await page.getByRole("button", { name, exact: true }).click();
  const response = await queued;
  expect(response.status(), await response.text()).toBe(202);
  return (await response.json()) as Deployment;
}

test("rolls a Git App back to its exact image with the Source gone", async ({
  page,
  admin,
  api,
}) => {
  test.setTimeout(90_000);
  if (!process.env.CI) {
    const docker = await run("docker", ["version"]).then(
      () => true,
      () => false,
    );
    test.skip(!docker, "needs docker (try make smoke-docker)");
  }
  const name = `rollback-${randomBytes(4).toString("hex")}`;
  const hostname = `${name}.test`;
  const repo = await smokeRepo();
  let projectId = "";
  let appId = "";
  try {
    const project = await api.post("/api/v1/projects", { data: { name } });
    expect(project.status(), await project.text()).toBe(201);
    projectId = ((await project.json()) as Project).id;
    const created = await api.post("/api/v1/apps", {
      data: { project_id: projectId, name, repo_url: repo, port: 8080 },
    });
    expect(created.status(), await created.text()).toBe(201);
    appId = ((await created.json()) as App).id;
    const history = `/apps/${appId}/deployments`;
    const path = `/api/v1${history}`;
    const domain = await api.post(`/api/v1/apps/${appId}/domains`, {
      data: { hostname, certificate_authority: "none" },
    });
    expect(domain.status(), await domain.text()).toBe(201);

    async function waitForLive(id: string) {
      let deployment: Deployment | undefined;
      await expect
        .poll(
          async () => {
            deployment = (await (await api.get(`${path}/${id}`)).json()) as Deployment;
            if (deployment.status === "failed") throw new Error(deployment.error);
            return deployment.status;
          },
          { timeout: 25_000 },
        )
        .toBe("live");
      return deployment!;
    }
    const original = await api.post(path);
    expect(original.status(), await original.text()).toBe(202);
    const target = await waitForLive(((await original.json()) as Deployment).id);
    const originalMarker = await buildMarker(api, hostname);
    const next = await api.post(path, { data: { no_cache: true } });
    expect(next.status(), await next.text()).toBe(202);
    await waitForLive(((await next.json()) as Deployment).id);
    expect(await buildMarker(api, hostname)).not.toBe(originalMarker);
    await rm(repo, { recursive: true });

    await page.setViewportSize({ width: 390, height: 844 });
    await openDeploymentPage(page, history);
    await signIn(page, admin);
    const row = page.getByRole("row").filter({ hasText: target.id });
    await row.getByRole("button", { name: target.id, exact: true }).press("Enter");
    const dialog = page.getByRole("dialog", { name: new RegExp(`Deployment ${target.id}`) });
    await expect(dialog).toHaveJSProperty("open", true);
    await expect(dialog.getByText("Retained for rollback")).toBeVisible();
    await expect(dialog.getByRole("button", { name: "Redeploy this commit" })).toBeVisible();
    await test.info().attach("Git rollback actions", {
      body: await dialog.screenshot(),
      contentType: "image/png",
    });
    const queued = page.waitForResponse(
      (resp) =>
        resp.request().method() === "POST" &&
        new URL(resp.url()).pathname === `${path}/${target.id}/rollback`,
    );
    await dialog.getByRole("button", { name: "Roll back to this image" }).press("Enter");
    const response = await queued;
    expect(response.status(), await response.text()).toBe(202);
    const { id } = (await response.json()) as Deployment;
    const rollback = await waitForLive(id);
    expect(rollback.image_id).toBe(target.image_id);
    expect(rollback.rollback_of).toBe(target.id);
    expect(await buildMarker(api, hostname)).toBe(originalMarker);
  } finally {
    if (appId) await api.delete(`/api/v1/apps/${appId}`);
    if (projectId) await api.delete(`/api/v1/projects/${projectId}`);
    await rm(repo, { recursive: true, force: true });
  }
});

test("opts in to App IP bans and lifts a live ban from the Dashboard", async ({
  page,
  admin,
  api,
}) => {
  test.setTimeout(90_000);
  if (!process.env.CI) {
    const docker = await run("docker", ["version"]).then(
      () => true,
      () => false,
    );
    test.skip(!docker, "needs docker (try make smoke-docker)");
  }
  const name = `app-bans-${randomBytes(4).toString("hex")}`;
  const hostname = `${name}.test`;
  const repo = await smokeRepo();
  let projectId = "";
  let appId = "";
  try {
    const project = await api.post("/api/v1/projects", { data: { name } });
    expect(project.status(), await project.text()).toBe(201);
    projectId = ((await project.json()) as Project).id;
    const created = await api.post("/api/v1/apps", {
      data: { project_id: projectId, name, repo_url: repo, port: 8080 },
    });
    expect(created.status(), await created.text()).toBe(201);
    appId = ((await created.json()) as App).id;
    const path = `/api/v1/apps/${appId}`;
    const domain = await api.post(`${path}/domains`, {
      data: { hostname, certificate_authority: "none" },
    });
    expect(domain.status(), await domain.text()).toBe(201);
    await page.setViewportSize({ width: 390, height: 844 });
    await openDeploymentPage(page, `/apps/${appId}/settings#rate-limit`);
    await signIn(page, admin);
    const settings = page.getByRole("region", { name: "Rate limit" });
    const bans = settings.getByRole("checkbox", { name: "Enable App IP bans" });
    await settings.getByRole("checkbox", { name: "Enable rate limiting" }).press("Space");
    await expect(bans).not.toBeChecked();
    await settings.getByLabel("Requests per second").fill("1");
    await settings.getByLabel("Burst").fill("1");
    await bans.press("Space");
    await settings.getByRole("button", { name: "Save Rate limit" }).click();
    await expect(settings.getByRole("status")).toHaveText("Saved. No redeploy needed.");
    await page.reload();
    await expect(bans).toBeChecked();
    await bans.scrollIntoViewIfNeeded();
    await test.info().attach("App IP ban opt-in", {
      body: await settings.screenshot(),
      contentType: "image/png",
    });

    const queued = await api.post(`${path}/deployments`);
    expect(queued.status(), await queued.text()).toBe(202);
    const { id: deploymentId } = (await queued.json()) as Deployment;
    await expect
      .poll(
        async () => {
          const response = await api.get(`${path}/deployments/${deploymentId}`);
          const deployment = (await response.json()) as Deployment;
          if (deployment.status === "failed") throw new Error(JSON.stringify(deployment));
          return deployment.status;
        },
        { timeout: 60_000 },
      )
      .toBe("live");
    const publicRequest = () =>
      api.get(process.env.PANTALAN_SMOKE_PROXY_URL!, { headers: { Host: hostname } });
    expect((await publicRequest()).status()).toBe(200);
    for (let i = 0; i < 29; i++) {
      const limited = await publicRequest();
      expect(limited.status()).toBe(429);
      expect(limited.headers()["retry-after"]).toBe("1");
    }
    const blocked = await publicRequest();
    expect(blocked.status()).toBe(429);
    expect(blocked.headers()["retry-after"]).toBe("600");

    await openDeploymentPage(page, "/security/bans");
    const panel = page.getByRole("region", { name: "Active bans" });
    await expect(panel).toBeVisible();
    const unban = panel.getByRole("button", { name: `Unban 127.0.0.1 for ${name}` });
    await expect
      .poll(async () => ((await (await api.get("/api/v1/bans")).json()).apps ?? []).length)
      .toBeGreaterThan(0);
    await panel.getByRole("button", { name: "Check bans now" }).click();
    await expect(unban).toBeVisible();
    await expect(
      panel.getByText("Repeated public rate-limit rejections", { exact: false }),
    ).toBeVisible();
    await expect(panel.getByText("Confirmed", { exact: true })).toBeVisible();
    await unban.scrollIntoViewIfNeeded();
    await test
      .info()
      .attach("Live App IP ban", { body: await page.screenshot(), contentType: "image/png" });
    await unban.press("Enter");
    const confirmation = page.getByRole("dialog", { name: "Lift App IP ban?" });
    await expect(confirmation).toHaveAccessibleDescription(new RegExp(name));
    await confirmation.getByRole("button", { name: "Lift ban" }).press("Enter");
    await expect(panel.getByRole("status")).toContainText("Ban removal requested for 127.0.0.1");
    await expect(unban).toHaveCount(0);
    await expect.poll(async () => (await publicRequest()).status()).toBe(200);
  } finally {
    if (appId) {
      await api.delete(`/api/v1/apps/${appId}`);
      const { stdout } = await run("docker", [
        "image",
        "ls",
        "--format",
        "{{.Repository}}:{{.Tag}}",
        "--filter",
        `reference=pantalan/${appId}:*`,
      ]);
      const images = stdout.split("\n").filter(Boolean);
      if (images.length) await run("docker", ["image", "rm", ...images]);
    }
    if (projectId) await api.delete(`/api/v1/projects/${projectId}`);
    await rm(repo, { recursive: true, force: true });
  }
});

function atBottom(log: Locator) {
  return expect.poll(() =>
    log.evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop <= 1),
  );
}

async function jumpToLatestWithKeyboard(
  page: Page,
  region: Locator,
  log: Locator,
  evidence: string,
) {
  const jump = region.getByRole("button", { name: "Jump to latest" });
  await page.keyboard.press("Tab");
  await expect(jump).toBeFocused();
  await test.info().attach(evidence, { body: await region.screenshot(), contentType: "image/png" });
  await page.keyboard.press("Enter");
  await expect(log).toBeFocused();
  await expect(jump).toHaveCount(0);
  await atBottom(log).toBe(true);
}

test.describe("the Deployment Log", () => {
  let repo = "";
  let projectId = "";
  let deployed: Deployment | undefined;
  let hostname = "";
  let warmMarker = "";
  let buildNodeName = "";

  test.beforeAll(async () => {
    const docker = await run("docker", ["version"]).then(
      () => true,
      () => false,
    );
    // CI's runner has Docker: there, a missing one is a failure.
    test.skip(!docker && !process.env.CI, "needs docker (try make smoke-docker)");
    repo = await smokeRepo();
  });

  // Leave nothing behind on this machine's Docker.
  test.afterAll(async () => {
    if (deployed) {
      const ids = await run("docker", [
        "ps",
        "--all",
        "--quiet",
        "--filter",
        `label=pantalan.app=${deployed.app_id}`,
      ]);
      const containers = ids.stdout.split("\n").filter(Boolean);
      if (containers.length) await run("docker", ["rm", "--force", ...containers]);
      // Every Deployment's image, if its build got that far.
      const images = await run("docker", [
        "images",
        "--quiet",
        "--filter",
        `reference=pantalan/${deployed.app_id}`,
      ]);
      const built = [...new Set(images.stdout.split("\n").filter(Boolean))];
      if (built.length) await run("docker", ["rmi", "--force", ...built]);
    }
    if (projectId) {
      const networks = await run("docker", [
        "network",
        "ls",
        "--quiet",
        "--filter",
        `label=pantalan.project=${projectId}`,
      ]);
      const ids = networks.stdout.split("\n").filter(Boolean);
      if (ids.length) await run("docker", ["network", "rm", ...ids]);
    }
    if (repo) await rm(repo, { recursive: true, force: true });
  });

  test("streams to done as a Deployment goes live", async ({ page, admin, api }) => {
    test.setTimeout(180_000); // a first build may pull busybox
    const project = await api.post("/api/v1/projects", {
      data: { name: `smoke-${randomBytes(4).toString("hex")}` },
    });
    expect(project.status(), await project.text()).toBe(201);
    projectId = ((await project.json()) as Project).id;
    const created = await api.post("/api/v1/apps", {
      data: {
        project_id: projectId,
        name: "smoke",
        repo_url: repo,
        branch: "main",
        port: 8080,
      },
    });
    expect(created.status(), await created.text()).toBe(201);
    const app = (await created.json()) as App;
    hostname = `smoke-${randomBytes(4).toString("hex")}.test`;
    const domain = await api.post(`/api/v1/apps/${app.id}/domains`, {
      data: { hostname, certificate_authority: "none" },
    });
    expect(domain.status(), await domain.text()).toBe(201);
    // Keep readiness pending until Chromium has paused the live log.
    const env = await api.put(`/api/v1/apps/${app.id}/env`, {
      data: { env: "SMOKE_HOLD_START=1" },
    });
    expect(env.status(), await env.text()).toBe(200);
    const queued = await api.post(`/api/v1/apps/${app.id}/deployments`);
    expect(queued.status(), await queued.text()).toBe(202);
    deployed = (await queued.json()) as Deployment;
    const node = await api.get("/api/v1/nodes/node");
    expect(node.status(), await node.text()).toBe(200);
    buildNodeName = ((await node.json()) as Node).name;

    const deploymentId = deployed.id;

    // A deep link, signed out: sign in, and land on it.
    await openDeploymentPage(page, `/apps/${app.id}/deployments/${deployed.id}`);
    await expect(page).toHaveURL(/\/login\?next=/);
    await signIn(page, admin);

    const log = page.getByRole("log", { name: "Deployment Log" });
    await expect(log).toContainText(`==> fetching ${repo} at main`);
    await expect(log).toContainText(
      `==> building on the App Node ${buildNodeName} (cached build layers: allowed)`,
    );
    await expect(log).toContainText("building the smoke App", { timeout: 150_000 });
    const waiting = "==> HTTP health check: path /,";
    await expect(log).toContainText(waiting);

    await test.step("opens and reopens a quiet retained Deployment Log at the latest line", async () => {
      const retained = await log.innerText();
      await page.getByRole("link", { name: app.name, exact: true }).click();
      const opener = page
        .getByRole("region", { name: "Recent Deployments" })
        .getByRole("button", { name: deploymentId, exact: true });
      const dialog = page.getByRole("dialog", { name: /Deployment/ });
      const dialogLog = dialog.getByRole("log", { name: "Deployment Log" });

      for (let opening = 0; opening < 2; opening++) {
        await opener.click();
        await expect(dialogLog).toHaveText(retained);
        await expect(dialog.getByText("End of the log.")).toHaveCount(0);
        await expect(dialog.getByText("Auto-scroll paused")).toHaveCount(0);
        await expect.poll(() => dialogLog.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
        await atBottom(dialogLog).toBe(true);
        await dialogLog.press("Home");
        await expect(dialog.getByText("Auto-scroll paused")).toBeVisible();
        if (opening === 0) {
          await dialogLog.press("Escape");
          await expect(dialog).toBeHidden();
        }
      }

      await dialog.getByRole("link", { name: "Open Deployment page" }).click();
      await expect(log).toContainText(waiting);
    });

    const region = page.getByRole("region", { name: "Deployment Log" });
    const jump = region.getByRole("button", { name: "Jump to latest" });
    await atBottom(log).toBe(true);
    await log.focus();
    await page.keyboard.press("Home");
    await expect(region.getByText("Auto-scroll paused")).toBeVisible();
    await atBottom(log).toBe(false);

    const { stdout } = await run("docker", [
      "ps",
      "--quiet",
      "--filter",
      `label=pantalan.app=${app.id}`,
    ]);
    await run("docker", ["exec", stdout.trim(), "touch", "/tmp/release-smoke"]);
    await expect(region.getByText("End of the log.")).toBeVisible();
    await expect(log).not.toContainText(`==> live at ${hostname}`);

    await page.keyboard.press("End");
    await atBottom(log).toBe(true);
    await expect(log).not.toContainText(`==> live at ${hostname}`);
    await jumpToLatestWithKeyboard(page, region, log, "Deployment Log paused after completion");
    await expect(log).toContainText(`==> live at ${hostname}`);

    await page.keyboard.press("Home");
    await atBottom(log).toBe(false);
    await expect(jump).toHaveCount(0);
    await expect(page.getByRole("region", { name: "Deployment", exact: true })).toContainText(
      "Live",
    );

    // The plain-text log includes the same timings and go-live line as the stream.
    const whole = await page.request.get(`/api/v1/apps/${app.id}/deployments/${deployed.id}/log`);
    expect(whole.headers()["content-type"]).toBe("text/plain; charset=utf-8");
    const text = await whole.text();
    for (const phase of ["fetch", "build", "start"]) {
      const timing = new RegExp(`^==> the ${phase} took (?:\\d+(?:\\.\\d+)?(?:h|ms|m|s))+$`, "m");
      await expect(log).toContainText(timing);
      expect(text).toMatch(timing);
    }
    expect(text).toContain(`==> live at ${hostname}\n`);
    warmMarker = await buildMarker(api, hostname);
    const cleared = await api.put(`/api/v1/apps/${app.id}/env`, { data: { env: "" } });
    expect(cleared.status(), await cleared.text()).toBe(200);
  });

  test("then the App follows its App Log and can deploy with or without cache", async ({
    page,
    admin,
    api,
  }) => {
    if (!deployed || !warmMarker) {
      test.skip(true, "the first Deployment did not warm the build layer");
      return;
    }
    test.setTimeout(120_000);
    const app = deployed.app_id;
    await openDeploymentPage(page, `/apps/${app}`);
    await signIn(page, admin);

    const log = page.getByRole("log", { name: "App Log" });
    await expect(log).toContainText("the smoke App on stdout");
    await expect(log).toContainText("the smoke App on stderr");

    const region = page.getByRole("region", { name: "App Log" });
    const filter = region.getByRole("searchbox", { name: "Filter messages" });
    await expect(filter).toHaveCount(0); // The Overview is unchanged.
    const readApp = await api.get(`/api/v1/apps/${app}`);
    expect(readApp.status()).toBe(200);
    const container = ((await readApp.json()) as App).deployment_summary?.live?.container_id;
    if (!container) throw new Error("expected the live container");
    const containerLog = await run("docker", ["logs", "--timestamps", container]);
    const stdoutTime = containerLog.stdout.match(/^(\S+) the smoke App on stdout$/m)?.[1];
    const stderrTime = containerLog.stderr.match(/^(\S+) the smoke App on stderr$/m)?.[1];
    if (!stdoutTime || !stderrTime) throw new Error("expected both recorded timestamps");

    const print = (text: string, lines = 1) =>
      run("docker", [
        "exec",
        container,
        "sh",
        "-c",
        'for i in $(seq "$2"); do printf "%s %s\\n" "$1" "$i"; done > /proc/1/fd/1',
        "smoke-log",
        text,
        String(lines),
      ]);

    await print("scrollable output", 80);
    for (const tab of ["Overview", "Logs"]) {
      if (tab === "Logs") {
        await expect(log.locator("time")).toHaveCount(0); // Overview is still plain text.
        await region.getByRole("link", { name: "Open Logs" }).click();
        for (const recorded of [stdoutTime, stderrTime]) {
          const time = log.locator(`time[datetime="${recorded}"]`);
          await expect(time).toHaveText(new Date(recorded).toISOString());
        }

        // A single unbroken token needs more than one line, not a horizontal scroller.
        const viewport = page.viewportSize()!;
        await page.getByRole("button", { name: "Collapse sidebar" }).click();
        await page.setViewportSize({ width: 390, height: 844 });
        await atBottom(log).toBe(true);
        const token = "x".repeat(1_200);
        await print(token);
        const line = log.getByText(`${token} 1`, { exact: true });
        await expect(line).toBeAttached();
        expect(
          await line.evaluate((el) => {
            const range = document.createRange();
            range.selectNodeContents(el);
            const view = el.closest('[role="log"]')!;
            return range.getClientRects().length > 1 && view.scrollWidth === view.clientWidth;
          }),
        ).toBe(true);
        await test.info().attach("App Log wraps on a phone", {
          body: await region.screenshot(),
          contentType: "image/png",
        });
        await page.setViewportSize(viewport);
        await atBottom(log).toBe(true);

        // A quiet stream must also follow reflow without a window resize.
        const wideHeight = await log.evaluate((el) => el.scrollHeight);
        await page.getByRole("button", { name: "Expand sidebar" }).click();
        await expect.poll(() => log.evaluate((el) => el.scrollHeight)).toBeGreaterThan(wideHeight);
        await atBottom(log).toBe(true);
      }
      await expect(log).toContainText("scrollable output 80");
      await atBottom(log).toBe(true);
      await log.focus();
      if (tab === "Overview") {
        await log.hover();
        await page.mouse.wheel(0, -180);
      } else {
        await page.keyboard.press("Home");
      }
      await expect(region.getByText("Auto-scroll paused")).toBeVisible();
      await atBottom(log).toBe(false);
      await print(`${tab} output while paused`);
      await page.keyboard.press("End");
      await atBottom(log).toBe(true);
      await expect(log).not.toContainText(`${tab} output while paused`);
      await expect(region.getByText("Auto-scroll paused")).toBeVisible();

      await jumpToLatestWithKeyboard(page, region, log, `${tab} paused App Log`);
      await expect(log).toContainText(`${tab} output while paused`);

      await print(`${tab} output after resuming`);
      await expect(log).toContainText(`${tab} output after resuming`);
      await atBottom(log).toBe(true);
    }

    const clear = region.getByRole("button", { name: "Clear filter" });
    const longLine = "x".repeat(16_384 - "Across".length) + "AcrossBoundary";
    const before = "AcrossBoundary before on stdout";
    const after = "AcrossBoundary after on stdout";
    await run("docker", [
      "exec",
      container,
      "sh",
      "-c",
      'printf "%s\\n%s\\n%s\\n" "$1" "$2" "$3" > /proc/1/fd/1',
      "smoke-log",
      before,
      longLine,
      after,
    ]);
    const fragmentTime = (await run("docker", ["logs", "--timestamps", container])).stdout.match(
      /(?:^|\n)(\S+) x{16378}Across\n?\d{4}-\S+ Boundary/,
    )?.[1];
    if (!fragmentTime) throw new Error("expected the first long-line fragment's recorded time");
    await filter.fill("acrossboundary");
    const messages = log.getByText(/AcrossBoundary/);
    await expect(messages).toHaveText([before, longLine, after]);
    await expect(log.locator(`time[datetime="${fragmentTime}"]`)).toHaveText(
      new Date(fragmentTime).toISOString(),
    );
    await clear.press("Enter");

    await expect(filter).toHaveAccessibleDescription("Only filters loaded output.");
    await print("detail [.*]", 80);
    await print("detail X");
    await expect(log).toContainText("detail X 1");

    await filter.focus();
    await page.keyboard.type(new Date(stdoutTime).toISOString());
    await expect(log).toContainText("No matches in loaded output.");
    await page.keyboard.press("Tab");
    await expect(clear).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(filter).toBeFocused();
    await expect(filter).toHaveValue("");
    await expect(log).toContainText("detail X 1");

    await page.keyboard.type("DeTaIl [.*]");
    await expect(log).toContainText("detail [.*] 80");
    await expect(log).not.toContainText("detail X 1");
    await print("detail [.*] while following");
    await expect(log).toContainText("detail [.*] while following");
    await atBottom(log).toBe(true);
    await log.press("Home");
    await expect(region.getByText("Auto-scroll paused")).toBeVisible();
    await print("evicting-" + "x".repeat(1_300), 220); // More than the 256 KiB browser replay.
    await print("detail [.*] while paused");

    await filter.fill("detail X");
    await expect(log).toContainText("detail X 1");
    await expect(log).not.toContainText("detail [.*]");
    await expect(region.getByText("Auto-scroll paused")).toBeVisible();
    await filter.fill("DeTaIl [.*]");
    await expect(log).toContainText("detail [.*] 80");
    await expect(log).not.toContainText("detail [.*] while paused");
    await log.focus();
    await jumpToLatestWithKeyboard(page, region, log, "App Log paused with an active filter");
    await expect(filter).toHaveValue("DeTaIl [.*]");
    await expect(log).toContainText("detail [.*] while paused");
    await expect(log).toContainText("Earlier output omitted");
    await expect(log).not.toContainText("detail [.*] 80");
    await expect(log).not.toContainText("detail X 1");
    await clear.press("Enter");

    // A new Deployment replaces the container the log follows.
    const repeat = await deployFromDashboard(page, app, "Deploy");
    await expect(region).toContainText("A new Deployment replaced the container", {
      timeout: 100_000,
    });
    await page.getByRole("button", { name: "Follow the new Deployment" }).click();
    await expect(log).toContainText("the smoke App on stdout");
    const path = `/api/v1/apps/${app}/deployments`;
    const read = async (id: string) => {
      const response = await api.get(`${path}/${id}`);
      expect(response.status(), await response.text()).toBe(200);
      return (await response.json()) as Deployment;
    };
    const revision = (await read(deployed.id)).commit;
    expect((await read(repeat.id)).commit).toBe(revision);
    expect(await buildMarker(api, hostname)).toBe(warmMarker);

    await page.getByRole("button", { name: "Deploy options" }).click();
    await expect(
      page.getByRole("button", { name: "Deploy without cache" }),
    ).toHaveAccessibleDescription(
      /package caches may still be reused; base images aren’t force-pulled/i,
    );
    const bypass = await deployFromDashboard(page, app, "Deploy without cache");
    await openDeploymentPage(page, `/apps/${app}/deployments/${bypass.id}`);
    const buildLog = page.getByRole("log", { name: "Deployment Log" });
    const mode = `==> building on the App Node ${buildNodeName} (cached build layers: bypassed)`;
    await expect(buildLog).toContainText(mode);
    await expect(buildLog).toContainText(`==> live at ${hostname}`);
    await expect(page.getByRole("region", { name: "Deployment Log" })).toContainText(
      "End of the log.",
    );
    expect((await read(bypass.id)).commit).toBe(revision);
    const whole = await page.request.get(`${path}/${bypass.id}/log`);
    expect(whole.headers()["content-type"]).toBe("text/plain; charset=utf-8");
    expect(await whole.text()).toContain(`${mode}\n`);
    const freshMarker = await buildMarker(api, hostname);
    expect(freshMarker).not.toBe(warmMarker);
    await test.info().attach("build layer evidence", {
      body: JSON.stringify({ revision, normalMarker: warmMarker, bypassMarker: freshMarker, mode }),
      contentType: "application/json",
    });
  });

  test("changes Project private access without changing Domain Serving", async ({
    page,
    admin,
    api,
  }) => {
    test.setTimeout(120_000);
    const suffix = randomBytes(4).toString("hex");
    const hostname = `membership-${suffix}.test`;
    const projects: Project[] = [];
    const peers: string[] = [];
    const apps: string[] = [];
    try {
      for (const role of ["old", "new"]) {
        const created = await api.post("/api/v1/projects", { data: { name: `${role}-${suffix}` } });
        expect(created.status(), await created.text()).toBe(201);
        const project = (await created.json()) as Project;
        projects.push(project);
        const network = `pantalan-${project.id}`;
        await run("docker", [
          "network",
          "create",
          "--label",
          `pantalan.project=${project.id}`,
          network,
        ]);
        const peer = `${role}-${suffix}`;
        await run("docker", [
          "run",
          "--detach",
          "--name",
          peer,
          "--network",
          network,
          "--network-alias",
          `${role}-peer`,
          "busybox:latest",
          "sh",
          "-c",
          `echo ${role} > /tmp/index.html; exec httpd -f -p 8080 -h /tmp`,
        ]);
        peers.push(peer);
      }
      const [old, target] = projects;
      if (!old || !target) throw new Error("expected both Projects");
      const createApp = async (project: Project) => {
        const res = await api.post("/api/v1/apps", {
          data: { project_id: project.id, name: "mover", repo_url: repo, port: 8080 },
        });
        expect(res.status(), await res.text()).toBe(201);
        const app = (await res.json()) as App;
        apps.push(app.id);
        return app;
      };
      const app = await createApp(old);
      const clash = await createApp(target);
      const path = `/api/v1/apps/${app.id}`;
      const addDomain = await api.post(`${path}/domains`, {
        data: { hostname, certificate_authority: "none" },
      });
      expect(addDomain.status(), await addDomain.text()).toBe(201);

      // Load Settings before Docker starts the App: Chromium can drop lazy
      // Dashboard chunks when the container changes the host network.
      await openDeploymentPage(page, `/apps/${app.id}/settings`);
      await signIn(page, admin);
      const general = page.getByRole("region", { name: "General" });
      const projectSelect = general.getByLabel("Project");
      await expect(projectSelect).toBeEnabled();

      const queued = await api.post(`${path}/deployments`);
      expect(queued.status(), await queued.text()).toBe(202);
      const deployment = (await queued.json()) as Deployment;
      const readApp = async () => (await (await api.get(path)).json()) as App;

      await expect
        .poll(async () => (await readApp()).deployment_summary?.live?.id)
        .toBe(deployment.id);
      const live = (await readApp()).deployment_summary!.live!;
      const bodyFrom = (host: string) =>
        run("docker", [
          "exec",
          live.container_id!,
          "wget",
          "-T",
          "2",
          "-qO-",
          `http://${host}:8080`,
        ]).then(({ stdout }) => stdout.trim());
      const serving = async () => {
        const res = await api.get(process.env.PANTALAN_SMOKE_PROXY_URL!, {
          headers: { Host: hostname },
        });
        expect(res.status(), await res.text()).toBe(200);
        expect((await res.text()).trim()).toBe("smoke");
      };
      await serving();
      await expect(bodyFrom("old-peer")).resolves.toBe("old");
      await expect(bodyFrom("new-peer")).rejects.toThrow();

      await projectSelect.selectOption({ label: target.name });
      await general.getByRole("button", { name: "Save General" }).click();
      await expect(general.getByText(/has the Internal name mover/)).toBeVisible();
      expect((await readApp()).project_id).toBe(old.id);
      await serving();
      await expect(bodyFrom("old-peer")).resolves.toBe("old");
      await expect(bodyFrom("new-peer")).rejects.toThrow();

      const removed = await api.delete(`/api/v1/apps/${clash.id}`);
      expect(removed.status(), await removed.text()).toBe(204);
      // Chromium can drop the response when Docker reconfigures a live bridge.
      const saved = await api.put(path, {
        data: { project_id: target.id, name: "mover", repo_url: repo, port: 8080 },
      });
      expect(saved.status(), await saved.text()).toBe(200);
      const moved = await readApp();
      expect(moved.project_id).toBe(target.id);
      expect(moved.node_id).toBe(app.node_id);
      expect(moved.deployment_summary).toMatchObject({
        live: { id: live.id, container_id: live.container_id },
        total: 1,
      });
      await serving();
      await expect(bodyFrom("old-peer")).rejects.toThrow();
      await expect(bodyFrom("new-peer")).resolves.toBe("new");
    } finally {
      for (const id of apps) await api.delete(`/api/v1/apps/${id}`);
      for (const peer of peers) await run("docker", ["rm", "--force", peer]);
      for (const project of projects) await api.delete(`/api/v1/projects/${project.id}`);
    }
  });
});
