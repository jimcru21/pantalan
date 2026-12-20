import { createAgent } from "@ui-sdk/react/agent";
import { screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
import { json, status } from "@/test/network";
import { anAddedNode } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const title = "SSH brute-force protection";
const noFirewall = () => status(503);
let approve = false;
const agent = createAgent({ allow: (step) => !step.confirm || approve });

it("shows the fixed policy and takes effect only after enabling and disabling", async () => {
  const path = "/api/v1/nodes/node/ssh/protection";
  let protectedPorts: number[] | undefined;
  const report = () =>
    json(protectedPorts ? { state: "on", managed: true, ports: protectedPorts } : { state: "off" });
  renderApp("/security", {
    api: {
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
    expect((await agent.act({ steps: [{ ref: "Disable protection", action: "press" }] })).ok).toBe(
      true,
    );
    expect(await panel.findByText("Off")).toBeVisible();
  } finally {
    approve = false;
  }
});

it("explains an unverified enable without claiming protection is on", async () => {
  const path = "/api/v1/nodes/node/ssh/protection";
  const { user } = renderApp("/security", {
    api: {
      "GET /api/v1/nodes/node/firewall": noFirewall,
      [`GET ${path}`]: () => json({ state: "off" }),
      [`POST ${path}/enable`]: () =>
        json({ state: "unverified", problem: "OpenSSH isn't writing to the system journal." }),
    },
  });
  const panel = within(await screen.findByRole("region", { name: title }));
  await user.click(await panel.findByRole("button", { name: "Enable protection" }));
  expect(await panel.findByRole("alert")).toHaveTextContent(
    "OpenSSH isn't writing to the system journal.",
  );
  expect(panel.queryByText("On")).not.toBeInTheDocument();
});

it.each([
  [
    anAddedNode({ id: "a1", role: "app" }),
    { state: "operator", problem: "Fail2Ban jail sshd is managed outside Pantalan." },
    "Operator-managed",
  ],
  [anAddedNode(), { state: "unavailable" }, "Unavailable"],
])("shows read-only protection state on added Nodes (%#)", async (node, report, state) => {
  const path = `/api/v1/nodes/${node.id}`;
  renderApp(`/nodes/${node.id}`, {
    api: {
      [`GET ${path}`]: () => json(node),
      [`GET ${path}/usage`]: () => json({ range: "1h", step_seconds: 60, buckets: [] }),
      [`GET ${path}/firewall`]: noFirewall,
      [`GET ${path}/ssh`]: () => json({ state: "unavailable" }),
      "GET /api/v1/projects": () => json([]),
      [`GET ${path}/ssh/protection`]: () => json(report),
    },
  });
  const panel = within(await screen.findByRole("region", { name: title }));
  expect(await panel.findByText(state)).toBeVisible();
  if ("problem" in report && report.problem) expect(panel.getByText(report.problem)).toBeVisible();
  expect(panel.queryByRole("button")).not.toBeInTheDocument();
});
