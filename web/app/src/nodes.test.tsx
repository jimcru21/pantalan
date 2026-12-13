import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { NodeListItem } from "@/api/generated/httpapi";
import { json } from "@/test/network";
import { anAddedNode, anAppNode, overviewApi } from "@/test/node-fixtures";

const GiB = 1024 ** 3;
import { renderApp } from "@/test/render";

const nodesApi = (nodes: NodeListItem[] = [anAppNode()]) => ({
  "GET /api/v1/nodes": () => json<NodeListItem[]>(nodes),
});

describe("the Nodes page", () => {
  it("lists the Node Pantalan is installed on with its role, status and current CPU, memory and disk", async () => {
    renderApp("/nodes", { api: nodesApi() });

    expect(await screen.findByRole("heading", { level: 1, name: "Nodes" })).toBeVisible();
    const table = await screen.findByRole("table", { name: "Nodes" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(1);
    const cells = within(rows[0]!).getAllByRole("cell");
    expect(cells.map((c) => c.textContent)).toEqual([
      "node-1",
      "App Node",
      expect.stringContaining("Healthy"),
      "30%",
      "75%6.0 of 8.0 GiB",
      "/var/lib/docker25.0 GiB free of 100.0 GiB/30.0 GiB free of 40.0 GiB",
    ]);
    expect(within(rows[0]!).getByRole("button", { name: "Status: Healthy" })).toBeInTheDocument();
  });

  it("offers no way to remove the Node Pantalan is installed on", async () => {
    renderApp("/nodes", { api: nodesApi() });

    await screen.findByRole("table", { name: "Nodes" });
    expect(screen.queryByRole("button", { name: /remove/i })).not.toBeInTheDocument();
  });

  it("shows a Node without a host reading as unavailable", async () => {
    renderApp("/nodes", {
      api: nodesApi([
        anAppNode({
          status: { level: "off", reasons: ["No host reading yet"] },
          host: undefined,
          host_error: "open /proc/meminfo: permission denied",
        }),
      ]),
    });

    const table = await screen.findByRole("table", { name: "Nodes" });
    expect(within(table).getByText("node-1")).toBeInTheDocument();
    expect(table).toHaveTextContent("Unavailable: open /proc/meminfo: permission denied");
  });

  it("shows an added Node's status and current CPU, memory and disk, and can't be reached while its Node agent isn't connected", async () => {
    renderApp("/nodes", {
      api: nodesApi([
        anAppNode(),
        anAddedNode({
          status: { level: "warn", reasons: ["Disk / has under 10% free"] },
          host: {
            hostname: "build-1",
            os: "",
            uptime_seconds: 0,
            load: [0, 0, 0],
            cpu: { ratio: 0.5, history: [] },
            memory: {
              total: 4 * GiB,
              available: 3 * GiB,
              used: 1 * GiB,
              swap_total: 0,
              swap_used: 0,
              history: [],
            },
            disks: [{ path: "/", total: 100 * GiB, free: 5 * GiB }],
          },
        }),
        {
          id: "b2",
          role: "build",
          hostname: "build-2",
          status: { level: "unreachable", reasons: ["Its Node agent isn't connected"] },
        },
      ]),
    });

    const table = await screen.findByRole("table", { name: "Nodes" });
    const [, ready, unreachable] = within(table).getAllByRole("row").slice(1);
    expect(
      within(ready!)
        .getAllByRole("cell")
        .map((c) => c.textContent),
    ).toEqual([
      "build-1",
      "Build Node",
      expect.stringContaining("Disk / has under 10% free"),
      "50%",
      "25%1.0 of 4.0 GiB",
      "/5.0 GiB free of 100.0 GiB",
    ]);
    expect(
      within(ready!).getByRole("button", { name: "Status: Warning. Disk / has under 10% free" }),
    ).toBeInTheDocument();
    expect(
      within(unreachable!).getByRole("button", {
        name: "Status: Can't be reached. Its Node agent isn't connected",
      }),
    ).toBeInTheDocument();
  });

  it("is reachable from the Dashboard's navigation", async () => {
    const { user } = renderApp("/", { api: { ...overviewApi(), ...nodesApi() } });
    expect(await screen.findByRole("heading", { name: "Overview" })).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "Nodes" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Nodes" })).toBeVisible();
    expect(window.location.pathname).toBe("/nodes");
    expect(screen.getByRole("link", { name: "Nodes" })).toHaveAttribute("aria-current", "page");
  });
});
