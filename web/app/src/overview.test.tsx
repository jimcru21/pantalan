import { focusManager } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Node, NodeDockerInfo, NodeEventLog, NodeUsage } from "@/api/generated/httpapi";
import type { LoginInfo } from "@/api/generated/httpapi";
import { anAppListItem, appPageApi, appsListApi } from "@/test/app-fixtures";
import { aLoginInfo } from "@/test/fixtures";
import { json, status } from "@/test/network";
import {
  aContainer,
  aDockerInfo,
  aNode,
  anEvent,
  anEventLog,
  anImage,
  aNodeWithDockerDown,
  dockerUnreachable,
  inventoryPage,
  MiB,
  overviewApi,
} from "@/test/node-fixtures";
import { renderApp } from "@/test/render";
import { setHidden } from "@/test/visibility";

const inventory = "/nodes/node/inventory";

describe("the Node overview", () => {
  it("waits until the Admin opens inventory before requesting containers", async () => {
    const { user, calls } = renderApp("/", { api: overviewApi() });
    await screen.findByText("No Apps yet.");
    const requestedContainers = () =>
      calls.some(({ path }) => path.startsWith("/api/v1/node/containers"));

    expect(requestedContainers()).toBe(false);
    await user.click(screen.getByRole("link", { name: "View Node inventory" }));

    expect(await screen.findByRole("heading", { name: "Node inventory" })).toBeVisible();
    expect(await screen.findByRole("row", { name: /postgres/ })).toBeVisible();
    expect(window.location.pathname).toBe(inventory);
    expect(requestedContainers()).toBe(true);
    await user.click(screen.getByRole("link", { name: "Back to Overview" }));
    expect(await screen.findByRole("heading", { name: "Overview" })).toBeVisible();
  });

  it("names the Node in the Overview's header", async () => {
    renderApp("/", { api: overviewApi() });

    expect(
      await screen.findByRole("heading", { level: 1, name: "Overview" }, { timeout: 3000 }),
    ).toBeVisible();
    const top = await screen.findByRole("region", { name: "Node" });
    expect(await within(top).findByText("node-1")).toBeVisible();
    expect(top).toHaveTextContent("203.0.113.10 · Linux 6.12.38 · amd64");
    expect(top).toHaveTextContent("up 12d 4h 17m");
    expect(top).toHaveTextContent("1 min: 0.42");
    expect(top).toHaveTextContent("5 min: 0.38");
    expect(top).toHaveTextContent("15 min: 0.31");
    expect(within(top).getByRole("button", { name: "Status: Healthy" })).toBeInTheDocument();
  });

  it("discloses the complete Node identity", async () => {
    const node = aNode();
    node.host!.os = "Linux 6.12.38 with a long custom kernel release";
    const { user } = renderApp("/", {
      api: { ...overviewApi(), "GET /api/v1/node": () => json<Node>(node) },
    });

    const top = await screen.findByRole("region", { name: "Node" });
    const details = await within(top).findByText("Node details");
    const os = within(top).getByText(`System: ${node.host!.os} · amd64`);
    expect(os).not.toBeVisible();
    await user.click(details);
    expect(os).toBeVisible();
    expect(details.closest("details")).toHaveTextContent(
      `Name: node-1 · Address: 203.0.113.10 · System: ${node.host!.os} · amd64`,
    );
  });

  it("names the Node by its Node name, which the Admin can rename", async () => {
    let node = aNode({ name: "web" });
    let sent: unknown;
    const { user } = renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/node": () => json<Node>(node),
        "PUT /api/v1/nodes/node": async (req) => {
          sent = await req.json();
          node = { ...node, name: "web-1" };
          return json({ id: "node", name: "web-1" });
        },
      },
    });

    const top = await screen.findByRole("region", { name: "Node" });
    expect(await within(top).findByText("web")).toBeVisible();
    expect(top).not.toHaveTextContent("node-1");
    const opener = screen.getByRole("button", { name: "Rename" });
    await user.click(opener);
    const dialog = screen.getByRole("dialog", { name: "Rename web" });
    await user.clear(within(dialog).getByLabelText("Name"));
    await user.type(within(dialog).getByLabelText("Name"), "web-1");
    await user.click(within(dialog).getByRole("button", { name: "Rename" }));

    expect(await within(top).findByText("web-1")).toBeVisible();
    expect(sent).toEqual({ name: "web-1" });
    const announcement = await screen.findByText("Node renamed to web-1.");
    expect(announcement.closest('[role="status"]')).not.toBeNull();
    await waitFor(() => expect(opener).toHaveFocus());
  });

  it("shows the Node's Public IP in the header when it is known", async () => {
    renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/node": () => json<Node>(aNode({ ip: "10.0.0.5", public_ip: "198.51.100.7" })),
      },
    });

    const top = await screen.findByRole("region", { name: "Node" });
    expect(await within(top).findByText(/198\.51\.100\.7 · Linux/)).toBeInTheDocument();
    expect(top).not.toHaveTextContent("10.0.0.5");
  });

  it("shows the address the request came in on in the header when the Public IP is unknown", async () => {
    renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/node": () => json<Node>(aNode({ ip: "10.0.0.5", public_ip: undefined })),
      },
    });

    const top = await screen.findByRole("region", { name: "Node" });
    expect(await within(top).findByText(/10\.0\.0\.5 · Linux/)).toBeInTheDocument();
  });

  it("lists the status dot's reasons in its tooltip", async () => {
    const reasons = ["Disk / has under 10% free", "Container web is unhealthy"];
    const { user } = renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/node": () => json<Node>(aNode({ status: { level: "warn", reasons } })),
      },
    });

    const dot = await screen.findByRole("button", {
      name: `Status: Warning. ${reasons.join("; ")}`,
    });
    expect(dot).toHaveTextContent("Warning");
    // UI SDK shows a tooltip on keyboard focus, not on focus from a script.
    while (document.activeElement !== dot) await user.tab();
    const tooltip = await screen.findByRole("tooltip");
    expect(tooltip).toHaveTextContent(reasons[0]!);
    expect(tooltip).toHaveTextContent(reasons[1]!);
  });

  it("describes recent CPU and Memory readings without hovering and links to Node Usage", async () => {
    const node = aNode();
    node.host!.cpu.history = [0.1, 0.79, 0.42];
    node.host!.pantalan!.cpu_history = [null, 0.018, 0.014];
    node.host!.memory.history = [0.75];
    const { user } = renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/node": () => json<Node>(node),
        "GET /api/v1/node/usage": () =>
          json<NodeUsage>({ range: "1h", step_seconds: 60, buckets: [] }),
      },
    });

    const band = await screen.findByRole("region", { name: "Node health" });
    const cpu = await within(band).findByRole("group", { name: "CPU" });
    expect(cpu).toHaveTextContent("Node, oldest to latest: 10% to 42% · peak 79%");
    expect(cpu).toHaveTextContent("Pantalan, same samples: unavailable to 1.4%");
    expect(within(band).getByRole("group", { name: "Memory" })).toHaveTextContent(
      "One Node sample: 75%",
    );
    expect(within(band).getByText("Node running Pantalan")).toBeVisible();

    const usage = within(band).getByRole("link", { name: "View Node Usage" });
    const nodes = within(band).getByRole("link", { name: "View all Nodes" });
    nodes.focus();
    await user.tab();
    expect(usage).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(await screen.findByRole("tabpanel", { name: "Usage" })).toBeVisible();
    expect(window.location.pathname).toBe(inventory);
  });

  it("says when no trend readings are available", async () => {
    const node = aNode();
    node.host!.cpu.history = [];
    renderApp("/", { api: { ...overviewApi(), "GET /api/v1/node": () => json<Node>(node) } });

    const cpu = await screen.findByRole("group", { name: "CPU" });
    expect(within(cpu).getByText("No history yet")).toBeVisible();
  });

  it("shows the value at the hovered point of a sparkline", async () => {
    const node = aNode();
    node.host!.cpu.history = [0.1, 0.42, 0.87];
    node.host!.pantalan = undefined; // the Node's line alone
    renderApp("/", { api: { ...overviewApi(), "GET /api/v1/node": () => json<Node>(node) } });

    const cpu = await screen.findByRole("group", { name: "CPU" });
    // Hidden from the accessibility tree and the tab order: the tile's figure says it.
    await waitFor(() => expect(cpu.querySelector("svg.recharts-surface")).not.toBeNull());
    const chart = cpu.querySelector<SVGSVGElement>("svg.recharts-surface")!;
    expect(chart.closest("[aria-hidden]")).not.toBeNull();
    const width = Number(chart.getAttribute("width"));

    // The newest sample is at the right edge, the one before it a slot to its left.
    hover(chart, width);
    expect(await within(cpu).findByText("87%")).toBeInTheDocument();
    hover(chart, width * (118 / 119));
    expect(await within(cpu).findByText("42%")).toBeInTheDocument();
    expect(within(cpu).queryByText("87%")).not.toBeInTheDocument();
    // Recharts draws without a <style> element, which the CSP would block.
    expect(document.querySelectorAll("style")).toHaveLength(0);
  });

  it("shows both the Node's value and Pantalan's at the hovered point of the Memory sparkline", async () => {
    const node = aNode();
    node.host!.memory.history = [0.7, 0.75];
    node.host!.pantalan = {
      memory_used: 182 * MiB,
      memory_history: [150 * MiB, 182 * MiB],
      cpu_history: [],
    };
    renderApp("/", { api: { ...overviewApi(), "GET /api/v1/node": () => json<Node>(node) } });

    const memory = await screen.findByRole("group", { name: "Memory" });
    await waitFor(() => expect(memory.querySelector("svg.recharts-surface")).not.toBeNull());
    const chart = memory.querySelector<SVGSVGElement>("svg.recharts-surface")!;
    // Two lines: the Node's and Pantalan's.
    await waitFor(() => expect(chart.querySelectorAll(".recharts-line-curve")).toHaveLength(2));

    const width = Number(chart.getAttribute("width"));
    hover(chart, width);
    const tip = (await within(memory).findByText("Node 75%")).parentElement!;
    expect(tip).toHaveTextContent("Pantalan 182.0 MiB");
    hover(chart, width * (118 / 119));
    const before = (await within(memory).findByText("Node 70%")).parentElement!;
    expect(before).toHaveTextContent("Pantalan 150.0 MiB");
  });

  it("keeps Pantalan's values beside the Node's across a gap in Pantalan's readings", async () => {
    const node = aNode();
    node.host!.memory.history = [0.6, 0.65, 0.7, 0.72, 0.75];
    node.host!.pantalan = {
      memory_used: 182 * MiB,
      // Its cgroup couldn't be read in the middle sample.
      memory_history: [140 * MiB, 150 * MiB, null, 180 * MiB, 182 * MiB],
      cpu_history: [],
    };
    renderApp("/", { api: { ...overviewApi(), "GET /api/v1/node": () => json<Node>(node) } });

    const memory = await screen.findByRole("group", { name: "Memory" });
    await waitFor(() => expect(memory.querySelector("svg.recharts-surface")).not.toBeNull());
    const chart = memory.querySelector<SVGSVGElement>("svg.recharts-surface")!;
    await waitFor(() => expect(chart.querySelectorAll(".recharts-line-curve")).toHaveLength(2));
    // Pantalan's line breaks at the gap: two pieces.
    const pantalan = chart.querySelectorAll(".recharts-line-curve")[1]!;
    expect(pantalan.getAttribute("d")!.match(/M/g)).toHaveLength(2);

    const width = Number(chart.getAttribute("width"));
    const at = (slot: number) => {
      hover(chart, width * (slot / 119));
    };
    at(119);
    expect((await within(memory).findByText("Node 75%")).parentElement!).toHaveTextContent(
      "Pantalan 182.0 MiB",
    );
    at(117);
    expect((await within(memory).findByText("Node 70%")).parentElement!).toHaveTextContent(
      "Pantalan –",
    );
    at(116);
    expect((await within(memory).findByText("Node 65%")).parentElement!).toHaveTextContent(
      "Pantalan 150.0 MiB",
    );
  });

  it("shows both the Node's value and Pantalan's at the hovered point of the CPU sparkline", async () => {
    const node = aNode();
    node.host!.cpu.history = [0.1, 0.42, 0.87];
    node.host!.pantalan!.cpu_history = [0.012, 0.014, 0.021];
    renderApp("/", { api: { ...overviewApi(), "GET /api/v1/node": () => json<Node>(node) } });

    const cpu = await screen.findByRole("group", { name: "CPU" });
    await waitFor(() => expect(cpu.querySelector("svg.recharts-surface")).not.toBeNull());
    const chart = cpu.querySelector<SVGSVGElement>("svg.recharts-surface")!;
    // Two lines: the Node's and Pantalan's.
    await waitFor(() => expect(chart.querySelectorAll(".recharts-line-curve")).toHaveLength(2));

    const width = Number(chart.getAttribute("width"));
    hover(chart, width);
    const tip = (await within(cpu).findByText("Node 87%")).parentElement!;
    expect(tip).toHaveTextContent("Pantalan 2.1%");
    hover(chart, width * (118 / 119));
    const before = (await within(cpu).findByText("Node 42%")).parentElement!;
    expect(before).toHaveTextContent("Pantalan 1.4%");
  });

  it("shows Pantalan – in the CPU tile before Pantalan's second sample", async () => {
    const node = aNode();
    node.host!.pantalan = { ...node.host!.pantalan!, cpu_ratio: undefined, cpu_history: [] };
    renderApp("/", { api: { ...overviewApi(), "GET /api/v1/node": () => json<Node>(node) } });

    const band = await screen.findByRole("region", { name: "Node health" });
    expect(await within(band).findByRole("group", { name: "CPU" })).toHaveTextContent("Pantalan –");
  });

  it("shows Pantalan – in the CPU and Memory tiles when Pantalan's cgroup can't be read", async () => {
    const node = aNode();
    node.host!.pantalan = undefined;
    node.host!.pantalan_error = "read Pantalan's cgroup: no cgroup v2 entry in /proc/self/cgroup";
    renderApp("/", { api: { ...overviewApi(), "GET /api/v1/node": () => json<Node>(node) } });

    const band = await screen.findByRole("region", { name: "Node health" });
    expect(await within(band).findByRole("group", { name: "Memory" })).toHaveTextContent(
      "Pantalan –",
    );
    expect(within(band).getByRole("group", { name: "CPU" })).toHaveTextContent("Pantalan –");
  });

  it("shows the Node's health in its panel", async () => {
    renderApp("/", { api: overviewApi() });

    const band = await screen.findByRole("region", { name: "Node health" });
    const tile = (name: string) => within(band).getByRole("group", { name });
    expect(await within(band).findByRole("group", { name: "CPU" })).toHaveTextContent("30%");
    expect(tile("CPU")).toHaveTextContent("Pantalan 1.4%");
    expect(tile("Memory")).toHaveTextContent("75%");
    expect(tile("Memory")).toHaveTextContent("6.0 of 8.0 GiB");
    expect(tile("Memory")).not.toHaveTextContent("Swap");
    expect(tile("Memory")).toHaveTextContent("Pantalan 182.0 MiB");
    expect(tile("Disk /var/lib/docker")).toHaveTextContent("25.0 GiB free");
    expect(tile("Disk /var/lib/docker")).toHaveTextContent("of 100.0 GiB");
    const meter = within(tile("Disk /var/lib/docker")).getByRole("meter", {
      name: "Disk /var/lib/docker used",
    });
    expect(meter).toHaveAttribute("aria-valuenow", "75");
    expect(meter).toHaveAttribute("aria-valuetext", "75.0% used");
    expect(tile("Disk /")).toHaveTextContent("30.0 GiB free");
    expect(tile("Containers")).toHaveTextContent("3/4 running");
    expect(tile("Containers")).toHaveTextContent("Docker 29.1.3");
  });

  it("warns only when disk free space falls below 10%, even when meters round the same", async () => {
    const node = aNode();
    node.host!.disks = [
      { path: "/", total: 10_000, free: 1_000 },
      { path: "/var/lib/docker", total: 10_000, free: 999 },
    ];
    renderApp("/", { api: { ...overviewApi(), "GET /api/v1/node": () => json<Node>(node) } });

    const exact = await screen.findByRole("group", { name: "Disk /" });
    const low = screen.getByRole("group", { name: "Disk /var/lib/docker" });
    expect(within(exact).getByRole("meter")).toHaveAttribute("aria-valuenow", "90");
    expect(within(low).getByRole("meter")).toHaveAttribute("aria-valuenow", "90");
    expect(within(exact).queryByText("Under 10% free")).not.toBeInTheDocument();
    expect(within(low).getByText("Under 10% free")).toBeVisible();
  });

  it("shows swap in use and unhealthy containers", async () => {
    const node = aNode();
    node.host!.memory.swap_used = 2 ** 29;
    node.docker.containers = { running: 2, total: 2, unhealthy: 1 };
    renderApp("/", { api: { ...overviewApi(), "GET /api/v1/node": () => json<Node>(node) } });

    const band = await screen.findByRole("region", { name: "Node health" });
    expect(await within(band).findByRole("group", { name: "Memory" })).toHaveTextContent(
      "Swap 0.5 of 2.0 GiB",
    );
    expect(within(band).getByRole("group", { name: "Containers" })).toHaveTextContent(
      "1 unhealthy",
    );
  });

  it("says so before the Node has a reading", async () => {
    renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/node": () =>
          json<Node>(
            aNode({
              host: undefined,
              host_error: "read /proc/meminfo: permission denied",
              status: { level: "off", reasons: ["No Node information yet"] },
            }),
          ),
      },
    });

    const top = await screen.findByRole("region", { name: "Node" });
    expect(await within(top).findByText("Node information unavailable")).toBeInTheDocument();
    expect(within(top).getByRole("button", { name: "Status: Unknown. No Node information yet" }));
    const band = screen.getByRole("region", { name: "Node health" });
    expect(within(band).getByRole("group", { name: "Node" })).toHaveTextContent(
      "Unavailable: read /proc/meminfo: permission denied",
    );
    expect(within(band).getByRole("group", { name: "Containers" })).toHaveTextContent(
      "Docker 29.1.3",
    );
  });
});

describe("the overview's session", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("sends a tab whose session expired to sign-in at its next poll", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let signedIn = true;
    renderApp("/", {
      api: {
        ...appsListApi(),
        "GET /api/v1/node": () => (signedIn ? json<Node>(aNode()) : status(401)),
        "GET /api/v1/login-info": () => json<LoginInfo>(aLoginInfo()),
      },
    });
    await screen.findByRole("button", { name: "Status: Healthy" });

    signedIn = false;
    await act(() => vi.advanceTimersByTimeAsync(5_000));

    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/login");
  });
});

describe("the overview while Docker is down", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("keeps the host tiles updating, shows the Docker card, and recovers on its own", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let dockerUp = false;
    let cpu = 0.2;
    const node = () => {
      const n = dockerUp ? aNode() : aNodeWithDockerDown();
      n.host!.cpu.ratio = cpu;
      return n;
    };
    const { user } = renderApp("/", {
      api: {
        ...appsListApi(),
        "GET /api/v1/node": () => json<Node>(node()),
        "GET /api/v1/node/containers": () =>
          dockerUp ? inventoryPage([aContainer()]) : dockerUnreachable("connection refused"),
      },
    });

    await screen.findByRole("button", { name: /^Status: (Warning|Down)\. Docker unreachable/ });
    const band = screen.getByRole("region", { name: "Node health" });
    expect(within(band).getByRole("group", { name: "CPU" })).toHaveTextContent("20%");
    expect(within(band).getByRole("group", { name: "Containers" })).toHaveTextContent(
      "Docker unreachable",
    );

    // The host keeps updating while Docker stays down.
    cpu = 0.55;
    await act(() => vi.advanceTimersByTimeAsync(5_000));
    expect(within(band).getByRole("group", { name: "CPU" })).toHaveTextContent("55%");

    await user.click(screen.getByRole("link", { name: "View Node inventory" }));
    const panel = await screen.findByRole("tabpanel", { name: "Containers" });
    const card = await within(panel).findByRole("alert");
    expect(card).toHaveTextContent("Docker unreachable: connection refused");
    expect(card).toHaveTextContent("Check the daemon on the Node with systemctl status docker.");

    // Docker comes back: the next poll brings it all back, with no reload.
    dockerUp = true;
    await act(() => vi.advanceTimersByTimeAsync(5_000));
    expect(await within(panel).findByRole("row", { name: /postgres/ })).toBeInTheDocument();
    expect(within(panel).queryByRole("alert")).not.toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Status: Healthy" })).toBeInTheDocument();
    await user.click(screen.getByRole("link", { name: "Back to Overview" }));
    const health = await screen.findByRole("region", { name: "Node health" });
    expect(within(health).getByRole("group", { name: "Containers" })).toHaveTextContent(
      "Docker 29.1.3",
    );
  });

  it("shows the Docker card on every Docker tab, and keeps the events from before", async () => {
    const { user } = renderApp(inventory, {
      api: {
        ...appsListApi(),
        "GET /api/v1/node": () => json<Node>(aNodeWithDockerDown()),
        "GET /api/v1/node/containers": () => dockerUnreachable(),
        "GET /api/v1/node/images": () => dockerUnreachable(),
        "GET /api/v1/node/docker": () => dockerUnreachable(),
        "GET /api/v1/node/events": () =>
          json<NodeEventLog>(anEventLog({ stream_error: "connection refused" })),
      },
    });

    for (const name of ["Images", "Docker"]) {
      await user.click(await screen.findByRole("tab", { name }));
      const panel = await screen.findByRole("tabpanel", { name });
      expect(await within(panel).findByRole("alert")).toHaveTextContent(
        "Check the daemon on the Node with systemctl status docker.",
      );
    }

    await user.click(screen.getByRole("tab", { name: "Events" }));
    const events = await screen.findByRole("tabpanel", { name: "Events" });
    expect(await within(events).findByRole("row", { name: /postgres/ })).toBeInTheDocument();
    expect(within(events).getByRole("alert")).toHaveTextContent("connection refused");
  });
});

describe("Node inventory tabs", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("opens on Containers, badging each App's container with the App's name", async () => {
    renderApp(inventory, {
      api: {
        ...overviewApi(),
        "GET /api/v1/node/containers": () =>
          inventoryPage([
            aContainer({
              name: "pantalan-app1-dep7",
              image: "pantalan/hello:0123456",
              health: "healthy",
              status: "Up 3 hours (healthy)",
              id: "c1",
              ports: [
                { ip: "127.0.0.1", private_port: 8080, public_port: 49153, type: "tcp" },
                { private_port: 9000, type: "udp" },
              ],
              app: { id: "app1", name: "hello" },
            }),
            aContainer({ id: "c2", name: "orphan", image: "busybox", app: { id: "gone1" } }),
            aContainer({
              id: "c3",
              name: "postgres",
              state: "exited",
              status: "Exited (0) 2 days ago",
              ports: [],
              stats: undefined,
            }),
          ]),
      },
    });

    const tab = await screen.findByRole("tab", { name: "Containers" });
    expect(tab).toHaveAttribute("aria-selected", "true");
    const panel = await screen.findByRole("tabpanel", { name: "Containers" });
    const app = await within(panel).findByRole("row", { name: /pantalan-app1-dep7/ });
    expect(within(app).getByRole("link", { name: "hello" })).toHaveAttribute("href", "/apps/app1");
    expect(app).toHaveTextContent("pantalan/hello:0123456");
    expect(app).toHaveTextContent("running · healthy");
    expect(app).toHaveTextContent("127.0.0.1:49153→8080/tcp, 9000/udp");
    expect(app).toHaveTextContent("3 hours");
    expect(app).toHaveTextContent("12.5%");
    expect(app).toHaveTextContent("256.0 MiB / 8.0 GiB");
    // An App that no longer exists is no link, its ID on hover.
    const orphan = within(panel).getByRole("row", { name: /orphan/ });
    expect(within(orphan).getByText("Deleted App")).toHaveAttribute("title", "App gone1, deleted");
    const stopped = within(panel).getByRole("row", { name: /postgres/ });
    expect(stopped).toHaveTextContent("Exited (0) 2 days ago");
    expect(stopped).not.toHaveTextContent("%");
  });

  it("takes a bookmarked Overview tab to the same inventory tab", async () => {
    renderApp("/?tab=docker", {
      api: {
        ...overviewApi(),
        "GET /api/v1/node/docker": () => json<NodeDockerInfo>(aDockerInfo()),
      },
    });

    expect(await screen.findByRole("tab", { name: "Docker" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(window.location.pathname + window.location.search).toBe(`${inventory}?tab=docker`);
  });

  it("uses Containers for an unknown inventory tab", async () => {
    renderApp(`${inventory}?tab=unknown`, { api: overviewApi() });
    expect(await screen.findByRole("tab", { name: "Containers" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(await screen.findByRole("row", { name: /postgres/ })).toBeVisible();
  });

  it("says when the Node has no containers", async () => {
    renderApp(inventory, {
      api: { ...overviewApi(), "GET /api/v1/node/containers": () => inventoryPage([]) },
    });

    expect(await screen.findByText("No containers on this Node.")).toBeInTheDocument();
  });

  it("keeps keyboard focus while paging and starts a new container search on page one", async () => {
    const { user, calls } = renderApp(inventory, {
      api: {
        ...overviewApi(),
        "GET /api/v1/node/containers": (req) => {
          const params = new URL(req.url).searchParams;
          if (params.get("q") === "worker-25" && params.get("page") === "1") {
            if (params.get("state") === "running") return inventoryPage([]);
            return inventoryPage([aContainer({ name: "worker-25", state: "exited" })]);
          }
          if (params.get("page") === "2") {
            return inventoryPage([aContainer({ name: "worker-25" })], { page: 2, total: 26 });
          }
          return inventoryPage(
            Array.from({ length: 25 }, (_, i) =>
              aContainer({ id: String(i), name: `worker-${i}` }),
            ),
            { total: 26 },
          );
        },
      },
    });

    const table = await screen.findByRole("table", { name: "Containers" });
    await within(table).findByRole("row", { name: /worker-24/ });
    expect(within(table).queryByRole("row", { name: /worker-25/ })).not.toBeInTheDocument();
    const next = screen.getByRole("button", { name: "Next page" });
    next.focus();
    await user.keyboard("{Enter}");
    expect(await screen.findByRole("row", { name: /worker-25/ })).toBeVisible();
    expect(next).toHaveFocus();
    expect(next).toHaveAttribute("aria-disabled", "true");
    await user.click(screen.getByRole("button", { name: "Previous page" }));
    expect(await screen.findByRole("row", { name: /worker-24/ })).toBeVisible();
    await user.click(next);
    await screen.findByRole("row", { name: /worker-25/ });

    const search = screen.getByRole("searchbox", { name: "Search containers" });
    await user.type(search, "worker-25");
    expect(calls.some(({ path }) => path.includes("&q="))).toBe(false);
    await user.keyboard("{Enter}");
    expect(await screen.findByText("Page 1 of 1 · 1 result")).toBeVisible();
    expect(screen.getByRole("row", { name: /worker-25/ })).toBeVisible();

    await user.selectOptions(screen.getByRole("combobox", { name: "Container state" }), "running");
    expect(await screen.findByText("No containers match your filters.")).toBeVisible();
    expect(screen.queryByRole("row", { name: /worker-25/ })).not.toBeInTheDocument();
  });

  it("opens the image inventory from Docker and applies image filters and size order", async () => {
    const { user } = renderApp(`${inventory}?tab=docker`, {
      api: {
        ...overviewApi(),
        "GET /api/v1/node/docker": () => json<NodeDockerInfo>(aDockerInfo()),
        "GET /api/v1/node/images": (req) => {
          const params = new URL(req.url).searchParams;
          const images = [
            anImage({ id: "new", tags: ["worker:new"], size: 32, in_use: true }),
            anImage({ id: "old", tags: ["worker:old"], size: 64, in_use: false }),
            anImage({ id: "large", tags: ["worker:large"], size: 128, in_use: false }),
          ];
          return inventoryPage(
            images
              .filter((image) => params.get("state") !== "unused" || !image.in_use)
              .filter((image) => image.tags.some((tag) => tag.includes(params.get("q") ?? "")))
              .sort((a, b) => (params.get("sort") === "size" ? b.size - a.size : 0)),
          );
        },
      },
    });

    const diskUsage = await screen.findByRole("region", { name: "Disk usage" });
    await user.click(within(diskUsage).getByRole("link", { name: "Images" }));
    await screen.findByRole("row", { name: /worker:new/ });
    expect(window.location.search).toBe("?tab=images");
    const panel = screen.getByRole("tabpanel", { name: "Images" });
    await user.selectOptions(
      within(panel).getByRole("combobox", { name: "Image usage" }),
      "unused",
    );
    await screen.findByText("Page 1 of 1 · 2 results");
    expect(screen.queryByRole("row", { name: /worker:new/ })).not.toBeInTheDocument();
    await user.selectOptions(within(panel).getByRole("combobox", { name: "Image sort" }), "size");
    await waitFor(() =>
      expect(within(panel).getAllByRole("row")[1]).toHaveTextContent("worker:large"),
    );
    await user.type(screen.getByRole("searchbox", { name: "Search images" }), "worker:old{Enter}");
    expect(await screen.findByText("Page 1 of 1 · 1 result")).toBeVisible();
    expect(screen.getByRole("row", { name: /worker:old/ })).toBeVisible();
    expect(screen.queryByRole("row", { name: /worker:large/ })).not.toBeInTheDocument();
  });

  it("fetches and polls only the open tab", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { user, calls } = renderApp(inventory, {
      api: {
        ...overviewApi(),
        "GET /api/v1/node/images": () => inventoryPage([anImage()]),
        "GET /api/v1/node/events": () => json<NodeEventLog>(anEventLog()),
      },
    });
    const fetched = (path: string) =>
      calls.filter((c) => new URL(c.request.url).pathname === path).length;

    await screen.findByRole("row", { name: /postgres/ });
    expect(fetched("/api/v1/node/containers")).toBe(1);
    await act(() => vi.advanceTimersByTimeAsync(5_000));
    expect(fetched("/api/v1/node/containers")).toBe(2);
    expect(fetched("/api/v1/node")).toBe(2);

    await user.click(screen.getByRole("tab", { name: "Images" }));
    await screen.findByRole("tabpanel", { name: "Images" });
    await act(() => vi.advanceTimersByTimeAsync(25_000));
    expect(fetched("/api/v1/node/images")).toBe(1);
    expect(fetched("/api/v1/node/containers")).toBe(2);
    await act(() => vi.advanceTimersByTimeAsync(5_000));
    expect(fetched("/api/v1/node/images")).toBe(2);

    await user.click(screen.getByRole("tab", { name: "Events" }));
    await screen.findByRole("tabpanel", { name: "Events" });
    await act(() => vi.advanceTimersByTimeAsync(30_000));
    expect(fetched("/api/v1/node/images")).toBe(2);
    expect(fetched("/api/v1/node/events")).toBeGreaterThanOrEqual(6);
    expect(fetched("/api/v1/node/containers")).toBe(2);
    expect(fetched("/api/v1/node/docker")).toBe(0);
  });

  it("loads the Docker tab only when asked: on opening it and on Refresh", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { user, calls } = renderApp(inventory, {
      api: {
        ...overviewApi(),
        "GET /api/v1/node/docker": () =>
          json<NodeDockerInfo>(aDockerInfo({ warnings: ["No swap limit support"] })),
      },
    });
    const fetched = () => calls.filter((c) => c.path === "/api/v1/node/docker").length;
    await screen.findByRole("row", { name: /postgres/ });
    expect(fetched()).toBe(0);

    await user.click(screen.getByRole("tab", { name: "Docker" }));
    const engine = await screen.findByRole("region", { name: "Engine" });
    expect(engine).toHaveTextContent("Version29.1.3");
    expect(engine).toHaveTextContent("API version1.47 daemon accepts 1.24–1.52");
    expect(engine).toHaveTextContent("Storage driveroverlay2");
    expect(engine).toHaveTextContent("Cgroupv2 (systemd)");
    expect(engine).toHaveTextContent("Root dir/var/lib/docker");
    expect(within(engine).getByRole("listitem")).toHaveTextContent("No swap limit support");
    const usage = screen.getByRole("region", { name: "Disk usage" });
    expect(within(usage).getByRole("row", { name: /Build cache/ })).toHaveTextContent(
      "Build cache422.0 GiB1.0 GiB",
    );
    expect(fetched()).toBe(1);

    // It doesn't poll, nor refetch when the browser tab comes back.
    await act(() => vi.advanceTimersByTimeAsync(120_000));
    await act(async () => setHidden(true));
    await act(async () => setHidden(false));
    expect(fetched()).toBe(1);

    await user.click(within(engine).getByRole("button", { name: "Refresh" }));
    await vi.waitFor(() => expect(fetched()).toBe(2));
  });

  it("shows the Docker tab's facts when its disk usage can't be read", async () => {
    const { user } = renderApp(inventory, {
      api: {
        ...overviewApi(),
        "GET /api/v1/node/docker": () =>
          json<NodeDockerInfo>(
            aDockerInfo({ disk_usage: undefined, disk_usage_error: "system/df: timeout" }),
          ),
      },
    });
    await user.click(await screen.findByRole("tab", { name: "Docker" }));

    expect(await screen.findByRole("region", { name: "Engine" })).toHaveTextContent("None");
    expect(
      within(screen.getByRole("region", { name: "Disk usage" })).getByRole("alert"),
    ).toHaveTextContent("system/df: timeout");
  });

  it("lists the images and whether each is in use", async () => {
    const { user } = renderApp(inventory, {
      api: {
        ...overviewApi(),
        "GET /api/v1/node/images": () =>
          inventoryPage([
            anImage({ id: "i1", tags: ["postgres:17", "postgres:latest"] }),
            anImage({ id: "i2", tags: [], size: 512, in_use: false }),
          ]),
      },
    });
    await user.click(await screen.findByRole("tab", { name: "Images" }));

    const panel = await screen.findByRole("tabpanel", { name: "Images" });
    const used = await within(panel).findByRole("row", { name: /postgres:17/ });
    expect(used).toHaveTextContent("postgres:17, postgres:latest");
    expect(used).toHaveTextContent("450.0 MiB");
    expect(used).toHaveTextContent("Oct 20, 2026");
    expect(used).toHaveTextContent("In use");
    const dangling = within(panel).getByRole("row", { name: /<none>:<none>/ });
    expect(dangling).toHaveTextContent("512 B");
    expect(dangling).toHaveTextContent("Unused");
  });

  it("lists events newest first, marking where some may be missing", async () => {
    const { user } = renderApp(inventory, {
      api: {
        ...overviewApi(),
        "GET /api/v1/node/events": () =>
          json<NodeEventLog>({
            stream_error: "connection reset",
            events: [
              anEvent({ time: "2026-11-09T10:15:30.5Z", action: "die", exit_code: 137 }),
              anEvent({
                time: "2026-11-09T10:15:29Z",
                action: "kill",
                signal: "SIGKILL",
                gap_before: true,
              }),
              anEvent({
                time: "2026-11-09T09:00:00Z",
                container: undefined,
                container_id: "deadbeef",
                action: "health_status",
                health: "unhealthy",
              }),
            ],
          }),
      },
    });
    await user.click(await screen.findByRole("tab", { name: "Events" }));

    const panel = await screen.findByRole("tabpanel", { name: "Events" });
    expect(await within(panel).findByRole("alert")).toHaveTextContent(
      "Not connected to Docker's event stream, retrying: connection reset",
    );
    const rows = within(panel).getAllByRole("row").slice(1); // after the header
    expect(rows.map((r) => r.textContent)).toEqual([
      "10:15:30postgresdieexit code 137postgres:17",
      "10:15:29postgreskillsignal SIGKILLpostgres:17",
      "Stream reconnected: earlier events may be missing",
      "09:00:00deadbeefhealth_statusunhealthypostgres:17",
    ]);
  });

  it("says when there have been no events", async () => {
    const { user } = renderApp(inventory, {
      api: {
        ...overviewApi(),
        "GET /api/v1/node/events": () => json<NodeEventLog>({ events: [] }),
      },
    });
    await user.click(await screen.findByRole("tab", { name: "Events" }));

    expect(
      await screen.findByText("No container events since Pantalan started."),
    ).toBeInTheDocument();
  });

  it("pauses polling while the browser tab is hidden and catches up on return", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { calls } = renderApp(inventory, { api: overviewApi() });
    const fetched = (path: string) =>
      calls.filter((c) => new URL(c.request.url).pathname === path).length;
    await screen.findByRole("row", { name: /postgres/ });

    await act(async () => setHidden(true));
    await act(() => vi.advanceTimersByTimeAsync(60_000));
    expect(fetched("/api/v1/node")).toBe(1);
    expect(fetched("/api/v1/node/containers")).toBe(1);

    await act(async () => setHidden(false));
    await vi.waitFor(() => {
      expect(fetched("/api/v1/node")).toBe(2);
      expect(fetched("/api/v1/node/containers")).toBe(2);
    });
  });

  it("can be moved between with the keyboard", async () => {
    const { user } = renderApp(inventory, {
      api: {
        ...overviewApi(),
        "GET /api/v1/node/images": () => inventoryPage([anImage()]),
      },
    });
    await screen.findByRole("row", { name: /postgres/ });

    act(() => screen.getByRole("tab", { name: "Containers" }).focus());
    await user.keyboard("{ArrowRight}");
    expect(screen.getByRole("tab", { name: "Images" })).toHaveFocus();
    expect(await screen.findByRole("tabpanel", { name: "Images" })).toBeInTheDocument();
  });
});

// Moves the pointer over a chart to x pixels from its left edge. jsdom
// lays nothing out, so the chart's own box starts at 0.
function hover(chart: Element, x: number) {
  fireEvent.mouseMove(chart, { clientX: x, clientY: 10 });
}

describe("the Overview when Pantalan can't be read", () => {
  it("never says there are no Apps while it can't read them", async () => {
    renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/apps": () => json({ error: "internal error" }, { status: 500 }),
      },
    });

    const apps = await screen.findByRole("region", { name: "Apps" });
    expect(await within(apps).findByText("Couldn't read the Apps.")).toBeInTheDocument();
    expect(apps).not.toHaveTextContent("No Apps yet.");
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /^Couldn't read the Apps\. Pantalan answered/,
    );
  });

  it("turns the Node's status Unknown and says from when its readings are", async () => {
    let fail = false;
    renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/node": () =>
          fail ? json({ error: "internal error" }, { status: 500 }) : json<Node>(aNode()),
      },
    });
    const top = await screen.findByRole("region", { name: "Node" });
    await within(top).findByRole("button", { name: "Status: Healthy" });

    fail = true;
    act(() => focusManager.setFocused(true)); // refetch now, as the next poll would
    act(() => focusManager.setFocused(undefined));

    expect(
      await within(top).findByRole("button", {
        name: /^Status: Unknown\. Couldn't read the Node since \d\d:\d\d:\d\d; it was Healthy then\.$/,
      }),
    ).toBeInTheDocument();
    expect(top).toHaveTextContent(/Last read \d\d:\d\d:\d\d/);
    expect(
      await screen.findByText(/^Couldn't read the Node\. Last read at \d\d:\d\d:\d\d\./),
    ).toBeInTheDocument();
  });

  it("names both failed reads and retries both when neither source can be read", async () => {
    let fail = true;
    const { user, calls } = renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/node": () =>
          fail ? json({ error: "Node unavailable" }, { status: 500 }) : json<Node>(aNode()),
        "GET /api/v1/apps": () =>
          fail ? json({ error: "App list unavailable" }, { status: 500 }) : json([]),
      },
    });

    const retry = await screen.findByRole("button", { name: "Try both again now" });
    const notice = screen.getByRole("alert");
    expect(notice).toHaveTextContent(/Couldn't read the Node.*Node unavailable/);
    expect(notice).toHaveTextContent(/Couldn't read the Apps.*App list unavailable/);
    const before = calls.length;
    fail = false;

    await user.click(retry);
    await screen.findByRole("button", { name: "Status: Healthy" });
    await within(screen.getByRole("region", { name: "Apps" })).findByText("No Apps yet.");
    expect(calls.slice(before).map((call) => call.path)).toEqual(
      expect.arrayContaining(["/api/v1/node", "/api/v1/apps"]),
    );
    expect(screen.queryByRole("button", { name: /Try .*again now/ })).not.toBeInTheDocument();
  });

  it("keeps saying it can't read the Node while it tries again, not that it is reading", async () => {
    let answer = (): Promise<Response> => Promise.reject(new TypeError("Failed to fetch"));
    const { user } = renderApp("/", {
      api: { ...overviewApi(), "GET /api/v1/node": () => answer() },
    });
    const notice = /^Couldn't read the Node\. The Dashboard can't reach Pantalan: check/;
    expect(await screen.findByText(notice)).toBeInTheDocument();

    answer = () => new Promise<Response>(() => {});
    await user.click(screen.getByRole("button", { name: "Try again now" }));

    expect(await screen.findByRole("button", { name: /Trying…/ })).toBeInTheDocument();
    expect(screen.getByText(notice)).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Node health" })).not.toBeInTheDocument();
  });

  it("keeps the containers while Pantalan can't be reached, the page's notice saying so once", async () => {
    let down = false;
    const api = overviewApi();
    const unlessDown = (route: string) => (request: Request) => {
      if (down) throw new TypeError("Failed to fetch");
      return api[route]!(request);
    };
    renderApp(inventory, {
      api: {
        ...api,
        "GET /api/v1/node": unlessDown("GET /api/v1/node"),
        "GET /api/v1/node/containers": unlessDown("GET /api/v1/node/containers"),
      },
    });
    expect(await screen.findByText("postgres")).toBeInTheDocument();

    down = true;
    act(() => focusManager.setFocused(true)); // refetch now, as the next poll would
    act(() => focusManager.setFocused(undefined));

    expect(
      await screen.findByText(/^Couldn't read the Node since \d\d:\d\d:\d\d, so/),
    ).toBeInTheDocument();
    expect(screen.getByText("postgres")).toBeInTheDocument();
    expect(screen.getAllByText(/can't reach Pantalan/)).toHaveLength(1);
  });
});

describe("opening an App from the Overview", () => {
  it("names the App's page from the Apps list while the App itself loads", async () => {
    const item = anAppListItem();
    const { user } = renderApp("/", {
      api: {
        ...appPageApi(item),
        ...overviewApi(),
        ...appsListApi([item]),
        [`GET /api/v1/apps/${item.id}`]: () => new Promise<Response>(() => {}),
      },
    });

    await user.click(await screen.findByRole("link", { name: item.name }));

    expect(await screen.findByRole("heading", { level: 1, name: item.name })).toBeVisible();
  });
});
