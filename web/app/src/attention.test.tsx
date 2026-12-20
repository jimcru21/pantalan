import { focusManager } from "@tanstack/react-query";
import { act, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Project } from "@/api/generated/domain";
import type { Node, NodeUsage } from "@/api/generated/httpapi";
import { anAppListItem, appsListApi } from "@/test/app-fixtures";
import { deploymentsServer } from "@/test/deployment-fixtures";
import { aDeployment, aDomain, anApp, aProject } from "@/test/fixtures";
import { json } from "@/test/network";
import { aNode, overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString();

const failed = aDeployment({
  id: "dep-bad",
  app_id: "app7",
  status: "failed",
  error: "build: exit status 1",
  created_at: minutesAgo(14),
  finished_at: minutesAgo(12),
});
const billing = anAppListItem({
  id: "app7",
  project_id: "p2",
  name: "billing-worker",
  latest_deployment: failed,
});
const live = aDeployment({ id: "dep-live", app_id: "app7", status: "live" });

const block = () => screen.findByRole("region", { name: "Needs attention" });

const incidentApp = {
  ...billing,
  latest_deployment: { ...failed, error: "fetch source: repository unavailable" },
  domains: [
    aDomain({
      hostname: "shop.example.com",
      certificate: { status: "failed", error: "DNS problem: NXDOMAIN" },
    }),
  ],
};

describe("the Overview's needs-attention block", () => {
  it("lists an App whose latest Deployment failed, with its Project, error and age", async () => {
    renderApp("/", {
      api: {
        ...overviewApi(),
        ...appsListApi([anAppListItem(), billing]),
        "GET /api/v1/projects": () =>
          json<Project[]>([aProject(), aProject({ id: "p2", name: "storefront" })]),
      },
    });

    const attention = await block();
    expect(
      within(attention).getByRole("heading", { name: "1 thing needs attention" }),
    ).toBeInTheDocument();
    const rows = within(attention).getAllByRole("listitem");
    expect(rows).toHaveLength(1);
    expect(await within(rows[0]!).findByText(/storefront/)).toBeInTheDocument();
    expect(rows[0]).toHaveTextContent(
      "billing-worker in storefront failed to deploy 12m ago. The build failed: its Deployment Log shows which step.",
    );
    // The raw error, under the plain words.
    expect(within(rows[0]!).getByText("build: exit status 1")).toHaveClass("font-mono");
    expect(attention).not.toHaveTextContent("hello");
  });

  it("says the previous Deployment is still live only while the App runs, asking for no Deployments", async () => {
    const api = {
      ...overviewApi(),
      ...appsListApi([billing]),
      "GET /api/v1/projects": () => json<Project[]>([aProject({ id: "p2", name: "storefront" })]),
    };
    const { reload, calls } = renderApp("/", { api });
    expect(await within(await block()).findByText(/still live/)).toHaveTextContent(
      "The previous Deployment is still live.",
    );

    Object.assign(api, appsListApi([{ ...billing, state: "failed" }]));
    reload();
    const attention = await block();
    await within(attention).findByText(/storefront/);
    expect(attention).not.toHaveTextContent("still live");
    expect(calls.filter((c) => c.path.endsWith("/deployments"))).toEqual([]);
  });

  it("leaves out a stopped App whose newer Deployment failed", async () => {
    renderApp("/", {
      api: {
        ...overviewApi(),
        ...appsListApi([{ ...billing, state: "stopped" }]),
        "GET /api/v1/node": () =>
          json<Node>(aNode({ status: { level: "warn", reasons: ["Disk / has under 10% free"] } })),
      },
    });

    const attention = await block();
    expect(within(attention).getAllByRole("listitem")).toHaveLength(1);
    expect(attention).not.toHaveTextContent("billing-worker");
  });

  it("opens the failed Deployment's log, and offers Redeploy when it resolved a commit", async () => {
    const server = deploymentsServer(
      anApp({ id: "app7", project_id: "p2", name: "billing-worker" }),
      [live, failed],
    );
    // The server's own handlers, so a redeploy's new Deployment is readable.
    const api = Object.assign(server.api, {
      ...overviewApi(),
      ...appsListApi([billing]),
      "GET /api/v1/projects": () => json<Project[]>([aProject({ id: "p2", name: "storefront" })]),
    });
    const { user, reload } = renderApp("/", { api });

    const attention = await block();
    await user.click(within(attention).getByRole("button", { name: "View Deployment Log" }));
    const dialog = await screen.findByRole("dialog", { name: /Deployment dep-bad/ });
    expect(within(dialog).getByRole("log", { name: "Deployment Log" })).toBeInTheDocument();
    await user.click(within(dialog).getAllByRole("button", { name: "Close" })[0]!);

    await user.click(within(attention).getByRole("button", { name: "Retry failed Deployment" }));
    expect(
      await screen.findByRole("heading", { level: 1, name: "Deployment dep-1" }),
    ).toBeInTheDocument();

    window.history.replaceState(null, "", "/");
    Object.assign(api, appsListApi([{ ...billing, latest_deployment: { ...failed, commit: "" } }]));
    reload();
    await within(await block()).findByText(/storefront/);
    expect(
      screen.queryByRole("button", { name: "Retry failed Deployment" }),
    ).not.toBeInTheDocument();
  });

  it("lists each of the Node's status reasons when its level is not ok", async () => {
    const reasons = ["Disk / has under 10% free", "Container web is unhealthy"];
    const { user } = renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/node": () => json<Node>(aNode({ status: { level: "warn", reasons } })),
        "GET /api/v1/node/usage": () =>
          json<NodeUsage>({
            range: "1h",
            step_seconds: 60,
            buckets: [
              {
                at: minutesAgo(1),
                cpu: null,
                memory_used: null,
                memory_total: null,
                load1: null,
                disks: [{ path: "/", used: 95, total: 100 }],
              },
            ],
          }),
      },
    });

    const attention = await block();
    expect(
      within(attention).getByRole("heading", { name: "2 things need attention" }),
    ).toBeInTheDocument();
    const rows = within(attention).getAllByRole("listitem");
    expect(rows.map((r) => r.textContent)).toEqual([
      expect.stringContaining(reasons[0]!),
      expect.stringContaining(reasons[1]!),
    ]);

    expect(within(rows[1]!).getByRole("link", { name: "View container" })).toHaveAttribute(
      "href",
      "/nodes/node/inventory?q=web&state=trouble",
    );
    await user.click(within(rows[0]!).getByRole("link", { name: "View disk usage" }));
    expect(await screen.findByRole("tab", { name: "Usage" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await screen.findByRole("heading", { name: "Disk /" });
    expect(window.location.pathname + window.location.search + window.location.hash).toBe(
      "/nodes/node/inventory?tab=usage#disk-%2F",
    );
    expect(document.getElementById("disk-/")).toHaveFocus();
  });
  it("links to the Serving Node's DNS target and keeps a focused receipt across retry outcomes", async () => {
    const bad = aDomain({
      hostname: "shop.example.com",
      certificate: { status: "failed", error: "DNS problem: NXDOMAIN" },
    });
    const off = aDomain({
      hostname: "old.example.com",
      enabled: false,
      certificate: { status: "failed", error: "ignored" },
    });
    let current = bad;
    const { user, calls } = renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/apps": () =>
          json([anAppListItem({ id: "app7", name: "shop", domains: [current, off] })]),
        "POST /api/v1/apps/app7/domains/shop.example.com/certificate/retry": () => {
          current = { ...bad, certificate: { status: "pending" } };
          return json(anApp({ id: "app7", domains: [current] }));
        },
      },
    });

    const attention = await block();
    const rows = within(attention).getAllByRole("listitem");
    expect(rows).toHaveLength(1);
    expect(rows[0]).toHaveTextContent("shop couldn't get a Certificate for shop.example.com.");
    expect(
      within(rows[0]!).getByRole("link", { name: "Check the expected DNS target" }),
    ).toHaveAttribute("href", "/apps/app7/domains#dns-target");

    within(rows[0]!).getByRole("button", { name: "Retry Certificate: shop.example.com" }).focus();
    await user.keyboard("{Enter}");
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7/domains/shop.example.com/certificate/retry",
    ]);
    const results = within(await screen.findByRole("region", { name: "Certificate retries" }));
    expect(await results.findByText(/Waiting for a Certificate/)).toHaveFocus();
    expect(screen.queryByRole("region", { name: "Needs attention" })).not.toBeInTheDocument();

    current = { ...bad, certificate: { status: "issued" } };
    act(() => focusManager.setFocused(true));
    act(() => focusManager.setFocused(undefined));
    expect(await results.findByText(/Certificate issued/)).toHaveFocus();
  });

  it("tells the Admin to wait rather than retry after a rate limit", async () => {
    const rateLimited = aDomain({
      certificate: { status: "failed", error: "rateLimited: too many requests" },
    });
    renderApp("/", {
      api: { ...overviewApi(), ...appsListApi([anAppListItem({ domains: [rateLimited] })]) },
    });
    const attention = within(await block());
    expect(attention.getByText(/Wait for its automatic retry/)).toBeVisible();
    expect(attention.queryByRole("button", { name: /Retry Certificate/ })).not.toBeInTheDocument();
  });

  it("announces incident changes even when the count stays the same, not when a read merely fails", async () => {
    let current: typeof billing | null = billing;
    let unreadable = false;
    renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/apps": () =>
          unreadable
            ? json({ error: "Read failed" }, { status: 500 })
            : json(current ? [current] : []),
        "GET /api/v1/node": () =>
          json<Node>(aNode({ status: { level: "off", reasons: ["No Node information yet"] } })),
      },
    });
    const attention = within(await block());
    await attention.findByRole("heading", { name: "1 thing needs attention" });
    expect(attention.queryByText(/No Node information yet/)).not.toBeInTheDocument();

    const update = screen.getByRole("status", { name: "Attention updates" });
    const poll = () => {
      act(() => focusManager.setFocused(true));
      act(() => focusManager.setFocused(undefined));
    };
    current = { ...billing, id: "worker2", name: "mail-worker" };
    poll();
    await within(update).findByText(
      /New issue: mail-worker Deployment\. No longer listed: billing-worker Deployment\./,
    );

    unreadable = true;
    poll();
    await attention.findByRole("heading", { name: "Last known issues" });
    expect(update).toHaveTextContent(/New issue: mail-worker Deployment/);

    unreadable = false;
    current = null;
    poll();
    await within(update).findByText(/^No longer listed: mail-worker Deployment\.$/);
    expect(screen.queryByRole("region", { name: "Needs attention" })).not.toBeInTheDocument();
  });

  it.each([
    { level: "down", reason: "Docker unreachable: connection refused", leads: true },
    { level: "warn", reason: "Memory has under 10% available", leads: false },
  ] as const)(
    "ranks a $level Node against App recovery actions",
    async ({ level, reason, leads }) => {
      renderApp("/", {
        api: {
          ...overviewApi(),
          ...appsListApi([incidentApp]),
          "GET /api/v1/node": () => json<Node>(aNode({ status: { level, reasons: [reason] } })),
        },
      });

      const attention = await block();
      await within(attention).findByRole("heading", { name: "3 things need attention" });
      const rows = within(attention).getAllByRole("listitem");
      expect(rows[leads ? 0 : 2]).toHaveTextContent(reason);
      expect(
        within(rows[leads ? 1 : 0]!).getByRole("button", { name: "Retry failed Deployment" }),
      ).toBeInTheDocument();
      expect(
        within(rows[leads ? 2 : 1]!).getByRole("button", {
          name: "Retry Certificate: shop.example.com",
        }),
      ).toBeInTheDocument();
    },
  );

  it.each(["Node", "Apps", "both"] as const)(
    "marks only stale sources and pauses their App recovery actions when %s cannot be read",
    async (source) => {
      let fail = false;
      const api = {
        ...overviewApi(),
        "GET /api/v1/node": () =>
          fail && source !== "Apps"
            ? json({ error: "Node unavailable" }, { status: 500 })
            : json<Node>(aNode({ status: { level: "down", reasons: ["Docker unreachable"] } })),
        "GET /api/v1/apps": () =>
          fail && source !== "Node"
            ? json({ error: "App list unavailable" }, { status: 500 })
            : json([incidentApp]),
      };
      const { user } = renderApp("/", { api });
      const attention = await block();
      await within(attention).findByRole("heading", { name: "3 things need attention" });

      fail = true;
      act(() => focusManager.setFocused(true));
      act(() => focusManager.setFocused(undefined));
      const nodeStale = source !== "Apps";
      const appsStale = source !== "Node";
      const notice = await screen.findByRole("button", {
        name: source === "both" ? "Try both again now" : "Try again now",
      });
      const row = within(attention);
      if (nodeStale) {
        expect(await row.findByText(/^Node last read at /)).toBeInTheDocument();
      } else {
        expect(row.queryByText(/^Node last read at /)).not.toBeInTheDocument();
      }
      if (appsStale) {
        expect(await row.findAllByText(/^Apps last read at /)).toHaveLength(2);
        expect(row.getByText(/was still live at the last reading/)).toBeInTheDocument();
        expect(row.queryByRole("button", { name: "Change the Source" })).not.toBeInTheDocument();
        expect(
          row.queryByRole("button", { name: "Retry failed Deployment" }),
        ).not.toBeInTheDocument();
        expect(
          row.queryByRole("button", { name: "Retry Certificate: shop.example.com" }),
        ).not.toBeInTheDocument();
      } else {
        expect(row.queryByText(/^Apps last read at /)).not.toBeInTheDocument();
        expect(row.getByRole("button", { name: "Retry failed Deployment" })).toBeVisible();
        expect(row.getAllByRole("listitem")[2]).toHaveTextContent("Docker unreachable");
      }
      expect(row.getByRole("button", { name: "View Deployment Log" })).toBeVisible();
      expect(
        within(row.getByRole("button", { name: "View Deployment Log" }).closest("li")!).getByRole(
          "link",
          { name: "billing-worker" },
        ),
      ).toHaveAttribute("href", "/apps/app7");
      if (source === "both") {
        expect(row.getByRole("heading", { name: "Last known issues" })).toBeVisible();
      }

      fail = false;
      await user.click(notice);
      await row.findByRole("heading", { name: "3 things need attention" });
      expect(
        row.getByRole("button", { name: "Retry Certificate: shop.example.com" }),
      ).toBeVisible();
      expect(row.getAllByRole("listitem")[0]).toHaveTextContent("Docker unreachable");
    },
  );

  it("is not rendered when nothing needs attention", async () => {
    renderApp("/", { api: { ...overviewApi(), ...appsListApi([anAppListItem()]) } });

    await screen.findByRole("button", { name: "Status: Healthy" });
    await screen.findByRole("region", { name: "Apps" });
    expect(screen.queryByRole("region", { name: "Needs attention" })).not.toBeInTheDocument();
  });
});
