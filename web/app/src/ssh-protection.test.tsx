import { createAgent } from "@ui-sdk/react/agent";
import { screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
import {
  FirstNodeID,
  SSHProtectionOff,
  SSHProtectionOn,
  SSHProtectionOperator,
  SSHProtectionUnavailable,
  SSHProtectionUnverified,
  type SSHProtection,
} from "@/api/generated/domain";
import type { NodeDetail, NodeUsage } from "@/api/generated/httpapi";
import { json, status } from "@/test/network";
import { anAddedNode, unavailableSSH } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const title = "SSH brute-force protection";
const noFirewall = () => status(503);
const noSSH = unavailableSSH(FirstNodeID);
let approve = false;
const agent = createAgent({ allow: (step) => !step.confirm || approve });

it("shows the fixed policy and takes effect only after enabling and disabling", async () => {
  const path = "/api/v1/nodes/node/ssh/protection";
  let protectedPorts: number[] | undefined;
  const report = () =>
    json<SSHProtection>(
      protectedPorts
        ? { state: SSHProtectionOn, managed: true, ports: protectedPorts }
        : { state: SSHProtectionOff },
    );
  const { user } = renderApp("/security/ssh", {
    api: {
      ...noSSH,
      [`GET ${path}`]: report,
      "GET /api/v1/nodes/node/firewall": noFirewall,
      [`POST ${path}/enable`]: () => {
        protectedPorts = [2222];
        return report();
      },
      [`POST ${path}/disable`]: () => {
        protectedPorts = undefined;
        return report();
      },
    },
  });
  const panel = within(await screen.findByRole("region", { name: title }));
  expect(await panel.findByText("Off")).toBeVisible();
  expect(
    panel.getByText(/five matching SSH failures.+within ten minutes.+ten-minute ban/i),
  ).toBeVisible();
  const enable = { steps: [{ ref: "Enable protection", action: "press" }] };
  expect(
    agent.snapshot().some(({ label, offPage }) => label === "Enable protection" && !offPage),
  ).toBe(true);
  expect((await agent.act(enable)).ok).toBe(false);
  approve = true;
  try {
    expect((await agent.act(enable)).ok).toBe(true);
    expect(await panel.findByText("On")).toBeVisible();
    expect(panel.getByText("2222")).toBeVisible();
    const open = { steps: [{ ref: "Disable protection", action: "press" }] };
    const confirm = { steps: [{ ref: "Turn off SSH protection", action: "press" }] };
    expect((await agent.act(open)).ok).toBe(true);
    const dialog = screen.getByRole("dialog", { name: "Disable SSH protection?" });
    expect(dialog).toHaveAccessibleDescription(/lift its current SSH bans/);
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(panel.getByRole("status")).toHaveTextContent("On");
    expect(panel.getByRole("button", { name: "Disable protection" })).toHaveFocus();
    expect((await agent.act(open)).ok).toBe(true);
    approve = false;
    expect((await agent.act(confirm)).ok).toBe(false);
    expect(protectedPorts).toEqual([2222]);
    approve = true;
    expect((await agent.act(confirm)).ok).toBe(true);
    expect(await panel.findByText("Off")).toBeVisible();
  } finally {
    approve = false;
  }
});

it("explains an unverified enable without claiming protection is on", async () => {
  const path = "/api/v1/nodes/node/ssh/protection";
  const { user } = renderApp("/security/ssh", {
    api: {
      ...noSSH,
      "GET /api/v1/nodes/node/firewall": noFirewall,
      [`GET ${path}`]: () => json<SSHProtection>({ state: SSHProtectionOff }),
      [`POST ${path}/enable`]: () =>
        json<SSHProtection>({
          state: SSHProtectionUnverified,
          problem: "OpenSSH isn't writing to the system journal.",
        }),
    },
  });
  const panel = within(await screen.findByRole("region", { name: title }));
  await user.click(await panel.findByRole("button", { name: "Enable protection" }));
  expect(await panel.findByRole("alert")).toHaveTextContent(
    "OpenSSH isn't writing to the system journal.",
  );
  expect(panel.queryByText("On")).not.toBeInTheDocument();
});

it.each<[NodeDetail, SSHProtection, string]>([
  [
    anAddedNode({ id: "a1", role: "app" }),
    { state: SSHProtectionOperator, problem: "Fail2Ban jail sshd is managed outside Pantalan." },
    "Operator-managed",
  ],
  [anAddedNode(), { state: SSHProtectionUnavailable }, "Unavailable"],
])("shows read-only protection state on added Nodes (%#)", async (node, report, state) => {
  const path = `/api/v1/nodes/${node.id}`;
  const { user, calls } = renderApp(`/nodes/${node.id}`, {
    api: {
      [`GET ${path}`]: () => json<NodeDetail>(node),
      [`GET ${path}/usage`]: () => json<NodeUsage>({ range: "1h", step_seconds: 60, buckets: [] }),
      [`GET ${path}/firewall`]: noFirewall,
      ...unavailableSSH(node.id),
      "GET /api/v1/projects": () => json([]),
      [`GET ${path}/ssh/protection`]: () => json<SSHProtection>(report),
    },
  });
  const panel = within(await screen.findByRole("region", { name: title }));
  expect(await panel.findByText(state)).toBeVisible();
  if ("problem" in report && report.problem) expect(panel.getByText(report.problem)).toBeVisible();
  const check = panel.getByRole("button", { name: "Check protection now" });
  expect(panel.getAllByRole("button")).toEqual([check]);
  await user.click(check);
  const protectionCalls = calls.filter((call) => call.path === `${path}/ssh/protection`);
  expect(protectionCalls.map((call) => call.method)).toEqual(["GET", "GET"]);
});
