import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Project } from "@/api/generated/domain";
import type { Node, NodeDockerInfo } from "@/api/generated/httpapi";
import { anAppListItem, appsListApi } from "@/test/app-fixtures";
import { deploymentsServer } from "@/test/deployment-fixtures";
import { aDeployment, aDomain, anApp, aProject } from "@/test/fixtures";
import { json } from "@/test/network";
import { aDockerInfo, aNode, overviewApi } from "@/test/node-fixtures";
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

    await user.click(within(attention).getByRole("button", { name: "Redeploy this commit" }));
    expect(
      await screen.findByRole("heading", { level: 1, name: "Deployment dep-1" }),
    ).toBeInTheDocument();

    window.history.replaceState(null, "", "/");
    Object.assign(api, appsListApi([{ ...billing, latest_deployment: { ...failed, commit: "" } }]));
    reload();
    await within(await block()).findByText(/storefront/);
    expect(screen.queryByRole("button", { name: /Redeploy/ })).not.toBeInTheDocument();
  });

  it("lists each of the Node's status reasons when its level is not ok", async () => {
    const reasons = ["Disk / has under 10% free", "Container web is unhealthy"];
    const { user } = renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/node": () => json<Node>(aNode({ status: { level: "warn", reasons } })),
        "GET /api/v1/node/docker": () => json<NodeDockerInfo>(aDockerInfo()),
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

    // A full disk's fix: the Docker tab, with its disk usage.
    expect(within(rows[1]!).queryByRole("link")).not.toBeInTheDocument();
    await user.click(within(rows[0]!).getByRole("link", { name: "Open Docker disk usage" }));
    expect(await screen.findByRole("tab", { name: "Docker" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(await screen.findByRole("region", { name: "Disk usage" })).toBeInTheDocument();
    expect(window.location.pathname + window.location.search + window.location.hash).toBe(
      "/nodes/node/inventory?tab=docker#disk-usage",
    );
    expect(document.getElementById("disk-usage")).toHaveFocus();
  });
  it("lists a Domain that's on whose Certificate failed, linking its App's Domains, and retries it", async () => {
    const bad = aDomain({
      hostname: "shop.example.com",
      certificate: { status: "failed", error: "DNS problem: NXDOMAIN" },
    });
    const off = aDomain({
      hostname: "old.example.com",
      enabled: false,
      certificate: { status: "failed", error: "ignored" },
    });
    const { user, calls } = renderApp("/", {
      api: {
        ...overviewApi(),
        ...appsListApi([anAppListItem({ id: "app7", name: "shop", domains: [bad, off] })]),
        "POST /api/v1/apps/app7/domains/shop.example.com/certificate/retry": () =>
          json(anApp({ id: "app7", domains: [{ ...bad, certificate: { status: "pending" } }] })),
      },
    });

    const attention = await block();
    const rows = within(attention).getAllByRole("listitem");
    expect(rows).toHaveLength(1);
    expect(rows[0]).toHaveTextContent(
      "Certificate failedshop couldn't get a Certificate for shop.example.com. Its DNS doesn't point at this Node yet.DNS problem: NXDOMAIN",
    );
    expect(within(rows[0]!).getByRole("link", { name: "shop" })).toHaveAttribute(
      "href",
      "/apps/app7/domains",
    );

    await user.click(within(rows[0]!).getByRole("button", { name: "Retry now: shop.example.com" }));
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7/domains/shop.example.com/certificate/retry",
    ]);
  });

  it("is not rendered when nothing needs attention", async () => {
    renderApp("/", { api: { ...overviewApi(), ...appsListApi([anAppListItem()]) } });

    await screen.findByRole("button", { name: "Status: Healthy" });
    await screen.findByRole("region", { name: "Apps" });
    expect(screen.queryByRole("region", { name: "Needs attention" })).not.toBeInTheDocument();
  });
});
