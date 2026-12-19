import type { Response } from "@playwright/test";
import { expect, test } from "./fixtures";

const nodesChunk = /\/assets\/NodesPage-[^/]+\.js$/;
const overviewChunk = /\/assets\/OverviewPage-[^/]+\.js$/;
const chartMarker = "recharts-wrapper";

test("fetches page and chart code only after sign-in", async ({ page, admin }) => {
  const scripts: Response[] = [];
  page.on("response", (response) => {
    if (/\/assets\/[^/]+\.js$/.test(new URL(response.url()).pathname)) scripts.push(response);
  });
  await page.goto("/login");
  const signIn = page.getByRole("button", { name: "Sign in" });
  await expect(signIn).toBeVisible();

  // Includes response bodies fetched by modulepreload, not just script tags.
  const initialScripts = scripts.splice(0);
  expect(initialScripts.length).toBeGreaterThan(0);
  for (const script of initialScripts) {
    expect(new URL(script.url()).pathname).not.toMatch(/Page-[^/]+\.js$/);
    expect(await script.text()).not.toContain(chartMarker);
  }

  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await signIn.click();
  await expect(page.getByRole("heading", { name: "Overview", level: 1 })).toBeVisible();
  expect(scripts.some((script) => overviewChunk.test(script.url()))).toBe(true);
  const overviewScripts = await Promise.all(scripts.map((script) => script.text()));
  expect(overviewScripts.some((source) => source.includes(chartMarker))).toBe(true);
});

test("keeps navigation usable while a Dashboard page downloads", async ({ page, admin }) => {
  await page.goto("/login");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Overview", level: 1 })).toBeVisible();

  let finish!: () => void;
  const download = new Promise<void>((resolve) => (finish = resolve));
  await page.route(nodesChunk, async (route) => {
    await download;
    await route.continue();
  });

  const nodes = page.getByRole("link", { name: "Nodes" });
  const loading = page.getByRole("status").filter({ hasText: "Reading this page" });
  try {
    await nodes.click();
    await expect(loading).toBeVisible();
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

test("reloads a direct link after its Dashboard page fails to download", async ({
  page,
  admin,
}) => {
  await page.goto("/nodes");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page).toHaveURL("/nodes");
  await expect(page.getByRole("heading", { name: "Nodes", level: 1 })).toBeVisible();
  await page.goto("/nodes#list");

  // An old tab can ask for a file the new Release no longer serves.
  let finish!: () => void;
  const download = new Promise<void>((resolve) => (finish = resolve));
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
  } finally {
    finish();
  }
  await expect(page.getByRole("alert")).toContainText("Reload this page");
  await expect(page.getByRole("navigation", { name: "Dashboard" })).toBeVisible();
  await page.getByRole("button", { name: "Reload page" }).press("Enter");
  await expect(page.getByRole("heading", { name: "Nodes", level: 1 })).toBeVisible();
  await expect(page).toHaveURL("/nodes#list");
});
