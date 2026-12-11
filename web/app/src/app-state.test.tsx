import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { App } from "@/api/generated/httpapi";
import { appPageApi } from "@/test/app-fixtures";
import { aDeployment, anApp } from "@/test/fixtures";
import { json, type Api } from "@/test/network";
import { renderApp } from "@/test/render";

// Stop, Start and Restart in an App's header, and how a stopped App looks.

const app = anApp({ id: "app7", name: "shop" });
const live = aDeployment({ id: "dep1", app_id: "app7" });

/** app7's page API, live, whose Stop and Start answer it stopped and running. */
function stateApi(fields: Partial<App> = {}, deployments = [live]): Api {
  let current: App = { ...app, ...fields };
  const api = appPageApi(current, deployments);
  api["GET /api/v1/apps/app7"] = () => json<App>(current);
  const action = (state: App["state"]) => () => json<App>((current = { ...current, state }));
  api["POST /api/v1/apps/app7/stop"] = action("stopped");
  api["POST /api/v1/apps/app7/start"] = action("running");
  api["POST /api/v1/apps/app7/restart"] = action("running");
  return api;
}

const header = () => screen.getByRole("heading", { level: 1, name: "shop" }).parentElement!;

async function openPage(path: string, api: Api) {
  const view = renderApp(path, { api });
  await screen.findByRole("region", { name: "Live Deployment" });
  return view;
}

describe("an App's Stop and Start", () => {
  it("offers Stop while running, then Start once stopped, with a grey Stopped pill", async () => {
    const { user, calls } = await openPage("/apps/app7", stateApi());
    expect(screen.queryByRole("button", { name: "Start" })).not.toBeInTheDocument();
    expect(header()).toHaveTextContent("Running");

    await user.click(screen.getByRole("button", { name: "Stop" }));

    const pill = await within(header()).findByText("Stopped");
    expect(pill).toHaveClass("bg-secondary", "text-muted-foreground");
    expect(screen.getByRole("button", { name: "Start" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Restart" })).not.toBeInTheDocument();
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7/stop",
    ]);
  });

  it("starts a stopped App, and it shows Running again", async () => {
    const { user, calls } = await openPage("/apps/app7", stateApi({ state: "stopped" }));
    expect(within(header()).getByText("Stopped")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Start" }));

    expect(await within(header()).findByText("Running")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Stop" })).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7/start",
    ]);
  });

  it("offers neither with no live Deployment", async () => {
    const failed = aDeployment({ id: "dep2", app_id: "app7", status: "failed" });
    await openPage("/apps/app7", stateApi({ state: "failed" }, [failed]));

    expect(screen.getByRole("button", { name: "Deploy" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Start" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Restart" })).not.toBeInTheDocument();
  });

  it("restarts a running App next to Stop, with no confirmation", async () => {
    const { user, calls } = await openPage("/apps/app7", stateApi());
    expect(screen.getByRole("button", { name: "Stop" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Restart" }));

    await waitFor(() =>
      expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
        "/api/v1/apps/app7/restart",
      ]),
    );
    expect(await screen.findByRole("button", { name: "Restart" })).toBeEnabled();
    expect(header()).toHaveTextContent("Running");
  });

  it("disables Restart with a spinner while its request is pending, and shows a refusal inline", async () => {
    let answer!: (r: Response) => void;
    const api = stateApi();
    api["POST /api/v1/apps/app7/restart"] = () => new Promise<Response>((r) => (answer = r));
    const { user } = await openPage("/apps/app7", api);

    await user.click(screen.getByRole("button", { name: "Restart" }));

    const restart = screen.getByRole("button", { name: /Restart/ });
    await waitFor(() => expect(restart).toBeDisabled());
    expect(within(restart).getByRole("img", { name: "In progress" })).toBeInTheDocument();
    expect(within(screen.getByRole("button", { name: "Stop" })).queryByRole("img")).toBeNull();

    answer(json({ error: "start the container: Docker is unreachable" }, { status: 500 }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "start the container: Docker is unreachable",
    );
    expect(screen.getByRole("button", { name: "Restart" })).toBeEnabled();
  });

  it("disables Stop with a spinner while its request is pending, and shows a refusal inline", async () => {
    let answer!: (r: Response) => void;
    const api = stateApi();
    api["POST /api/v1/apps/app7/stop"] = () => new Promise<Response>((r) => (answer = r));
    const { user } = await openPage("/apps/app7", api);

    await user.click(screen.getByRole("button", { name: "Stop" }));

    const stop = screen.getByRole("button", { name: /Stop/ });
    await waitFor(() => expect(stop).toBeDisabled());
    expect(within(stop).getByRole("img", { name: "In progress" })).toBeInTheDocument();

    answer(json({ error: "stop the container: Docker is unreachable" }, { status: 500 }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "stop the container: Docker is unreachable",
    );
    expect(screen.getByRole("button", { name: "Stop" })).toBeEnabled();
    expect(header()).toHaveTextContent("Running");
  });

  it("hides Usage while stopped", async () => {
    const { calls } = await openPage("/apps/app7", stateApi({ state: "stopped" }));

    await screen.findByRole("region", { name: "Recent Deployments" });
    expect(screen.queryByRole("region", { name: "Usage" })).not.toBeInTheDocument();
    expect(calls.some((c) => c.path.endsWith("/stats"))).toBe(false);
  });

  it("still marks the live Deployment Live in the history while stopped", async () => {
    await openPage("/apps/app7/deployments", stateApi({ state: "stopped" }));

    const history = screen.getByRole("region", { name: "Deployments" });
    expect(within(history).getAllByRole("row")[1]).toHaveTextContent("Live");
  });

  it("says in the App Log that the App is stopped, and follows it again once started", async () => {
    const { user, eventSources } = await openPage("/apps/app7", stateApi());
    const logURL = "/api/v1/apps/app7/log/stream";
    const stream = eventSources.latest(logURL)!;
    act(() => stream.open());
    act(() => stream.emit("serving\n", { id: "dep1@1794230238000000001" }));

    await user.click(screen.getByRole("button", { name: "Stop" }));
    act(() => stream.emit("stopped", { type: "done" }));
    await within(header()).findByText("Stopped");

    const log = screen.getByRole("region", { name: "App Log" });
    expect(within(log).getByText(/The App is stopped/)).toBeInTheDocument();
    expect(within(log).getByRole("log")).toHaveTextContent("serving");

    await user.click(screen.getByRole("button", { name: "Start" }));
    await within(header()).findByText("Running");

    const next = eventSources.latest(logURL)!;
    expect(next).not.toBe(stream);
    act(() => next.open());
    act(() => next.emit("serving again\n", { id: "dep1@1794230239000000000" }));
    expect(within(log).getByRole("log")).toHaveTextContent("serving again");
    expect(within(log).queryByText(/The App is stopped/)).not.toBeInTheDocument();
  });
});
