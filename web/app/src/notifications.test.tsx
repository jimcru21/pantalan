import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Notification } from "@/api/generated/domain";
import type { UnseenNotifications } from "@/api/generated/httpapi";
import { json, status, type Api } from "@/test/network";
import { overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

function aNotification(over: Partial<Notification> = {}): Notification {
  return {
    id: "n1",
    kind: "deployment_failed",
    subject: { id: "app-1", name: "storefront", project_id: "p1", project_name: "shop" },
    message: "storefront in shop failed to deploy: build: compile error",
    created_at: new Date(Date.now() - 5 * 60_000).toISOString(),
    seen: false,
    ...over,
  };
}

// The Notifications the server keeps, newest first, which opening the
// page marks seen.
function notificationsApi(notifications: Notification[]): Api {
  let kept = notifications;
  return {
    "GET /api/v1/notifications": () => json<Notification[]>(kept),
    "GET /api/v1/notifications/unseen": () =>
      json<UnseenNotifications>({ count: kept.filter((n) => !n.seen).length }),
    "POST /api/v1/notifications/seen": () => {
      kept = kept.map((n) => ({ ...n, seen: true }));
      return status(204);
    },
  };
}

describe("the Notifications link", () => {
  it("counts the unseen Notifications beside the bell, in both widths", async () => {
    const { user } = renderApp("/", {
      api: {
        ...overviewApi(),
        ...notificationsApi([aNotification(), aNotification({ id: "n2" })]),
      },
    });

    const link = await screen.findByRole("link", { name: "Notifications, 2 unseen" });
    expect(link).toHaveAttribute("href", "/notifications");
    expect(link).toHaveTextContent(/^Notifications2$/);
    expect(within(link).getByText("2")).not.toHaveClass("sr-only");

    await user.click(screen.getByRole("button", { name: "Collapse sidebar" }));
    const rail = screen.getByRole("link", { name: "Notifications, 2 unseen" });
    expect(within(rail).getByText("2")).not.toHaveClass("sr-only");
    expect(within(rail).getByText("Notifications")).toHaveClass("sr-only");
    while (document.activeElement !== rail) await user.tab();
    expect(await screen.findByRole("tooltip")).toHaveTextContent("Notifications, 2 unseen");
  });

  it("shows no count while every Notification is seen", async () => {
    renderApp("/", {
      api: { ...overviewApi(), ...notificationsApi([aNotification({ seen: true })]) },
    });

    const link = await screen.findByRole("link", { name: "Notifications" });
    expect(link).toHaveTextContent(/^Notifications$/);
  });
});

describe("the Notifications page", () => {
  it("lists them newest first, each linking to its App, and marks them all seen", async () => {
    const { calls } = renderApp("/notifications", {
      api: notificationsApi([
        aNotification({
          id: "n2",
          subject: { id: "app-2", name: "api", project_id: "p1", project_name: "shop" },
          message: "api in shop failed to deploy: pull: denied",
        }),
        aNotification({ created_at: new Date(Date.now() - 2 * 3600_000).toISOString() }),
      ]),
    });

    expect(await screen.findByRole("heading", { name: "Notifications" })).toBeInTheDocument();
    const [newest, older] = within(
      await screen.findByRole("list", { name: "Notifications" }),
    ).getAllByRole("listitem");
    expect(
      within(screen.getByRole("list", { name: "Notifications" })).getAllByRole("listitem"),
    ).toHaveLength(2);
    expect(newest).toHaveTextContent("api in shop failed to deploy: pull: denied");
    expect(newest).toHaveTextContent("5m ago");
    expect(within(newest!).getByRole("link", { name: "Open api" })).toHaveAttribute(
      "href",
      "/apps/app-2",
    );
    expect(older).toHaveTextContent("storefront in shop failed to deploy: build: compile error");
    expect(older).toHaveTextContent("2h ago");
    expect(within(older!).getByRole("link", { name: "Open storefront" })).toHaveAttribute(
      "href",
      "/apps/app-1",
    );

    await waitFor(() =>
      expect(
        calls.some((c) => c.method === "POST" && c.path === "/api/v1/notifications/seen"),
      ).toBe(true),
    );
    expect(await screen.findByRole("link", { name: "Notifications" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("links each kind to the page of what failed", async () => {
    const database = { id: "db-1", name: "main", project_id: "p1", project_name: "shop" };
    renderApp("/notifications", {
      api: notificationsApi([
        aNotification({ id: "n1", kind: "backup_failed", subject: database }),
        aNotification({ id: "n2", kind: "out_of_memory", subject: database }),
        aNotification({
          id: "n3",
          kind: "certificate_failed",
          subject: {
            id: "shop.test",
            name: "shop.test",
            project_id: "p1",
            project_name: "shop",
            app_id: "app-1",
          },
        }),
        aNotification({
          id: "n4",
          kind: "dashboard_certificate_failed",
          subject: {
            id: "dashboard-certificate",
            name: "Dashboard certificate",
            project_id: "",
            project_name: "",
          },
        }),
        aNotification({
          id: "n5",
          kind: "node_status_worse",
          subject: { id: "node", name: "node-1", project_id: "", project_name: "" },
        }),
      ]),
    });

    const items = within(await screen.findByRole("list", { name: "Notifications" })).getAllByRole(
      "listitem",
    );
    const links = items.map((item) => {
      const link = within(item).getByRole("link");
      return [link.textContent, link.getAttribute("href")];
    });
    expect(links).toEqual([
      ["Open main", "/databases/db-1"],
      ["Open main", "/databases/db-1"],
      ["Open shop.test", "/apps/app-1"],
      ["Open Overview", "/"],
      ["Open Overview", "/"],
    ]);
  });

  it("says so when there are none", async () => {
    renderApp("/notifications", { api: notificationsApi([]) });

    expect(await screen.findByText("No Notifications yet.")).toBeInTheDocument();
  });
});
