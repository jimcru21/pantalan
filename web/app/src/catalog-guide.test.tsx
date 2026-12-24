import { screen, within } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { expect, it } from "vitest";
import type { Catalog } from "@/api/generated/httpapi";
import { json } from "@/test/network";
import { openAddChoice, projectPageApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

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
      icon_svg:
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>',
      icon_attribution: "Example contributors",
      icon_license: "MIT",
      guide_markdown: "# Getting started\n\n1. Keep a **Backup**.\n2. Check `DATA_DIR`.",
    },
  ],
};

it("opens and returns from a cached Template guide without leaving or writing to the Project", async () => {
  const { user, calls } = renderApp("/projects/p1", {
    api: {
      ...projectPageApi(),
      "GET /api/v1/catalog": () => json(cached),
    },
  });

  await openAddChoice(user, "Templates");
  const modal = screen.getByRole("dialog", { name: "Templates" });
  const dialog = within(modal);
  const openerName = "Read guide for Example";
  await dialog.findByRole("button", { name: openerName });
  const agent = createAgent();
  expect((await agent.act({ steps: [{ ref: openerName, action: "press" }] })).ok).toBe(true);
  expect(screen.getByRole("dialog", { name: "Templates" })).toBe(modal);
  expect(dialog.getByRole("heading", { name: "Example guide" })).toHaveFocus();
  expect(dialog.getByRole("heading", { name: "Getting started" })).toBeVisible();
  expect(dialog.getAllByRole("listitem")).toHaveLength(2);
  expect(dialog.getByText("Backup", { selector: "strong" })).toBeVisible();
  expect(dialog.getByText("DATA_DIR", { selector: "code" })).toBeVisible();
  expect(window.location.pathname).toBe("/projects/p1");

  await user.click(dialog.getByRole("button", { name: "Back to Templates" }));
  expect(dialog.getByRole("button", { name: openerName })).toHaveFocus();
  expect(dialog.getByRole("heading", { name: "Example" })).toBeVisible();
  expect(window.location.pathname).toBe("/projects/p1");

  await user.click(dialog.getByRole("button", { name: openerName }));
  await user.click(dialog.getByRole("button", { name: "Close" }));
  await openAddChoice(user, "Templates");
  expect(dialog.getByRole("button", { name: openerName })).toBeVisible();
  expect(
    calls
      .filter(({ path }) => path.startsWith("/api/v1/catalog"))
      .map(({ method, path }) => `${method} ${path}`),
  ).toEqual(["GET /api/v1/catalog"]);
  expect(calls.every(({ method }) => method === "GET")).toBe(true);
});
