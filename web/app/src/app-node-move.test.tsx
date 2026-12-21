import { createAgent } from "@ui-sdk/react/agent";
import { screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
import { appPageApi } from "@/test/app-fixtures";
import { aDeployment, anApp, appWithDeployments } from "@/test/fixtures";
import { json } from "@/test/network";
import { anAppNode } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const app = anApp({ id: "shop", node_id: "assigned" });
const live = aDeployment({ id: "live", app_id: app.id, status: "live", node_id: "assigned" });
const nodes = {
  "GET /api/v1/nodes": () =>
    json([
      anAppNode({ id: "assigned", name: "Harbor" }),
      anAppNode({ id: "serving", name: "Pier" }),
      anAppNode({ id: "target", name: "Wharf" }),
      anAppNode({ id: "offline", name: "Offline", can_place_app: false }),
    ]),
};

it("distinguishes Assigned, Serving and Pending Nodes", async () => {
  const pending = { ...app, serving_node_id: "serving", pending_node_id: "target" };
  renderApp("/apps/shop/settings", { api: { ...appPageApi(pending, [live]), ...nodes } });
  const panel = within(await screen.findByRole("region", { name: "App Node" }));
  expect(await panel.findByRole("link", { name: "Wharf" })).toHaveAttribute(
    "href",
    "/nodes/target",
  );
  expect(panel.getByText("Assigned").nextElementSibling).toHaveTextContent("Harbor");
  expect(panel.getByText("Serving").nextElementSibling).toHaveTextContent("Pier");
  expect(panel.getByText("Pending").nextElementSibling).toHaveTextContent("Wharf");
  expect(panel.queryByRole("button", { name: "Move App" })).not.toBeInTheDocument();
});

it("submits an eligible Node and shows the pending move without changing the assignment", async () => {
  const agent = createAgent();
  let body: unknown;
  const pending = { ...app, pending_node_id: "target" };
  const queued = aDeployment({ id: "move", app_id: app.id, status: "queued" });
  const api = appPageApi(app, [live]);
  const { user } = renderApp("/apps/shop/settings", {
    api: {
      ...api,
      ...nodes,
      "GET /api/v1/nodes/target/capacity": () =>
        json({ cpus: 2, memory: 4 * 2 ** 30, committed_memory: 2 * 2 ** 30 }),
      "GET /api/v1/apps/shop": (request) =>
        body
          ? json(appWithDeployments(pending, [queued, live]))
          : api["GET /api/v1/apps/shop"]!(request),
      "POST /api/v1/apps/shop/move": async (request) => {
        body = await request.json();
        return json(pending, { status: 202 });
      },
    },
  });
  const panel = within(await screen.findByRole("region", { name: "App Node" }));
  const button = await panel.findByRole("button", { name: "Move App" });
  expect(button).toBeDisabled();
  const select = agent.snapshot().find((entry) => entry.label === "Destination App Node");
  expect(select?.items?.map((item) => item.label)).toEqual(["Pier", "Wharf"]);
  expect(select?.items?.find((item) => item.label === "Wharf")).toBeDefined();
  const selection = await agent.act({
    steps: [{ ref: "Destination App Node", action: "setValue", args: ["target"] }],
  });
  expect(selection.ok, selection.error?.message).toBe(true);
  expect(await panel.findByText("2 CPU · 4.0 GiB of memory · 2.0 GiB committed")).toBeVisible();
  expect(button).toBeEnabled();
  await user.click(button);
  expect(await panel.findByRole("status")).toHaveTextContent("until the move goes live");
  expect(body).toEqual({ node_id: "target" });
  expect(panel.getByText("Assigned").nextElementSibling).toHaveTextContent("Harbor");
  expect(panel.getByText("Pending").nextElementSibling).toHaveTextContent("Wharf");
});
