import { act, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Firewall, FirewallRule } from "@/api/generated/domain";
import { json } from "@/test/network";
import { overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";
import { setHidden } from "@/test/visibility";

const path = "/api/v1/nodes/node/firewall";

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
    { port: 80, for: "domains", open: true },
    { port: 443, for: "domains", open: false },
    { port: 8443, for: "dashboard", open: true },
    { port: 8444, for: "admin_tools", open: true },
  ],
  ssh_ports: [22],
  default_allows: false,
  published_containers: [],
  ...over,
});

const empty = {
  rules: [],
  required_ports: [],
  ssh_ports: [],
  default_allows: false,
  published_containers: [],
};

const renderSecurity = (firewall: Firewall) =>
  renderApp("/security", { api: { [`GET ${path}`]: () => json(firewall) } });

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
  afterEach(() => {
    vi.useRealTimers();
    setHidden(false);
  });

  it("is in the sidebar and shows the Firewall's rules, what Pantalan needs marked", async () => {
    const { user } = renderApp("/", {
      api: { ...overviewApi(), [`GET ${path}`]: () => json(aFirewall()) },
    });
    await user.click(await screen.findByRole("link", { name: "Security" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Security" })).toBeVisible();
    expect(rowsOf(await screen.findByRole("table", { name: "Firewall rules" }))).toEqual([
      ["80Required port", "TCP", "Anyone", "pantalan"],
      ["22SSH", "TCP", "Anyone", "pantalan-ssh"],
      ["6000:6010", "TCP and UDP", "10.0.0.0/8", ""],
      ["deny 3306/tcp", "no database"],
    ]);
    expect(
      within(screen.getByRole("region", { name: "Firewall" })).getByText("On"),
    ).toBeInTheDocument();
  });

  it("shows which Required ports are open, and one with no rule as closed", async () => {
    renderSecurity(aFirewall());
    expect(rowsOf(await screen.findByRole("table", { name: "Required ports" }))).toEqual([
      ["80", "Domains and their Certificates", "Open"],
      ["443", "Domains and their Certificates", "Closed"],
      ["8443", "The Dashboard", "Open"],
      ["8444", "The databases' admin tools", "Open"],
    ]);
  });

  it("shows the rules while the Firewall is off, and says they don't apply", async () => {
    renderSecurity(aFirewall({ state: "off" }));
    expect(await screen.findByText(/The Firewall is off, so it blocks nothing/)).toBeVisible();
    expect(rowsOf(screen.getByRole("table", { name: "Firewall rules" }))).toHaveLength(4);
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
      expect(panel).toHaveTextContent(/ahead of the Firewall, so they can be reached whatever/);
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
      api: { [`GET ${path}`]: () => json({ error: "internal error" }, { status: 500 }) },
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
