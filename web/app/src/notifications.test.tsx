import { act, screen, waitFor, within } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { describe, expect, it } from "vitest";
import * as domain from "@/api/generated/domain";
import type { Notification } from "@/api/generated/domain";
import {
  NotificationsChanged,
  type ClearNotifications,
  type ErrorResponse,
  type LoginInfo,
  type NotificationWebhook,
  type NotificationWebhookURL,
  type SeenNotifications,
  type UnseenNotifications,
} from "@/api/generated/httpapi";
import { aLoginInfo } from "@/test/fixtures";
import { json, status, type Api, type ApiCall } from "@/test/network";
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
// page marks seen. A test records a new one by adding it to the front.
function notificationsApi(kept: Notification[]): Api {
  return {
    "GET /api/v1/notifications": () => json<Notification[]>(kept),
    "GET /api/v1/notifications/unseen": () =>
      json<UnseenNotifications>({ count: kept.filter((n) => !n.seen).length }),
    "POST /api/v1/notifications/seen": async (request) => {
      const { ids } = (await request.clone().json()) as SeenNotifications;
      for (const n of kept) if (ids.includes(n.id)) n.seen = true;
      return status(204);
    },
    "POST /api/v1/notifications/clear": async (request) => {
      const { ids } = (await request.json()) as ClearNotifications;
      for (let i = kept.length - 1; i >= 0; i--) {
        if (ids.includes(kept[i]!.id)) kept.splice(i, 1);
      }
      return status(204);
    },
    ...webhookApi(),
  };
}

// The mark-seen requests, in order.
function seenCalls(calls: ApiCall[]): ApiCall[] {
  return calls.filter((c) => c.method === "POST" && c.path === "/api/v1/notifications/seen");
}

// The ids each mark-seen request named, in order.
function seenIds(calls: ApiCall[]): Promise<string[][]> {
  return Promise.all(
    seenCalls(calls).map(async (c) => ((await c.request.clone().json()) as SeenNotifications).ids),
  );
}

// The Notification Webhook the server keeps: only its host is answered.
// It refuses a URL that isn't absolute http or https.
function webhookApi(host = ""): Api {
  let saved = host;
  return {
    "GET /api/v1/notifications/webhook": () => json<NotificationWebhook>({ host: saved }),
    "PUT /api/v1/notifications/webhook": async (request) => {
      const { url } = (await request.clone().json()) as NotificationWebhookURL;
      if (url !== "" && !/^https?:\/\/[^/]+/.test(url))
        return json<ErrorResponse>(
          { error: "the Notification Webhook must be an absolute http or https URL", field: "url" },
          { status: 400 },
        );
      saved = url === "" ? "" : new URL(url).host;
      return json<NotificationWebhook>({ host: saved });
    },
  };
}

describe("the bell", () => {
  it("counts unseen Notifications in the top bar, outside the page and sidebar", async () => {
    renderApp("/", {
      api: {
        ...overviewApi(),
        ...notificationsApi([aNotification(), aNotification({ id: "n2" })]),
      },
    });

    const bell = await screen.findByRole("button", { name: "Notifications, 2 unseen" });
    expect(screen.getByRole("complementary")).not.toContainElement(bell);
    expect(screen.getByRole("main")).not.toContainElement(bell);
    expect(bell.closest("header")).toHaveAttribute("id", "dashboard-header");
    expect(bell).toHaveTextContent(/^2$/);
  });

  it("shows no count while every Notification is seen", async () => {
    renderApp("/", {
      api: { ...overviewApi(), ...notificationsApi([aNotification({ seen: true })]) },
    });

    const bell = await screen.findByRole("button", { name: "Notifications" });
    expect(bell).not.toHaveTextContent(/\d/);
  });

  it("opens a panel of cards, newest first, and marks the shown ones seen", async () => {
    const { user, calls } = renderApp("/", {
      api: {
        ...overviewApi(),
        ...notificationsApi([
          aNotification({
            id: "n2",
            subject: { id: "app-2", name: "api", project_id: "p1", project_name: "shop" },
            message: "api in shop failed to deploy: pull: denied",
          }),
          aNotification({ created_at: new Date(Date.now() - 2 * 3600_000).toISOString() }),
        ]),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Notifications, 2 unseen" }));

    const panel = await screen.findByRole("dialog", { name: "Notifications" });
    expect(within(panel).getByRole("heading", { name: "Notifications" })).toHaveTextContent(
      /^Notifications$/,
    );
    const [newest, older] = within(
      await within(panel).findByRole("list", { name: "Notifications" }),
    ).getAllByRole("listitem");
    expect(within(newest!).getByRole("heading", { name: "Deployment failed" })).toBeInTheDocument();
    expect(newest).toHaveTextContent("api in shop failed to deploy: pull: denied");
    expect(newest).toHaveTextContent("5m ago");
    expect(within(newest!).getByRole("link", { name: "Open api" })).toHaveAttribute(
      "href",
      "/apps/app-2",
    );
    expect(older).toHaveTextContent("storefront in shop failed to deploy: build: compile error");
    expect(older).toHaveTextContent("2h ago");

    expect(await screen.findByRole("button", { name: "Notifications" })).toBeInTheDocument();
    expect(await seenIds(calls)).toEqual([["n2", "n1"]]);
  });

  it("leaves unseen one recorded after the panel loaded", async () => {
    const kept = [aNotification()];
    const api = notificationsApi(kept);
    const { user, calls } = renderApp("/", {
      api: {
        ...overviewApi(),
        ...api,
        // Another is recorded after the list is read, before it is marked seen.
        "GET /api/v1/notifications": async (request) => {
          const shown = await api["GET /api/v1/notifications"]!(request);
          kept.unshift(aNotification({ id: "n2" }));
          return shown;
        },
      },
    });

    await user.click(await screen.findByRole("button", { name: "Notifications, 1 unseen" }));

    expect(
      await screen.findByRole("button", { name: "Notifications, 1 unseen" }),
    ).toBeInTheDocument();
    await waitFor(async () => expect(await seenIds(calls)).toEqual([["n1"]]));
    expect(kept.map((n) => [n.id, n.seen])).toEqual([
      ["n2", false],
      ["n1", true],
    ]);
  });
});

describe("the Notifications panel", () => {
  async function openPanel(notifications: Notification[]) {
    const view = renderApp("/", { api: { ...overviewApi(), ...notificationsApi(notifications) } });
    await view.user.click(await screen.findByRole("button", { name: /^Notifications/ }));
    return { ...view, panel: await screen.findByRole("dialog", { name: "Notifications" }) };
  }

  it("opens Installation Backups in Settings from a scheduled failure", async () => {
    const { user, panel } = await openPanel([
      aNotification({
        kind: "installation_backup_failed",
        subject: {
          id: "installation",
          name: "Installation Backups",
          project_id: "",
          project_name: "",
        },
        message: "The S3 destination is not configured.",
      }),
    ]);
    expect(
      await within(panel).findByRole("heading", { name: "Scheduled Installation Backup failed" }),
    ).toBeVisible();
    await user.click(within(panel).getByRole("link", { name: "Open Installation Backups" }));
    expect(await screen.findByRole("region", { name: "Installation Backups" })).toBeVisible();
    expect(window.location.pathname + window.location.hash).toBe("/settings#installation-backups");
    expect(
      within(screen.getByRole("navigation", { name: "Settings" })).getByRole("link", {
        name: "System",
      }),
    ).toHaveAttribute("aria-current", "page");
  });

  it("titles each card by kind and links it to the page of what failed", async () => {
    const database = { id: "db-1", name: "main", project_id: "p1", project_name: "shop" };
    const { panel } = await openPanel([
      aNotification({ id: "n0" }),
      aNotification({ id: "n1", kind: "backup_failed", subject: database }),
      aNotification({ id: "n2", kind: "out_of_memory", subject: database }),
      aNotification({
        id: "n2a",
        kind: "out_of_memory",
        subject: {
          id: "app-1",
          name: "storefront",
          project_id: "p1",
          project_name: "shop",
          app_id: "app-1",
        },
      }),
      aNotification({ id: "n2b", kind: "crashed", subject: database }),
      aNotification({
        id: "n2c",
        kind: "crashed",
        subject: {
          id: "app-1",
          name: "storefront",
          project_id: "p1",
          project_name: "shop",
          app_id: "app-1",
        },
      }),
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
        id: "n3a",
        kind: "dns_record_failed",
        subject: {
          id: "shop.example.com",
          name: "shop.example.com",
          project_id: "p1",
          project_name: "shop",
          app_id: "app-1",
        },
      }),
      aNotification({
        id: "n3b",
        kind: "dns_record_failed",
        subject: {
          id: "old.example.com",
          name: "old.example.com",
          project_id: "",
          project_name: "",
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
      aNotification({
        id: "n6",
        kind: "node_status_worse",
        subject: { id: "b1", name: "build-1", project_id: "", project_name: "" },
      }),
      aNotification({
        id: "n7",
        kind: "upgrade_failed",
        subject: { id: "upgrade", name: "Upgrades", project_id: "", project_name: "" },
      }),
      aNotification({
        id: "volume-backup-failed",
        kind: "volume_backup_failed",
        subject: {
          id: "app-1",
          app_id: "app-1",
          name: "storefront",
          project_id: "",
          project_name: "",
        },
      }),
      aNotification({
        id: "volume-backup-stale",
        kind: "volume_backup_stale",
        subject: {
          id: "app-1",
          app_id: "app-1",
          name: "storefront",
          project_id: "",
          project_name: "",
        },
      }),
    ]);

    const cards = within(
      await within(panel).findByRole("list", { name: "Notifications" }),
    ).getAllByRole("listitem");
    expect(
      cards.map((card) => {
        const link = within(card).getByRole("link");
        return [
          within(card).getByRole("heading").textContent,
          link.textContent,
          link.getAttribute("href"),
        ];
      }),
    ).toEqual([
      ["Deployment failed", "Open storefront", "/apps/app-1"],
      ["Backup failed", "Open main", "/databases/db-1"],
      ["Database ran out of memory", "Open main", "/databases/db-1"],
      ["App ran out of memory", "Open storefront", "/apps/app-1"],
      ["Database crashed", "Open main", "/databases/db-1"],
      ["App crashed", "Open storefront", "/apps/app-1"],
      ["Certificate failed", "Open shop.test", "/apps/app-1"],
      ["DNS record failed", "Open shop.example.com", "/apps/app-1"],
      ["DNS record failed", "Open Cloudflare Connection", "/settings#cloudflare"],
      ["Dashboard certificate failed", "Open Overview", "/"],
      ["Node status worse", "Open Overview", "/"],
      ["Node status worse", "Open build-1", "/nodes/b1"],
      ["Upgrades need attention", "Open Upgrades", "/settings#upgrades"],
      ["Scheduled Volume Backup failed", "Open storefront", "/apps/app-1/backups"],
      ["Volume Backup is stale", "Open storefront", "/apps/app-1/backups"],
    ]);
  });

  it("has a title and a page for every kind the server knows", async () => {
    // The kinds tygo generates from the Go constants: a new one fails here
    // until the per-kind table has it.
    const kinds = Object.entries(domain)
      .filter(([name, value]) => name.startsWith("Notification") && typeof value === "string")
      .map(([, kind]) => kind as string);
    const { panel } = await openPanel(kinds.map((kind) => aNotification({ id: kind, kind })));

    const cards = within(
      await within(panel).findByRole("list", { name: "Notifications" }),
    ).getAllByRole("listitem");
    expect(cards).toHaveLength(kinds.length);
    const cleanupCard = cards.find((card) =>
      within(card).queryByRole("heading", { name: "Automatic Local image cleanup failed" }),
    );
    expect(cleanupCard).toBeDefined();
    expect(within(cleanupCard!).getByRole("link", { name: "Open Nodes" })).toHaveAttribute(
      "href",
      "/nodes#image-cleanup",
    );
    for (const card of cards) {
      expect(within(card).getByRole("heading").textContent).not.toBe("");
      expect(within(card).getByRole("link")).toHaveAttribute("href");
    }
  });

  it("shows recovery code use separately from completed authenticator replacement", async () => {
    const consumed =
      "Sign-in recovery code consumed; authenticator replacement is not yet complete.";
    const { panel } = await openPanel([
      aNotification({
        id: "replacement",
        kind: "admin_security",
        message: "Authenticator replaced.",
      }),
      aNotification({ id: "consumption", kind: "admin_security", message: consumed }),
    ]);
    const cards = within(
      await within(panel).findByRole("list", { name: "Notifications" }),
    ).getAllByRole("listitem");
    expect(cards[0]).toHaveTextContent("Authenticator replaced.");
    expect(cards[1]).toHaveTextContent(consumed);
    for (const card of cards) {
      expect(within(card).getByRole("link", { name: "Open Account settings" })).toHaveAttribute(
        "href",
        "/settings/account",
      );
    }
  });

  it("says what will appear there when there are none", async () => {
    const { panel } = await openPanel([]);

    expect(
      await within(panel).findByText(
        "No Notifications. Pantalan reports failures and Admin security changes here.",
      ),
    ).toBeInTheDocument();
  });

  it("links to the Notifications page from its footer", async () => {
    const { user, panel } = await openPanel([aNotification()]);

    const footer = within(panel).getByRole("link", { name: "All notifications" });
    expect(footer).toHaveAttribute("href", "/notifications");
    await user.click(footer);

    expect(await screen.findByRole("region", { name: "Notification Webhook" })).toBeVisible();
    expect(screen.queryByRole("dialog", { name: "Notifications" })).not.toBeInTheDocument();
  });

  it("works by keyboard, and Escape closes it with focus back on the bell", async () => {
    const { user } = renderApp("/", {
      api: { ...overviewApi(), ...notificationsApi([aNotification()]) },
    });
    const bell = await screen.findByRole("button", { name: "Notifications, 1 unseen" });
    while (document.activeElement !== bell) await user.tab();

    await user.keyboard("{Enter}");
    const panel = await screen.findByRole("dialog", { name: "Notifications" });
    await within(panel).findByRole("link", { name: "Open storefront" });
    const visited: string[] = [];
    for (let i = 0; i < 3; i++) {
      await user.tab();
      visited.push(document.activeElement?.textContent ?? "");
    }
    expect(visited).toEqual(["Open storefront", "Clear", "All notifications"]);

    await user.keyboard("{Escape}");
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Notifications" })).not.toBeInTheDocument(),
    );
    expect(document.activeElement).toBe(screen.getByRole("button", { name: /^Notifications/ }));
  });
});

describe("clearing Notifications", () => {
  it("clears one from the bell and keeps it cleared on the Notifications page", async () => {
    const n = aNotification();
    const { user } = renderApp("/", { api: { ...overviewApi(), ...notificationsApi([n]) } });
    await user.click(await screen.findByRole("button", { name: /^Notifications/ }));
    const panel = await screen.findByRole("dialog", { name: "Notifications" });
    await user.click(
      await within(panel).findByRole("button", { name: `Clear Notification: ${n.message}` }),
    );
    expect(await within(panel).findByText(/^No Notifications\./)).toBeInTheDocument();

    await user.click(within(panel).getByRole("link", { name: "All notifications" }));
    expect(await screen.findByText("No Notifications.")).toBeInTheDocument();
  });

  it("lets an agent clear one on the page only with approval", async () => {
    const n = aNotification();
    const other = aNotification({ id: "n2", message: "Another failure" });
    let approved = false;
    const agent = createAgent({ allow: (step) => !step.confirm || approved });
    renderApp("/notifications", { api: notificationsApi([n, other]) });
    const label = `Clear Notification: ${n.message}`;
    await screen.findByRole("button", { name: label });

    const action = { steps: [{ ref: label, action: "press" }] };
    expect((await agent.act(action)).ok).toBe(false);
    expect(screen.getByText(n.message)).toBeInTheDocument();

    approved = true;
    const result = await agent.act(action);
    expect(result.ok, result.error?.message).toBe(true);
    await waitFor(() => expect(screen.queryByText(n.message)).not.toBeInTheDocument());
    expect(screen.getByText(other.message)).toBeInTheDocument();
  });

  it("doesn't clear on Cancel and keeps arrivals after Clear all was opened", async () => {
    const stream = "/api/v1/notifications/stream";
    const kept = [aNotification(), aNotification({ id: "n2", message: "Another failure" })];
    const { user, eventSources } = renderApp("/notifications", { api: notificationsApi(kept) });
    const bulk = await screen.findByRole("button", { name: "Clear all" });
    const original = kept[0]!.message;
    await user.click(bulk);
    const dialog = () => screen.getByRole("dialog", { name: "Clear all shown Notifications?" });
    await user.click(within(dialog()).getByRole("button", { name: "Cancel" }));
    expect(screen.getByText(original)).toBeInTheDocument();
    expect(bulk).toHaveFocus();

    await user.click(bulk);
    const incoming = aNotification({ id: "n3", message: "New failure" });
    kept.unshift(incoming);
    act(() => eventSources.latest(stream)!.emit("", { type: NotificationsChanged }));
    await screen.findByText(incoming.message);
    await user.click(within(dialog()).getByRole("button", { name: "Clear all shown" }));
    await waitFor(() => expect(screen.queryByText(original)).not.toBeInTheDocument());
    expect(screen.queryByText("Another failure")).not.toBeInTheDocument();
    expect(screen.getByText(incoming.message)).toBeInTheDocument();
  });
});

describe("live Notifications", () => {
  const stream = "/api/v1/notifications/stream";

  it("update the badge when the stream says they changed", async () => {
    const kept = [aNotification()];
    const { eventSources } = renderApp("/", {
      api: { ...overviewApi(), ...notificationsApi(kept) },
    });
    await screen.findByRole("button", { name: "Notifications, 1 unseen" });

    kept.unshift(aNotification({ id: "n2" }));
    act(() => eventSources.latest(stream)!.emit("", { type: NotificationsChanged }));

    expect(
      await screen.findByRole("button", { name: "Notifications, 2 unseen" }),
    ).toBeInTheDocument();
  });

  it("are read again each time the stream (re)opens, to catch up on missed ones", async () => {
    const kept = [aNotification()];
    const { eventSources } = renderApp("/", {
      api: { ...overviewApi(), ...notificationsApi(kept) },
    });
    await screen.findByRole("button", { name: "Notifications, 1 unseen" });
    const source = eventSources.latest(stream)!;

    kept.unshift(aNotification({ id: "n2" }));
    act(() => source.open());
    expect(
      await screen.findByRole("button", { name: "Notifications, 2 unseen" }),
    ).toBeInTheDocument();

    act(() => source.fail()); // dropped: the browser reconnects
    kept.unshift(aNotification({ id: "n3" }));
    act(() => source.open());
    expect(
      await screen.findByRole("button", { name: "Notifications, 3 unseen" }),
    ).toBeInTheDocument();
  });

  it("go to sign in when a reconnect is refused as signed out", async () => {
    let live = true;
    const { eventSources } = renderApp("/", {
      api: {
        ...overviewApi(),
        ...notificationsApi([]),
        "GET /api/v1/login-info": () => json<LoginInfo>(aLoginInfo()),
        "GET /api/v1/sessions/current": () =>
          live ? status(204) : json({ error: "not signed in" }, { status: 401 }),
      },
    });
    await screen.findByRole("button", { name: "Notifications" });

    live = false;
    act(() => eventSources.latest(stream)!.fail({ closed: true })); // the reconnect got 401

    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
  });

  it("show a new one at once in the open panel, and count it seen", async () => {
    const kept = [aNotification()];
    const { user, calls, eventSources } = renderApp("/", {
      api: { ...overviewApi(), ...notificationsApi(kept) },
    });
    await user.click(await screen.findByRole("button", { name: "Notifications, 1 unseen" }));
    const panel = await screen.findByRole("dialog", { name: "Notifications" });
    await screen.findByRole("button", { name: "Notifications" });

    kept.unshift(aNotification({ id: "n2", message: "api in shop failed to deploy: oops" }));
    act(() => eventSources.latest(stream)!.emit("", { type: NotificationsChanged }));

    expect(
      await within(panel).findByText("api in shop failed to deploy: oops"),
    ).toBeInTheDocument();
    const seen = () => seenCalls(calls).length;
    await waitFor(() => expect(seen()).toBe(2));
    expect(screen.getByRole("button", { name: "Notifications" })).toBeInTheDocument();
    expect(kept.every((n) => n.seen)).toBe(true);
  });

  it("are not marked seen before the bell is clicked", async () => {
    const kept = [aNotification()];
    const { calls, eventSources } = renderApp("/", {
      api: { ...overviewApi(), ...notificationsApi(kept) },
    });
    await screen.findByRole("button", { name: "Notifications, 1 unseen" });

    kept.unshift(aNotification({ id: "n2" }));
    act(() => eventSources.latest(stream)!.emit("", { type: NotificationsChanged }));
    await screen.findByRole("button", { name: "Notifications, 2 unseen" });

    expect(calls.filter((c) => c.path === "/api/v1/notifications")).toHaveLength(0);
    expect(seenCalls(calls)).toHaveLength(0);
  });

  it("show a new one at once on the Notifications page, and count it seen", async () => {
    const kept = [aNotification()];
    const { calls, eventSources } = renderApp("/notifications", {
      api: notificationsApi(kept),
    });
    await screen.findByRole("list", { name: "Notifications" });
    const seen = () => seenCalls(calls).length;
    await waitFor(() => expect(seen()).toBe(1));

    kept.unshift(aNotification({ id: "n2", message: "api in shop failed to deploy: oops" }));
    act(() => eventSources.latest(stream)!.emit("", { type: NotificationsChanged }));

    expect(await screen.findByText("api in shop failed to deploy: oops")).toBeInTheDocument();
    await waitFor(() => expect(seen()).toBe(2));
    expect(kept.every((n) => n.seen)).toBe(true);
  });

  it("don't mark them seen again when the change was only their being seen", async () => {
    const kept = [aNotification()];
    const { user, calls, eventSources } = renderApp("/", {
      api: { ...overviewApi(), ...notificationsApi(kept) },
    });
    await user.click(await screen.findByRole("button", { name: "Notifications, 1 unseen" }));
    await screen.findByRole("button", { name: "Notifications" });
    const lists = () => calls.filter((c) => c.path === "/api/v1/notifications").length;
    const before = lists();

    // The server announces the marking, in every tab: this one too.
    act(() => eventSources.latest(stream)!.emit("", { type: NotificationsChanged }));

    await waitFor(() => expect(lists()).toBe(before + 1));
    await new Promise((r) => setTimeout(r, 50));
    expect(seenCalls(calls)).toHaveLength(1);
  });
});

describe("the Notifications page", () => {
  it("lists them newest first, each linking to its App, and marks the shown ones seen", async () => {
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

    await waitFor(async () => expect(await seenIds(calls)).toEqual([["n2", "n1"]]));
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

    expect(await screen.findByText("No Notifications.")).toBeInTheDocument();
  });
});

describe("the Notification Webhook form", () => {
  function renderPage(api: Api) {
    return renderApp("/notifications", { api: { ...notificationsApi([]), ...api } });
  }
  const sending = (host: string) =>
    screen.findByText((_, el) => el?.textContent === `Sending each Notification to ${host}.`);

  it("is on the Notifications page, under the Notifications", async () => {
    renderPage(webhookApi());

    expect(await screen.findByText("No Notifications.")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Notification Webhook" })).toBeInTheDocument();
  });

  it("shows the saved webhook's host, never its URL", async () => {
    const { user } = renderPage(webhookApi("discord.com"));

    expect(await sending("discord.com")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Change URL" }));
    expect(screen.getByLabelText("New webhook URL")).toHaveValue("");
  });

  it("saves a URL, then shows its host", async () => {
    const { user, calls } = renderPage(webhookApi());
    expect(await screen.findByText("No Notification Webhook is set.")).toBeInTheDocument();

    await user.type(screen.getByLabelText("Webhook URL"), "https://hooks.slack.com/services/T/B/x");
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(await sending("hooks.slack.com")).toBeInTheDocument();
    const put = calls.find((c) => c.method === "PUT");
    expect(await put!.request.json()).toEqual({ url: "https://hooks.slack.com/services/T/B/x" });
  });

  it("shows a refused URL's error beside the field", async () => {
    const { user } = renderPage(webhookApi());
    const input = await screen.findByLabelText("Webhook URL");

    await user.type(input, "ftp://x");
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(
      await screen.findByText("the Notification Webhook must be an absolute http or https URL"),
    ).toBeInTheDocument();
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveValue("ftp://x");
  });

  it("won't save an empty URL over a set one", async () => {
    const { user, calls } = renderPage(webhookApi("discord.com"));
    await user.click(await screen.findByRole("button", { name: "Change URL" }));

    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(screen.getByLabelText("New webhook URL")).toHaveAttribute("aria-invalid", "true");
    expect(calls.filter((c) => c.method === "PUT")).toHaveLength(0);
  });

  it("turns the webhook off after asking", async () => {
    const { user, calls } = renderPage(webhookApi("discord.com"));
    await sending("discord.com");

    await user.click(screen.getByRole("button", { name: "Turn off" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Turn off the Notification Webhook?",
    });
    expect(calls.filter((c) => c.method === "PUT")).toHaveLength(0);
    await user.click(within(dialog).getByRole("button", { name: "Turn off" }));

    expect(await screen.findByText("No Notification Webhook is set.")).toBeInTheDocument();
    const put = calls.find((c) => c.method === "PUT");
    expect(await put!.request.json()).toEqual({ url: "" });
  });

  it("says when the test message was sent", async () => {
    const { user, calls } = renderPage({
      ...webhookApi("discord.com"),
      "POST /api/v1/notifications/webhook/test": () => status(204),
    });

    await sending("discord.com");
    await user.click(screen.getByRole("button", { name: "Send test message" }));

    expect(await screen.findByRole("status")).toHaveTextContent("Test message sent.");
    expect(calls.filter((c) => c.path === "/api/v1/notifications/webhook/test")).toHaveLength(1);
  });

  it("shows why the test message failed next to the button", async () => {
    const { user } = renderPage({
      ...webhookApi("discord.com"),
      "POST /api/v1/notifications/webhook/test": () =>
        json<ErrorResponse>(
          {
            error:
              "the Notification Webhook failed: discord.com answered 500 Internal Server Error",
          },
          { status: 502 },
        ),
    });

    await sending("discord.com");
    await user.click(screen.getByRole("button", { name: "Send test message" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "the Notification Webhook failed: discord.com answered 500 Internal Server Error",
    );
  });
});
