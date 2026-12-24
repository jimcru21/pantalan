import { randomBytes } from "node:crypto";
import type { Project } from "../src/api/generated/domain";
import type { Catalog } from "../src/api/generated/httpapi";
import { expect, test } from "./fixtures";

const cached: Catalog = {
  repository: "jimcru21/pantalan-templates",
  tag: "catalog-v1.2.3",
  sha256: "a".repeat(64),
  templates: [
    {
      slug: "vaultwarden",
      name: "Vaultwarden",
      category: "Security",
      description: "A self-hosted password manager.",
      icon_svg: "",
      icon_attribution: "Vaultwarden contributors",
      icon_license: "MIT",
      guide_markdown: "Getting started",
    },
  ],
};

test("browses cached Templates and returns keyboard focus to Add", async ({ page, admin, api }) => {
  const name = `catalog-${randomBytes(4).toString("hex")}`;
  const response = await api.post("/api/v1/projects", { data: { name } });
  expect(response.status(), await response.text()).toBe(201);
  const { id } = (await response.json()) as Project;
  const path = `/projects/${id}`;
  let refreshes = 0;
  try {
    await page.route("**/api/v1/catalog", (route) => route.fulfill({ json: cached }));
    await page.route("**/api/v1/catalog/refresh", (route) => {
      refreshes++;
      return route.abort();
    });
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(path);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();

    const add = page.getByRole("button", { name: "Add" });
    await add.press("Enter");
    const templates = page.getByRole("button", { name: "Templates", exact: true });
    for (const choice of ["GitHub repository", "Docker image", "Database"]) {
      await expect(page.getByRole("button", { name: choice, exact: true })).toBeVisible();
      await page.keyboard.press("Tab");
      await expect(page.getByRole("button", { name: choice, exact: true })).toBeFocused();
    }
    await page.keyboard.press("Tab");
    await expect(templates).toBeFocused();
    await page.keyboard.press("Enter");

    const dialog = page.getByRole("dialog", { name: "Templates" });
    await expect(dialog).toHaveJSProperty("open", true);
    await expect(dialog.getByRole("heading", { name: "Vaultwarden" })).toBeVisible();
    await expect(dialog).toContainText("Security");
    await expect(dialog).toContainText("A self-hosted password manager.");
    await expect(dialog.getByRole("button", { name: "Close" })).toBeFocused();
    await expect(page).toHaveURL(path);
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(add).toBeFocused();
    await expect(page).toHaveURL(path);
    expect(refreshes).toBe(0);
  } finally {
    await api.delete(`/api/v1/projects/${id}`);
  }
});
