import { act, screen, within } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { describe, expect, it, vi } from "vitest";
import { vaultwardenCatalog as catalog } from "@/test/catalog-fixture";
import { json } from "@/test/network";
import { aProject } from "@/test/fixtures";
import { openAddChoice, projectPageApi, projectsListApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

const agent = createAgent();

describe("the Catalog on a Project", () => {
  it("loads on first open, explains a failed fetch, and can retry to a verified empty Catalog", async () => {
    const first = Promise.withResolvers<Response>();
    const read = vi.fn(() => new Response(null, { status: 204 }));
    const refresh = vi
      .fn()
      .mockReturnValueOnce(first.promise)
      .mockImplementationOnce(() => json({ ...catalog, templates: [] }))
      .mockImplementationOnce(() => json({ ...catalog, templates: [] }));
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(),
        "GET /api/v1/catalog": read,
        "POST /api/v1/catalog/refresh": refresh,
      },
    });
    await screen.findByRole("button", { name: "Add" });
    expect(read).not.toHaveBeenCalled();
    expect(refresh).not.toHaveBeenCalled();

    await openAddChoice(user, "Templates");
    const dialog = within(screen.getByRole("dialog", { name: "Templates" }));
    expect(dialog.getByRole("status")).toHaveTextContent("Reading the Catalog");
    first.resolve(
      json({ error: "no stable Catalog release is published on GitHub yet" }, { status: 503 }),
    );
    expect(await dialog.findByRole("alert")).toHaveTextContent("no stable Catalog release");
    expect(dialog.queryByText("The Catalog has no Templates yet.")).not.toBeInTheDocument();
    expect(agent.snapshot().some((part) => part.label === "Refresh" && !part.offPage)).toBe(true);
    expect((await agent.act({ steps: [{ ref: "Refresh", action: "press" }] })).ok).toBe(true);
    expect(await dialog.findByText("The Catalog has no Templates yet.")).toBeVisible();
    await user.click(dialog.getByRole("button", { name: "Refresh" }));
    expect(await dialog.findByText("The Catalog is already current.")).toBeVisible();
    expect(dialog.getByText("The Catalog has no Templates yet.")).toBeVisible();
    expect(refresh).toHaveBeenCalledTimes(3);
    expect(window.location.pathname).toBe("/projects/p1");
  });

  it("shows cached Templates immediately and reads the current snapshot on reopen and between Projects", async () => {
    const first = aProject();
    const second = aProject({ id: "p2", name: "Second Project" });
    const reopened = Promise.withResolvers<Response>();
    const next = {
      ...catalog,
      templates: [{ ...catalog.templates[0], name: "Updated Vaultwarden" }],
    };
    const read = vi
      .fn<() => Response | Promise<Response>>(() => json(next))
      .mockImplementationOnce(() => json(catalog))
      .mockReturnValueOnce(reopened.promise);
    const refresh = vi.fn();
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectsListApi([first, second]),
        ...projectPageApi(first),
        ...projectPageApi(second),
        "GET /api/v1/catalog": read,
        "POST /api/v1/catalog/refresh": refresh,
      },
    });

    await openAddChoice(user, "Templates");
    const dialog = within(screen.getByRole("dialog", { name: "Templates" }));
    expect(await dialog.findByRole("heading", { name: "Vaultwarden" })).toBeVisible();
    expect(dialog.getByText("Security")).toBeVisible();
    expect(dialog.getByText("A self-hosted password manager.")).toBeVisible();
    expect(dialog.getByRole("button", { name: "Refresh" })).toBeEnabled();
    await user.click(dialog.getByRole("button", { name: "Close" }));
    expect(screen.getByRole("button", { name: "Add" })).toHaveFocus();

    await openAddChoice(user, "Templates");
    expect(dialog.getByRole("heading", { name: "Vaultwarden" })).toBeVisible();
    expect(read).toHaveBeenCalledTimes(2);
    reopened.resolve(json(next));
    expect(await dialog.findByRole("heading", { name: "Updated Vaultwarden" })).toBeVisible();
    await user.click(dialog.getByRole("button", { name: "Close" }));
    const breadcrumb = within(screen.getByRole("navigation", { name: "Breadcrumb" }));
    await user.click(breadcrumb.getByRole("link", { name: "Projects" }));
    await user.click(await screen.findByRole("link", { name: "Second Project" }));
    await openAddChoice(user, "Templates");
    expect(
      within(screen.getByRole("dialog", { name: "Templates" })).getByRole("heading", {
        name: "Updated Vaultwarden",
      }),
    ).toBeVisible();
    expect(window.location.pathname).toBe("/projects/p2");
    expect(read).toHaveBeenCalledTimes(3);
    expect(refresh).not.toHaveBeenCalled();
  });

  it.each([204, 200])(
    "uses a fresh %i read instead of previously cached absence",
    async (status) => {
      const first = aProject();
      const second = aProject({ id: "p2", name: "Second Project" });
      const recheck = Promise.withResolvers<Response>();
      const read = vi
        .fn()
        .mockReturnValueOnce(new Response(null, { status: 204 }))
        .mockReturnValueOnce(recheck.promise);
      const refresh = vi
        .fn()
        .mockReturnValueOnce(json({ error: "No stable Catalog" }, { status: 503 }))
        .mockImplementationOnce(() => json(catalog));
      const { user } = renderApp("/projects/p1", {
        api: {
          ...projectsListApi([first, second]),
          ...projectPageApi(first),
          ...projectPageApi(second),
          "GET /api/v1/catalog": read,
          "POST /api/v1/catalog/refresh": refresh,
        },
      });

      await openAddChoice(user, "Templates");
      const original = within(screen.getByRole("dialog", { name: "Templates" }));
      expect(await original.findByRole("alert")).toHaveTextContent("No stable Catalog");
      await user.click(original.getByRole("button", { name: "Close" }));
      const breadcrumb = within(screen.getByRole("navigation", { name: "Breadcrumb" }));
      await user.click(breadcrumb.getByRole("link", { name: "Projects" }));
      await user.click(await screen.findByRole("link", { name: "Second Project" }));

      await openAddChoice(user, "Templates");
      const dialog = within(screen.getByRole("dialog", { name: "Templates" }));
      expect(dialog.getByRole("status")).toHaveTextContent("Reading the Catalog");
      expect(read).toHaveBeenCalledTimes(2);
      expect(refresh).toHaveBeenCalledTimes(1);
      recheck.resolve(status === 204 ? new Response(null, { status }) : json(catalog));
      expect(await dialog.findByRole("heading", { name: "Vaultwarden" })).toBeVisible();
      expect(refresh).toHaveBeenCalledTimes(status === 204 ? 2 : 1);
    },
  );

  it("keeps browsing during a refresh and reports replacement, no change, and failure", async () => {
    const next = {
      ...catalog,
      tag: "catalog-v1.2.4",
      sha256: "b".repeat(64),
      templates: [
        { ...catalog.templates[0], description: "An updated password manager." },
        { ...catalog.templates[0], slug: "workbench", name: "Workbench" },
      ],
    };
    const pending = Promise.withResolvers<Response>();
    const overlappingRead = Promise.withResolvers<Response>();
    const read = vi
      .fn()
      .mockReturnValueOnce(json(catalog))
      .mockReturnValueOnce(overlappingRead.promise);
    const refresh = vi
      .fn()
      .mockReturnValueOnce(pending.promise)
      .mockImplementationOnce(() => json(next))
      .mockImplementationOnce(() =>
        json({ error: "could not verify the GitHub Catalog release" }, { status: 503 }),
      );
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(),
        "GET /api/v1/catalog": read,
        "POST /api/v1/catalog/refresh": refresh,
      },
    });

    await openAddChoice(user, "Templates");
    const dialog = within(screen.getByRole("dialog", { name: "Templates" }));
    expect(await dialog.findByText("A self-hosted password manager.")).toBeVisible();
    const button = dialog.getByRole("button", { name: "Refresh" });
    await user.dblClick(button);
    expect(await dialog.findByText("Checking for Catalog updates…")).toBeVisible();
    expect(dialog.getByRole("heading", { name: "Vaultwarden" })).toBeVisible();
    expect(refresh).toHaveBeenCalledTimes(1);

    await user.click(dialog.getByRole("button", { name: "Close" }));
    await openAddChoice(user, "Templates");
    expect(dialog.getByRole("button", { name: "Refresh" })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(dialog.getByText("Checking for Catalog updates…")).toBeVisible();
    expect(read).toHaveBeenCalledTimes(2);
    expect(refresh).toHaveBeenCalledTimes(1);
    pending.resolve(json(next));

    expect(await dialog.findByRole("heading", { name: "Workbench" })).toBeVisible();
    await act(async () => overlappingRead.resolve(json(catalog)));
    expect(dialog.getByText("An updated password manager.")).toBeVisible();
    expect(dialog.getByRole("status")).toHaveTextContent("Catalog updated.");
    expect(agent.snapshot().some((part) => part.label === "Refresh" && !part.offPage)).toBe(true);
    expect((await agent.act({ steps: [{ ref: "Refresh", action: "press" }] })).ok).toBe(true);
    expect(await dialog.findByText("The Catalog is already current.")).toBeVisible();

    await user.click(dialog.getByRole("button", { name: "Refresh" }));
    expect(await dialog.findByRole("alert")).toHaveTextContent(
      "Refresh failed: could not verify the GitHub Catalog release. Showing the last verified Catalog.",
    );
    expect(dialog.getByRole("heading", { name: "Workbench" })).toBeVisible();
    expect(dialog.getByText("An updated password manager.")).toBeVisible();
    expect(dialog.getByRole("button", { name: "Refresh" })).toBeEnabled();
    expect(refresh).toHaveBeenCalledTimes(3);
  });
});
