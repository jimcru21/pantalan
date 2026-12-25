import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type {
  ErrorResponse,
  NodeDetail,
  NodeListItem,
  NodeSettings,
  NodeUsage,
  NodeUsageBucket,
  SetNodePublicIP,
} from "@/api/generated/httpapi";
import type { Firewall, SSHProtection, SSHStatus } from "@/api/generated/domain";
import { json, status, type Api } from "@/test/network";
import { anAddedNode, anAppNode, imageCleanupApi, unavailableSSH } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";
import { setHidden } from "@/test/visibility";

const GiB = 2 ** 30;
const start = Date.parse("2026-12-01T10:00:00Z");

// n groups of step seconds from 10:00 UTC, each a gap but those in
// points: index to [cpu, memory used, load, / used]; 4 GiB of memory, a
// 50 GiB disk.
function nodeBuckets(
  n: number,
  step: number,
  points: Record<number, [number, number, number, number]>,
): NodeUsageBucket[] {
  return Array.from({ length: n }, (_, i) => {
    const p = points[i];
    return {
      at: new Date(start + i * step * 1000).toISOString().replace(".000", ""),
      cpu: p ? p[0] : null,
      memory_used: p ? p[1] : null,
      memory_total: p ? 4 * GiB : null,
      load1: p ? p[2] : null,
      disks: p ? [{ path: "/", used: p[3], total: 50 * GiB }] : [],
    };
  });
}

const hour: NodeUsage = {
  range: "1h",
  step_seconds: 60,
  buckets: nodeBuckets(60, 60, { 0: [0.2, GiB, 0.5, 10 * GiB], 58: [0.6, 3 * GiB, 1.5, 20 * GiB] }),
};
const week: NodeUsage = {
  range: "7d",
  step_seconds: 1800,
  buckets: nodeBuckets(336, 1800, { 300: [0.1, GiB, 0.25, 5 * GiB] }),
};

const aFirewall = (over: Partial<Firewall> = {}): Firewall => ({
  state: "on",
  rules: [],
  required_ports: [],
  ssh_ports: [22],
  default_allows: false,
  published_containers: [],
  ssh_to_open: [],
  turning_on: false,
  ...over,
});

function nodeApi(node: NodeDetail, byRange: Record<string, NodeUsage> = { "1h": hour }): Api {
  return {
    [`GET /api/v1/nodes/${node.id}`]: () => json<NodeDetail>(node),
    [`GET /api/v1/nodes/${node.id}/firewall`]: () => json<Firewall>(aFirewall()),
    ...unavailableSSH(node.id),
    [`GET /api/v1/nodes/${node.id}/usage`]: (req) =>
      json<NodeUsage>(byRange[new URL(req.url).searchParams.get("range") ?? ""]!),
  };
}

// A chart's region, once Recharts has drawn it.
async function chart(name: string) {
  const region = await screen.findByRole("region", { name });
  await waitFor(() => expect(region.querySelector("svg.recharts-surface")).not.toBeNull());
  return region;
}

describe("an added Node's page", () => {
  it.each(["refused", "unavailable", "lost reply"])(
    "does not report success when an SSH unban is %s",
    async (outcome) => {
      const node = anAddedNode();
      const path = `/api/v1/nodes/${node.id}/ssh/protection`;
      const ip = "192.0.2.1";
      const refusal = "This address no longer has an active ban in Pantalan's SSH jail.";
      let report: SSHProtection = { state: "on", managed: true, active_bans: [ip] };
      const unban = vi.fn(() => {
        if (outcome === "refused") {
          report = { ...report, active_bans: [] };
          return json<SSHProtection>({ ...report, problem: refusal });
        }
        report = { state: "unavailable" };
        return outcome === "lost reply" ? status(503) : json(report);
      });
      const { user } = renderApp(`/nodes/${node.id}/bans`, {
        api: {
          ...nodeApi(node),
          [`GET /api/v1/nodes/${node.id}/bans`]: () =>
            json({
              nodes: [
                {
                  node_id: node.id,
                  node_name: node.name,
                  state: report.state,
                  bans: report.active_bans?.map((ip) => ({
                    ip,
                    scope: "ssh",
                    reason: "Repeated failed SSH sign-ins",
                    local_only: true,
                  })),
                },
              ],
              shared: [],
              apps: [],
            }),
          [`POST ${path}/unban/${ip}`]: unban,
        },
      });
      const panel = within(await screen.findByRole("region", { name: "Active bans" }));
      const name = `Unban ${ip} on ${node.name}`;
      await user.click(await panel.findByRole("button", { name }));
      await user.click(
        within(screen.getByRole("dialog")).getByRole("button", { name: "Lift ban" }),
      );
      expect(await panel.findByRole("alert")).toHaveTextContent(
        outcome === "refused" ? refusal : "couldn't verify that the ban was lifted",
      );
      expect(panel.queryByText("Ban lifted", { exact: false })).not.toBeInTheDocument();
      expect(panel.queryByRole("button", { name })).not.toBeInTheDocument();
      expect(
        await panel.findByText(
          outcome === "refused" ? "No active SSH bans." : "Active SSH bans are unavailable.",
        ),
      ).toBeVisible();
      expect(unban).toHaveBeenCalledTimes(1);
    },
  );

  it.each<[NodeDetail, SSHStatus, string]>([
    [
      anAppNode(),
      { state: "available", ports: [2224], password: "conditional", root: "disabled" },
      "Varies or depends on sign-in method",
    ],
    [anAddedNode(), { state: "unavailable" }, "Couldn't read SSH sign-in settings."],
  ])("shows SSH status for the selected Node %#", async (node, sshStatus, label) => {
    renderApp(`/nodes/${node.id}`, {
      api: {
        ...nodeApi(node),
        [`GET /api/v1/nodes/${node.id}/ssh`]: () => json<SSHStatus>(sshStatus),
      },
    });

    const ssh = await screen.findByRole("region", { name: "SSH sign-in settings" });
    expect(await within(ssh).findByText(label)).toBeVisible();
    if (sshStatus.state === "available") {
      expect(within(ssh).getByText("2224")).toBeVisible();
      expect(within(ssh).getByText("Disabled")).toBeVisible();
    } else {
      expect(within(ssh).queryByText("Disabled")).not.toBeInTheDocument();
    }
  });

  it("reads a failed rollback on reconnect without retrying an uncertain SSH mutation", async () => {
    const node = anAddedNode();
    const path = `/api/v1/nodes/${node.id}/ssh`;
    let report: SSHStatus = {
      state: "available",
      password: "allowed",
      password_managed: false,
      root: "key_only",
      ports: [22],
    };
    const apply = vi.fn(() => {
      report = { state: "unavailable" };
      return status(503);
    });
    const { user } = renderApp(`/nodes/${node.id}`, {
      api: {
        ...nodeApi(node),
        [`GET ${path}`]: () => json(report),
        [`POST ${path}/apply`]: apply,
      },
    });
    const panel = within(await screen.findByRole("region", { name: "SSH sign-in settings" }));
    await user.click(await panel.findByRole("button", { name: "Disable password sign-in" }));
    await user.click(
      within(screen.getByRole("dialog")).getByRole("button", { name: "Start temporary change" }),
    );
    expect(await panel.findByText(/Couldn't verify the result of the SSH action/)).toBeVisible();
    expect(panel.getByRole("button", { name: "Check status now" })).toBeVisible();
    expect(panel.queryByRole("button", { name: "Disable password sign-in" })).toBeNull();
    report = {
      state: "available",
      change: {
        id: "lost-change",
        state: "rollback_failed",
        reason: "The Pantalan SSH file was changed outside the Dashboard.",
      },
    };
    act(() => {
      setHidden(true);
      setHidden(false);
    });
    expect(await panel.findByText(/SSH rollback failed/)).toBeVisible();
    expect(apply).toHaveBeenCalledTimes(1);
  });

  it("shows its hostname with the typed address beneath, its role, status and Docker version", async () => {
    renderApp("/nodes/b1", {
      api: nodeApi(anAddedNode({ address: "203.0.113.7", docker_version: "29.1.2" })),
    });

    const title = await screen.findByRole("heading", { level: 1, name: "build-1" });
    expect(title).toBeVisible();
    expect(title).toHaveClass("font-mono"); // a machine's name
    const about = screen.getByRole("region", { name: "About build-1" });
    expect(about).toHaveTextContent("203.0.113.7");
    expect(about).toHaveTextContent("RoleBuild Node");
    expect(about).toHaveTextContent("Docker29.1.2");
    expect(within(about).getByRole("button", { name: "Status: Healthy" })).toBeVisible();
    const crumbs = screen.getByRole("navigation", { name: "Breadcrumb" });
    expect(within(crumbs).getByRole("link", { name: "Nodes" })).toHaveAttribute("href", "/nodes");
  });

  it("shows when it was last refreshed and, after a failure, why", async () => {
    renderApp("/nodes/b1", {
      api: nodeApi(
        anAddedNode({
          docker_version: "29.1.2",
          refreshed_at: new Date(Date.now() - 2 * 3600_000).toISOString(),
          refresh_error: "E: Could not get lock /var/lib/dpkg/lock-frontend",
        }),
      ),
    });

    const about = await screen.findByRole("region", { name: "About build-1" });
    expect(about).toHaveTextContent("Node refreshed2h ago");
    expect(about).toHaveTextContent(
      "The last Node refresh failed: E: Could not get lock /var/lib/dpkg/lock-frontend",
    );
  });

  it("says it hasn't been refreshed yet before its first Node refresh", async () => {
    renderApp("/nodes/b1", { api: nodeApi(anAddedNode({ docker_version: "29.1.2" })) });

    const about = await screen.findByRole("region", { name: "About build-1" });
    expect(about).toHaveTextContent("Node refreshedNot yet");
    expect(about).not.toHaveTextContent("failed");
  });

  it("starts a Node refresh with Refresh now and shows it running", async () => {
    const { user, calls } = renderApp("/nodes/b1", {
      api: {
        ...nodeApi(anAddedNode()),
        "POST /api/v1/nodes/b1/refresh": () =>
          json<NodeDetail>(anAddedNode({ refreshing: true }), { status: 202 }),
      },
    });
    const about = await screen.findByRole("region", { name: "About build-1" });

    await user.click(within(about).getByRole("button", { name: "Refresh now" }));

    expect(await within(about).findByText("Refreshing…")).toBeVisible();
    expect(within(about).queryByRole("button", { name: "Refresh now" })).toBeNull();
    expect(calls.some((c) => c.method === "POST" && c.path === "/api/v1/nodes/b1/refresh")).toBe(
      true,
    );
  });

  it("says why Refresh now was refused", async () => {
    const refusal = "build-1 can't be refreshed: its Node agent isn't connected";
    const { user } = renderApp("/nodes/b1", {
      api: {
        ...nodeApi(anAddedNode()),
        "POST /api/v1/nodes/b1/refresh": () =>
          json<ErrorResponse>({ error: refusal }, { status: 409 }),
      },
    });
    const about = await screen.findByRole("region", { name: "About build-1" });

    await user.click(within(about).getByRole("button", { name: "Refresh now" }));

    expect(await within(about).findByText(`Couldn't refresh build-1: ${refusal}`)).toBeVisible();
  });

  it("charts its Usage: CPU, memory, load and each disk", async () => {
    const { calls } = renderApp("/nodes/b1", { api: nodeApi(anAddedNode()) });

    expect(await chart("CPU")).toHaveTextContent("Average 40.0%, highest 60.0%");
    const memory = await chart("Memory");
    expect(memory).toHaveTextContent("Highest 3.0 GiB of 4.0 GiB");
    expect(memory).toHaveTextContent("Dashed: the Node's memory");
    expect(await chart("Load")).toHaveTextContent("Average 1.00, highest 1.50");
    expect(await chart("Disk /")).toHaveTextContent("Highest 20.0 GiB of 50.0 GiB");
    expect(calls.map((c) => c.path)).toContain("/api/v1/nodes/b1/usage?range=1h");
  });

  it("offers the Overview's ranges and keeps the one chosen in its address", async () => {
    const { user, calls } = renderApp("/nodes/b1", {
      api: nodeApi(anAddedNode(), { "1h": hour, "7d": week }),
    });
    const range = await screen.findByRole("group", { name: "Range" });
    expect(
      within(range)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["1 h", "24 h", "7 d"]);

    await user.click(within(range).getByRole("button", { name: "7 d" }));

    expect(await chart("Load")).toHaveTextContent("Average 0.25, highest 0.25");
    expect(calls.map((c) => c.path)).toContain("/api/v1/nodes/b1/usage?range=7d");
    expect(new URLSearchParams(window.location.search).get("range")).toBe("7d");
  });

  it("shows a Node whose Node agent isn't connected as can't be reached, its Docker version unknown", async () => {
    renderApp("/nodes/b1", {
      api: nodeApi(
        anAddedNode({
          status: { level: "unreachable", reasons: ["Its Node agent isn't connected"] },
        }),
      ),
    });

    const about = await screen.findByRole("region", { name: "About build-1" });
    expect(
      within(about).getByRole("button", {
        name: "Status: Can't be reached. Its Node agent isn't connected",
      }),
    ).toBeVisible();
    expect(about).toHaveTextContent("DockerUnknown");
  });

  it("renames the Node, showing a name another Node has beside the field", async () => {
    let node = anAddedNode();
    const sent: unknown[] = [];
    const { user } = renderApp("/nodes/b1", {
      api: {
        ...nodeApi(node),
        "GET /api/v1/nodes/b1": () => json<NodeDetail>(node),
        "PUT /api/v1/nodes/b1": async (req) => {
          const body = (await req.json()) as NodeSettings;
          sent.push(body);
          if (body.name === "node-1") {
            return json<ErrorResponse>(
              { error: "a Node named node-1 already exists", field: "name" },
              { status: 409 },
            );
          }
          node = { ...node, name: body.name };
          return json(node);
        },
      },
    });

    await user.click(await screen.findByRole("button", { name: "Rename" }));
    const dialog = screen.getByRole("dialog", { name: "Rename build-1" });
    const name = within(dialog).getByLabelText("Name");
    expect(name).toHaveValue("build-1");
    await user.clear(name);
    await user.type(name, "node-1");
    await user.click(within(dialog).getByRole("button", { name: "Rename" }));
    expect(await within(dialog).findByText("a Node named node-1 already exists")).toBeVisible();

    await user.clear(name);
    await user.type(name, "builder");
    await user.click(within(dialog).getByRole("button", { name: "Rename" }));

    expect(await screen.findByRole("heading", { level: 1, name: "builder" })).toBeVisible();
    expect(sent).toEqual([{ name: "node-1" }, { name: "builder" }] satisfies NodeSettings[]);
  });

  it("is opened from the Nodes page", async () => {
    const { user } = renderApp("/nodes", {
      api: {
        ...imageCleanupApi,
        "GET /api/v1/nodes": () => json<NodeListItem[]>([anAppNode(), anAddedNode()]),
        ...nodeApi(anAddedNode()),
      },
    });

    await user.click(await screen.findByRole("link", { name: "build-1" }));

    expect(await screen.findByRole("heading", { level: 1, name: "build-1" })).toBeVisible();
    expect(window.location.pathname).toBe("/nodes/b1");
  });

  it("says so for a Node that doesn't exist", async () => {
    renderApp("/nodes/nope", {
      api: { "GET /api/v1/nodes/nope": () => status(404) },
    });

    expect(await screen.findByRole("heading", { name: "Node not found" })).toBeVisible();
    expect(screen.getByRole("link", { name: "Back to Nodes" })).toHaveAttribute("href", "/nodes");
  });
});

describe("an added Node's Firewall", () => {
  const firewallPath = "GET /api/v1/nodes/b1/firewall";
  const removal = () => screen.getByRole("region", { name: "Remove this Node" });

  it("shows on its page as on the Security page, above its removal", async () => {
    renderApp("/nodes/a1", {
      api: {
        ...nodeApi(anAddedNode({ id: "a1", role: "app", name: "app-1" })),
        "GET /api/v1/nodes/a1/firewall": () =>
          json<Firewall>(
            aFirewall({
              rules: [
                {
                  id: "r1",
                  text: "allow 443/tcp",
                  port: "443",
                  protocol: "tcp",
                  note: "web",
                  required: true,
                  ssh: false,
                },
              ],
              required_ports: [
                { port: 80, for: "domains", open: false, by_rule: false },
                { port: 443, for: "domains", open: true, by_rule: true },
              ],
            }),
          ),
      },
    });

    const rules = await screen.findByRole("table", { name: "Firewall rules" });
    expect(
      within(rules).getByRole("row", { name: /443.*Required port.*TCP.*Anyone.*web/ }),
    ).toBeVisible();
    const required = screen.getByRole("table", { name: "Required ports" });
    expect(
      within(required).getByRole("row", { name: /80.*Not guaranteed for every source/ }),
    ).toBeVisible();
    expect(
      rules.compareDocumentPosition(removal()) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("has no Required ports to show on the Build Node", async () => {
    renderApp("/nodes/b1", { api: nodeApi(anAddedNode()) });

    expect(await screen.findByRole("table", { name: "Firewall rules" })).toBeVisible();
    expect(screen.queryByRole("table", { name: "Required ports" })).toBeNull();
  });

  it("opens, edits and closes ports in that Node's own Firewall", async () => {
    const firewall = aFirewall();
    const { user } = renderApp("/nodes/b1", {
      api: {
        ...nodeApi(anAddedNode()),
        [firewallPath]: () => json<Firewall>(firewall),
        "POST /api/v1/nodes/b1/firewall/rules": () => {
          firewall.rules.push({
            id: "r1",
            text: "allow 9000/tcp",
            port: "9000",
            protocol: "tcp",
            required: false,
            ssh: false,
          });
          return status(204);
        },
        "DELETE /api/v1/nodes/b1/firewall/rules/r1": () => {
          firewall.rules = [];
          return status(204);
        },
        "PUT /api/v1/nodes/b1/firewall/rules/r1": () => {
          firewall.rules[0]!.source = "10.0.0.0/8";
          return status(204);
        },
      },
    });
    await user.click(await screen.findByRole("button", { name: "Open port" }));
    const open = screen.getByRole("dialog", { name: "Open port" });
    await user.type(within(open).getByLabelText("Port"), "9000");
    await user.click(within(open).getByRole("button", { name: "Open port" }));

    await user.click(await screen.findByRole("button", { name: "Edit allow 9000/tcp" }));
    const edit = screen.getByRole("dialog", { name: "Edit port 9000" });
    await user.type(within(edit).getByLabelText("Source (optional)"), "10.0.0.0/8");
    await user.click(within(edit).getByRole("button", { name: "Save" }));
    expect(await screen.findByRole("cell", { name: "10.0.0.0/8" })).toBeVisible();

    await user.click(await screen.findByRole("button", { name: "Close allow 9000/tcp" }));
    const close = screen.getByRole("dialog", { name: "Close port 9000?" });
    await user.click(within(close).getByRole("button", { name: "Close port" }));
    expect(await screen.findByText("The Firewall has no rules.")).toBeVisible();
  });

  it("warns about what the Build Node's Firewall doesn't control", async () => {
    renderApp("/nodes/b1", {
      api: {
        ...nodeApi(anAddedNode()),
        [firewallPath]: () =>
          json<Firewall>(
            aFirewall({
              default_allows: true,
              published_containers: [{ name: "web", ports: [{ port: 8080, protocol: "tcp" }] }],
            }),
          ),
      },
    });

    const published = await screen.findByRole("region", { name: "Ports Docker publishes" });
    expect(within(published).getByRole("row", { name: "web 8080/tcp" })).toBeVisible();
    const warning = screen.getByRole("alert");
    expect(warning).toHaveTextContent("sudo ufw default deny incoming");
    expect(warning).not.toHaveTextContent("Required port");
  });

  it("says the Node can't be reached while its Node agent isn't connected, and reads again when asked", async () => {
    let connected = false;
    const { user } = renderApp("/nodes/b1", {
      api: {
        ...nodeApi(anAddedNode()),
        [firewallPath]: () =>
          connected
            ? json<Firewall>(aFirewall())
            : json<ErrorResponse>(
                { error: "Node b1 can't be reached: its Node agent isn't connected" },
                { status: 503 },
              ),
      },
    });

    const panel = await screen.findByRole("region", { name: "Firewall" });
    expect(panel).toHaveTextContent(
      "This Node can't be reached: its Node agent isn't connected. Its Firewall shows once it is.",
    );
    expect(panel).not.toHaveTextContent("journalctl");

    connected = true;
    await user.click(within(panel).getByRole("button", { name: "Try again now" }));
    expect(await screen.findByRole("table", { name: "Firewall rules" })).toBeVisible();
  });

  it("isn't read while the Node is being set up", async () => {
    const { calls } = renderApp("/nodes/b1", {
      api: nodeApi(anAddedNode({ status: { level: "setting_up", reasons: ["Setting up"] } })),
    });

    expect(await screen.findByRole("region", { name: "Remove this Node" })).toBeVisible();
    expect(calls.map((c) => c.path)).not.toContain("/api/v1/nodes/b1/firewall");
  });
});

describe("removing an added Node", () => {
  async function openDialog(node = anAddedNode(), removed: Api[string] = () => status(204)) {
    const view = renderApp("/nodes/b1", {
      api: {
        ...nodeApi(node),
        "DELETE /api/v1/nodes/b1": removed,
        ...imageCleanupApi,
        "GET /api/v1/nodes": () => json<NodeListItem[]>([anAppNode()]),
      },
    });
    await view.user.click(await screen.findByRole("button", { name: "Remove" }));
    return { ...view, dialog: screen.getByRole("dialog", { name: "Remove build-1?" }) };
  }

  it("says what removal does and that Docker stays, before anything is removed", async () => {
    const { dialog, calls } = await openDialog();

    expect(dialog).toHaveAccessibleDescription(/builds go back to the App Node/);
    expect(dialog).toHaveAccessibleDescription(/takes its Node agent off the server/);
    expect(dialog).toHaveAccessibleDescription(/Docker stays/);
    expect(dialog).toHaveAccessibleDescription(/Usage is deleted/);
    expect(dialog).not.toHaveAccessibleDescription(/by hand/);
    expect(calls.some((c) => c.method === "DELETE")).toBe(false);
  });

  it("removes it and returns to the Nodes page", async () => {
    const { user, dialog, calls } = await openDialog();

    await user.click(within(dialog).getByRole("button", { name: "Remove Node" }));

    await waitFor(() => expect(window.location.pathname).toBe("/nodes"));
    expect(screen.getByRole("heading", { level: 1, name: "Nodes" })).toBeVisible();
    expect(calls.filter((c) => c.method === "DELETE").map((c) => c.path)).toEqual([
      "/api/v1/nodes/b1",
    ]);
  });

  it("warns that a Node that can't be reached keeps its Node agent until it is removed by hand", async () => {
    const { dialog } = await openDialog(
      anAddedNode({
        status: { level: "unreachable", reasons: ["Its Node agent isn't connected"] },
      }),
    );

    expect(dialog).toHaveAccessibleDescription(/can't be reached/);
    expect(dialog).toHaveAccessibleDescription(/remove its Node agent by hand/);
  });

  it("shows a refusal in the dialog, which stays open", async () => {
    const { user, dialog } = await openDialog(anAddedNode(), () =>
      json({ error: "build-1 is being set up" }, { status: 409 }),
    );

    await user.click(within(dialog).getByRole("button", { name: "Remove Node" }));

    expect(await within(dialog).findByText(/build-1 is being set up/)).toBeVisible();
    expect(window.location.pathname).toBe("/nodes/b1");
  });
});

describe("an added App Node's page", () => {
  const a1 = anAddedNode({
    id: "a1",
    role: "app",
    name: "app-1",
    hostname: "app-1",
    public_ip: "203.0.113.20",
  });

  async function openPublicIP(put: Api[string]) {
    let node: NodeDetail = a1;
    const view = renderApp("/nodes/a1", {
      api: {
        ...nodeApi(a1),
        "GET /api/v1/nodes/a1": () => json<NodeDetail>(node),
        "PUT /api/v1/nodes/a1/public-ip": async (req) => {
          const res = await put(req);
          if (res.ok) node = (await res.clone().json()) as NodeDetail;
          return res;
        },
      },
    });
    const about = await screen.findByRole("region", { name: "About app-1" });
    await view.user.click(within(about).getByRole("button", { name: "Change Public IP" }));
    return { ...view, about, dialog: screen.getByRole("dialog", { name: "Public IP of app-1" }) };
  }

  it("doesn't offer Refresh now", async () => {
    renderApp("/nodes/a1", { api: nodeApi(a1) });

    const about = await screen.findByRole("region", { name: "About app-1" });
    expect(about).toHaveTextContent("Node refreshedNot yet");
    expect(within(about).queryByRole("button", { name: "Refresh now" })).toBeNull();
  });

  it("shows the Public IP its Domains point at, which the Admin can set in place of the one its Node agent reports", async () => {
    const set = { ...a1, public_ip: "198.51.100.4", public_ip_override: "198.51.100.4" };
    const { user, calls, about, dialog } = await openPublicIP(() => json<NodeDetail>(set));

    expect(about).toHaveTextContent("RoleApp Node");
    expect(about).toHaveTextContent("Public IP203.0.113.20");
    const input = within(dialog).getByLabelText("Public IP");
    expect(input).toHaveValue("");
    expect(input).toHaveAttribute("placeholder", "203.0.113.20");
    await user.type(input, "198.51.100.4");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(about).toHaveTextContent("Public IP198.51.100.4"));
    expect(dialog).not.toBeVisible();
    const put = calls.find((c) => c.method === "PUT");
    expect(await put?.request.json()).toEqual({
      public_ip: "198.51.100.4",
    } satisfies SetNodePublicIP);
  });

  it("shows a refused Public IP beside it, keeping the dialog open", async () => {
    const refusal = "give an IPv4 address, such as 203.0.113.7";
    const { user, dialog } = await openPublicIP(() =>
      json<ErrorResponse>({ error: refusal, field: "public_ip" }, { status: 400 }),
    );

    const input = within(dialog).getByLabelText("Public IP");
    await user.type(input, "app-1.example.com");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(await within(dialog).findByText(refusal)).toBeVisible();
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveValue("app-1.example.com");
  });

  it("says removing it takes its Node agent off the server, and nothing about builds", async () => {
    const { user } = renderApp("/nodes/a1", { api: nodeApi(a1) });

    await user.click(await screen.findByRole("button", { name: "Remove" }));

    const dialog = screen.getByRole("dialog", { name: "Remove app-1?" });
    expect(dialog).toHaveAccessibleDescription(/takes its Node agent off the server/);
    expect(dialog).not.toHaveAccessibleDescription(/build/);
  });
});
