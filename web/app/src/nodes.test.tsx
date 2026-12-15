import { act, screen, within } from "@testing-library/react";
import { focusManager } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import type { Notification } from "@/api/generated/domain";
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
    renderApp("/nodes", { api: nodesApi([anAppNode({ public_ip: "203.0.113.10" })]) });

    expect(await screen.findByRole("heading", { level: 1, name: "Nodes" })).toBeVisible();
    const table = await screen.findByRole("table", { name: "Nodes" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(1);
    const cells = within(rows[0]!).getAllByRole("cell");
    expect(cells.map((c) => c.textContent)).toEqual([
      "node-1203.0.113.10 · its page is the Overview",
      "App Node",
      "Healthy",
      "CPU 30%",
      "Memory 75%6.0 of 8.0 GiB",
      "Disks25.0 GiB free of 100.0 GiB on /var/lib/docker30.0 GiB free of 40.0 GiB on /",
    ]);
    expect(within(rows[0]!).queryByRole("button")).not.toBeInTheDocument();
    expect(within(rows[0]!).getByRole("link", { name: "node-1" })).toHaveAttribute("href", "/");
    expect(screen.getByText("Healthy", { selector: "p > span" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add Node" })).toBeEnabled();
    expect(
      within(screen.getByRole("main")).getByRole("link", { name: "SSH keys" }),
    ).toHaveAttribute("href", "/ssh-keys");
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
    expect(table).toHaveTextContent(
      "Pantalan can't read this Node.open /proc/meminfo: permission denied",
    );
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
          name: "build-2",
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
      "CPU 50%",
      "Memory 25%1.0 of 4.0 GiB",
      "Disks5.0 GiB free of 100.0 GiB on /",
    ]);
    expect(unreachable).toHaveTextContent(
      "Pantalan can't read this Node.Its Node agent isn't connected",
    );
    expect(within(unreachable!).getByRole("link", { name: "Set up again" })).toHaveAttribute(
      "href",
      "/nodes/b2/setup-again",
    );
    expect(screen.getByText("1 Warning · 1 Can't be reached")).toBeInTheDocument();
    expect(within(ready!).getByText("Disk / has under 10% free")).toBeVisible();
    expect(within(ready!).getByRole("link", { name: "Set up again" })).toHaveAttribute(
      "href",
      "/nodes/b1/setup-again",
    );
    expect(within(table).queryByRole("button")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add Node" })).toBeEnabled(); // App Nodes have no limit
  });

  it("names each Node by its Node name, an added one with its address beneath", async () => {
    renderApp("/nodes", {
      api: nodesApi([
        anAppNode({ name: "web" }),
        anAddedNode({ name: "builder", address: "10.0.0.5" }),
      ]),
    });

    const table = await screen.findByRole("table", { name: "Nodes" });
    const [app, added] = within(table).getAllByRole("row").slice(1);
    expect(within(app!).getByRole("link", { name: "web" })).toHaveAttribute("href", "/");
    expect(within(added!).getByRole("link", { name: "builder" })).toHaveAttribute(
      "href",
      "/nodes/b1",
    );
    expect(within(added!).getAllByRole("cell")[0]).toHaveTextContent("builder10.0.0.5");
  });

  it("shows a Node being set up as setting up, linking to its setup log", async () => {
    renderApp("/nodes", {
      api: nodesApi([
        anAppNode(),
        {
          id: "b1",
          role: "build",
          name: "10.0.0.5",
          hostname: "",
          address: "10.0.0.5",
          status: { level: "setting_up", reasons: ["Setting up"] },
        },
      ]),
    });

    const table = await screen.findByRole("table", { name: "Nodes" });
    const row = within(table).getAllByRole("row")[2]!;
    expect(within(row).getByText("Setting up")).toBeInTheDocument();
    expect(within(row).getByText("named by its hostname once set up")).toBeInTheDocument();
    expect(row).toHaveTextContent("Being set up. Open it to follow the setup log.");
    expect(within(row).getAllByRole("link")).toHaveLength(1);
    expect(within(row).getByRole("link", { name: "10.0.0.5" })).toHaveAttribute(
      "href",
      "/nodes/b1/setup",
    );
    expect(screen.getByText("1 Setting up")).toBeInTheDocument();
  });

  it("says why the Nodes can't be read, and reads them again when asked", async () => {
    let fail = true;
    const { user } = renderApp("/nodes", {
      api: {
        "GET /api/v1/nodes": () =>
          fail
            ? json({ error: "internal error" }, { status: 500 })
            : json<NodeListItem[]>([anAppNode()]),
      },
    });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't read the Nodes. Pantalan answered “internal error”; its log says why: journalctl -u pantalan. This page tries again every 5 s.",
    );
    expect(screen.queryByRole("button", { name: "Add Node" })).not.toBeInTheDocument();
    fail = false;
    await user.click(screen.getByRole("button", { name: "Try again now" }));

    expect(await screen.findByRole("table", { name: "Nodes" })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("keeps the last readings when the Nodes can't be read again, saying they are from then", async () => {
    let fail = false;
    renderApp("/nodes", {
      api: {
        "GET /api/v1/nodes": () =>
          fail
            ? json({ error: "internal error" }, { status: 500 })
            : json<NodeListItem[]>([anAppNode()]),
      },
    });
    await screen.findByRole("table", { name: "Nodes" });

    fail = true;
    act(() => focusManager.setFocused(true)); // refetch now, as the next poll would
    act(() => focusManager.setFocused(undefined));

    const banner = await screen.findByText(/^Couldn't read the Nodes since \d\d:\d\d:\d\d, so/);
    expect(banner).toHaveTextContent(
      /so what this page shows is from then\. Pantalan answered “internal error”/,
    );
    expect(banner.closest("[role=status]")).not.toBeNull();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByText(/^Last read \d\d:\d\d:\d\d · Healthy$/)).toBeInTheDocument();
    expect(screen.getByRole("table", { name: "Nodes" })).toBeInTheDocument();
  });

  it("says when the Dashboard can't reach Pantalan at all", async () => {
    renderApp("/nodes", {
      api: {
        "GET /api/v1/nodes": () => {
          throw new TypeError("Failed to fetch");
        },
      },
    });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't read the Nodes. The Dashboard can't reach Pantalan: check that it is running.",
    );
  });

  it("shows how the last Build Node setup failed while there is no Build Node", async () => {
    renderApp("/nodes", {
      api: {
        ...nodesApi(),
        "GET /api/v1/notifications": () =>
          json<Notification[]>([
            {
              id: "n1",
              kind: "node_setup_failed",
              subject: { id: "b1", name: "10.0.0.5", project_id: "", project_name: "" },
              message:
                "Setting up 10.0.0.5 as a Build Node failed while signing in: 10.0.0.5:22 refused Pantalan's key for root",
              created_at: new Date().toISOString(),
              seen: true,
            },
          ]),
      },
    });

    const note = await screen.findByRole("region", { name: "No Build Node" });
    expect(
      await within(note).findByText(
        /^Setting up 10\.0\.0\.5 as a Build Node failed while signing in/,
      ),
    ).toBeInTheDocument();
    expect(within(note).getByRole("link", { name: "Setup log" })).toHaveAttribute(
      "href",
      "/nodes/b1/setup",
    );
    expect(
      within(note)
        .getAllByRole("listitem")
        .map((li) => li.textContent),
    ).toEqual([
      "Debian or Ubuntu",
      "The same CPU architecture as the Node Pantalan is installed on",
      "SSH sign-in as root, or as a user who can sudo without a password",
    ]);
  });

  it("tells a screen reader when a Node's level changes", async () => {
    let level: "ok" | "warn" = "ok";
    renderApp("/nodes", {
      api: {
        "GET /api/v1/nodes": () =>
          json<NodeListItem[]>([
            anAppNode({
              status: {
                level,
                reasons: [level === "ok" ? "Healthy" : "Memory under 10% available"],
              },
            }),
          ]),
      },
    });
    await screen.findByRole("table", { name: "Nodes" });

    level = "warn";
    act(() => focusManager.setFocused(true));
    act(() => focusManager.setFocused(undefined));

    expect(await screen.findByText("node-1 is now Warning.")).toHaveAttribute("role", "status");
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
