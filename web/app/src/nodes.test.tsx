import { act, screen, waitFor, within } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { focusManager } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import type { ImageCleanup, LocalImageInventory, Notification } from "@/api/generated/domain";
import type { DeleteLocalImage, NodeListItem, SetImageCleanup } from "@/api/generated/httpapi";
import { json, status as emptyResponse } from "@/test/network";
import { anAddedNode, anAppNode, imageCleanupApi, overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const GiB = 1024 ** 3;

const nodesApi = (nodes: NodeListItem[] = [anAppNode()]) => ({
  ...imageCleanupApi,
  "GET /api/v1/nodes": () => json<NodeListItem[]>(nodes),
});

describe("the Nodes page", () => {
  it("saves the shared cleanup switch and shows each Node's last outcome", async () => {
    const path = "/api/v1/nodes/image-cleanup";
    const at = "2026-12-22T03:04:05Z";
    const outcomes: ImageCleanup["outcomes"] = {
      node: { at, status: "completed", removed: 1 },
      a1: { at, status: "skipped", reason: "The Node is busy", removed: 0 },
      b1: { at, status: "failed", reason: "Docker inspection failed", removed: 0 },
    };
    let enabled = false;
    const { user, reload } = renderApp("/nodes", {
      api: {
        ...nodesApi([
          anAppNode(),
          anAddedNode({ id: "a1", name: "extra-app", role: "app" }),
          anAddedNode(),
        ]),
        [`GET ${path}`]: () => json<ImageCleanup>({ enabled, outcomes }),
        [`PUT ${path}`]: async (request) => {
          const setting: SetImageCleanup = await request.json();
          if (setting.enabled === undefined) throw new Error("Missing cleanup setting");
          enabled = setting.enabled;
          return json<ImageCleanup>({ enabled, outcomes });
        },
      },
    });

    const label = "Automatic Local image cleanup";
    const control = await screen.findByRole("switch", { name: label });
    expect(control).not.toBeChecked();
    expect(control).toHaveAccessibleDescription(/seven days/);
    let approve = false;
    const agent = createAgent({ allow: (step) => !step.confirm || approve });
    expect(agent.snapshot().some((entry) => entry.label === label && !entry.offPage)).toBe(true);
    expect(
      (await agent.act({ steps: [{ ref: label, action: "setChecked", args: [true] }] })).ok,
    ).toBe(false);
    expect(enabled).toBe(false);

    control.focus();
    await user.keyboard(" ");
    await waitFor(() => expect(control).toBeChecked());
    reload();
    expect(await screen.findByRole("switch", { name: label })).toBeChecked();

    const table = await screen.findByRole("table", { name: "Nodes" });
    const [first, app, build] = within(table).getAllByRole("row").slice(1);
    expect(first).toHaveTextContent("1 image removed");
    expect(first?.querySelector("time")).toHaveAttribute("datetime", at);
    expect(app).toHaveTextContent("Skipped");
    expect(app).toHaveTextContent("The Node is busy");
    expect(build).toHaveTextContent("Failed");
    expect(build).toHaveTextContent("Docker inspection failed");

    approve = true;
    expect(
      (await agent.act({ steps: [{ ref: label, action: "setChecked", args: [false] }] })).ok,
    ).toBe(true);
    await waitFor(() => expect(screen.getByRole("switch", { name: label })).not.toBeChecked());
  });

  it("opens the selected Node's Local images and shows all tags, sizes and blocking reasons", async () => {
    const id = `sha256:${"a".repeat(64)}`;
    const { user } = renderApp("/nodes", {
      api: {
        ...nodesApi([
          anAppNode(),
          anAddedNode({ id: "a1", name: "extra-app", role: "app" }),
          anAddedNode(),
        ]),
        "GET /api/v1/nodes/b1/images": () =>
          json<LocalImageInventory>({
            node_name: "build-1",
            images: [
              {
                id,
                tags: ["worker:latest", "worker:stable"],
                size_bytes: 32 * 2 ** 20,
                blocked_by: "container",
              },
              {
                id: `sha256:${"b".repeat(64)}`,
                tags: [],
                size_bytes: 1024,
                blocked_by: "deployment",
              },
              { id: `sha256:${"c".repeat(64)}`, tags: ["base:latest"], size_bytes: 0 },
              {
                id: `sha256:${"d".repeat(64)}`,
                tags: [],
                size_bytes: 1024,
                blocked_by: "unresolved-image-mount",
              },
            ],
          }),
      },
    });

    expect(await screen.findByRole("link", { name: "Images on node-1" })).toHaveAttribute(
      "href",
      "/nodes/node/images",
    );
    expect(screen.getByRole("link", { name: "Images on extra-app" })).toHaveAttribute(
      "href",
      "/nodes/a1/images",
    );
    screen.getByRole("link", { name: "Images on build-1" }).focus();
    await user.keyboard("{Enter}");

    const table = await screen.findByRole("table", { name: "Local images" });
    const [used, needed, eligible, unknownMount] = within(table).getAllByRole("row").slice(1);
    expect(used).toHaveTextContent(id);
    expect(used).toHaveTextContent("worker:latest");
    expect(used).toHaveTextContent("worker:stable");
    expect(used).toHaveTextContent("32.0 MiB");
    expect(used).toHaveTextContent("Referenced by a container");
    expect(needed).toHaveTextContent("Untagged");
    expect(needed).toHaveTextContent("Needed by a Deployment");
    expect(eligible).toHaveTextContent("Eligible");
    expect(within(used!).queryByRole("button")).not.toBeInTheDocument();
    expect(within(needed!).queryByRole("button")).not.toBeInTheDocument();
    expect(within(eligible!).getByRole("button", { name: /Delete/ })).toBeVisible();
    expect(unknownMount).toHaveTextContent("Docker cannot identify which image a container mounts");
    expect(within(unknownMount!).queryByRole("button")).not.toBeInTheDocument();
  });

  it("warns before deleting a retained image and acknowledges the rollback loss on confirmation", async () => {
    const id = `sha256:${"a".repeat(64)}`;
    let deleted = false;
    const { user, calls } = renderApp("/nodes/node/images", {
      api: {
        "GET /api/v1/nodes/node/images": () =>
          json<LocalImageInventory>({
            node_name: "node-1",
            images: deleted ? [] : [{ id, tags: [], size_bytes: 0, image_retained: true }],
          }),
        [`DELETE /api/v1/nodes/node/images/${encodeURIComponent(id)}`]: () => {
          deleted = true;
          return new Response(null, { status: 204 });
        },
      },
    });

    expect(await screen.findByText("Retained for rollback")).toBeVisible();
    await user.click(screen.getByRole("button", { name: `Delete image ${id}` }));
    const dialog = await screen.findByRole("dialog", { name: "Delete Local image?" });
    expect(dialog).toHaveAccessibleDescription(/may make rollback to this image unavailable/);
    expect(calls.some(({ method }) => method === "DELETE")).toBe(false);
    await user.click(within(dialog).getByRole("button", { name: "Delete Local image" }));
    expect(await screen.findByText("No Local images on this Node.")).toBeVisible();
    const request = calls.find(({ method }) => method === "DELETE")?.request;
    await expect(request?.json()).resolves.toEqual({ tags: [], allow_rollback_loss: true });
  });

  it("confirms the displayed Node, ID and tags, then refreshes after stale and successful deletion", async () => {
    const id = `sha256:${"a".repeat(64)}`;
    let tags = ["worker:latest", "worker:stable"];
    let deleted = false;
    const confirmations: DeleteLocalImage[] = [];
    const { user } = renderApp("/nodes/b1/images", {
      api: {
        "GET /api/v1/nodes/b1/images": () =>
          json<LocalImageInventory>({
            node_name: "build-1",
            images: deleted ? [] : [{ id, tags, size_bytes: 0 }],
          }),
        [`DELETE /api/v1/nodes/b1/images/${encodeURIComponent(id)}`]: async (request) => {
          const body: DeleteLocalImage = await request.json();
          confirmations.push(body);
          if (confirmations.length === 1) {
            tags = ["worker:new"];
            return json(
              { error: "The tags changed; reload the inventory and confirm again" },
              { status: 409 },
            );
          }
          deleted = true;
          return emptyResponse(204);
        },
      },
    });

    const opener = await screen.findByRole("button", { name: `Delete image ${id}` });
    opener.focus();
    await user.keyboard("{Enter}");
    let dialog = screen.getByRole("dialog", { name: "Delete Local image?" });
    expect(dialog).toHaveTextContent("build-1");
    expect(dialog).toHaveTextContent(id);
    expect(dialog).toHaveTextContent("worker:latest");
    expect(dialog).toHaveTextContent("worker:stable");
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(confirmations).toEqual([]);

    await user.click(opener);
    dialog = screen.getByRole("dialog", { name: "Delete Local image?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete Local image" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("confirm again");
    expect(within(dialog).getByRole("button", { name: "Delete Local image" })).toBeDisabled();
    expect(confirmations).toEqual([{ tags: ["worker:latest", "worker:stable"] }]);
    await user.click(within(dialog).getByRole("button", { name: "Close" }));
    await user.click(await screen.findByRole("button", { name: `Delete image ${id}` }));
    dialog = screen.getByRole("dialog", { name: "Delete Local image?" });
    expect(dialog).toHaveTextContent("worker:new");
    await user.click(within(dialog).getByRole("button", { name: "Delete Local image" }));
    expect(await screen.findByText("No Local images on this Node.")).toBeVisible();
    expect(confirmations).toEqual([
      { tags: ["worker:latest", "worker:stable"] },
      { tags: ["worker:new"] },
    ]);
  });

  it("still shows why deletion failed after dismissing the pending confirmation", async () => {
    const id = `sha256:${"a".repeat(64)}`;
    const { promise, resolve } = Promise.withResolvers<Response>();
    const { user } = renderApp("/nodes/b1/images", {
      api: {
        "GET /api/v1/nodes/b1/images": () =>
          json<LocalImageInventory>({
            node_name: "build-1",
            images: [{ id, tags: [], size_bytes: 0 }],
          }),
        [`DELETE /api/v1/nodes/b1/images/${encodeURIComponent(id)}`]: () => promise,
      },
    });

    await user.click(await screen.findByRole("button", { name: `Delete image ${id}` }));
    const dialog = screen.getByRole("dialog", { name: "Delete Local image?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete Local image" }));
    expect(await within(dialog).findByRole("button", { name: /Deleting…/ })).toBeDisabled();
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(dialog).not.toBeVisible();
    resolve(json({ error: "Docker would not remove the image" }, { status: 409 }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Docker would not remove the image");
  });

  it("distinguishes an unreachable Node and a Docker read error from an empty inventory", async () => {
    let status = 503;
    const { user } = renderApp("/nodes/a1/images", {
      api: {
        "GET /api/v1/nodes/a1/images": () =>
          status === 200
            ? json<LocalImageInventory>({ node_name: "extra-app", images: [] })
            : json(
                { error: status === 503 ? "Node can't be reached" : "internal error" },
                { status },
              ),
      },
    });

    expect(await screen.findByRole("alert")).toHaveTextContent("Node can't be reached");
    expect(screen.queryByText("No Local images on this Node.")).not.toBeInTheDocument();
    status = 500;
    await user.click(screen.getByRole("button", { name: "Try again now" }));
    expect(await screen.findByText(/Pantalan answered “internal error”/)).toHaveTextContent(
      "Couldn't read Local images",
    );
    expect(screen.queryByText("No Local images on this Node.")).not.toBeInTheDocument();

    status = 200;
    await user.click(screen.getByRole("button", { name: "Try again now" }));
    expect(await screen.findByText("No Local images on this Node.")).toBeVisible();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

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
      "Images",
      "Last image cleanup—",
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
      "Images",
      "Last image cleanup—",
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
    expect(within(row).getByRole("link", { name: "Images on 10.0.0.5" })).toHaveAttribute(
      "href",
      "/nodes/b1/images",
    );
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
        ...imageCleanupApi,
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
        ...imageCleanupApi,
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
        ...imageCleanupApi,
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
        ...imageCleanupApi,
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

    await screen.findByRole("table", { name: "Nodes" });
    expect(screen.getByRole("heading", { level: 1, name: "Nodes" })).toBeVisible();
    expect(window.location.pathname).toBe("/nodes");
    expect(screen.getByRole("link", { name: "Nodes" })).toHaveAttribute("aria-current", "page");
  });
});
