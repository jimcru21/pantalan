/// <reference lib="es2024.promise" />
import type { Page, Response } from "@playwright/test";
import { expect, test } from "./fixtures";

const nodesChunk = /\/assets\/NodesPage-[^/]+\.js$/;
const overviewChunk = /\/assets\/OverviewPage-[^/]+\.js$/;
const projectsChunk = /\/assets\/ProjectsPage-[^/]+\.js$/;
const chartMarker = "recharts-wrapper";

async function submitSignIn(page: Page, admin: { username: string; password: string }) {
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
}

async function skipToPendingPage(page: Page, title: string) {
  const skip = page.getByRole("link", { name: "Skip to content" });
  await skip.focus();
  await expect(skip).toBeInViewport();
  await page.keyboard.press("Enter");
  const main = page.getByRole("main");
  await expect(main).toBeFocused();
  await expect(main.getByRole("heading", { name: title, level: 1 })).toBeVisible();
  await expect(main.getByRole("status")).toContainText("Reading this page");
}

test("fetches page and chart code only after sign-in", async ({ page, admin }) => {
  const scripts: Response[] = [];
  page.on("response", (response) => {
    if (/\/assets\/[^/]+\.js$/.test(new URL(response.url()).pathname)) scripts.push(response);
  });
  const login = await page.goto("/login");
  expect(login?.headers()["content-security-policy"]).toContain("script-src 'self'");
  await expect(page.getByRole("button", { name: "Sign in" })).toBeVisible();

  // Includes response bodies fetched by modulepreload, not just script tags.
  const initialScripts = scripts.splice(0);
  expect(initialScripts.length).toBeGreaterThan(0);
  for (const script of initialScripts) {
    expect(new URL(script.url()).pathname).not.toMatch(/Page-[^/]+\.js$/);
    expect(await script.text()).not.toContain(chartMarker);
  }

  const { promise: download, resolve: finish } = Promise.withResolvers<void>();
  await page.route(overviewChunk, async (route) => {
    await download;
    await route.continue();
  });
  const requested = page.waitForRequest(overviewChunk);
  try {
    await submitSignIn(page, admin);
    await requested;
    await expect(page.getByRole("status")).toContainText("Opening the Dashboard");
    await expect(page.getByRole("button", { name: "Sign in" })).toBeDisabled();
    await expect(page.getByLabel("Password")).toBeDisabled();
  } finally {
    finish();
  }
  await expect(page.getByRole("heading", { name: "Overview", level: 1 })).toBeVisible();
  expect(scripts.some((script) => overviewChunk.test(script.url()))).toBe(true);
  const overviewScripts = await Promise.all(scripts.map((script) => script.text()));
  expect(overviewScripts.some((source) => source.includes(chartMarker))).toBe(true);
});

test("keeps navigation usable while a Dashboard page downloads", async ({ page, admin }) => {
  await page.goto("/login");
  await submitSignIn(page, admin);
  await expect(page.getByRole("heading", { name: "Overview", level: 1 })).toBeVisible();

  const { promise: download, resolve: finish } = Promise.withResolvers<void>();
  await page.route(nodesChunk, async (route) => {
    await download;
    await route.continue();
  });

  const nodes = page.getByRole("link", { name: "Nodes", exact: true });
  const loading = page.getByRole("status").filter({ hasText: "Reading this page" });
  try {
    await nodes.click();
    await expect(loading).toBeVisible();
    await skipToPendingPage(page, "Nodes");
    await page.getByRole("link", { name: "Overview" }).click();
    await expect(page.getByRole("heading", { name: "Overview", level: 1 })).toBeVisible();
    await expect(loading).toBeHidden();
    await nodes.click();
    await expect(loading).toBeVisible();
  } finally {
    finish();
  }
  await expect(page.getByRole("heading", { name: "Nodes", level: 1 })).toBeVisible();
});

test("keeps the Projects title visible through refresh and the first data load", async ({
  page,
  admin,
}, testInfo) => {
  const { promise: download, resolve: finish } = Promise.withResolvers<void>();
  await page.goto("/projects");
  await submitSignIn(page, admin);

  const main = page.getByRole("main");
  const title = main.getByRole("heading", { name: "Projects", level: 1 });
  const action = main.getByRole("button", { name: "New Project" });
  const pending = main.getByRole("status").filter({ hasText: "Reading Projects…" });
  await expect(action).toBeVisible();

  const { promise: chunk, resolve: finishChunk } = Promise.withResolvers<void>();
  await page.route(projectsChunk, async (route) => {
    await chunk;
    await route.continue();
  });
  await page.route("**/api/v1/projects", async (route) => {
    await download;
    await route.continue();
  });

  try {
    try {
      await page.reload({ waitUntil: "domcontentloaded" });
      await expect(main.getByRole("status").filter({ hasText: "Reading this page" })).toBeVisible();
      await expect(title).toBeVisible();
      await page.screenshot({ path: testInfo.outputPath("projects-refresh.png") });
    } finally {
      finishChunk();
    }
    await expect(title).toBeVisible();
    await expect(action).toBeEnabled();
    await expect(pending.locator('[data-slot="skeleton"]').first()).toBeVisible();
    await expect(main.getByRole("table", { name: "Projects" })).toHaveCount(0);
    await page.screenshot({ path: testInfo.outputPath("projects-pending-desktop.png") });

    await page.setViewportSize({ width: 390, height: 844 });
    await page.getByRole("button", { name: "Switch to light theme" }).click();
    await expect(title).toBeInViewport({ ratio: 1 });
    await expect(action).toBeInViewport({ ratio: 1 });
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
    await page.screenshot({ path: testInfo.outputPath("projects-pending-phone.png") });
  } finally {
    finish();
  }

  await expect(main.getByRole("table", { name: "Projects" })).toBeVisible();
  await expect(pending).toHaveCount(0);
  await expect(title).toBeVisible();
});

test("keeps the Projects header controls reachable in the rail layout", async ({
  page,
  admin,
}, testInfo) => {
  // Verify the empty layout independently of Projects left by earlier smoke tests.
  await page.route("**/api/v1/projects", (route) => route.fulfill({ json: [] }));
  await page.goto("/projects");
  await submitSignIn(page, admin);
  const title = page.getByRole("heading", { name: "Projects", level: 1 });
  const action = page.getByRole("button", { name: "New Project" });
  const connection = page.getByRole("complementary").getByRole("button", { name: /Live|Reading…/ });
  const bell = page.getByRole("button", { name: /^Notifications(?:, \d+ unseen)?$/ });
  const sidebar = page.getByRole("navigation", { name: "Dashboard" });
  const table = page.getByRole("table", { name: "Projects" });
  const aligned = () =>
    page.evaluate(() => {
      const bounds = (selector: string) => {
        const { left, right } = document.querySelector(selector)!.getBoundingClientRect();
        return { left, right };
      };
      return {
        bar: bounds("#dashboard-header"),
        heading: bounds('main > [data-slot="page-header"]'),
        title: bounds("main h1"),
        table: bounds("main table"),
      };
    });
  const shellInset = () =>
    page.evaluate(() => {
      const rail = document.getElementById("dashboard-sidebar")!.getBoundingClientRect();
      const bar = document.getElementById("dashboard-header")!.getBoundingClientRect();
      return { top: rail.top, left: rail.left, bottom: innerHeight - rail.bottom, bar: bar.top };
    });

  await expect(title).toBeVisible();
  await expect(sidebar.getByRole("list", { name: "Infrastructure" })).toBeVisible();
  await expect(connection).toBeVisible();
  await expect(bell).toBeVisible();
  expect(await shellInset()).toEqual({ top: 12, left: 12, bottom: 12, bar: 12 });
  await expect(table).toBeVisible();
  const desktop = await aligned();
  expect(desktop.heading).toEqual(desktop.bar);
  expect(desktop.title.left).toBe(desktop.bar.left);
  expect(desktop.table).toEqual({ left: desktop.bar.left + 1, right: desktop.bar.right - 1 });
  await page.screenshot({ path: testInfo.outputPath("dashboard-desktop.png") });

  const collapse = page.getByRole("button", { name: "Collapse sidebar" });
  await collapse.press("Enter");
  await expect(page.getByRole("button", { name: "Expand sidebar" })).toBeFocused();
  await expect(sidebar.getByRole("link", { name: "Projects" })).toBeInViewport({ ratio: 1 });
  const rail = await aligned();
  expect(rail.heading).toEqual(rail.bar);
  await page.getByRole("button", { name: "Expand sidebar" }).press("Enter");

  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(shellInset).toEqual({ top: 4, left: 4, bottom: 4, bar: 4 });
  await expect(sidebar.getByRole("link", { name: "SSH keys" })).toBeInViewport({ ratio: 1 });
  for (const control of [title, action, connection, bell]) {
    await expect(control).toBeInViewport({ ratio: 1 });
  }
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  const phone = await aligned();
  expect(phone.heading).toEqual(phone.bar);
  expect(phone.title.left).toBe(phone.bar.left);
  expect(phone.table).toEqual({ left: phone.bar.left + 1, right: phone.bar.right - 1 });
  await expect(table.getByRole("cell", { name: /No Projects yet/ })).toBeInViewport({ ratio: 1 });
  await page.getByRole("button", { name: "Switch to light theme" }).click();
  await page.screenshot({ path: testInfo.outputPath("dashboard-phone.png") });

  await bell.press("Enter");
  await expect(page.getByRole("dialog", { name: "Notifications" })).toBeInViewport({ ratio: 1 });
  await page.keyboard.press("Escape");
  await expect(bell).toBeFocused();
});

test("reloads a direct link after its Dashboard page fails to download", async ({
  page,
  admin,
}) => {
  await page.goto("/nodes");
  await submitSignIn(page, admin);
  await expect(page).toHaveURL("/nodes");
  await expect(page.getByRole("heading", { name: "Nodes", level: 1 })).toBeVisible();
  await page.goto("/nodes#list");

  // An old tab can ask for a file the new Release no longer serves.
  const { promise: download, resolve: finish } = Promise.withResolvers<void>();
  await page.route(
    nodesChunk,
    async (route) => {
      await download;
      await route.fulfill({ status: 404 });
    },
    { times: 1 },
  );
  try {
    await page.reload({ waitUntil: "domcontentloaded" });
    await expect(page.getByRole("status").filter({ hasText: "Reading this page" })).toBeVisible();
    await expect(page.getByRole("navigation", { name: "Dashboard" })).toBeVisible();
    await skipToPendingPage(page, "Nodes");
  } finally {
    finish();
  }
  await expect(page.getByRole("alert")).toContainText("Reload this page");
  await expect(page.getByRole("navigation", { name: "Dashboard" })).toBeVisible();
  await page.getByRole("button", { name: "Reload page" }).press("Enter");
  await expect(page.getByRole("heading", { name: "Nodes", level: 1 })).toBeVisible();
  await expect(page).toHaveURL("/nodes#list");
});
