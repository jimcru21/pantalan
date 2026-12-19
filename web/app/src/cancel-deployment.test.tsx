import { act, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { DeploymentStatus } from "@/api/generated/domain";
import { anAppListItem, appsListApi } from "@/test/app-fixtures";
import { deploymentsServer } from "@/test/deployment-fixtures";
import { aDeployment, anApp } from "@/test/fixtures";
import { json } from "@/test/network";
import { overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const app = anApp({ id: "app7", name: "shop", branch: "release" });
const at = (status: DeploymentStatus, fields: Parameters<typeof aDeployment>[0] = {}) =>
  aDeployment({
    id: `dep-${status}`,
    app_id: "app7",
    ref: "release",
    commit: "1111111aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    status,
    created_at: "2026-11-09T12:00:00Z",
    finished_at: undefined,
    error: "",
    ...fields,
  });
const building = at("building");

const cancelButton = () => screen.findByRole("button", { name: "Cancel Deployment" });

describe("Cancel Deployment", () => {
  it("cancels a building Deployment from its page, which then shows it cancelled", async () => {
    const server = deploymentsServer(app, [building]);
    const { user, calls } = renderApp("/apps/app7/deployments/dep-building", { api: server.api });

    await user.click(await cancelButton());

    const posts = calls.filter((c) => c.method === "POST");
    expect(posts.map((c) => c.path)).toEqual(["/api/v1/apps/app7/deployments/dep-building/cancel"]);
    const facts = screen.getByRole("region", { name: "Deployment" });
    expect(await within(facts).findByText("Cancelled")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Cancel Deployment" })).not.toBeInTheDocument();
    expect(calls.filter(({ path }) => path === "/api/v1/apps/app7/deployments")).toHaveLength(0);
  });

  it("does not restore Building when an earlier status read returns after Cancel", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const path = "/api/v1/apps/app7/deployments/dep-building";
    const { api } = deploymentsServer(app, [building]);
    const stale = Promise.withResolvers<Response>();
    const { user, calls } = renderApp("/apps/app7/deployments/dep-building", { api });
    const button = await cancelButton();
    const read = api[`GET ${path}`]!;
    api[`GET ${path}`] = () => stale.promise;
    const reads = () => calls.filter((c) => c.path === path && c.method === "GET").length;
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(reads()).toBe(2);
    api[`GET ${path}`] = read;

    await user.click(button);
    const facts = within(screen.getByRole("region", { name: "Deployment" }));
    expect(await facts.findByText("Cancelled")).toBeInTheDocument();
    await act(async () => stale.resolve(json(building)));
    expect(facts.getByText("Cancelled")).toBeInTheDocument();
    expect(facts.queryByText("Building")).not.toBeInTheDocument();
    const settled = reads();
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(reads()).toBe(settled);
  });

  it("is offered only while the Deployment is queued or building", async () => {
    const all = (
      ["queued", "building", "starting", "live", "failed", "superseded", "cancelled"] as const
    ).map((s) => at(s));
    const { reload } = renderApp("/apps/app7/deployments/dep-queued", {
      api: deploymentsServer(app, all).api,
    });

    for (const dep of all) {
      window.history.replaceState(null, "", `/apps/app7/deployments/${dep.id}`);
      reload();
      const facts = await screen.findByRole("region", { name: "Deployment" });
      await within(facts).findByText(dep.commit);
      const shown = screen.queryByRole("button", { name: "Cancel Deployment" }) !== null;
      expect(shown, `on a ${dep.status} Deployment`).toBe(
        dep.status === "queued" || dep.status === "building",
      );
    }
  });

  it("reads Cancelling… while pending, then says why the server refused", async () => {
    let answer!: (r: Response) => void;
    const { user } = renderApp("/apps/app7/deployments/dep-building", {
      api: {
        ...deploymentsServer(app, [building]).api,
        "POST /api/v1/apps/app7/deployments/dep-building/cancel": () =>
          new Promise<Response>((resolve) => (answer = resolve)),
      },
    });

    await user.click(await cancelButton());

    expect(await screen.findByRole("button", { name: /Cancelling…/ })).toBeDisabled();
    answer(json({ error: "conflict: the Deployment is already starting" }, { status: 409 }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Cancel failed: conflict: the Deployment is already starting",
    );
  });

  it("is offered in the Deployment Log dialog", async () => {
    const server = deploymentsServer(app, [building]);
    const { user, calls } = renderApp("/apps/app7", { api: server.api });

    const history = await screen.findByRole("region", { name: "Recent Deployments" });
    await user.click(await within(history).findByRole("button", { name: "dep-building" }));
    await user.click(
      await within(await screen.findByRole("dialog")).findByRole("button", {
        name: "Cancel Deployment",
      }),
    );

    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7/deployments/dep-building/cancel",
    ]);
  });
});

describe("a cancelled Deployment", () => {
  it("has a neutral pill, not the failure colour", async () => {
    renderApp("/apps/app7/deployments/dep-cancelled", {
      api: deploymentsServer(app, [at("cancelled")]).api,
    });

    const facts = await screen.findByRole("region", { name: "Deployment" });
    const pill = await within(facts).findByText("Cancelled");
    expect(pill).toHaveClass("text-muted-foreground");
    expect(pill).not.toHaveClass("text-destructive");
  });

  it("offers Redeploy when it resolved a commit, and not when it didn't", async () => {
    const unfetched = at("cancelled", { id: "dep-early", commit: "" });
    const { reload } = renderApp("/apps/app7/deployments/dep-cancelled", {
      api: deploymentsServer(app, [at("cancelled"), unfetched]).api,
    });
    expect(await screen.findByRole("button", { name: "Redeploy this commit" })).toBeInTheDocument();

    window.history.replaceState(null, "", "/apps/app7/deployments/dep-early");
    reload();
    await within(await screen.findByRole("region", { name: "Deployment" })).findByText("Cancelled");
    expect(screen.queryByRole("button", { name: "Redeploy this commit" })).not.toBeInTheDocument();
  });

  it("puts nothing in the Overview's needs-attention block", async () => {
    renderApp("/", {
      api: {
        ...overviewApi(),
        ...appsListApi([
          anAppListItem({
            id: "app7",
            name: "shop",
            state: "not_deployed",
            latest_deployment: at("cancelled"),
          }),
        ]),
      },
    });

    await screen.findByRole("heading", { level: 1 });
    expect(await screen.findByText(/shop/)).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Needs attention" })).not.toBeInTheDocument();
  });
});
