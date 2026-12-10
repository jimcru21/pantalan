import { act, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Project } from "@/api/generated/domain";
import type {
  AppListItem,
  Database,
  DatabaseConnection,
  DatabaseStorage,
} from "@/api/generated/httpapi";
import { anAppListItem } from "@/test/app-fixtures";
import { aDatabase, aProject } from "@/test/fixtures";
import { json, status, type Api, type FakeEventSource } from "@/test/network";
import { renderApp } from "@/test/render";

const db = aDatabase({ id: "db1", name: "main-db", internal_name: "main-db", version: "17" });
const password = "q7Rk2mXv9LpT4wZc8NbH3sYd6FgJ1aQe";
const url = `postgresql://shop:${password}@main-db:5432/app`;
const logURL = "/api/v1/databases/db1/log/stream";

// What the Database page fetches, for db with fields; set changes what
// the next GET of the Database answers.
function databasePageApi(fields: Partial<Database> = {}, apps: AppListItem[] = []) {
  let current: Database = { ...db, ...fields };
  const api: Api = {
    "GET /api/v1/databases/db1": () => json<Database>(current),
    "GET /api/v1/databases/db1/storage": () => json<DatabaseStorage>({ used: 412 * 2 ** 20 }),
    "GET /api/v1/databases/db1/connection": () => json<DatabaseConnection>({ password, url }),
    "GET /api/v1/projects/p1": () => json<Project>(aProject()),
    "GET /api/v1/apps": () => json<AppListItem[]>(apps),
  };
  const set = (f: Partial<Database>) => (current = { ...current, ...f });
  const action = (state: Database["state"]) => () => json<Database>(set({ state }));
  api["POST /api/v1/databases/db1/stop"] = action("stopped");
  api["POST /api/v1/databases/db1/start"] = action("starting");
  api["POST /api/v1/databases/db1/restart"] = action("starting");
  return api;
}

async function openPage(path = "/databases/db1", api: Api = databasePageApi()) {
  const view = renderApp(path, { api });
  await screen.findByRole("heading", { level: 1, name: "main-db" });
  return view;
}

function logStream(eventSources: typeof FakeEventSource): FakeEventSource {
  const stream = eventSources.latest(logURL);
  if (!stream) throw new Error(`no stream opened on ${logURL}`);
  return stream;
}

describe("the Database page", () => {
  it("shows the state, engine and version, Size, Internal name and storage used in its header", async () => {
    await openPage();

    const about = screen.getByRole("region", { name: "About main-db" });
    expect(screen.getByText("Running")).toBeInTheDocument();
    expect(about).toHaveTextContent("PostgreSQL 17");
    expect(about).toHaveTextContent("Small");
    expect(about).toHaveTextContent("main-db");
    expect(await within(about).findByText("412.0 MiB")).toBeInTheDocument();
    const crumbs = screen.getByRole("navigation", { name: "Breadcrumb" });
    expect(await within(crumbs).findByRole("link", { name: "Shop" })).toHaveAttribute(
      "href",
      "/projects/p1",
    );
  });

  it("has Overview, Logs and Settings tabs, each at its own address", async () => {
    const { user } = await openPage();
    const tabs = screen.getByRole("navigation", { name: "Database" });
    expect(screen.getByRole("region", { name: "Connection" })).toBeInTheDocument();

    await user.click(within(tabs).getByRole("link", { name: "Logs" }));
    expect(window.location.pathname).toBe("/databases/db1/logs");
    expect(screen.getByRole("log", { name: "Database Log" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Connection" })).not.toBeInTheDocument();

    await user.click(within(tabs).getByRole("link", { name: "Settings" }));
    expect(window.location.pathname).toBe("/databases/db1/settings");
    const details = screen.getByRole("region", { name: "Details" });
    expect(details).toHaveTextContent("PostgreSQL");
    expect(details).toHaveTextContent("17");
    expect(details).toHaveTextContent("Nov 1, 2026");
    expect(await within(details).findByText("412.0 MiB")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Delete this Database" })).toBeInTheDocument();

    await user.click(within(tabs).getByRole("link", { name: "Overview" }));
    expect(window.location.pathname).toBe("/databases/db1");
  });

  it("hides the password and connection URL until Reveal", async () => {
    const { user, calls } = await openPage();
    const connection = screen.getByRole("region", { name: "Connection" });
    expect(connection).toHaveTextContent("main-db"); // the host
    expect(connection).toHaveTextContent("5432");
    expect(connection).toHaveTextContent("shop");
    expect(connection).not.toHaveTextContent(password);
    expect(calls.some((c) => c.path.endsWith("/connection"))).toBe(false);

    await user.click(within(connection).getByRole("button", { name: "Reveal" }));

    expect(await within(connection).findByText(url)).toBeInTheDocument();
    expect(within(connection).getByText(password)).toBeInTheDocument();

    await user.click(within(connection).getByRole("button", { name: "Hide" }));
    expect(connection).not.toHaveTextContent(password);
  });

  it("lists the Apps Linked to it in the Connection panel", async () => {
    const apps = [
      anAppListItem({ id: "app1", name: "web", links: ["db1"] }),
      anAppListItem({ id: "app2", name: "worker", links: ["app1", "db1"] }),
      anAppListItem({ id: "app3", name: "blog", links: ["app1"] }),
    ];
    await openPage("/databases/db1", databasePageApi({}, apps));
    const connection = screen.getByRole("region", { name: "Connection" });

    expect(await within(connection).findByRole("link", { name: "web" })).toHaveAttribute(
      "href",
      "/apps/app1",
    );
    expect(within(connection).getByRole("link", { name: "worker" })).toBeInTheDocument();
    expect(within(connection).queryByRole("link", { name: "blog" })).not.toBeInTheDocument();
  });

  it("offers Stop and Restart while running, and Start once stopped", async () => {
    const { user, calls } = await openPage();
    expect(screen.getByRole("button", { name: "Restart" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Stop" }));

    expect(await screen.findByText("Stopped")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Start" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/databases/db1/stop",
    ]);
  });

  it("opens pgAdmin in a new tab while the Database runs", async () => {
    const { user } = await openPage();
    const open = screen.getByRole("link", { name: "Open pgAdmin" });
    expect(open).toHaveAttribute("href", "/api/v1/databases/db1/admin-tool");
    expect(open).toHaveAttribute("target", "_blank");

    await user.click(screen.getByRole("button", { name: "Stop" }));

    expect(await screen.findByText("Stopped")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Open pgAdmin" })).not.toBeInTheDocument();
  });

  it("offers no pgAdmin while the Database starts", async () => {
    await openPage("/databases/db1", databasePageApi({ state: "starting" }));

    expect(screen.queryByRole("link", { name: "Open pgAdmin" })).not.toBeInTheDocument();
  });

  it("shows why a failed Database failed", async () => {
    await openPage(
      "/databases/db1",
      databasePageApi({ state: "failed", error: "the container stopped while starting" }),
    );

    expect(screen.getByText("Failed")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("the container stopped while starting");
  });

  it("says so for an ID no Database has", async () => {
    renderApp("/databases/nope", {
      api: {
        "GET /api/v1/databases/nope": () => json({ error: "not found" }, { status: 404 }),
        "GET /api/v1/databases/nope/storage": () => json({ error: "not found" }, { status: 404 }),
      },
    });

    expect(
      await screen.findByRole("heading", { level: 1, name: "Database not found" }),
    ).toBeInTheDocument();
  });
});

describe("the Database Log", () => {
  it("follows what the Database's container writes on the Logs tab", async () => {
    const { eventSources } = await openPage("/databases/db1/logs");
    const log = screen.getByRole("log", { name: "Database Log" });
    const stream = logStream(eventSources);
    act(() => stream.open());

    act(() => stream.emit("database system is ready to accept connections\n", { id: "1" }));
    act(() => stream.emit("checkpoint starting: time\n", { id: "2" }));

    expect(log.textContent).toContain(
      "database system is ready to accept connections\ncheckpoint starting: time\n",
    );
  });

  it("says when the Database isn't running, and follows again once it starts", async () => {
    const { user, eventSources } = await openPage("/databases/db1/logs");
    const stream = logStream(eventSources);
    act(() => stream.open());
    await user.click(screen.getByRole("button", { name: "Stop" }));
    await screen.findByText("Stopped");

    act(() => stream.emit("stopped", { type: "done" }));
    expect(screen.getByText(/isn't running/)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Start" }));

    const next = logStream(eventSources);
    expect(next).not.toBe(stream);
    act(() => next.open());
    act(() => next.emit("starting PostgreSQL 17\n", { id: "3" }));
    expect(screen.getByRole("log", { name: "Database Log" })).toHaveTextContent(
      "starting PostgreSQL 17",
    );
    expect(screen.queryByText(/isn't running/)).not.toBeInTheDocument();
  });
});

describe("deleting a Database", () => {
  function deletableApi(): Api {
    let deleted = false;
    return {
      ...databasePageApi(),
      "DELETE /api/v1/databases/db1": () => {
        deleted = true;
        return status(204);
      },
      "GET /api/v1/databases": () => json<Database[]>(deleted ? [] : [db]),
    };
  }

  async function openDialog() {
    const view = await openPage("/databases/db1/settings", deletableApi());
    await view.user.click(screen.getByRole("button", { name: "Delete" }));
    return { ...view, dialog: screen.getByRole("dialog", { name: "Delete main-db?" }) };
  }

  it("warns that the data goes, and needs the Database's name typed exactly", async () => {
    const { user, dialog, calls } = await openDialog();
    const confirm = within(dialog).getByLabelText("Type main-db to confirm");
    const button = within(dialog).getByRole("button", { name: "Delete Database" });

    expect(dialog).toHaveAccessibleDescription(/all its data/);
    expect(dialog).toHaveAccessibleDescription(/can't be undone/);
    expect(confirm).toHaveFocus();
    expect(button).toBeDisabled();
    await user.type(confirm, "main");
    expect(button).toBeDisabled();
    await user.type(confirm, "-db");
    expect(button).toBeEnabled();
    expect(calls.some((c) => c.method === "DELETE")).toBe(false);
  });

  it("deletes it and returns to its Project's page", async () => {
    const { user, dialog, calls } = await openDialog();

    await user.type(within(dialog).getByLabelText(/to confirm/), "main-db");
    await user.click(within(dialog).getByRole("button", { name: "Delete Database" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Shop" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects/p1");
    expect(calls.filter((c) => c.method === "DELETE").map((c) => c.path)).toEqual([
      "/api/v1/databases/db1",
    ]);
  });
});
