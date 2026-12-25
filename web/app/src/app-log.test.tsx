import { act, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AppStateRunning, AppStateStopped, DeploymentLive } from "@/api/generated/domain";
import {
  AppLogNoLiveDeployment,
  AppLogReplaced,
  AppLogStopped,
  StreamDone,
  StreamOmitted,
} from "@/api/generated/httpapi";
import { anAppListItem, appPageApi, appsListApi } from "@/test/app-fixtures";
import { deploymentsServer } from "@/test/deployment-fixtures";
import { aDeployment, anApp, appWithDeployments } from "@/test/fixtures";
import { scrollLog } from "@/test/log-scroll";
import { json, type Api, type FakeEventSource } from "@/test/network";
import { projectPageApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

const app = anApp({ id: "app7", name: "shop" });
const live = aDeployment({ id: "dep-1", app_id: "app7", status: DeploymentLive });
const logURL = "/api/v1/apps/app7/log/stream";

afterEach(() => {
  vi.useRealTimers();
});

// The App's page, and the App Log stream it opened.
// Never deployed, the Overview shows no App Log; the Logs tab always does.
async function openAppLog(deployments = [live], path = "/apps/app7", overrides: Api = {}) {
  const server = deploymentsServer(app, deployments);
  const api = { ...appsListApi([anAppListItem(app)]), ...server.api, ...overrides };
  const view = renderApp(path, { api });
  const log = await screen.findByRole("log", { name: "App Log" });
  const stream = latest(view.eventSources);
  act(() => stream.open());
  return { ...view, api, server, log, stream };
}

function latest(eventSources: typeof FakeEventSource): FakeEventSource {
  const stream = eventSources.latest(logURL);
  if (!stream) throw new Error(`no stream opened on ${logURL}`);
  return stream;
}

// One line of the App Log, as the server sends it.
let written = 0;
function print(stream: FakeEventSource, line: string) {
  written++;
  act(() => stream.emit(line, { id: `dep-1@${1_794_230_238_000_000_000 + written}` }));
}

function region() {
  return screen.getByRole("region", { name: "App Log" });
}

describe("the App Log", () => {
  it("follows what the live container prints, stdout and stderr both", async () => {
    const { log, stream } = await openAppLog();

    print(stream, "listening on :8080\n"); // stdout
    print(stream, "warning: disk is slow\n"); // stderr
    print(stream, "GET / 200\n");

    expect(log.textContent).toContain("listening on :8080\nwarning: disk is slow\nGET / 200\n");
    expect(stream.readyState).toBe(stream.OPEN);
  });

  it("keeps paused output through eviction and follows again only after Jump to latest", async () => {
    const { user, log, stream } = await openAppLog();
    print(stream, "a stack trace\n");
    scrollLog(log, 100);

    const paused = within(region()).getByText("Auto-scroll paused");
    const jump = within(region()).getByRole("button", { name: "Jump to latest" });
    expect(log).not.toContainElement(paused);
    expect(log).not.toContainElement(jump);

    print(stream, "line to evict the trace\n".repeat(12_000) + "latest retained line\n");
    scrollLog(log, 400);
    expect(log.textContent).toBe("a stack trace\n");

    await user.click(jump);
    expect(log).toHaveFocus();
    expect(log).not.toHaveTextContent("a stack trace");
    expect(log).toHaveTextContent("latest retained line");
    expect(within(log).getByText("Earlier output omitted")).toBeInTheDocument();
    expect(paused).not.toBeInTheDocument();

    print(stream, "following again\n");
    expect(log).toHaveTextContent("following again");
  });

  it("keeps only the last 256 KiB on screen, with the omission line", async () => {
    const { log, stream } = await openAppLog();
    const line = (i: number) => `GET /item/${String(i).padStart(6, "0")} 200\n`; // 21 bytes
    const lines = Array.from({ length: 15_000 }, (_, i) => line(i)).join(""); // 315 kB

    print(stream, lines);

    expect(within(log).getByText("Earlier output omitted")).toBeInTheDocument();
    const shown = log.textContent ?? "";
    expect(shown.length).toBeLessThanOrEqual(256 * 1024 + "Earlier output omitted".length);
    expect(shown).not.toContain(line(0));
    expect(shown).toContain(line(14_999));
    expect(shown).toMatch(/omitted\s*GET \/item\/\d{6} 200\n/); // from a line's start
  });

  it("follows a replacement Deployment without losing the paused output", async () => {
    const { user, log, stream, eventSources } = await openAppLog();
    print(stream, "serving v1\n");
    scrollLog(log, 100);

    act(() => stream.emit(AppLogReplaced, { type: StreamDone }));

    expect(stream.readyState).toBe(stream.CLOSED);
    const ending = within(region()).getByText(/A new Deployment replaced the container/);
    expect(log).not.toContainElement(ending);
    expect(log).toHaveTextContent("serving v1"); // what it had stays until then
    expect(within(region()).queryByText("End of the log.")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Follow the new Deployment" }));

    const next = latest(eventSources);
    expect(next).not.toBe(stream);
    act(() => next.open());
    act(() => next.emit("serving v2\n", { id: "dep-2@1794230239000000000" }));
    expect(log.textContent).toBe("serving v1\n");
    await user.click(screen.getByRole("button", { name: "Jump to latest" }));
    expect(log.textContent).toBe("serving v2\n");
    expect(
      screen.queryByRole("button", { name: "Follow the new Deployment" }),
    ).not.toBeInTheDocument();
  });

  it("jumps to the final output after the stream ends, then scrolls normally", async () => {
    const { user, log, stream } = await openAppLog([], "/apps/app7/logs");
    print(stream, "a trace\n");
    act(() => stream.emit("", { type: StreamOmitted }));
    scrollLog(log, 100);

    print(stream, "last line\n");
    act(() => stream.emit("", { type: StreamDone }));

    expect(log).toHaveTextContent("a trace");
    expect(log).not.toHaveTextContent(/last line|End of the log/);
    expect(within(region()).getByText("End of the log.")).toBeInTheDocument();
    expect(within(log).getByText("Earlier output omitted")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Jump to latest" }));
    expect(log).toHaveTextContent("last line");
    expect(log).toHaveFocus();

    scrollLog(log, 100);
    expect(screen.queryByText("Auto-scroll paused")).not.toBeInTheDocument();
  });

  it("scrolls normally when the log finished before the Admin started reading", async () => {
    const { log, stream } = await openAppLog();
    print(stream, "final output\n");
    act(() => stream.emit("", { type: StreamDone }));
    scrollLog(log, 100);
    expect(log).toHaveTextContent("final output");
    expect(screen.queryByRole("button", { name: "Jump to latest" })).not.toBeInTheDocument();
  });

  it("keeps reading the same output through Stop and Start", async () => {
    let current = app;
    const action = (state: typeof app.state) => () => json((current = { ...current, state }));
    const { user, log, stream, eventSources } = await openAppLog([live], "/apps/app7/logs", {
      "GET /api/v1/apps/app7": () => json(appWithDeployments(current, [live])),
      "POST /api/v1/apps/app7/stop": action(AppStateStopped),
      "POST /api/v1/apps/app7/start": action(AppStateRunning),
    });
    print(stream, "output before Stop\n");
    scrollLog(log, 100);

    await user.click(screen.getByRole("button", { name: "Stop" }));
    await user.click(
      within(await screen.findByRole("dialog")).getByRole("button", { name: "Stop App" }),
    );
    act(() => stream.emit(AppLogStopped, { type: StreamDone }));
    const ending = await within(region()).findByText(/The App is stopped/);
    expect(log).not.toContainElement(ending);

    await user.click(await screen.findByRole("button", { name: "Start" }));
    await screen.findByRole("button", { name: "Stop" });
    const next = latest(eventSources);
    act(() => next.open());
    print(next, "output after Start\n");
    expect(log).toHaveTextContent("output before Stop");
    expect(log).not.toHaveTextContent("output after Start");
    expect(ending).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Jump to latest" }));
    expect(log).toHaveTextContent("output after Start");
    expect(log).not.toHaveTextContent("output before Stop");
  });

  it("distinguishes no live Deployment from empty output even with a filter", async () => {
    const { stream, user, log } = await openAppLog([], "/apps/app7/logs");
    await user.type(screen.getByRole("searchbox", { name: "Filter messages" }), "timeout");
    expect(log).toHaveTextContent("No output yet.");
    expect(log).not.toHaveTextContent("No matches in loaded output.");

    act(() => stream.emit(AppLogNoLiveDeployment, { type: StreamDone }));

    expect(stream.readyState).toBe(stream.CLOSED);
    expect(
      within(region()).getByText(/No live Deployment, so nothing to follow/),
    ).toBeInTheDocument();
    expect(log).not.toHaveTextContent("No output yet.");
    expect(log).not.toHaveTextContent("No matches in loaded output.");
    expect(within(region()).queryByText("End of the log.")).not.toBeInTheDocument();
  });

  it("starts following once a Deployment goes live", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { user, server, stream, eventSources } = await openAppLog([], "/apps/app7/logs");
    act(() => stream.emit(AppLogNoLiveDeployment, { type: StreamDone }));

    await user.click(screen.getByRole("button", { name: "Deploy" }));
    server.set("dep-1", { status: DeploymentLive });
    await act(() => vi.advanceTimersByTimeAsync(2_000)); // the page's status polling

    const next = latest(eventSources);
    expect(next).not.toBe(stream);
    act(() => next.open());
    act(() => next.emit("listening on :8080\n", { id: "dep-1@1794230239000000000" }));
    expect(screen.getByRole("log", { name: "App Log" })).toHaveTextContent("listening on :8080");
    expect(screen.queryByText(/No live Deployment, so nothing to follow/)).not.toBeInTheDocument();
  });

  it("ends for good, saying so, when a reconnect is refused as signed out", async () => {
    const { log, stream, api } = await openAppLog();
    print(stream, "GET / 200\n");
    api["GET /api/v1/sessions/current"] = () => json({ error: "not signed in" }, { status: 401 });

    act(() => stream.fail({ closed: true })); // the reconnect got 401

    expect(await within(region()).findByRole("status")).toHaveTextContent(
      "Signed out, reload to sign in.",
    );
    expect(log).toHaveTextContent("GET / 200");
  });

  it("shows a refused connection without replacing the paused output", async () => {
    const { user, log, stream } = await openAppLog([live], "/apps/app7/logs");
    print(stream, "reading this\n");
    scrollLog(log, 100);
    print(stream, "last available line\n");

    act(() => stream.fail({ closed: true })); // the App was deleted: a 404

    const refusal = await within(region()).findByRole("status");
    expect(refusal).toHaveTextContent("The server refused this log stream. Reload to try again.");
    expect(log).not.toContainElement(refusal);
    expect(log).toHaveTextContent("reading this");
    expect(log).not.toHaveTextContent("last available line");

    await user.click(screen.getByRole("button", { name: "Jump to latest" }));
    expect(log).toHaveTextContent("last available line");
  });

  it("opens a fresh view when changing tabs, changing Apps, or returning to the Overview", async () => {
    const other = anApp({ id: "app8", name: "worker", project_id: app.project_id });
    const { user, log, stream, eventSources } = await openAppLog([live], "/apps/app7", {
      ...appPageApi(other, [aDeployment({ id: "dep-2", app_id: "app8" })]),
      ...projectPageApi(undefined, [anAppListItem(app), anAppListItem(other)]),
    });
    act(() => stream.emit("Overview output\n", { id: "dep-1@1794230239000000042" }));
    expect(log).toHaveTextContent("Overview output");
    expect(log.querySelector("time")).not.toBeInTheDocument();
    scrollLog(log, 100);

    await user.click(screen.getByRole("link", { name: "Open Logs" }));
    await waitFor(() => expect(screen.queryByText("Auto-scroll paused")).not.toBeInTheDocument());
    const logsTab = await screen.findByRole("log", { name: "App Log" });
    expect(logsTab).toHaveTextContent("Overview output");
    expect(logsTab.querySelector("time")).toHaveAttribute(
      "datetime",
      "2026-11-09T13:17:19.000000042Z",
    );
    print(latest(eventSources), "Logs tab output\n");
    expect(logsTab).toHaveTextContent("Logs tab output");
    scrollLog(logsTab, 100);

    await user.click(screen.getByRole("link", { name: "Shop" })); // its Project
    await user.click(await screen.findByRole("link", { name: "worker" }));
    const otherLog = await screen.findByRole("log", { name: "App Log" });
    const otherStream = eventSources.latest("/api/v1/apps/app8/log/stream")!;
    print(otherStream, "Worker output\n");
    expect(otherLog.textContent).toBe("Worker output\n");
    expect(screen.queryByText("Auto-scroll paused")).not.toBeInTheDocument();
    scrollLog(otherLog, 100);

    await user.click(screen.getByRole("link", { name: "Shop" }));
    await user.click(await screen.findByRole("link", { name: "shop" }));
    const overview = await screen.findByRole("log", { name: "App Log" });
    print(latest(eventSources), "Back on the Overview\n");
    expect(overview.textContent).toBe("Back on the Overview\n");
    expect(screen.queryByText("Auto-scroll paused")).not.toBeInTheDocument();
  });

  it("closes the stream when the Admin leaves the App's page", async () => {
    const { user, stream } = await openAppLog([live], "/apps/app7", projectPageApi());

    await user.click(await screen.findByRole("link", { name: "Shop" })); // its Project
    await screen.findByRole("heading", { level: 1, name: "Shop" });

    expect(stream.readyState).toBe(stream.CLOSED);
  });
});
