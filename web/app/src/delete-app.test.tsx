import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { AppListItem, ErrorResponse } from "@/api/generated/httpapi";
import { anAppListItem, appPageApi } from "@/test/app-fixtures";
import { aDeployment, aDomain, anApp } from "@/test/fixtures";
import { json, status, type Api } from "@/test/network";
import { projectPageApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

const app = anApp({
  id: "app7",
  name: "shop",
  domains: [aDomain({ hostname: "shop.example.com" })],
});
const other = anAppListItem({
  id: "app8",
  name: "blog",
  domains: [aDomain({ hostname: "blog.example.com" })],
});

// The App page of app, and a DELETE that succeeds: afterwards the Apps
// list no longer has it.
function deletableApi(): Api {
  let deleted = false;
  return {
    ...projectPageApi(),
    ...appPageApi(app, [aDeployment({ app_id: app.id })]),
    [`DELETE /api/v1/apps/${app.id}`]: () => {
      deleted = true;
      return status(204);
    },
    "GET /api/v1/apps": () => json<AppListItem[]>(deleted ? [other] : [anAppListItem(app), other]),
  };
}

async function openDialog(user: ReturnType<typeof renderApp>["user"]) {
  await user.click(await screen.findByRole("button", { name: "Delete" }));
  return screen.getByRole("dialog", { name: "Delete shop?" });
}

describe("deleting an App", () => {
  it("opens a dialog from the App page that says what will be removed", async () => {
    const { user } = renderApp(`/apps/${app.id}/settings`, { api: deletableApi() });

    const dialog = await openDialog(user);

    expect(dialog).toHaveAccessibleDescription(/container/);
    expect(dialog).toHaveAccessibleDescription(/images/);
    expect(dialog).toHaveAccessibleDescription(/route/);
    expect(dialog).toHaveAccessibleDescription(/shop\.example\.com/);
    expect(dialog).toHaveAccessibleDescription(/Deployment Logs/);
    expect(dialog).toHaveAccessibleDescription(/Deployments/);
    expect(dialog).toHaveAccessibleDescription(/can't be undone/);
  });

  it("names each Volume whose files deleting removes", async () => {
    const withVolumes = anApp({
      ...app,
      volumes: [
        { id: "v1", path: "/data", removed: false, created_at: "2026-11-01T09:00:00Z" },
        { id: "v2", path: "/cache", removed: true, created_at: "2026-11-02T09:00:00Z" },
      ],
    });
    const { user } = renderApp(`/apps/${app.id}/settings`, { api: appPageApi(withVolumes) });

    const dialog = await openDialog(user);

    expect(dialog).toHaveAccessibleDescription(/Volumes \/data, \/cache and their files/);
  });

  it("keeps the delete button disabled until the App's name is typed exactly", async () => {
    const { user, calls } = renderApp(`/apps/${app.id}/settings`, { api: deletableApi() });
    const dialog = await openDialog(user);
    const confirm = within(dialog).getByLabelText("Type shop to confirm");
    const button = within(dialog).getByRole("button", { name: "Delete App" });

    expect(button).toBeDisabled();
    await user.type(confirm, "sho");
    expect(button).toBeDisabled();
    await user.clear(confirm);
    await user.type(confirm, "SHOP");
    expect(button).toBeDisabled();
    await user.clear(confirm);
    await user.type(confirm, "shop ");
    expect(button).toBeDisabled();
    await user.clear(confirm);
    await user.type(confirm, "shop.example.com");
    expect(button).toBeDisabled();

    // Enter in the field doesn't delete either while it doesn't match.
    await user.type(confirm, "{Enter}");
    expect(calls.some((c) => c.method === "DELETE")).toBe(false);

    await user.clear(confirm);
    await user.type(confirm, "shop");
    expect(button).toBeEnabled();
  });

  it("deletes the App and returns to its Project's page, which no longer has it", async () => {
    const { user, calls } = renderApp(`/apps/${app.id}/settings`, { api: deletableApi() });
    const dialog = await openDialog(user);

    await user.type(within(dialog).getByLabelText(/to confirm/), "shop");
    await user.click(within(dialog).getByRole("button", { name: "Delete App" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Shop" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects/p1");
    expect(calls.filter((c) => c.method === "DELETE").map((c) => c.path)).toEqual([
      `/api/v1/apps/${app.id}`,
    ]);
    const list = await screen.findByRole("list", { name: "Apps" });
    expect(await within(list).findByRole("link", { name: "blog" })).toBeInTheDocument();
    expect(within(list).queryByRole("link", { name: "shop" })).not.toBeInTheDocument();
  });

  it("shows a refusal in the dialog and keeps it open with what was typed", async () => {
    const { user } = renderApp(`/apps/${app.id}/settings`, {
      api: {
        ...deletableApi(),
        [`DELETE /api/v1/apps/${app.id}`]: () =>
          json<ErrorResponse>(
            {
              error:
                "conflict: Deployment dep2 of shop is building; delete the App once it has finished",
            },
            { status: 409 },
          ),
      },
    });
    const dialog = await openDialog(user);
    const confirm = within(dialog).getByLabelText(/to confirm/);

    await user.type(confirm, "shop");
    await user.click(within(dialog).getByRole("button", { name: "Delete App" }));

    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "Deployment dep2 of shop is building",
    );
    expect(screen.getByRole("dialog", { name: "Delete shop?" })).toBeInTheDocument();
    expect(confirm).toHaveValue("shop");
    expect(window.location.pathname).toBe(`/apps/${app.id}/settings`);
  });

  describe("the dialog with a keyboard", () => {
    it("moves focus to the confirmation field when it opens", async () => {
      const { user } = renderApp(`/apps/${app.id}/settings`, { api: deletableApi() });

      const dialog = await openDialog(user);

      expect(within(dialog).getByLabelText(/to confirm/)).toHaveFocus();
    });

    it("deletes with Enter once the App's name is typed", async () => {
      const { user, calls } = renderApp(`/apps/${app.id}/settings`, { api: deletableApi() });
      await openDialog(user);

      await user.keyboard("shop{Enter}");

      expect(await screen.findByRole("heading", { level: 1, name: "Shop" })).toBeInTheDocument();
      expect(calls.some((c) => c.method === "DELETE")).toBe(true);
    });

    it("closes on Cancel, and on Escape, deleting nothing and focusing Delete again", async () => {
      const { user, calls } = renderApp(`/apps/${app.id}/settings`, { api: deletableApi() });

      const dialog = await openDialog(user);
      await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Delete" })).toHaveFocus();

      await user.keyboard("{Enter}");
      expect(screen.getByRole("dialog", { name: "Delete shop?" })).toBeInTheDocument();
      await user.keyboard("shop{Escape}");
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Delete" })).toHaveFocus();

      expect(calls.some((c) => c.method === "DELETE")).toBe(false);
    });

    it("starts empty each time it opens", async () => {
      const { user } = renderApp(`/apps/${app.id}/settings`, { api: deletableApi() });

      let dialog = await openDialog(user);
      await user.type(within(dialog).getByLabelText(/to confirm/), "shop");
      await user.keyboard("{Escape}");
      dialog = await openDialog(user);

      expect(within(dialog).getByLabelText(/to confirm/)).toHaveValue("");
      expect(within(dialog).getByRole("button", { name: "Delete App" })).toBeDisabled();
    });
  });
});
