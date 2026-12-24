import type { APIRequestContext, Page } from "@playwright/test";
import type { HTTPAccessEntry, Project } from "../src/api/generated/domain";
import type { App, HTTPAccessLog } from "../src/api/generated/httpapi";
import { expect, test } from "./fixtures";

async function createApp(api: APIRequestContext, projectId: string, name: string) {
  const response = await api.post("/api/v1/apps", {
    data: { project_id: projectId, name, repo_url: "https://github.com/example/shop", port: 8080 },
  });
  expect(response.status(), await response.text()).toBe(201);
  return ((await response.json()) as App).id;
}

async function createProject(api: APIRequestContext, name: string) {
  const response = await api.post("/api/v1/projects", { data: { name } });
  expect(response.status(), await response.text()).toBe(201);
  return ((await response.json()) as Project).id;
}

async function openLogs(page: Page, admin: { username: string; password: string }, url: string) {
  await page.goto(url);
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).press("Enter");
}

function entry(path: string, status: number, second: number): HTTPAccessEntry {
  return {
    at: new Date(Date.UTC(2026, 0, 1, 0, 0, second)).toISOString(),
    method: "POST",
    domain: "shop.test",
    path,
    status,
    first_response_ms: 12.5,
  };
}

async function httpFixture(page: Page, appId: string, entries: HTTPAccessEntry[]) {
  const log: HTTPAccessLog = {
    node_name: "Shop Node",
    available: true,
    enabled: true,
    generation: "fixture",
    entries,
  };
  await page.route(`**/api/v1/apps/${appId}/http-access-log`, (route) =>
    route.fulfill({ json: log }),
  );
  return log;
}

test("remembers each tab's filters only for the current App's Logs session", async ({
  page,
  admin,
  api,
}) => {
  const projectId = await createProject(api, "Log sessions");
  const shop = await createApp(api, projectId, "shop");
  const worker = await createApp(api, projectId, "worker");
  await httpFixture(page, shop, [entry("/checkout/ok", 200, 1), entry("/checkout/retry", 502, 2)]);
  await httpFixture(page, worker, [entry("/jobs", 200, 1)]);
  const requests: string[] = [];
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (url.pathname === `/api/v1/apps/${shop}/http-access-log`) requests.push(url.search);
  });
  await page.clock.install();
  await openLogs(page, admin, `/apps/${shop}/logs`);

  const tabs = page.getByRole("navigation", { name: "Logs" });
  const appTab = tabs.getByRole("link", { name: "App Log", exact: true });
  const httpTab = tabs.getByRole("link", { name: "HTTP Access Log", exact: true });
  const messages = page.getByRole("searchbox", { name: "Filter messages" });
  const responses = page.getByRole("searchbox", { name: "Filter responses" });
  const status = page.getByRole("combobox", { name: "HTTP status" });
  await messages.fill("boot");
  expect(requests).toEqual([]);

  await appTab.focus();
  await page.keyboard.press("Tab");
  await expect(httpTab).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(responses).toHaveValue("");
  await responses.fill("/checkout");
  await status.click();
  await page.getByRole("option", { name: "5xx" }).click();
  await expect(page.getByRole("cell", { name: "/checkout/retry" })).toBeVisible();
  await expect(page.getByRole("cell", { name: "/checkout/ok" })).toHaveCount(0);

  await appTab.press("Enter");
  await expect(messages).toHaveValue("boot");
  const seen = requests.length;
  await page.clock.runFor(2_100);
  expect(requests).toHaveLength(seen);
  await messages.fill("startup");
  await httpTab.press("Enter");
  await expect(responses).toHaveValue("/checkout");
  await expect(status).toHaveText("5xx");
  await expect(page.getByRole("cell", { name: "/checkout/retry" })).toBeVisible();
  await expect(page.getByRole("cell", { name: "/checkout/ok" })).toHaveCount(0);
  expect(requests.every((search) => search === "")).toBe(true);
  await appTab.press("Enter");
  await expect(messages).toHaveValue("startup");

  await page.getByRole("link", { name: "Log sessions", exact: true }).click();
  await page.getByRole("link", { name: "worker", exact: true }).click();
  await page
    .getByRole("navigation", { name: "App", exact: true })
    .getByRole("link", { name: "Logs" })
    .click();
  await expect(messages).toHaveValue("");
  await httpTab.press("Enter");
  await expect(responses).toHaveValue("");
  await expect(status).toHaveText("All");
  await expect(page.getByRole("cell", { name: "/jobs" })).toBeVisible();
});

test("filters the paused snapshot and resumes with both HTTP filters intact", async ({
  page,
  admin,
  api,
}) => {
  const projectId = await createProject(api, "Paused HTTP");
  const appId = await createApp(api, projectId, "shop");
  const entries = [
    entry("/checkout/old", 502, 0),
    ...Array.from({ length: 32 }, (_, i) => entry(`/checkout/ok-${i}`, 200, i + 1)),
  ];
  const log = await httpFixture(page, appId, entries);
  await openLogs(page, admin, `/apps/${appId}/logs/http`);
  const rows = page.getByRole("log", { name: "Captured HTTP responses" });
  const text = page.getByRole("searchbox", { name: "Filter responses" });
  const status = page.getByRole("combobox", { name: "HTTP status" });
  const paths = rows.getByRole("cell").filter({ hasText: /^\// });
  const jump = page.getByRole("button", { name: "Jump to latest" });
  await expect(paths).toHaveCount(33);
  await rows.press("Home");
  await expect(jump).toBeVisible();

  await text.fill("/checkout");
  await status.click();
  await page.getByRole("option", { name: "5xx" }).click();
  await expect(paths).toHaveText(["/checkout/old"]);

  const received = page.waitForResponse(
    async (response) =>
      new URL(response.url()).pathname === `/api/v1/apps/${appId}/http-access-log` &&
      (await response.text()).includes("/checkout/new"),
  );
  log.entries = [
    ...entries,
    entry("/checkout/new", 503, 33),
    entry("/checkout/bad-request", 400, 34),
    entry("/search/failure", 500, 35),
  ];
  await received;
  await text.fill("/checkout/new");
  await expect(rows.getByText("No matches in loaded responses.")).toBeVisible();
  await text.fill("/checkout");
  await expect(paths).toHaveText(["/checkout/old"]);
  await jump.press("Enter");
  await expect(rows).toBeFocused();
  await expect(jump).toHaveCount(0);
  await expect(text).toHaveValue("/checkout");
  await expect(status).toHaveText("5xx");
  await expect(paths).toHaveText(["/checkout/old", "/checkout/new"]);

  log.entries = [...log.entries, entry("/checkout/following", 500, 36)];
  await expect(paths).toHaveText(["/checkout/old", "/checkout/new", "/checkout/following"]);
});

test("narrows loaded HTTP responses by literal text and status, then clears both filters", async ({
  page,
  admin,
  api,
}) => {
  const projectId = await createProject(api, "HTTP filters");
  const appId = await createApp(api, projectId, "shop");
  const log = await httpFixture(page, appId, [
    entry("/CheckOut.[id]/ok", 200, 1),
    entry("/checkout.[id]/retry", 502, 2),
    entry("/checkout.[id]/missing", 404, 3),
    entry("/checkoutXid/server-error", 500, 4),
  ]);
  await openLogs(page, admin, `/apps/${appId}/logs/http`);
  const panel = page.getByRole("region", { name: "Recent HTTP Access Log" });
  const text = panel.getByRole("searchbox", { name: "Filter responses" });
  const status = panel.getByRole("combobox", { name: "HTTP status" });
  const paths = panel.getByRole("cell").filter({ hasText: /^\// });
  await expect(paths).toHaveCount(4);
  await expect(text).toHaveAccessibleDescription("Only filters loaded responses.");

  await text.pressSequentially("/CHECKOUT.[ID]");
  await expect(paths).toHaveText([
    "/CheckOut.[id]/ok",
    "/checkout.[id]/retry",
    "/checkout.[id]/missing",
  ]);
  await page.keyboard.press("Tab");
  await expect(status).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("option", { name: "All" })).toBeVisible();
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Enter");
  await expect(paths).toHaveText(["/checkout.[id]/missing"]);
  await status.press("Enter");
  await expect(page.getByRole("option", { name: "5xx" })).toBeVisible();
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Enter");
  await expect(paths).toHaveText(["/checkout.[id]/retry"]);

  await text.fill("12.5 MS");
  await expect(paths).toHaveText(["/checkout.[id]/retry", "/checkoutXid/server-error"]);
  await text.fill("sHOp.TeSt");
  await expect(paths).toHaveCount(2);
  await text.fill("post");
  await expect(paths).toHaveCount(2);
  await text.fill("502");
  await expect(paths).toHaveText(["/checkout.[id]/retry"]);
  await text.fill((await panel.locator("time").innerText()).toUpperCase());
  await expect(paths.first()).toHaveText("/checkout.[id]/retry");
  await text.fill("no such response");
  await expect(panel.getByText("No matches in loaded responses.")).toBeVisible();
  log.entries = [];
  await expect(panel.getByText("No HTTP responses captured yet.")).toBeVisible();
  log.enabled = false;
  await expect(panel.getByText("Capture is disabled.")).toBeVisible();
  log.available = false;
  await expect(panel.getByText("HTTP Access Log is unavailable.")).toBeVisible();
  await expect(panel.getByRole("button", { name: "Enable capture" })).toHaveCount(0);
  await expect(panel.getByText("No matches in loaded responses.")).toHaveCount(0);

  log.available = true;
  log.enabled = true;
  log.entries = [entry("/checkout.[id]/ok", 200, 1)];
  const clear = panel.getByRole("button", { name: "Clear filters" });
  await clear.press("Enter");
  await expect(text).toHaveValue("");
  await expect(status).toHaveText("All");
  await expect(paths).toHaveText(["/checkout.[id]/ok"]);
  await test.info().attach("HTTP filters at desktop width", {
    body: await panel.screenshot(),
    contentType: "image/png",
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(() => panel.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  await test.info().attach("HTTP filters at phone width", {
    body: await panel.screenshot(),
    contentType: "image/png",
  });
});

test("discards paused HTTP rows offline and resumes only with fresh responses", async ({
  page,
  context,
  admin,
  api,
}) => {
  const projectId = await createProject(api, "Offline HTTP");
  const appId = await createApp(api, projectId, "shop");
  const path = `/api/v1/apps/${appId}/http-access-log`;
  const log = await httpFixture(
    page,
    appId,
    Array.from({ length: 40 }, (_, i) => entry(`/old-${i}`, 200, i)),
  );
  await openLogs(page, admin, `/apps/${appId}/logs/http`);
  const rows = page.getByRole("log", { name: "Captured HTTP responses" });
  const jump = page.getByRole("button", { name: "Jump to latest" });
  const unavailable = page.getByText("HTTP Access Log is unavailable.");
  await expect(rows.getByRole("cell", { name: "/old-39" })).toBeVisible();
  await rows.press("Home");
  await expect(jump).toBeVisible();

  await context.setOffline(true);
  await expect(unavailable).toBeVisible();
  await expect(rows).toHaveCount(0);
  await expect(jump).toHaveCount(0);

  log.entries = [entry("/after-reconnect", 200, 1)];
  const { promise: waitForReconnect, resolve: resume } = Promise.withResolvers<void>();
  await page.route(`**${path}`, async (route) => {
    await waitForReconnect;
    await route.fulfill({ json: log });
  });
  try {
    const refresh = page.waitForRequest(`**${path}`);
    await context.setOffline(false);
    await refresh;
    await expect(rows).toHaveCount(0);
    await expect(unavailable).toBeVisible();
  } finally {
    resume();
  }
  await expect(rows.getByRole("cell", { name: "/after-reconnect" })).toBeVisible();
  await expect(rows.getByRole("cell", { name: "/old-39" })).toHaveCount(0);
  await expect(jump).toHaveCount(0);
});
