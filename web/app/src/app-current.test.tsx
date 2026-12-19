import { act, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Deployment } from "@/api/generated/domain";
import { appPageApi } from "@/test/app-fixtures";
import { aDeployment, aDomain, anApp, appWithDeployments } from "@/test/fixtures";
import { json } from "@/test/network";
import { renderApp } from "@/test/render";

const app = anApp({ id: "app7", name: "shop" });
const base = "/api/v1/apps/app7";
const historyPath = `${base}/deployments`;
const tabs = () => within(screen.getByRole("navigation", { name: "App" }));
const attempt = (id: string, status: Deployment["status"]) =>
  aDeployment({ id, app_id: app.id, ref: id, status });

const newest = [
  attempt("fourth", "failed"),
  attempt("third", "superseded"),
  attempt("second", "failed"),
];
const live = attempt("first-live", "live");

describe("reading the current App", () => {
  it("loads full history only on Deployments and keeps its exact total on other tabs", async () => {
    const { user, calls } = renderApp("/apps/app7", { api: appPageApi(app, [...newest, live]) });
    const historyReads = () => calls.filter(({ path }) => path === historyPath);

    const recent = await screen.findByRole("region", { name: "Recent Deployments" });
    expect(within(recent).getByText("1 older")).toBeInTheDocument();
    expect(recent).not.toHaveTextContent("first-live");
    expect(historyReads()).toHaveLength(0);
    await user.click(tabs().getByRole("link", { name: "Settings" }));
    expect(await screen.findByRole("region", { name: "General" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Delete" }));
    const confirmation = await screen.findByRole("dialog", { name: "Delete shop?" });
    expect(confirmation).toHaveAccessibleDescription(/4 in its history/);
    await user.click(within(confirmation).getByRole("button", { name: "Cancel" }));
    expect(historyReads()).toHaveLength(0);
    await user.click(tabs().getByRole("link", { name: "Deployments 4" }));
    const history = await screen.findByRole("region", { name: "Deployments" });
    expect(within(history).getByRole("button", { name: "first-live" })).toBeInTheDocument();
    expect(historyReads()).toHaveLength(1);
    await user.click(tabs().getByRole("link", { name: "Logs" }));
    expect(await screen.findByRole("region", { name: "App Log" })).toBeInTheDocument();
    expect(historyReads()).toHaveLength(1);
  });

  it("keeps polling an older attempt and detects completion when another starts", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const old = attempt("older-active", "queued");
    let rows = [...newest, old, live];
    const api = appPageApi(app, rows);
    api[`GET ${base}`] = () => json(appWithDeployments(app, rows));
    const { calls } = renderApp("/apps/app7", { api });
    const reads = () => calls.filter(({ path }) => path === base).length;
    const progress = () => screen.getByRole("region", { name: "Deployment in progress" });

    await screen.findByRole("region", { name: "Recent Deployments" });
    expect(progress()).toHaveTextContent(/older-active.*Queued/);
    const initial = reads();
    rows = [...newest, { ...old, status: "building" }, live];
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(reads()).toBe(initial + 1);
    expect(within(progress()).getByText("Building").closest("li")).toHaveAttribute(
      "aria-current",
      "step",
    );

    const replacement = attempt("replacement", "starting");
    rows = [replacement, ...newest, { ...old, status: "cancelled" }, live];
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(progress()).toHaveTextContent("Deploying replacement");
    expect(within(progress()).getByText("Starting").closest("li")).toHaveAttribute(
      "aria-current",
      "step",
    );

    rows = [
      { ...replacement, status: "live", ref: "replacement-live" },
      ...newest,
      { ...old, status: "cancelled" },
      { ...live, status: "superseded" },
    ];
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(
      screen.queryByRole("region", { name: "Deployment in progress" }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Live Deployment" })).toHaveTextContent(
      "replacement-live",
    );
    const settled = reads();
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(reads()).toBe(settled);
    expect(calls.filter(({ path }) => path === historyPath)).toHaveLength(0);
  });

  it("does not present a history failure as an empty App", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const api = appPageApi(app, [...newest, live]);
    api[`GET ${historyPath}`] = () => json({ error: "storage unavailable" }, { status: 500 });
    renderApp("/apps/app7/deployments", { api });
    expect(await screen.findByRole("link", { name: "Deployments 4" })).toBeInTheDocument();
    await act(() => vi.advanceTimersByTimeAsync(1_100));
    expect(await screen.findByRole("alert")).toHaveTextContent("storage unavailable");
    expect(screen.queryByText("Not deployed yet.")).not.toBeInTheDocument();
  });

  it("replaces a slow first history response when a Deployment ends", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const queued = attempt("queued", "queued");
    let rows = [queued, live];
    const stale = Promise.withResolvers<Response>();
    let first = true;
    const api = appPageApi(app, rows);
    api[`GET ${base}`] = () => json(appWithDeployments(app, rows));
    api[`GET ${historyPath}`] = () => {
      if (!first) return json(rows);
      first = false;
      return stale.promise;
    };
    const { calls } = renderApp("/apps/app7/deployments", { api });
    await screen.findByRole("link", { name: "Deployments 2" });
    expect(calls.filter(({ path }) => path === historyPath)).toHaveLength(1);

    rows = [{ ...queued, status: "cancelled" }, live];
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    await act(async () => stale.resolve(json([queued, live])));
    const history = await screen.findByRole("region", { name: "Deployments" });
    expect(within(history).getByText("Cancelled")).toBeInTheDocument();
    expect(within(history).queryByText("Queued")).not.toBeInTheDocument();
  });

  it("reports the three-second retry cadence while a Certificate is pending", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const current = {
      ...app,
      domains: [aDomain({ certificate: { status: "pending" } })],
    };
    const api = appPageApi(current);
    renderApp("/apps/app7", { api });
    await screen.findByRole("region", { name: "Recent Deployments" });

    api[`GET ${base}`] = () => json({ error: "storage unavailable" }, { status: 500 });
    await act(() => vi.advanceTimersByTimeAsync(3_000));
    expect(screen.getByText(/every 3 s/)).toBeInTheDocument();
  });

  it("refreshes visible history after work ends and leaves it alone after leaving the tab", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const queued = attempt("queued", "queued");
    let rows = [queued, ...newest, live];
    const api = appPageApi(app, rows);
    api[`GET ${base}`] = () => json(appWithDeployments(app, rows));
    api[`GET ${historyPath}`] = () => json(rows);
    const { user, calls } = renderApp("/apps/app7/deployments", { api });
    const history = await screen.findByRole("region", { name: "Deployments" });
    expect(within(history).getByText("Queued", { exact: true })).toBeInTheDocument();

    rows = [{ ...queued, status: "cancelled" }, ...newest, live];
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(within(history).getAllByText("Cancelled")).toHaveLength(1);
    const historyReads = () => calls.filter(({ path }) => path === historyPath).length;
    expect(historyReads()).toBe(2);

    await user.click(tabs().getByRole("link", { name: "Overview" }));
    rows = [attempt("new", "queued"), ...rows];
    await act(() => vi.advanceTimersByTimeAsync(5_000));
    expect(screen.getByRole("region", { name: "Deployment in progress" })).toHaveTextContent(
      "Deploying new",
    );
    expect(historyReads()).toBe(2);
  });
});
