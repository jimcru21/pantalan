import { randomBytes } from "node:crypto";
import type { Project } from "../src/api/generated/domain";
import type { Catalog } from "../src/api/generated/httpapi";
import { expect, test } from "./fixtures";

const assetHost = "https://assets.example.invalid";
const documentation = "https://docs.example.invalid/operator";
const cached: Catalog = {
  repository: "jimcru21/pantalan-templates",
  tag: "catalog-v1.2.3",
  sha256: "a".repeat(64),
  templates: [
    {
      slug: "example",
      name: "Example",
      category: "Utilities",
      description: "An example Template.",
      icon_svg: `<svg xmlns="http://www.w3.org/2000/svg" data-catalog-probe="icon" viewBox="0 0 16 16" width="16" height="16">
        <circle cx="8" cy="8" r="7" fill="#6aa9f2"/>
        <image href="${assetHost}/icon.png" width="1" height="1" opacity="0"/>
      </svg>`,
      icon_attribution: "Example contributors",
      icon_license: "MIT",
      guide_markdown: [
        "# Operator notes",
        "Keep a **Backup** before changing `DATA_DIR`.",
        `[Upstream documentation](${documentation})`,
        "[Relative link](/projects) · [Protocol-relative link](//docs.example.invalid/operator) · [Data link](data:text/plain,example) · [Credentialed link](https://guest@docs.example.invalid/operator)",
        `![Remote preview](${assetHost}/guide.png)`,
        '<div data-catalog-probe="markup">Raw HTML marker</div>',
        '<script type="application/json" data-catalog-probe="data">{"marker":"inert"}</script>',
      ].join("\n\n"),
    },
  ],
};

test("shows cached Markdown and an isolated SVG under the Dashboard CSP", async ({
  page,
  context,
  admin,
  api,
}, info) => {
  const response = await api.post("/api/v1/projects", {
    data: { name: `catalog-guide-${randomBytes(4).toString("hex")}` },
  });
  expect(response.status(), await response.text()).toBe(201);
  const { id } = (await response.json()) as Project;
  const path = `/projects/${id}`;
  try {
    const externalAssets: string[] = [];
    await context.route(`${assetHost}/**`, (route) => {
      externalAssets.push(route.request().url());
      return route.abort();
    });
    await context.route(documentation, (route) =>
      route.fulfill({ body: "Operator documentation" }),
    );
    await page.route("**/api/v1/catalog", (route) => route.fulfill({ json: cached }));
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(path);
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).click();

    const add = page.getByRole("button", { name: "Add" });
    await expect(add).toBeVisible();
    const catalogRequests: string[] = [];
    const writes: string[] = [];
    page.on("request", (request) => {
      const target = new URL(request.url());
      if (target.pathname.startsWith("/api/v1/catalog")) catalogRequests.push(target.pathname);
      if (request.method() !== "GET") writes.push(`${request.method()} ${target.pathname}`);
    });
    await add.click();
    await page.getByRole("button", { name: "Templates", exact: true }).click();

    const dialog = page.getByRole("dialog", { name: "Templates" });
    const icon = dialog.getByRole("list", { name: "Catalog" }).locator("img");
    await expect(icon).toBeInViewport();
    expect(
      await icon.evaluate(async (image: HTMLImageElement) => {
        await image.decode();
        const canvas = new OffscreenCanvas(16, 16);
        const pixels = canvas.getContext("2d")!;
        pixels.drawImage(image, 0, 0, 16, 16);
        return Array.from(pixels.getImageData(8, 8, 1, 1).data);
      }),
    ).toEqual([106, 169, 242, 255]);
    await expect(dialog.locator("[data-catalog-probe]")).toHaveCount(0);
    await dialog.screenshot({ path: info.outputPath("catalog-list.png") });
    await dialog.getByRole("button", { name: "Read guide for Example" }).press("Enter");
    await expect(dialog.getByRole("heading", { name: "Example guide" })).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(dialog.getByRole("button", { name: "Back to Templates" })).toBeFocused();
    await expect(dialog.getByRole("heading", { name: "Operator notes" })).toBeVisible();
    await expect(dialog.locator("strong")).toHaveText("Backup");
    await expect(dialog.locator("code")).toHaveText("DATA_DIR");
    await expect(dialog.locator("img, [data-catalog-probe]")).toHaveCount(0);
    await expect(dialog.getByText("Raw HTML marker")).toHaveCount(0);
    await expect(dialog.getByRole("link")).toHaveCount(1);
    const link = dialog.getByRole("link", { name: "Upstream documentation" });
    await expect(link).toHaveAttribute("rel", "noopener noreferrer");
    await dialog.screenshot({ path: info.outputPath("catalog-guide.png") });
    const [docs] = await Promise.all([context.waitForEvent("page"), link.click()]);
    await expect(docs).toHaveURL(documentation);
    await docs.close();
    await expect(page).toHaveURL(path);

    await dialog.getByRole("button", { name: "Back to Templates" }).press("Enter");
    await expect(dialog.getByRole("button", { name: "Read guide for Example" })).toBeFocused();
    await expect(dialog.locator("[data-catalog-probe]")).toHaveCount(0);
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(add).toBeFocused();
    await expect(page).toHaveURL(path);
    expect(catalogRequests).toEqual(["/api/v1/catalog"]);
    expect(writes).toEqual([]);
    expect(externalAssets).toEqual([]);
  } finally {
    await api.delete(`/api/v1/projects/${id}`);
  }
});
