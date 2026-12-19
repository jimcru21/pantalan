import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { App } from "@/api/generated/httpapi";
import { appPageApi } from "@/test/app-fixtures";
import { aDeployment, anApp, appWithDeployments } from "@/test/fixtures";
import { json, type Api } from "@/test/network";
import { renderApp } from "@/test/render";

type User = ReturnType<typeof renderApp>["user"];

// Stop, Start and Restart in an App's header, and how a stopped App looks.

const app = anApp({ id: "app7", name: "shop" });
const live = aDeployment({ id: "dep1", app_id: "app7" });

/** app7's page API, live, whose Stop and Start answer it stopped and running. */
function stateApi(fields: Partial<App> = {}, deployments = [live]): Api {
  let current: App = { ...app, ...fields };
  const api = appPageApi(current, deployments);
  api["GET /api/v1/apps/app7"] = () => json<App>(appWithDeployments(current, deployments));
  const action = (state: App["state"]) => () => json<App>((current = { ...current, state }));
  api["POST /api/v1/apps/app7/stop"] = action("stopped");
  api["POST /api/v1/apps/app7/start"] = action("running");
  api["POST /api/v1/apps/app7/restart"] = action("running");
  return api;
}

const header = () => screen.getByRole("heading", { level: 1, name: "shop" }).parentElement!;

// Stop asks first; confirm it.
async function confirmStop(user: User) {
  await user.click(screen.getByRole("button", { name: "Stop" }));
  await user.click(
    within(await screen.findByRole("dialog")).getByRole("button", { name: "Stop App" }),
  );
}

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

    await confirmStop(user);

    const pill = await within(header()).findByText("Stopped");
    expect(pill).toHaveClass("bg-secondary", "text-muted-foreground");
    expect(screen.getByRole("button", { name: "Start" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Restart" })).not.toBeInTheDocument();
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7/stop",
    ]);
  });

  it("asks before Stop, naming the Domain that stops answering, and Cancel sends nothing", async () => {
    const { user, calls } = await openPage("/apps/app7", stateApi());

    await user.click(screen.getByRole("button", { name: "Stop" }));

    const dialog = await screen.findByRole("dialog", { name: "Stop shop?" });
    expect(dialog).toHaveAccessibleDescription(
      /hello\.example\.com stops answering until you start it again/,
    );
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(within(header()).getByText("Running")).toBeInTheDocument();
    expect(calls.some((c) => c.method === "POST")).toBe(false);
  });

  it("says nothing can reach an App without a Domain once stopped", async () => {
    const { user } = await openPage("/apps/app7", stateApi({ domains: [] }));

    await user.click(screen.getByRole("button", { name: "Stop" }));

    expect(await screen.findByRole("dialog")).toHaveAccessibleDescription(/nothing can reach it/);
  });

  it("says a stopped App's Domain serves nothing, and when it was deployed, not live since", async () => {
    await openPage("/apps/app7", stateApi({ state: "stopped" }));

    const meta = screen.getByRole("region", { name: "Live Deployment" });
    expect(meta).toHaveTextContent("hello.example.comStopped, so nothing is serving it.");
    expect(meta).toHaveTextContent("Deployed");
    expect(meta).not.toHaveTextContent("Went live");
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

  it("restarts a running App with a Domain once asked, naming what stops answering for a while", async () => {
    const { user, calls } = await openPage("/apps/app7", stateApi());

    await user.click(screen.getByRole("button", { name: "Restart" }));

    const dialog = await screen.findByRole("dialog", { name: "Restart shop?" });
    expect(dialog).toHaveAccessibleDescription(
      /hello\.example\.com stops answering for a few seconds/,
    );
    expect(calls.some((c) => c.method === "POST")).toBe(false);
    await user.click(within(dialog).getByRole("button", { name: "Restart App" }));

    await waitFor(() =>
      expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
        "/api/v1/apps/app7/restart",
      ]),
    );
    expect(header()).toHaveTextContent("Running");
  });

  it("restarts a running App without a Domain next to Stop, with no confirmation", async () => {
    const { user, calls } = await openPage("/apps/app7", stateApi({ domains: [] }));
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
    const api = stateApi({ domains: [] });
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

    await confirmStop(user);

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

    const history = await screen.findByRole("region", { name: "Deployments" });
    expect(within(history).getAllByRole("row")[1]).toHaveTextContent("Live");
  });

  it("says in the App Log that the App is stopped, and follows it again once started", async () => {
    const { user, eventSources } = await openPage("/apps/app7", stateApi());
    const logURL = "/api/v1/apps/app7/log/stream";
    const stream = eventSources.latest(logURL)!;
    act(() => stream.open());
    act(() => stream.emit("serving\n", { id: "dep1@1794230238000000001" }));

    await confirmStop(user);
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

describe("the Overview when the newest Deployment failed", () => {
  const failed = aDeployment({
    id: "dep2",
    app_id: "app7",
    status: "failed",
    error: "build: npm ci exited 1",
    created_at: "2026-11-02T09:00:00Z",
    finished_at: "2026-11-02T09:01:00Z",
  });
  const panel = () => screen.findByRole("region", { name: "Newest Deployment failed" });

  it("says why first, that the live one keeps serving, with its log and a redeploy", async () => {
    await openPage("/apps/app7", stateApi({}, [failed, live]));

    const p = await panel();
    expect(p).toHaveTextContent("build: npm ci exited 1");
    expect(p).toHaveTextContent("The previous Deployment is still live");
    expect(within(p).getByRole("button", { name: "View Deployment Log" })).toBeInTheDocument();
    expect(within(p).getByRole("button", { name: "Redeploy this commit" })).toBeInTheDocument();
  });

  it("says nothing is serving, once, in the header when no Deployment is live", async () => {
    await openPage("/apps/app7", stateApi({ state: "failed" }, [failed]));

    expect(await panel()).not.toHaveTextContent(/serving/);
    expect(screen.getByRole("region", { name: "Live Deployment" })).toHaveTextContent(
      "No live Deployment, so nothing is serving it.",
    );
  });

  it("isn't shown while stopped", async () => {
    await openPage("/apps/app7", stateApi({ state: "stopped" }, [failed, live]));
    await screen.findByRole("region", { name: "Recent Deployments" });
    expect(
      screen.queryByRole("region", { name: "Newest Deployment failed" }),
    ).not.toBeInTheDocument();
  });

  it("isn't shown once a newer Deployment is live", async () => {
    const newer = aDeployment({ id: "dep3", app_id: "app7", status: "live" });
    await openPage("/apps/app7", stateApi({}, [newer, { ...failed }]));
    await screen.findByRole("region", { name: "Recent Deployments" });
    expect(
      screen.queryByRole("region", { name: "Newest Deployment failed" }),
    ).not.toBeInTheDocument();
  });
});
