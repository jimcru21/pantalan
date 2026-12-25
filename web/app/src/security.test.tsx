import { act, screen, waitFor, within } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  FirstNodeID,
  SSHProtectionUnverified,
  type Firewall,
  type FirewallRule,
  type PortRule,
  type SSHChange,
  type SSHProtection,
  type SSHStatus,
} from "@/api/generated/domain";
import { json, status, type Api } from "@/test/network";
import { overviewApi, unavailableSSH } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";
import { setHidden } from "@/test/visibility";

const path = "/api/v1/nodes/node/firewall";
const sshPath = "/api/v1/nodes/node/ssh";
const agent = createAgent();
const sshReads = unavailableSSH(FirstNodeID);

const aRule = (over: Partial<FirewallRule>): FirewallRule => ({
  id: over.text ?? "r",
  text: "allow 9000/tcp",
  required: false,
  ssh: false,
  ...over,
});

const aFirewall = (over: Partial<Firewall> = {}): Firewall => ({
  state: "on",
  rules: [
    aRule({ text: "allow 80/tcp", port: "80", protocol: "tcp", note: "pantalan", required: true }),
    aRule({ text: "allow 22/tcp", port: "22", protocol: "tcp", note: "pantalan-ssh", ssh: true }),
    aRule({
      text: "allow from 10.0.0.0/8 to any port 6000:6010",
      port: "6000:6010",
      protocol: "both",
      source: "10.0.0.0/8",
    }),
    aRule({ text: "deny 3306/tcp", note: "no database" }),
  ],
  required_ports: [
    { port: 80, for: "domains", open: true, by_rule: true },
    { port: 443, for: "domains", open: false, by_rule: false },
    { port: 8443, for: "dashboard", open: true, by_rule: true },
    { port: 8444, for: "admin_tools", open: true, by_rule: true },
  ],
  ssh_ports: [22],
  default_allows: false,
  published_containers: [],
  ssh_to_open: [],
  turning_on: false,
  ...over,
});

const empty = {
  rules: [],
  required_ports: [],
  ssh_ports: [],
  default_allows: false,
  published_containers: [],
  ssh_to_open: [],
  turning_on: false,
};

const renderSecurity = (firewall: Firewall) =>
  renderApp("/security", { api: { ...sshReads, [`GET ${path}`]: () => json(firewall) } });

const rowsOf = (table: HTMLElement) =>
  within(table)
    .getAllByRole("row")
    .slice(1)
    .map((r) =>
      within(r)
        .getAllByRole("cell")
        .map((c) => c.textContent),
    );

describe("the Security page", () => {
  it("lifts only the selected SSH ban even when listener coverage drifted", async () => {
    const protection = `${sshPath}/protection`;
    const ip = "2001:db8::2";
    const problem = "Pantalan couldn't verify that bans cover all active SSH ports.";
    let readFails = false;
    let ips = ["192.0.2.1", ip];
    const unban = vi.fn(() => {
      ips = ["192.0.2.1"];
      return json<SSHProtection>({
        state: SSHProtectionUnverified,
        managed: true,
        active_bans: ips,
      });
    });
    const { user } = renderApp("/security/bans", {
      api: {
        ...sshReads,
        [`GET ${path}`]: () => json(aFirewall()),
        "GET /api/v1/bans": () =>
          readFails
            ? status(503)
            : json({
                nodes: [
                  {
                    node_id: FirstNodeID,
                    node_name: "Origin",
                    state: SSHProtectionUnverified,
                    problem,
                    bans: ips.map((ip) => ({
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
        [`POST ${protection}/unban/${encodeURIComponent(ip)}`]: unban,
      },
    });
    const panel = within(await screen.findByRole("region", { name: "Active bans" }));
    const button = await panel.findByRole("button", { name: `Unban ${ip} on Origin` });
    expect(panel.getByText(ip)).toBeVisible();
    await user.click(button);
    const dialog = within(screen.getByRole("dialog", { name: "Lift SSH ban?" }));
    expect(agent.snapshot().some((entry) => entry.label === "Lift ban")).toBe(true);
    const attempt = await agent.act({ steps: [{ ref: "Lift ban", action: "press" }] });
    expect(attempt.ok).toBe(false);
    expect(unban).not.toHaveBeenCalled();

    await user.click(dialog.getByRole("button", { name: "Lift ban" }));
    expect(await panel.findByText(/Ban lifted for/)).toHaveTextContent(
      `Ban lifted for ${ip} on Origin.`,
    );
    expect(panel.queryByRole("button", { name: `Unban ${ip} on Origin` })).not.toBeInTheDocument();
    expect(panel.getByRole("button", { name: "Unban 192.0.2.1 on Origin" })).toBeVisible();
    expect(await panel.findByText(problem)).toBeVisible();
    expect(panel.getByText("SSH enforcement unverified.")).toBeVisible();

    readFails = true;
    await user.click(panel.getByRole("button", { name: "Check bans now" }));
    expect(await panel.findByText("Couldn’t read active bans. Check again.")).toBeVisible();
    expect(panel.queryByText("No active SSH bans.")).not.toBeInTheDocument();
    readFails = false;
    await user.click(panel.getByRole("button", { name: "Check bans now" }));
    expect(await panel.findByRole("button", { name: "Unban 192.0.2.1 on Origin" })).toBeVisible();
    expect(unban).toHaveBeenCalledTimes(1);
  });

  it("shows read-only SSH sign-in settings separately from the Firewall", async () => {
    const { user } = renderApp("/security", {
      api: {
        ...sshReads,
        [`GET ${path}`]: () => json(aFirewall()),
        [`GET ${sshPath}`]: () =>
          json<SSHStatus>({
            state: "available",
            ports: [22, 2223],
            password: "disabled",
            root: "key_only",
          }),
      },
    });

    expect(await screen.findByRole("region", { name: "Firewall" })).toBeVisible();
    expect(screen.queryByRole("region", { name: "SSH sign-in settings" })).toBeNull();
    await user.click(screen.getByRole("link", { name: "SSH" }));
    const ssh = await screen.findByRole("region", { name: "SSH sign-in settings" });
    expect(await within(ssh).findByText("22, 2223")).toBeVisible();
    expect(within(ssh).getByText("Key only")).toBeVisible();
    expect(within(ssh).getByText("Disabled")).toBeVisible();
    expect(within(ssh).queryByRole("button")).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Firewall" })).toBeNull();
  });

  it("asks the Admin to test a fresh SSH login and lets them confirm or revert", async () => {
    let report: SSHStatus = {
      state: "available",
      password: "allowed",
      password_managed: false,
      root: "key_only",
      root_managed: false,
      ports: [2222],
    };
    const pending: SSHChange = {
      id: "latest-change",
      state: "pending",
      deadline: new Date(Date.now() + 299_000).toISOString(),
    };
    const { user, calls } = renderApp("/security/ssh", {
      api: {
        ...sshReads,
        [`GET ${path}`]: () => json(aFirewall()),
        [`GET ${sshPath}`]: () => json(report),
        [`POST ${sshPath}/apply`]: async (req) => {
          const { root } = await req.json();
          report = {
            ...report,
            root: root === "disable" ? "disabled" : "key_only",
            change: pending,
          };
          return status(204);
        },
        [`POST ${sshPath}/confirm`]: async (req) => {
          expect(await req.json()).toEqual({ id: pending.id });
          report = { ...report, root_managed: true, change: { ...pending, state: "confirmed" } };
          return status(204);
        },
        [`POST ${sshPath}/revert`]: async (req) => {
          expect(await req.json()).toEqual({ id: pending.id });
          report = { ...report, root: "disabled", change: { ...pending, state: "reverted" } };
          return status(204);
        },
      },
    });
    const panel = within(await screen.findByRole("region", { name: "SSH sign-in settings" }));
    const apply = await panel.findByRole("button", { name: "Disable direct root login" });
    expect(screen.queryByRole("link", { name: /SSH change needs confirmation/ })).toBeNull();
    expect(agent.snapshot().map((entry) => entry.label)).toEqual(
      expect.arrayContaining(["Disable direct root login", "Disable password sign-in"]),
    );
    apply.focus();
    await user.keyboard("{Enter}");
    const review = screen.getByRole("dialog", { name: "Disable direct root login?" });
    expect(review).toHaveAccessibleDescription(
      /non-root user.*five minutes.*reverts automatically/,
    );
    const start = () => within(review).getByRole("button", { name: "Start temporary change" });
    const attempt = await agent.act({
      steps: [{ ref: "Start temporary change", action: "press" }],
    });
    expect(attempt.ok).toBe(false);
    expect(calls.some((call) => call.method === "POST")).toBe(false);
    await user.click(within(review).getByRole("button", { name: "Cancel" }));
    expect(apply).toHaveFocus();
    expect(calls.some((call) => call.method === "POST")).toBe(false);
    await user.click(apply);
    await user.click(start());
    expect(await panel.findByText(/test a fresh SSH login using your usual client/i)).toBeVisible();
    expect(panel.getByText(/\d:\d{2} left/)).toBeVisible();
    expect(
      panel.getByText(/policies below include the temporary, unconfirmed change/),
    ).toBeVisible();
    const notice = screen.getByRole("link", { name: /SSH change needs confirmation by/ });
    expect(notice.querySelector("time")).toHaveAttribute("datetime", pending.deadline);
    expect(document.querySelector(notice.getAttribute("href")!)).toContainElement(
      panel.getByText("Temporary SSH sign-in change"),
    );
    const confirm = panel.getByRole("button", { name: "I tested a fresh login — confirm" });
    expect(panel.getByRole("button", { name: "Revert now" })).toBeVisible();
    expect(
      panel.queryByRole("button", { name: "Disable password sign-in" }),
    ).not.toBeInTheDocument();
    expect(panel.queryByRole("textbox")).not.toBeInTheDocument();
    await user.click(confirm);
    expect(await panel.findByText("SSH sign-in change confirmed.")).toBeVisible();
    expect(notice).not.toBeInTheDocument();
    await user.click(panel.getByRole("button", { name: "Remove Pantalan’s root restriction" }));
    await user.click(
      within(screen.getByRole("dialog", { name: "Remove Pantalan’s root restriction?" })).getByRole(
        "button",
        { name: "Start temporary change" },
      ),
    );
    await user.click(await panel.findByRole("button", { name: "Revert now" }));
    expect(await panel.findByText("Previous SSH sign-in settings restored.")).toBeVisible();
  });

  it("does not offer another SSH change until the Admin checks an uncertain outcome", async () => {
    const policy: SSHStatus = {
      state: "available",
      password: "allowed",
      password_managed: false,
      ports: [22],
    };
    const apply = vi.fn(() => status(500));
    let report = policy;
    const { user } = renderApp("/security/ssh", {
      api: {
        ...sshReads,
        [`GET ${path}`]: () => json(aFirewall()),
        [`GET ${sshPath}`]: () => json(report),
        [`POST ${sshPath}/apply`]: apply,
      },
    });
    const panel = within(await screen.findByRole("region", { name: "SSH sign-in settings" }));
    await user.click(await panel.findByRole("button", { name: "Disable password sign-in" }));
    await user.click(
      within(screen.getByRole("dialog")).getByRole("button", { name: "Start temporary change" }),
    );
    expect(await panel.findByRole("alert")).toHaveTextContent(
      "Couldn't verify that the SSH change was applied.",
    );
    await user.click(screen.getByRole("link", { name: "Firewall" }));
    expect(screen.queryByRole("region", { name: "SSH sign-in settings" })).toBeNull();
    await user.click(screen.getByRole("link", { name: "SSH" }));
    expect(await panel.findByRole("alert")).toBeVisible();
    expect(panel.queryByRole("button", { name: "Disable password sign-in" })).toBeNull();

    report = {
      ...policy,
      password: "disabled",
      change: { id: "late-change", state: "pending" },
    };
    await user.click(panel.getByRole("button", { name: "Check status now" }));
    expect(await panel.findByRole("button", { name: "Revert now" })).toBeVisible();
    expect(panel.queryByRole("alert")).toBeNull();
    expect(apply).toHaveBeenCalledTimes(1);
  });

  afterEach(() => {
    vi.useRealTimers();
    setHidden(false);
  });

  it("is in the sidebar and shows the Firewall's rules, what Pantalan needs marked", async () => {
    const { user } = renderApp("/", {
      api: { ...overviewApi(), ...sshReads, [`GET ${path}`]: () => json(aFirewall()) },
    });
    await user.click(await screen.findByRole("link", { name: "Security" }));

    const rules = await screen.findByRole("table", { name: "Firewall rules" });
    expect(screen.getByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    expect(rowsOf(rules)).toEqual([
      ["80Required port", "TCP", "Anyone", "pantalan", "Edit"],
      ["22SSH", "TCP", "Anyone", "pantalan-ssh", "EditClose"],
      ["6000:6010", "TCP and UDP", "10.0.0.0/8", "", "EditClose"],
      ["deny 3306/tcp", "no database", "Remove"],
    ]);
    expect(
      within(screen.getByRole("region", { name: "Firewall" })).getByText("On"),
    ).toBeInTheDocument();
  });

  it("distinguishes Required ports that allow any TCP source from those that don't", async () => {
    renderSecurity(aFirewall());
    expect(rowsOf(await screen.findByRole("table", { name: "Required ports" }))).toEqual([
      ["80", "Domains and their Certificates", "Any source", ""],
      [
        "443",
        "Domains and their Certificates",
        "Not guaranteed for every source",
        "Allow TCP from anyone",
      ],
      ["8443", "The Dashboard", "Any source", ""],
      ["8444", "The databases' admin tools", "Any source", ""],
    ]);
  });

  it("shows the rules while the Firewall is off, and says they don't apply", async () => {
    renderSecurity(aFirewall({ state: "off" }));
    expect(await screen.findByText(/The Firewall is off, so it blocks nothing/)).toBeVisible();
    expect(rowsOf(screen.getByRole("table", { name: "Firewall rules" }))).toHaveLength(4);
    expect(
      within(screen.getByRole("table", { name: "Required ports" })).getAllByText("Rules inactive"),
    ).toHaveLength(4);
  });

  it("says when there are no rules", async () => {
    renderSecurity(aFirewall({ rules: [] }));
    expect(await screen.findByText("The Firewall has no rules.")).toBeVisible();
  });

  it.each([
    ["ufw isn't installed", { state: "not_installed" }, /ufw isn't installed on this Node/],
    [
      "firewalld manages the Node",
      { state: "managed_elsewhere", manager: "firewalld" },
      /firewalld manages this Node's firewall/,
    ],
    [
      "a ruleset of the Admin's manages it",
      { state: "managed_elsewhere", manager: "nftables" },
      /A custom nftables ruleset manages this Node's firewall/,
    ],
    ["there is no helper", { state: "unavailable" }, /The Firewall isn't available here/],
  ])("says so instead of showing rules when %s", async (_, over, message) => {
    renderSecurity({ ...empty, ...over });
    expect(await screen.findByText(message)).toBeVisible();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it.each(["on", "off"] as const)(
    "lists the containers the Firewall doesn't cover while it is %s",
    async (state) => {
      renderSecurity(
        aFirewall({
          state,
          published_containers: [
            { name: "only6", ports: [{ port: 8083, protocol: "tcp" }] },
            {
              name: "web",
              ports: [
                { port: 53, protocol: "udp" },
                { port: 8080, protocol: "tcp" },
              ],
            },
          ],
        }),
      );
      const panel = await screen.findByRole("region", { name: "Ports Docker publishes" });
      expect(panel).toHaveTextContent(/ahead of the Firewall, even when it denies the host port/);
      expect(rowsOf(within(panel).getByRole("table"))).toEqual([
        ["only6", "8083/tcp"],
        ["web", "53/udp, 8080/tcp"],
      ]);
      expect(
        screen.getByRole("table", { name: "Firewall rules" }).compareDocumentPosition(panel) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    },
  );

  it("lists wildcard Docker ports without exposing controls under another manager", async () => {
    renderSecurity({
      ...empty,
      state: "managed_elsewhere",
      manager: "nftables",
      published_containers: [{ name: "web", ports: [{ port: 8080, protocol: "tcp" }] }],
    });
    expect(await screen.findByText(/custom nftables ruleset/)).toBeVisible();
    expect(await screen.findByRole("cell", { name: "8080/tcp" })).toBeVisible();
    expect(screen.queryByRole("switch", { name: "Firewall" })).toBeNull();
  });

  it("uses verified Docker status and grants only the selected binding", async () => {
    const v4 = { address: "192.0.2.9", port: 8080, protocol: "tcp", container_port: 80 };
    const v6 = { ...v4, address: "::" };
    let report: Firewall = aFirewall({
      state: "off",
      docker_protection: { enabled: false, state: "off", exceptions: [] },
      published_containers: [{ id: "original", name: "web", ports: [v4, v6] }],
    });
    const pathForChange = `${path}/docker-protection`;
    const change = vi.fn(async (request: Request) => {
      const body = await request.json();
      if ("enabled" in body) {
        report = {
          ...report,
          docker_protection: report.docker_protection?.enabled
            ? { enabled: true, state: "active", exceptions: [] }
            : { enabled: true, state: "failed", reason: "Could not verify rules", exceptions: [] },
        };
      } else {
        report = {
          ...report,
          docker_protection: {
            enabled: true,
            state: "active",
            exceptions: [body.exception],
          },
        };
      }
      return status(204);
    });
    const { user } = renderApp("/security", {
      api: { ...sshReads, [`GET ${path}`]: () => json(report), [`PUT ${pathForChange}`]: change },
    });
    const panel = within(await screen.findByRole("region", { name: "Ports Docker publishes" }));
    const control = panel.getByRole("switch", {
      name: "Block direct access to Docker-published ports",
    });
    expect(control).not.toBeChecked();
    expect(
      agent
        .snapshot()
        .some((entry) => entry.label === "Block direct access to Docker-published ports"),
    ).toBe(true);
    await user.click(control);
    expect(await panel.findByText("Could not verify rules")).toBeVisible();
    expect(control).toBeChecked();
    expect(panel.getByRole("status")).toHaveTextContent("Failed");
    expect(panel.queryByRole("button", { name: /Allow direct access/ })).not.toBeInTheDocument();

    await user.click(panel.getByRole("button", { name: "Verify protection again" }));
    const approve = await panel.findByRole("button", {
      name: "Allow direct access to web 192.0.2.9:8080/tcp → 80",
    });
    await user.click(approve);
    const review = screen.getByRole("dialog", { name: "Allow direct access to this binding?" });
    expect(review).toHaveAccessibleDescription(/web.*192\.0\.2\.9:8080\/tcp.*remote connections/);
    expect(report.docker_protection?.exceptions).toEqual([]);
    await user.click(within(review).getByRole("button", { name: "Cancel" }));
    expect(approve).toHaveFocus();
    expect(report.docker_protection?.exceptions).toEqual([]);
    await user.click(approve);
    await user.click(within(review).getByRole("button", { name: "Grant binding exception" }));
    expect(
      await panel.findByRole("button", {
        name: "Revoke direct access to web 192.0.2.9:8080/tcp → 80",
      }),
    ).toBeVisible();
    expect(
      panel.getByRole("button", { name: "Allow direct access to web [::]:8080/tcp → 80" }),
    ).toBeVisible();
    expect(report.docker_protection?.exceptions).toEqual([
      { container_id: "original", binding: v4 },
    ]);
  });

  it("says when the containers can't be read, beneath the rules", async () => {
    renderSecurity(aFirewall({ containers_error: "docker: connection refused" }));
    const panel = await screen.findByRole("region", { name: "Ports Docker publishes" });
    expect(within(panel).getByRole("alert")).toHaveTextContent(
      /containers couldn't be read.*docker: connection refused/,
    );
    expect(rowsOf(screen.getByRole("table", { name: "Firewall rules" }))).toHaveLength(4);
  });

  it.each(["on", "off"] as const)(
    "warns, with the command, when ufw's default lets ports in while it is %s",
    async (state) => {
      renderSecurity(aFirewall({ state, default_allows: true }));
      const warning = await screen.findByRole("alert");
      expect(warning).toHaveTextContent(/closing a port does nothing/);
      expect(warning).toHaveTextContent(/SSH and each Required port/);
      expect(within(warning).getByText("sudo ufw default deny incoming")).toBeVisible();
    },
  );

  it("shows neither when the Firewall is the whole story", async () => {
    renderSecurity(aFirewall());
    expect(await screen.findByRole("table", { name: "Firewall rules" })).toBeVisible();
    expect(screen.queryByRole("region", { name: "Ports Docker publishes" })).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("says when the Firewall can't be read", async () => {
    renderApp("/security", {
      api: {
        ...sshReads,
        [`GET ${path}`]: () => json({ error: "internal error" }, { status: 500 }),
      },
    });
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't read the Firewall.");
  });

  it("reads again when the browser tab comes back, and never polls", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { calls } = renderSecurity(aFirewall());
    const fetched = () => calls.filter((c) => c.path === path).length;
    await screen.findByRole("table", { name: "Firewall rules" });
    await act(() => vi.advanceTimersByTimeAsync(120_000));
    expect(fetched()).toBe(1);

    await act(async () => setHidden(true));
    await act(async () => setHidden(false));
    await vi.waitFor(() => expect(fetched()).toBe(2));
  });
});

describe("changing the Firewall", () => {
  // A Firewall whose changes show the next time it is read, as ufw's do.
  function renderChanging(firewall: Firewall, api: Api = {}) {
    const handlers: Api = {
      ...sshReads,
      [`GET ${path}`]: () => json(firewall),
      [`POST ${path}/rules`]: async (req) => {
        const port = (await req.clone().json()) as PortRule;
        const text = `allow ${port.port}/${port.protocol}`;
        firewall.rules.push(aRule({ text, port: port.port, protocol: port.protocol }));
        firewall.required_ports = firewall.required_ports.map((p) =>
          String(p.port) === port.port ? { ...p, open: true, by_rule: true } : p,
        );
        return status(204);
      },
      ...api,
    };
    return renderApp("/security", { api: handlers });
  }
  const rules = () => screen.findByRole("table", { name: "Firewall rules" });
  const sent = async (calls: { method: string; request: Request }[], method: string) =>
    Promise.all(calls.filter((c) => c.method === method).map((c) => c.request.clone().text()));

  async function openDialog(api: Api = {}) {
    const view = renderChanging(aFirewall(), api);
    await view.user.click(await screen.findByRole("button", { name: "Open port" }));
    return { ...view, dialog: screen.getByRole("dialog", { name: "Open port" }) };
  }

  it("opens a port with its protocol, source and note, and shows the new rule", async () => {
    const { user, dialog, calls } = await openDialog();
    await user.type(within(dialog).getByLabelText("Port"), "9000");
    await user.selectOptions(within(dialog).getByLabelText("Protocol"), "UDP");
    await user.type(within(dialog).getByLabelText("Source (optional)"), "203.0.113.7");
    await user.type(within(dialog).getByLabelText("Note (optional)"), "office");
    await user.click(within(dialog).getByRole("button", { name: "Open port" }));

    await waitFor(async () =>
      expect(within(await rules()).getByRole("row", { name: /9000.*UDP/ })).toBeVisible(),
    );
    expect(dialog).not.toHaveAttribute("open");
    expect((await sent(calls, "POST")).map((b) => JSON.parse(b) as unknown)).toEqual([
      { port: "9000", protocol: "udp", source: "203.0.113.7", note: "office" },
    ]);
  });

  it.each([
    ["port", "Port"],
    ["protocol", "Protocol"],
    ["source", "Source (optional)"],
    ["note", "Note (optional)"],
  ])("shows why the %s is refused beside it, and keeps what was typed", async (field, label) => {
    const { user, dialog } = await openDialog({
      [`POST ${path}/rules`]: () => json({ error: "not like that", field }, { status: 400 }),
    });
    await user.type(within(dialog).getByLabelText("Port"), "9000");
    await user.click(within(dialog).getByRole("button", { name: "Open port" }));

    const control = within(dialog).getByLabelText(label);
    await waitFor(() => expect(control).toHaveAccessibleDescription(/not like that/));
    expect(control).toHaveFocus();
    expect(within(dialog).getByLabelText("Port")).toHaveValue("9000");
  });

  it("says in the dialog why a port couldn't be opened", async () => {
    const { user, dialog } = await openDialog({
      [`POST ${path}/rules`]: () =>
        json({ error: "conflict: ufw isn't installed" }, { status: 409 }),
    });
    await user.type(within(dialog).getByLabelText("Port"), "9000");
    await user.click(within(dialog).getByRole("button", { name: "Open port" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("ufw isn't installed");
  });

  it("reviews any-source TCP access before opening a Required port", async () => {
    const { user, calls } = renderChanging(aFirewall());
    const opener = await screen.findByRole("button", {
      name: "Allow TCP from anyone for port 443",
    });
    await user.click(opener);
    const review = screen.getByRole("dialog", { name: "Add a Firewall rule for port 443?" });
    expect(review).toHaveAccessibleDescription(/allows TCP to port 443 from any source/);
    expect(await sent(calls, "POST")).toEqual([]);
    await user.click(within(review).getByRole("button", { name: "Cancel" }));
    expect(opener).toHaveFocus();
    expect(await sent(calls, "POST")).toEqual([]);
    await user.click(opener);
    await user.click(within(review).getByRole("button", { name: "Add TCP allow rule" }));

    const required = screen.getByRole("table", { name: "Required ports" });
    expect(await within(required).findByRole("row", { name: /^443.*Any source/ })).toBeVisible();
    await waitFor(() => expect(within(required).queryByRole("button")).toBeNull());
    expect((await sent(calls, "POST")).map((b) => JSON.parse(b) as unknown)).toEqual([
      { port: "443", protocol: "tcp" },
    ]);
  });

  it("offers a rule for a Required port only ufw's default opens", async () => {
    const { user, calls } = renderChanging(
      aFirewall({ required_ports: [{ port: 8443, for: "dashboard", open: true, by_rule: false }] }),
    );
    expect(await screen.findByText("Any source by default")).toBeVisible();
    await user.click(
      await screen.findByRole("button", { name: "Add explicit allow for port 8443" }),
    );
    const review = screen.getByRole("dialog", { name: "Add a Firewall rule for port 8443?" });
    expect(review).toHaveAccessibleDescription(/default policy already allows this traffic/);
    await user.click(within(review).getByRole("button", { name: "Add TCP allow rule" }));
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Add explicit allow for port 8443" })).toBeNull(),
    );
    expect(await sent(calls, "POST")).toEqual(['{"port":"8443","protocol":"tcp"}']);
  });

  it("says why a Required port couldn't be opened", async () => {
    const { user } = renderChanging(aFirewall(), {
      [`POST ${path}/rules`]: () =>
        json({ error: 'conflict: the rule "deny 443" comes first' }, { status: 409 }),
    });
    await user.click(
      await screen.findByRole("button", { name: "Allow TCP from anyone for port 443" }),
    );
    const review = within(
      screen.getByRole("dialog", { name: "Add a Firewall rule for port 443?" }),
    );
    await user.click(review.getByRole("button", { name: "Add TCP allow rule" }));
    expect(await review.findByRole("alert")).toHaveTextContent(/port 443.*"deny 443" comes first/);
  });

  // aFirewall with the rule text gone once it is closed.
  function renderClosing(text: string, answer?: () => Response) {
    const firewall = aFirewall();
    const id = encodeURIComponent(text);
    return renderChanging(firewall, {
      [`DELETE ${path}/rules/${id}`]: () => {
        firewall.rules = firewall.rules.filter((r) => r.text !== text);
        return answer?.() ?? status(204);
      },
    });
  }

  it("closes a port once confirmed, and shows the rules without it", async () => {
    const text = "allow from 10.0.0.0/8 to any port 6000:6010";
    const { user, calls } = renderClosing(text);
    await user.click(await screen.findByRole("button", { name: `Close ${text}` }));
    const dialog = screen.getByRole("dialog", { name: "Close port 6000:6010?" });
    expect(dialog).toHaveAccessibleDescription(/stops letting 10\.0\.0\.0\/8 in on port 6000:6010/);
    expect(dialog).not.toHaveAccessibleDescription(/SSH/);
    expect(calls.some((c) => c.method === "DELETE")).toBe(false);

    await user.click(within(dialog).getByRole("button", { name: "Close port" }));
    await waitFor(async () => expect(rowsOf(await rules())).toHaveLength(3));
    expect(dialog).not.toHaveAttribute("open");
  });

  it("removes an unusual rule, shown as ufw prints it", async () => {
    const { user } = renderClosing("deny 3306/tcp");
    await user.click(await screen.findByRole("button", { name: "Remove deny 3306/tcp" }));
    const dialog = screen.getByRole("dialog", { name: "Remove this rule?" });
    expect(dialog).toHaveAccessibleDescription(/deny 3306\/tcp/);
    await user.click(within(dialog).getByRole("button", { name: "Remove rule" }));
    await waitFor(async () => expect(rowsOf(await rules())).toHaveLength(3));
  });

  it("warns that only the provider's console is left once SSH is closed", async () => {
    const { user } = renderClosing("allow 22/tcp");
    await user.click(await screen.findByRole("button", { name: "Close allow 22/tcp" }));
    expect(screen.getByRole("dialog", { name: "Close port 22?" })).toHaveAccessibleDescription(
      /If Pantalan is down too, only your server provider's console gets you back in/,
    );
  });

  it("says when the rule is gone already, and shows the rules as they are", async () => {
    const { user } = renderClosing("deny 3306/tcp", () =>
      json({ error: "not found: the rule is no longer in this Node's Firewall" }, { status: 404 }),
    );
    await user.click(await screen.findByRole("button", { name: "Remove deny 3306/tcp" }));
    const dialog = screen.getByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Remove rule" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(/no longer in this Node/);
    await waitFor(async () => expect(rowsOf(await rules())).toHaveLength(3));
    expect(dialog).toHaveAttribute("open");
  });

  it("doesn't offer to close a Required port", async () => {
    renderChanging(aFirewall());
    const row = within(await rules()).getByRole("row", { name: /80.*Required port/ });
    expect(within(row).queryByRole("button", { name: /^Close/ })).toBeNull();
  });

  // Opens the Edit dialog of the rule `text`, which an edit, answered 204
  // unless `answer` says otherwise, makes into what it sends.
  async function openEdit(text: string, answer?: () => Response) {
    const firewall = aFirewall();
    const view = renderChanging(firewall, {
      [`PUT ${path}/rules/${encodeURIComponent(text)}`]: async (req) => {
        if (answer) return answer();
        const port = (await req.clone().json()) as PortRule;
        firewall.rules = firewall.rules.map((r) =>
          r.text === text
            ? aRule({ ...port, text: "edited", source: port.source || undefined })
            : r,
        );
        return status(204);
      },
    });
    await view.user.click(await screen.findByRole("button", { name: `Edit ${text}` }));
    const dialog = screen.getByRole("dialog");
    return { ...view, dialog, field: (label: string) => within(dialog).getByLabelText(label) };
  }
  const range = "allow from 10.0.0.0/8 to any port 6000:6010";
  const sshWarning = /only your server provider's console gets you back in/;

  it("edits a rule's port, protocol, source and note, starting from what they are", async () => {
    const { user, dialog, field, calls } = await openEdit(range);
    expect(dialog).toHaveAccessibleName("Edit port 6000:6010");
    expect(field("Port")).toHaveValue("6000:6010");
    expect(field("Protocol")).toHaveValue("both");
    expect(field("Source (optional)")).toHaveValue("10.0.0.0/8");
    expect(field("Note (optional)")).toHaveValue("");

    await user.clear(field("Port"));
    await user.type(field("Port"), "7000");
    await user.selectOptions(field("Protocol"), "TCP");
    await user.clear(field("Source (optional)"));
    await user.type(field("Note (optional)"), "lan");
    expect(dialog).not.toHaveTextContent(sshWarning);
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(dialog).not.toHaveAttribute("open"));
    expect(rowsOf(await rules())[2]).toEqual(["7000", "TCP", "Anyone", "lan", "EditClose"]);
    expect((await sent(calls, "PUT")).map((b) => JSON.parse(b) as unknown)).toEqual([
      { port: "7000", protocol: "tcp", source: "", note: "lan" },
    ]);
  });

  it("warns, as closing it does, once an edit limits SSH", async () => {
    const { user, dialog, field } = await openEdit("allow 22/tcp");
    expect(dialog).not.toHaveTextContent(sshWarning);
    await user.type(field("Source (optional)"), "203.0.113.7");
    expect(within(dialog).getByRole("status")).toHaveTextContent(sshWarning);
    await user.clear(field("Source (optional)"));
    expect(dialog).not.toHaveTextContent(sshWarning);

    await user.selectOptions(field("Protocol"), "UDP");
    expect(dialog).toHaveTextContent(sshWarning);
    await user.selectOptions(field("Protocol"), "TCP and UDP");
    expect(dialog).not.toHaveTextContent(sshWarning);
    await user.type(field("Port"), "2");
    expect(dialog).toHaveTextContent(sshWarning);
  });

  it("makes a rule of Pantalan's the Admin's, and says so", async () => {
    const { user, dialog, field, calls } = await openEdit("allow 22/tcp");
    expect(field("Note (optional)")).toHaveValue("");
    expect(field("Note (optional)")).toHaveAccessibleDescription(/Saving takes pantalan-ssh away/);
    await user.type(field("Source (optional)"), "203.0.113.7");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(async () => expect(await sent(calls, "PUT")).toHaveLength(1));
    expect(JSON.parse((await sent(calls, "PUT"))[0]!)).toMatchObject({ note: "" });
  });

  it("doesn't offer to close or limit a Required port by editing its rule", async () => {
    const { dialog, field } = await openEdit("allow 80/tcp");
    expect(field("Port")).toHaveAttribute("readonly");
    expect(field("Port")).toHaveAccessibleDescription(/needs to keep this port reachable/);
    expect(field("Source (optional)")).toHaveAttribute("readonly");
    expect(
      within(dialog)
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual(["TCP", "TCP and UDP"]);
    expect(field("Note (optional)")).not.toHaveAttribute("readonly");
  });

  it("offers no Edit for an unusual rule", async () => {
    renderChanging(aFirewall());
    const row = within(await rules()).getByRole("row", { name: /deny 3306/ });
    expect(within(row).queryByRole("button", { name: /^Edit/ })).toBeNull();
  });

  it("shows why an edit is refused beside its field", async () => {
    const { user, dialog, field } = await openEdit(range, () =>
      json({ error: "not like that", field: "source" }, { status: 400 }),
    );
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(field("Source (optional)")).toHaveAccessibleDescription(/not like that/),
    );
    expect(field("Source (optional)")).toHaveFocus();
  });

  it("says in the dialog that both rules are there when the old one couldn't go", async () => {
    const { user, dialog } = await openEdit(range, () =>
      json(
        { error: "conflict: the old one couldn't be removed, so both are there" },
        { status: 409 },
      ),
    );
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(/both are there/);
    expect(dialog).toHaveAttribute("open");
  });
});

describe("turning the Firewall on and off", () => {
  function renderSwitch(firewall: Firewall, answer?: () => Response | Promise<Response>) {
    const api: Api = {
      ...sshReads,
      [`GET ${path}`]: () => json(firewall),
      [`PUT ${path}`]: async (req) => {
        const { on } = (await req.clone().json()) as { on: boolean };
        if (answer) return answer();
        Object.assign(firewall, { state: on ? "on" : "off" });
        return status(204);
      },
    };
    return renderApp("/security", { api });
  }
  const theSwitch = () => screen.findByRole("switch", { name: "Firewall" });
  const items = (dialog: HTMLElement) =>
    within(dialog)
      .getAllByRole("listitem")
      .map((li) => li.textContent);

  afterEach(() => {
    vi.useRealTimers();
    setHidden(false);
  });

  it("shows switch progress without polling, and refreshes once on completion and focus", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const firewall = aFirewall({ state: "off", ssh_ports: [22, 2222], ssh_to_open: [2222] });
    let finish!: (reply: Response) => void;
    const { user, calls } = renderSwitch(
      firewall,
      () => new Promise<Response>((resolve) => (finish = resolve)),
    );
    const firewallReads = () => calls.filter((c) => c.path === path && c.method === "GET").length;
    expect(await theSwitch()).not.toBeChecked();
    await user.click(await theSwitch());
    const dialog = screen.getByRole("dialog", { name: "Turn the Firewall on?" });
    expect(dialog).toHaveAccessibleDescription(
      /Rules Pantalan will add.*443.*2222.*Existing rules that allow traffic.*80.*6000:6010/,
    );
    expect(items(dialog)).toEqual([
      "443 TCP, anyone: Domains and their Certificates",
      "2222 TCP, anyone: SSH",
      "80 TCP, anyone: Domains and their Certificates",
      "8443 TCP, anyone: The Dashboard",
      "8444 TCP, anyone: The databases' admin tools",
      "22 TCP, anyone: SSH",
      "6000:6010 TCP and UDP, 10.0.0.0/8",
    ]);
    expect(calls.some((c) => c.method === "PUT")).toBe(false);

    await user.click(within(dialog).getByRole("button", { name: "Turn on" }));
    expect(await screen.findByText(/The Firewall is being turned on/)).toBeVisible();
    await waitFor(() => expect(dialog).not.toHaveAttribute("open"));
    expect(await theSwitch()).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Open port" })).toBeNull();

    await act(() => vi.advanceTimersByTimeAsync(30_000));
    expect(firewallReads()).toBe(1);
    Object.assign(firewall, { state: "on", turning_on: false });
    finish(status(204));
    await waitFor(async () => expect(await theSwitch()).toBeChecked());
    expect(screen.queryByText(/The Firewall is being turned on/)).toBeNull();
    expect(firewallReads()).toBe(2);

    await act(async () => setHidden(true));
    await act(async () => setHidden(false));
    await vi.waitFor(() => expect(firewallReads()).toBe(3));
    const put = calls.find((c) => c.method === "PUT")!;
    expect(await put.request.clone().text()).toBe('{"on":true}');
  });

  it("offers to install ufw where it is missing, and says when there is no SSH server", async () => {
    let finish!: (reply: Response) => void;
    const { user } = renderSwitch(
      { ...empty, state: "not_installed" },
      () => new Promise<Response>((resolve) => (finish = resolve)),
    );
    expect(await screen.findByText(/Turning it on installs ufw/)).toBeVisible();
    expect(screen.queryByRole("button", { name: "Open port" })).toBeNull();
    await user.click(await theSwitch());
    const dialog = screen.getByRole("dialog", { name: "Turn the Firewall on?" });
    expect(dialog).toHaveAccessibleDescription(/installs ufw first.*No SSH server was found/);
    await user.click(within(dialog).getByRole("button", { name: "Turn on" }));
    expect(await screen.findByText(/Installing ufw can take a few minutes/)).toBeVisible();
    finish(json({ error: "can't install ufw" }, { status: 409 }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /couldn't be turned on: can't install ufw/,
    );
  });

  it("shows progress after a reload and reads the saved failure on focus, without polling", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const firewall = { ...empty, state: "not_installed", turning_on: true };
    const { calls } = renderSwitch(firewall);
    expect(await screen.findByText(/The Firewall is being turned on/)).toBeVisible();
    expect(screen.getByText("Turning on…")).toBeVisible();
    expect(await theSwitch()).toBeDisabled();
    Object.assign(firewall, { turning_on: false, turn_on_error: "install ufw: no network" });
    await act(() => vi.advanceTimersByTimeAsync(30_000));
    expect(calls.filter((c) => c.path === path)).toHaveLength(1);
    await act(async () => setHidden(true));
    await act(async () => setHidden(false));
    expect(await screen.findByRole("alert")).toHaveTextContent(/install ufw: no network/);
    expect(await theSwitch()).toBeEnabled();
  });

  it("says who SSH is limited to by the Admin's own rules, and what isn't blocked", async () => {
    const { user } = renderSwitch(
      aFirewall({
        state: "off",
        default_allows: true,
        rules: [
          aRule({
            text: "allow from 203.0.113.7 to any port 22",
            port: "22",
            protocol: "tcp",
            source: "203.0.113.7",
            ssh: true,
          }),
          aRule({ text: "limit 2222/tcp" }),
          aRule({ text: "allow out 25" }),
        ],
        required_ports: [],
        published_containers: [{ name: "web", ports: [{ port: 8080, protocol: "tcp" }] }],
      }),
    );
    await user.click(await theSwitch());
    const dialog = screen.getByRole("dialog");
    expect(items(dialog)).toEqual(["22 TCP, 203.0.113.7: SSH", "limit 2222/tcp "]);
    expect(dialog).toHaveAccessibleDescription(/your own rules decide who it lets in/);
    expect(dialog).toHaveAccessibleDescription(/ufw's default on this Node lets in every other/);
    expect(dialog).toHaveAccessibleDescription(/Docker publishes stay reachable.*web/);
  });

  it("warns that every port becomes reachable before turning it off", async () => {
    const { user } = renderSwitch(aFirewall());
    await user.click(await theSwitch());
    const dialog = screen.getByRole("dialog", { name: "Turn the Firewall off?" });
    expect(dialog).toHaveAccessibleDescription(/Every port .* becomes reachable.*rules are kept/);
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(await theSwitch()).toBeChecked();
    expect(await theSwitch()).toHaveFocus();

    await user.click(await theSwitch());
    await user.click(within(dialog).getByRole("button", { name: "Turn off" }));
    await waitFor(async () => expect(await theSwitch()).not.toBeChecked());
    await waitFor(() => expect(dialog).not.toHaveAttribute("open"));
  });

  it("says in the dialog why it couldn't be turned off", async () => {
    const { user } = renderSwitch(aFirewall(), () =>
      json({ error: "conflict: ufw is busy" }, { status: 409 }),
    );
    await user.click(await theSwitch());
    const dialog = screen.getByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Turn off" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(/turn it off.*ufw is busy/);
    expect(await theSwitch()).toBeChecked();
  });

  it("says why it can't be turned on, and why it failed", async () => {
    renderSwitch(
      aFirewall({
        state: "off",
        cant_turn_on: "MANAGE_BUILTINS=yes in /etc/default/ufw",
        turn_on_error: "install ufw: no network",
      }),
    );
    expect(await theSwitch()).toBeDisabled();
    expect(await theSwitch()).toHaveAccessibleDescription(
      /can't be turned on: MANAGE_BUILTINS=yes/,
    );
    expect(screen.getByRole("alert")).toHaveTextContent(/couldn't be turned on: install ufw/);
  });
});
