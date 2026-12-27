import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import {
  type Backup,
  DatabaseFailed,
  DatabaseStarting,
  DatabaseStopped,
  type NodeCapacity,
} from "@/api/generated/domain";
import {
  type AppListItem,
  type ContainerStats,
  type Database,
  type DatabaseConnection,
  DatabaseLogStopped,
  type BackupSchedule,
  type DatabasePassword,
  type DatabaseSize,
  type ErrorResponse,
  type DatabaseStorage,
  type NodeListItem,
  StreamDone,
  StreamOmitted,
} from "@/api/generated/httpapi";
import { anAppListItem } from "@/test/app-fixtures";
import { aDatabase, aProject, aRedisDatabase } from "@/test/fixtures";
import { scrollLog } from "@/test/log-scroll";
import { json, status, type Api, type FakeEventSource } from "@/test/network";
import { anAppNode } from "@/test/node-fixtures";
import { projectPageApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

const db = aDatabase({ id: "db1", name: "main-db", internal_name: "main-db", version: "17" });
const password = "q7Rk2mXv9LpT4wZc8NbH3sYd6FgJ1aQe";
const url = `postgresql://shop:${password}@main-db:5432/app`;
const logURL = "/api/v1/databases/db1/log/stream";

// What the Database page fetches, for db with fields; set changes what
// the next GET of the Database answers.
function databasePageApi(
  fields: Partial<Database> = {},
  apps: AppListItem[] = [],
  backups: Backup[] = [],
) {
  let current: Database = { ...db, ...fields };
  const api: Api = {
    ...projectPageApi(aProject(), apps),
    "GET /api/v1/databases/db1": () => json<Database>(current),
    "GET /api/v1/databases/db1/backups": () => json<Backup[]>(backups),
    "GET /api/v1/databases/db1/storage": () => json<DatabaseStorage>({ used: 412 * 2 ** 20 }),
    "GET /api/v1/databases/db1/stats": () =>
      json<ContainerStats>({ memory_used: 100 * 2 ** 20, memory_limit: 256 * 2 ** 20, cpu: 0.125 }),
    "GET /api/v1/databases/db1/connection": () => json<DatabaseConnection>({ password, url }),
    [`GET /api/v1/nodes/${current.node_id}/capacity`]: () =>
      json<NodeCapacity>({ cpus: 8, memory: 16 * 2 ** 30, committed_memory: 256 * 2 ** 20 }),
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

    const logs = within(tabs).getByRole("link", { name: "Logs" });
    logs.focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(logs).toHaveAttribute("aria-current", "page"));
    expect(logs).toHaveFocus();
    expect(screen.getByRole("log", { name: "Database Log" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/databases/db1/logs");
    expect(screen.queryByRole("region", { name: "Connection" })).not.toBeInTheDocument();

    await user.click(within(tabs).getByRole("link", { name: "Settings" }));
    const details = await screen.findByRole("region", { name: "Details" });
    expect(window.location.pathname).toBe("/databases/db1/settings");
    expect(details).toHaveTextContent("PostgreSQL");
    expect(details).toHaveTextContent("17");
    expect(details).toHaveTextContent("Nov 1, 2026");
    expect(await within(details).findByText("412.0 MiB")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Delete this Database" })).toBeInTheDocument();

    await user.click(within(tabs).getByRole("link", { name: "Overview" }));
    expect(await screen.findByRole("region", { name: "Connection" })).toBeInTheDocument();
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
    expect(connection).toHaveTextContent(
      'To Link an App, add the Connection URL in its env vars, under "Databases in this Project".',
    );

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

  it("restarts a persistent Redis Database without confirmation", async () => {
    const { user, calls } = await openPage("/databases/db1", databasePageApi(aRedisDatabase()));
    await user.click(screen.getByRole("button", { name: "Restart" }));
    expect(await screen.findByText("Starting")).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/databases/db1/restart",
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

  it("opens phpMyAdmin for a MariaDB Database", async () => {
    await openPage("/databases/db1", databasePageApi({ engine: "mariadb", version: "11.8" }));

    const open = screen.getByRole("link", { name: "Open phpMyAdmin" });
    expect(open).toHaveAttribute("href", "/api/v1/databases/db1/admin-tool");
    expect(open).toHaveAttribute("target", "_blank");
    expect(screen.queryByRole("link", { name: "Open pgAdmin" })).not.toBeInTheDocument();
  });

  it("shows a Redis Database's engine, version and Persistence, with no username, database name or admin tool", async () => {
    const { user } = await openPage("/databases/db1", databasePageApi(aRedisDatabase()));

    expect(screen.getByRole("region", { name: "About main-db" })).toHaveTextContent(
      "Redis 8.12 · Persistence on",
    );
    expect(screen.queryByRole("link", { name: /^Open .*(Admin|undefined)/ })).toBeNull();
    const connection = screen.getByRole("region", { name: "Connection" });
    expect(connection).toHaveTextContent("6379");
    expect(within(connection).queryByText("Username")).not.toBeInTheDocument();
    expect(within(connection).queryByText("Database")).not.toBeInTheDocument();
    await user.click(within(connection).getByRole("button", { name: "Reveal" }));
    expect(await within(connection).findByText(password)).toBeInTheDocument();
    expect(within(connection).getByText(url)).toBeInTheDocument();
  });

  it.each([
    ["on", true],
    ["off", false],
  ])("has no Backups for a Redis Database with Persistence %s", async (_, persistence) => {
    const { calls } = await openPage(
      "/databases/db1/backups",
      databasePageApi(aRedisDatabase({ persistence })),
    );

    // The Backups tab's address lands on the Overview.
    expect(await screen.findByRole("region", { name: "Connection" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/databases/db1");
    expect(screen.queryByRole("region", { name: /Backups/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Backups/ })).not.toBeInTheDocument();
    const line = screen.queryByText("A Redis Database has no Backups.");
    if (persistence) expect(line).toBeInTheDocument();
    else expect(line).not.toBeInTheDocument();
    expect(calls.some((c) => c.path.endsWith("/backups"))).toBe(false);
  });

  it.each(["Stop", "Restart"])(
    "confirms %s before losing a nonpersistent Database's data",
    async (label) => {
      const line = "Persistence is off: its data is lost when it stops, restarts or is resized.";
      const { user, calls } = await openPage(
        "/databases/db1",
        databasePageApi(aRedisDatabase({ persistence: false })),
      );
      expect(screen.getByRole("region", { name: "About main-db" })).toHaveTextContent(
        "Redis 8.12 · Persistence off",
      );
      expect(screen.getByText(line)).toBeInTheDocument();
      const tabs = screen.getByRole("navigation", { name: "Database" });
      await user.click(within(tabs).getByRole("link", { name: "Settings" }));
      await screen.findByRole("region", { name: "Details" });
      expect(screen.getByText(line)).toBeVisible();

      const requests = () => calls.filter((c) => c.method === "POST").map((c) => c.path);
      const opener = screen.getByRole("button", { name: label });
      await user.click(opener);
      const dialog = screen.getByRole("dialog", { name: `${label} main-db?` });
      expect(dialog).toHaveAccessibleDescription(
        "Persistence is off. This permanently deletes all data in this Database.",
      );
      expect(requests()).toEqual([]);
      await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
      expect(dialog).not.toBeVisible();
      expect(requests()).toEqual([]);

      await user.click(opener);
      await user.click(within(dialog).getByRole("button", { name: `${label} Database` }));
      await waitFor(() =>
        expect(requests()).toEqual([`/api/v1/databases/db1/${label.toLowerCase()}`]),
      );
    },
  );

  it.each([
    ["a Redis Database with Persistence on", aRedisDatabase()],
    ["a PostgreSQL Database", aDatabase()],
  ])("says nothing of lost data for %s", async (_, fields) => {
    await openPage("/databases/db1/settings", databasePageApi(fields));

    expect(screen.queryByText(/data is lost/)).not.toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Size" })).not.toHaveTextContent(/empties/);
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

  it("shows memory used against the Size's limit and current CPU while running", async () => {
    await openPage();

    const usage = await screen.findByRole("region", { name: "Usage" });
    expect(await within(usage).findByText("100.0 of 256.0 MiB")).toBeInTheDocument();
    expect(within(usage).getByText("12.5%")).toBeInTheDocument();
  });

  it("shows no usage for a stopped Database", async () => {
    const { calls } = await openPage("/databases/db1", databasePageApi({ state: "stopped" }));

    expect(screen.getByRole("region", { name: "Connection" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Usage" })).not.toBeInTheDocument();
    expect(calls.some((c) => c.path.endsWith("/stats"))).toBe(false);
  });

  it("says it restarted after running out of memory, suggests a larger Size, and dismisses that", async () => {
    const api = databasePageApi({ out_of_memory_at: "2026-11-02T03:04:05Z" });
    api["DELETE /api/v1/databases/db1/out-of-memory"] = () => {
      api["GET /api/v1/databases/db1"] = () => json<Database>({ ...db });
      return status(204);
    };
    const { user, calls } = await openPage("/databases/db1", api);

    const notice = screen.getByRole("status", { name: "Out of memory" });
    expect(notice).toHaveTextContent("main-db restarted after running out of memory");
    expect(within(notice).getByRole("link", { name: "Change the Size" })).toHaveAttribute(
      "href",
      "/databases/db1/settings",
    );

    await user.click(within(notice).getByRole("button", { name: "Dismiss" }));

    await waitFor(() =>
      expect(screen.queryByRole("status", { name: "Out of memory" })).not.toBeInTheDocument(),
    );
    expect(calls.filter((c) => c.method === "DELETE").map((c) => c.path)).toEqual([
      "/api/v1/databases/db1/out-of-memory",
    ]);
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

  it("keeps reading through Stop and Start and jumps to the new container's retained output", async () => {
    const { user, eventSources } = await openPage("/databases/db1/logs");
    const log = screen.getByRole("log", { name: "Database Log" });
    const stream = logStream(eventSources);
    act(() => stream.open());
    act(() => stream.emit("checkpoint starting: time\n", { id: "1" }));
    scrollLog(log, 100);

    const paused = screen.getByText("Auto-scroll paused");
    const jump = screen.getByRole("button", { name: "Jump to latest" });
    expect(log).not.toContainElement(paused);
    expect(log).not.toContainElement(jump);
    act(() => stream.emit("checkpoint complete\n".repeat(14_000), { id: "2" }));
    scrollLog(log, 400);
    expect(log.textContent).toBe("checkpoint starting: time\n");

    act(() => stream.emit(DatabaseLogStopped, { type: StreamDone }));
    const ending = screen.getByText(/isn't running/);
    expect(log).not.toContainElement(ending);
    await user.click(screen.getByRole("button", { name: "Stop" }));
    await screen.findByText("Stopped");
    expect(log.textContent).toBe("checkpoint starting: time\n");

    await user.click(screen.getByRole("button", { name: "Start" }));
    await screen.findByText("Starting");
    const next = logStream(eventSources);
    expect(next).not.toBe(stream);
    act(() => next.open());
    act(() => next.emit("", { type: StreamOmitted }));
    act(() => next.emit("starting PostgreSQL 17\n", { id: "3" }));
    expect(log.textContent).toBe("checkpoint starting: time\n");
    expect(ending).not.toBeInTheDocument();

    await user.click(jump);
    expect(log).toHaveFocus();
    expect(log).not.toHaveTextContent("checkpoint starting");
    expect(within(log).getByText("Earlier output omitted")).toBeInTheDocument();
    expect(log).toHaveTextContent("starting PostgreSQL 17");
    expect(paused).not.toBeInTheDocument();
    act(() => next.emit("ready to accept connections\n", { id: "4" }));
    expect(log).toHaveTextContent("ready to accept connections");
  });

  it("keeps the paused text when the Database fails and can jump to its final output", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      let state: Database["state"] = DatabaseStarting;
      const { user, eventSources } = await openPage("/databases/db1/logs", {
        ...databasePageApi(),
        "GET /api/v1/databases/db1": () => json({ ...db, state }),
      });
      const log = screen.getByRole("log", { name: "Database Log" });
      const stream = logStream(eventSources);
      act(() => stream.open());
      act(() => stream.emit("starting PostgreSQL 17\n", { id: "1" }));
      scrollLog(log, 100);

      state = DatabaseFailed;
      act(() => stream.emit("could not open configuration file\n", { id: "2" }));
      act(() => stream.emit(DatabaseLogStopped, { type: StreamDone }));
      await act(() => vi.advanceTimersByTimeAsync(2_000));
      expect(await screen.findByText("Failed")).toBeInTheDocument();
      expect(screen.getByText(/isn't running/)).toBeInTheDocument();
      expect(log.textContent).toBe("starting PostgreSQL 17\n");

      await user.click(screen.getByRole("button", { name: "Jump to latest" }));
      expect(log).toHaveTextContent("could not open configuration file");
      expect(log).toHaveFocus();
      scrollLog(log, 100);
      expect(screen.queryByText("Auto-scroll paused")).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("scrolls normally when the Database Log finished before the Admin started reading", async () => {
    const { eventSources } = await openPage(
      "/databases/db1/logs",
      databasePageApi({ state: DatabaseStopped }),
    );
    const log = screen.getByRole("log", { name: "Database Log" });
    const stream = logStream(eventSources);
    act(() => stream.open());
    act(() => stream.emit("database system is shut down\n", { id: "1" }));
    act(() => stream.emit(DatabaseLogStopped, { type: StreamDone }));

    scrollLog(log, 100);
    expect(log.textContent).toBe("database system is shut down\n");
    expect(screen.queryByRole("button", { name: "Jump to latest" })).not.toBeInTheDocument();
  });

  it("opens a fresh log when changing views or Databases", async () => {
    const other = aDatabase({ id: "db2", name: "other-db" });
    const { user, eventSources } = await openPage("/databases/db1", {
      ...databasePageApi(),
      "GET /api/v1/databases": () => json([db, other]),
      "GET /api/v1/databases/db2": () => json(other),
      "GET /api/v1/databases/db2/backups": () => json<Backup[]>([]),
      "GET /api/v1/databases/db2/connection": () => json<DatabaseConnection>({ password, url }),
      "GET /api/v1/databases/db2/stats": () =>
        json<ContainerStats>({ memory_used: 0, memory_limit: 0, cpu: 0 }),
      "GET /api/v1/databases/db2/storage": () => json<DatabaseStorage>({ used: 0 }),
    });
    const log = () => screen.getByRole("log", { name: "Database Log" });
    const print = (stream: FakeEventSource, text: string) => {
      act(() => stream.open());
      act(() => stream.emit(text, { id: "1" }));
    };
    print(logStream(eventSources), "Overview output\n");
    scrollLog(log(), 100);
    expect(screen.getByText("Auto-scroll paused")).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "Open Logs" }));
    print(logStream(eventSources), "Logs tab output\n");
    expect(log()).toHaveTextContent("Logs tab output");
    expect(screen.queryByText("Auto-scroll paused")).not.toBeInTheDocument();
    scrollLog(log(), 100);
    expect(screen.getByText("Auto-scroll paused")).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: aProject().name }));
    await user.click(await screen.findByRole("link", { name: "other-db" }));
    await screen.findByRole("heading", { level: 1, name: "other-db" });
    print(eventSources.latest("/api/v1/databases/db2/log/stream")!, "Other Database output\n");
    expect(log().textContent).toBe("Other Database output\n");
    expect(screen.queryByText("Auto-scroll paused")).not.toBeInTheDocument();
  });
});

describe("deleting a Database", () => {
  function deletableApi(): Api {
    let deleted = false;
    return {
      ...databasePageApi({}, [], [aBackup({ id: "b1" }), aBackup({ id: "b2" })]),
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
    expect(dialog).toHaveAccessibleDescription(/its 2 Backups/);
    expect(dialog).toHaveAccessibleDescription(/can't be undone/);
    expect(confirm).toHaveFocus();
    expect(button).toBeDisabled();
    await user.type(confirm, "main");
    expect(button).toBeDisabled();
    await user.type(confirm, "-db");
    expect(button).toBeEnabled();
    expect(calls.some((c) => c.method === "DELETE")).toBe(false);
  });

  it("names and reads no Backups for a Redis Database", async () => {
    const { user, calls } = await openPage(
      "/databases/db1/settings",
      databasePageApi(aRedisDatabase()),
    );
    await user.click(screen.getByRole("button", { name: "Delete" }));
    const dialog = screen.getByRole("dialog", { name: "Delete main-db?" });

    expect(dialog).toHaveAccessibleDescription(/all its data/);
    expect(dialog).not.toHaveAccessibleDescription(/Backup/);
    expect(calls.some((c) => c.path.endsWith("/backups"))).toBe(false);
  });

  it("names no volume for a Database with Persistence off, which has none", async () => {
    const { user } = await openPage(
      "/databases/db1/settings",
      databasePageApi(aRedisDatabase({ persistence: false })),
    );
    await user.click(screen.getByRole("button", { name: "Delete" }));
    const dialog = screen.getByRole("dialog", { name: "Delete main-db?" });

    expect(dialog).toHaveAccessibleDescription(/its data and its settings\./);
    expect(dialog).not.toHaveAccessibleDescription(/volume/);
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

function aBackup(fields: Partial<Backup> = {}): Backup {
  return {
    id: "b1",
    database_id: "db1",
    kind: "manual",
    state: "done",
    size: 3 * 2 ** 20,
    created_at: "2026-12-09T02:00:00Z",
    ...fields,
  };
}

describe("Backups", () => {
  const backups = [
    aBackup({ id: "b4", created_at: "2026-12-10T08:00:00Z", size: 2 * 2 ** 20 }),
    aBackup({
      id: "b3",
      created_at: "2026-12-10T07:00:00Z",
      state: "failed",
      size: 0,
      error: "the Backup exited with 1; its last lines:\npg_dump: error: out of memory",
    }),
    aBackup({ id: "b2", created_at: "2026-12-09T08:00:00Z", size: 2 ** 20 }),
    aBackup({ id: "b1", created_at: "2026-12-08T08:00:00Z", size: 2 ** 20 }),
  ];

  it("lists each Backup with its time, size and kind, the total size and what a Backup holds", async () => {
    await openPage("/databases/db1/backups", databasePageApi({}, [], backups));
    const panel = screen.getByRole("region", { name: "Backups" });
    const table = await within(panel).findByRole("table", { name: "Backups" });

    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(4);
    expect(rows[0]).toHaveTextContent("Dec 10, 2026");
    expect(rows[0]).toHaveTextContent("2.0 MiB");
    expect(rows[0]).toHaveTextContent("Manual");
    expect(within(rows[0]!).getByRole("link", { name: "Download" })).toHaveAttribute(
      "href",
      "/api/v1/databases/db1/backups/b4/download",
    );
    expect(rows[1]).toHaveTextContent("Failed");
    expect(rows[1]).toHaveTextContent("pg_dump: error: out of memory");
    expect(within(rows[1]!).queryByRole("link", { name: "Download" })).not.toBeInTheDocument();
    expect(panel).toHaveTextContent("Total 4.0 MiB");
    expect(panel).toHaveTextContent(/only the database app/);
  });

  it("shows a completed S3 Backup's saved location without Dashboard download or restore", async () => {
    const { user } = await openPage(
      "/databases/db1/backups",
      databasePageApi(
        {},
        [],
        [
          aBackup({
            bucket: "original-bucket",
            endpoint: "https://original.example.test",
            region: "original-1",
            object_key: "databases/db1/b1.dump",
          }),
        ],
      ),
    );
    const row = await screen.findByRole("row", { name: /original-bucket/ });
    expect(row).toHaveTextContent("Done");
    expect(row).toHaveTextContent("Endpoint: https://original.example.test");
    expect(row).toHaveTextContent("Signing region: original-1");
    expect(row).toHaveTextContent("Object key: databases/db1/b1.dump");
    expect(row).toHaveTextContent("Retrieve with the provider console or an S3 client");
    await user.click(within(row).getByRole("button", { name: "Copy object key" }));
    expect(await navigator.clipboard.readText()).toBe("databases/db1/b1.dump");
    expect(within(row).queryByRole("link", { name: "Download" })).not.toBeInTheDocument();
    expect(within(row).queryByRole("button", { name: "Restore" })).not.toBeInTheDocument();
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    expect(screen.getByRole("dialog", { name: "Delete this Backup?" })).toHaveAccessibleDescription(
      /Only the Backup record will be deleted\. This does not delete anything from S3/,
    );
  });

  it("keeps a failed upload's staged file recoverable until the Admin discards it", async () => {
    let list = [
      aBackup({
        state: "failed",
        error: "Upload rejected",
        bucket: "backup-bucket",
        staging_path: "/var/lib/pantalan/staging/b1.dump",
      }),
    ];
    const api = databasePageApi();
    api["GET /api/v1/databases/db1/backups"] = () => json<Backup[]>(list);
    api["DELETE /api/v1/databases/db1/backups/b1"] = () => {
      list = [];
      return status(204);
    };
    const { user } = await openPage("/databases/db1/backups", api);
    const row = await screen.findByRole("row", { name: /Upload rejected/ });
    expect(row).toHaveTextContent("Failed");
    expect(row).toHaveTextContent("/var/lib/pantalan/staging/b1.dump");
    expect(row).not.toHaveTextContent("Object key:");
    await user.click(within(row).getByRole("button", { name: "Copy staged file path" }));
    expect(await navigator.clipboard.readText()).toBe("/var/lib/pantalan/staging/b1.dump");
    await user.click(within(row).getByRole("button", { name: "Discard file" }));
    const dialog = screen.getByRole("dialog", { name: "Discard the staged Backup file?" });
    expect(dialog).toHaveAccessibleDescription(/does not delete anything from S3/);
    await user.click(within(dialog).getByRole("button", { name: "Discard staged file" }));
    expect(await screen.findByText("No Backups yet.")).toBeVisible();
  });

  it("reports staging cleanup separately from a confirmed S3 upload", async () => {
    await openPage(
      "/databases/db1/backups",
      databasePageApi(
        {},
        [],
        [
          aBackup({
            bucket: "backup-bucket",
            object_key: "databases/db1/b1.dump",
            staging_path: "/var/lib/pantalan/staging/b1.dump",
            cleanup_error: "permission denied",
          }),
        ],
      ),
    );
    const row = await screen.findByRole("row", { name: /Local cleanup failed/ });
    expect(row).toHaveTextContent("Done");
    expect(row).toHaveTextContent("Local cleanup failed: permission denied");
    expect(row).toHaveTextContent("Original endpoint and signing region were not recorded");
    expect(row).toHaveTextContent("Object key: databases/db1/b1.dump");
    expect(within(row).getByRole("button", { name: "Discard file" })).toBeVisible();
  });

  it("takes a Backup now, showing Backing up beside the state and disabling the other actions", async () => {
    let list: Backup[] = [];
    const api = databasePageApi();
    const getDb = api["GET /api/v1/databases/db1"];
    let backingUp = false;
    api["GET /api/v1/databases/db1"] = async (req) => {
      const current = (await (await getDb!(req)).json()) as Database;
      return json<Database>(backingUp ? { ...current, activity: "backing_up" } : current);
    };
    api["GET /api/v1/databases/db1/backups"] = () => json<Backup[]>(list);
    api["POST /api/v1/databases/db1/backups"] = () => {
      backingUp = true;
      list = [aBackup({ id: "b9", state: "running", size: 0 })];
      return json<Backup>(list[0]!, { status: 201 });
    };
    const { user, calls } = await openPage("/databases/db1/backups", api);

    await user.click(screen.getByRole("button", { name: "Back up now" }));

    expect(await screen.findByText("Backing up")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Back up now" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Stop" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Restart" })).toBeDisabled();
    expect(screen.getByRole("row", { name: /Running/ })).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/databases/db1/backups",
    ]);
  });

  it("switches the daily Backup off and on, and sets how many scheduled Backups are kept", async () => {
    const api = databasePageApi();
    const sent: BackupSchedule[] = [];
    let current = db;
    api["GET /api/v1/databases/db1"] = () => json<Database>(current);
    api["PUT /api/v1/databases/db1/backup-schedule"] = async (req) => {
      const body = (await req.json()) as BackupSchedule;
      sent.push(body);
      if (body.keep_backups > 30)
        return json<ErrorResponse>(
          { error: "keep_backups must be from 1 to 30", field: "keep_backups" },
          { status: 400 },
        );
      current = { ...current, ...body };
      return json<Database>(current);
    };
    const { user } = await openPage("/databases/db1/backups", api);

    const daily = screen.getByRole("switch", { name: "Daily Backup at 02:00" });
    expect(daily).toBeChecked();
    const keep = screen.getByRole("spinbutton", { name: "Keep the last" });
    expect(keep).toHaveValue(7);

    await user.click(daily);
    expect(await screen.findByRole("switch", { name: "Daily Backup at 02:00" })).not.toBeChecked();
    expect(sent).toEqual([{ daily_backups: false, keep_backups: 7 }]);
    expect(keep).toBeDisabled();

    await user.click(daily);
    await vi.waitFor(() => expect(keep).toBeEnabled());
    await user.clear(keep);
    await user.type(keep, "3{Enter}");
    await vi.waitFor(() => expect(sent).toHaveLength(3));
    expect(sent[2]).toEqual({ daily_backups: true, keep_backups: 3 });

    await user.clear(keep);
    await user.type(keep, "31");
    await user.tab();
    expect(await screen.findByRole("alert")).toHaveTextContent("keep_backups must be from 1 to 30");
  });

  it("labels scheduled Backups", async () => {
    await openPage(
      "/databases/db1/backups",
      databasePageApi({}, [], [aBackup({ id: "b1", kind: "scheduled" })]),
    );
    const table = await screen.findByRole("table", { name: "Backups" });
    expect(within(table).getAllByRole("row")[1]).toHaveTextContent("Scheduled");
  });

  it("disables Delete on Settings while a Backup runs", async () => {
    await openPage("/databases/db1/settings", databasePageApi({ activity: "backing_up" }));

    expect(screen.getByRole("button", { name: "Delete" })).toBeDisabled();
  });

  it("deletes a Backup once confirmed", async () => {
    let list = backups;
    const api = databasePageApi({}, [], backups);
    api["GET /api/v1/databases/db1/backups"] = () => json<Backup[]>(list);
    api["DELETE /api/v1/databases/db1/backups/b2"] = () => {
      list = list.filter((b) => b.id !== "b2");
      return status(204);
    };
    const { user, calls } = await openPage("/databases/db1/backups", api);
    const table = await screen.findByRole("table", { name: "Backups" });

    await user.click(
      within(within(table).getAllByRole("row")[3]!).getByRole("button", { name: "Delete" }),
    );
    const dialog = screen.getByRole("dialog", { name: "Delete this Backup?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete Backup" }));

    expect(await within(table).findAllByRole("row")).toHaveLength(4);
    expect(calls.filter((c) => c.method === "DELETE").map((c) => c.path)).toEqual([
      "/api/v1/databases/db1/backups/b2",
    ]);
  });

  it("disables deleting or discarding Backups while the Database is restoring", async () => {
    const { calls } = await openPage(
      "/databases/db1/backups",
      databasePageApi(
        { activity: "restoring" },
        [],
        [...backups, aBackup({ id: "staged", staging_path: "/tmp/staged.dump" })],
      ),
    );
    const table = await screen.findByRole("table", { name: "Backups" });
    for (const button of within(table).getAllByRole("button", { name: "Delete" })) {
      expect(button).toBeDisabled();
    }
    expect(within(table).getByRole("button", { name: "Discard file" })).toBeDisabled();
    expect(calls.filter((call) => call.method === "DELETE")).toEqual([]);
  });

  it("prevents deleting a Backup if restore starts while its confirmation is open", async () => {
    let restoring = false;
    const api = databasePageApi({}, [], backups);
    const getDb = api["GET /api/v1/databases/db1"]!;
    api["GET /api/v1/databases/db1"] = async (request) => {
      const current = (await (await getDb(request)).json()) as Database;
      return json<Database>(restoring ? { ...current, activity: "restoring" } : current);
    };
    const { user, calls } = await openPage("/databases/db1/backups", api);
    const table = await screen.findByRole("table", { name: "Backups" });
    const row = within(table).getAllByRole("row")[3]!;
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    const confirm = screen.getByRole("button", { name: "Delete Backup" });

    restoring = true;
    await waitFor(() => expect(confirm).toBeDisabled(), { timeout: 7_000 });
    await user.click(confirm);
    expect(calls.filter((call) => call.method === "DELETE")).toEqual([]);
  }, 10_000);

  it("shows the three newest on the Overview", async () => {
    await openPage("/databases/db1", databasePageApi({}, [], backups));
    const panel = screen.getByRole("region", { name: "Recent Backups" });

    const rows = within(await within(panel).findByRole("table"))
      .getAllByRole("row")
      .slice(1);
    expect(rows).toHaveLength(3);
    expect(within(panel).getByRole("link", { name: "All Backups" })).toHaveAttribute(
      "href",
      "/databases/db1/backups",
    );
  });
});

describe("restoring a Backup", () => {
  const backups = [
    aBackup({ id: "b2", created_at: "2026-12-10T08:00:00Z" }),
    aBackup({ id: "b1", created_at: "2026-12-09T02:00:00Z" }),
  ];

  async function openRestore(api = databasePageApi({}, [], backups)) {
    const view = await openPage("/databases/db1/backups", api);
    const table = await screen.findByRole("table", { name: "Backups" });
    await view.user.click(
      within(within(table).getAllByRole("row")[2]!).getByRole("button", { name: "Restore" }),
    );
    return { ...view, dialog: screen.getByRole("dialog", { name: "Restore main-db?" }) };
  }

  it("warns that everything is replaced, and needs the Database's name typed exactly", async () => {
    const { user, dialog, calls } = await openRestore();
    const button = within(dialog).getByRole("button", { name: "Restore Backup" });

    expect(dialog).toHaveAccessibleDescription(/replaces everything in the database app/);
    expect(dialog).toHaveAccessibleDescription(/Dec 9, 2026/);
    expect(dialog).toHaveAccessibleDescription(/"Before restore" Backup/);
    expect(button).toBeDisabled();
    await user.type(within(dialog).getByLabelText("Type main-db to confirm"), "main-d");
    expect(button).toBeDisabled();
    expect(calls.filter((c) => c.method === "POST")).toEqual([]);
  });

  it("restores once confirmed, showing Restoring beside the state and disabling the other actions", async () => {
    const api = databasePageApi({}, [], backups);
    let restoring = false;
    const getDb = api["GET /api/v1/databases/db1"];
    api["GET /api/v1/databases/db1"] = async (req) => {
      const current = (await (await getDb!(req)).json()) as Database;
      return json<Database>(restoring ? { ...current, activity: "restoring" } : current);
    };
    api["POST /api/v1/databases/db1/backups/b1/restore"] = () => {
      restoring = true;
      return json<Database>({ ...db, activity: "restoring" }, { status: 202 });
    };
    const { user, dialog, calls } = await openRestore(api);

    await user.type(within(dialog).getByLabelText("Type main-db to confirm"), "main-db");
    await user.click(within(dialog).getByRole("button", { name: "Restore Backup" }));

    expect(await screen.findByText("Restoring")).toBeInTheDocument();
    await expect.poll(() => dialog.hasAttribute("open")).toBe(false);
    for (const name of ["Stop", "Restart", "Back up now"]) {
      expect(screen.getByRole("button", { name })).toBeDisabled();
    }
    for (const button of screen.getAllByRole("button", { name: "Restore" })) {
      expect(button).toBeDisabled();
    }
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/databases/db1/backups/b1/restore",
    ]);
  });

  it("restores from exact S3 coordinates without Backup history", async () => {
    const api = databasePageApi();
    const path = "/api/v1/databases/db1/backups/restore-s3";
    let payload: unknown;
    api[`POST ${path}`] = async (request) => {
      payload = await request.json();
      const current: Database = { ...db, activity: "restoring" };
      api["GET /api/v1/databases/db1"] = () => json(current);
      return json(current, { status: 202 });
    };
    const { user, calls } = await openPage("/databases/db1/backups", api);
    await user.click(screen.getByRole("button", { name: "Restore from S3" }));
    const dialog = within(screen.getByRole("dialog", { name: "Restore main-db from S3?" }));
    const submit = dialog.getByRole("button", { name: "Restore from S3" });
    for (const [label, value] of [
      ["S3 endpoint", "https://objects.example.test"],
      ["Signing region", "test-1"],
      ["Bucket", "shop-backups"],
      ["Object key", "backups/shop + 1.dump"],
      ["Read access key", "read-key"],
      ["Read secret key", "read-secret"],
      ["Session token (optional)", "read-token"],
    ] as const) {
      await user.type(dialog.getByLabelText(label), value);
    }
    expect(submit).toBeDisabled();
    expect(calls.filter((call) => call.method === "POST")).toHaveLength(0);
    await user.type(dialog.getByLabelText("Type main-db to confirm"), "main-db");
    await user.click(submit);
    expect(await screen.findByText("Restoring")).toBeVisible();
    expect(payload).toEqual({
      object: {
        endpoint: "https://objects.example.test",
        region: "test-1",
        bucket: "shop-backups",
        key: "backups/shop + 1.dump",
      },
      read_credentials: {
        access_key: "read-key",
        secret_key: "read-secret",
        session_token: "read-token",
      },
    });
  });

  it("is offered only while the Database runs", async () => {
    await openPage("/databases/db1/backups", databasePageApi({ state: "stopped" }, [], backups));
    const table = await screen.findByRole("table", { name: "Backups" });

    for (const button of within(table).getAllByRole("button", { name: "Restore" })) {
      expect(button).toBeDisabled();
    }
  });

  it.each([
    [
      "the restore failed",
      'The restore failed, and the data is as it was; the "Before restore" Backup taken 2026-12-10 09:00:00 UTC holds it too.\nthe restore exited with 1; its last lines:\npg_restore: error: out of memory',
      "done",
    ],
    [
      "its Before restore Backup failed",
      'The restore didn\'t start: its "Before restore" Backup failed, so the data is as it was.',
      "failed",
    ],
  ] as const)("says why when %s, with the Before restore Backup listed", async (_, why, state) => {
    const list = [
      aBackup({ id: "b3", kind: "before_restore", state, created_at: "2026-12-10T09:00:00Z" }),
      ...backups,
    ];
    await openPage("/databases/db1/backups", databasePageApi({ restore_error: why }, [], list));
    const panel = screen.getByRole("region", { name: "Backups" });

    const alert = within(panel).getByRole("alert");
    expect(alert).toHaveTextContent("Before restore");
    expect(alert).toHaveTextContent(why.split("\n").at(-1)!);
    const rows = within(await within(panel).findByRole("table")).getAllByRole("row");
    expect(rows[1]).toHaveTextContent("Before restore");
  });

  it("keeps the restore error notice while a restore is waiting for confirmation", async () => {
    const why = "Waiting for confirmation on the App Node.";
    const { calls } = await openPage(
      "/databases/db1/backups",
      databasePageApi({ activity: "restoring", restore_error: why }),
    );
    const alert = screen.getByRole("alert");

    expect(alert).toHaveTextContent(why);
    expect(within(alert).getByRole("button", { name: "Dismiss" })).toBeDisabled();
    expect(calls.filter((call) => call.method === "DELETE")).toEqual([]);
  });

  it("shows why it failed on the Overview too, and dismisses that", async () => {
    const why =
      'The restore failed, and the data is as it was; the "Before restore" Backup taken 2026-12-10 09:00:00 UTC holds it too.';
    const api = databasePageApi({ restore_error: why });
    api["DELETE /api/v1/databases/db1/restore-error"] = () => {
      api["GET /api/v1/databases/db1"] = () => json<Database>({ ...db });
      return status(204);
    };
    const { user, calls } = await openPage("/databases/db1", api);

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent(why);
    await user.click(within(alert).getByRole("button", { name: "Dismiss" }));

    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
    expect(calls.filter((c) => c.method === "DELETE").map((c) => c.path)).toEqual([
      "/api/v1/databases/db1/restore-error",
    ]);
  });
});

describe("changing the password", () => {
  // databasePageApi whose password route takes a new password and whose
  // connection route then answers it.
  function passwordApi(fields: Partial<Database> = {}, apps: AppListItem[] = []) {
    const api = databasePageApi(fields, apps);
    const [scheme, user, rest] =
      fields.engine === "redis" ? ["redis", "default", "6379"] : ["postgresql", "shop", "5432/app"];
    let current = password;
    api["GET /api/v1/databases/db1/connection"] = () =>
      json<DatabaseConnection>({
        password: current,
        url: `${scheme}://${user}:${current}@main-db:${rest}`,
      });
    api["POST /api/v1/databases/db1/password"] = async (req) => {
      const body = (await req.json()) as DatabasePassword;
      if (!/^[A-Za-z0-9]+$/.test(body.password))
        return json(
          { error: "password must be letters and digits only, and not empty", field: "password" },
          { status: 400 },
        );
      current = body.password;
      return status(204);
    };
    return api;
  }

  it("is offered only while the Database runs", async () => {
    await openPage("/databases/db1", passwordApi({ state: "stopped" }));
    const connection = screen.getByRole("region", { name: "Connection" });

    expect(within(connection).getByRole("button", { name: "Change password" })).toBeDisabled();
  });

  it("warns that Apps using the old one stop connecting and names the Linked Apps", async () => {
    const apps = [
      anAppListItem({ id: "app1", name: "web", links: ["db1"] }),
      anAppListItem({ id: "app3", name: "blog", links: [] }),
    ];
    const { user } = await openPage("/databases/db1", passwordApi({}, apps));
    await screen.findByRole("link", { name: "web" });

    await user.click(screen.getByRole("button", { name: "Change password" }));

    const dialog = screen.getByRole("dialog", { name: "Change the password of main-db?" });
    expect(dialog).toHaveTextContent(/stop connecting/);
    expect(dialog).toHaveTextContent("web");
    expect(dialog).not.toHaveTextContent("blog");
  });

  it("changes it to a generated or typed password, and Reveal shows the new one", async () => {
    const { user, calls } = await openPage("/databases/db1", passwordApi());
    await user.click(screen.getByRole("button", { name: "Change password" }));
    const dialog = screen.getByRole("dialog", { name: "Change the password of main-db?" });
    const input = within(dialog).getByLabelText("New password");
    const generated = (input as HTMLInputElement).value;
    expect(generated).toMatch(/^[A-Za-z0-9]{32}$/);
    await user.click(within(dialog).getByRole("button", { name: "Generate password" }));
    expect((input as HTMLInputElement).value).toMatch(/^[A-Za-z0-9]{32}$/);
    expect((input as HTMLInputElement).value).not.toBe(generated);

    await user.clear(input);
    await user.type(input, "bad password!");
    await user.click(within(dialog).getByRole("button", { name: "Change password" }));
    expect(await within(dialog).findByText(/letters and digits only/)).toBeInTheDocument();

    await user.clear(input);
    await user.type(input, "MyOwnPassword42");
    await user.click(within(dialog).getByRole("button", { name: "Change password" }));

    await expect.poll(() => dialog.hasAttribute("open")).toBe(false);
    const posts = calls.filter((c) => c.path === "/api/v1/databases/db1/password");
    expect(posts).toHaveLength(2);
    const connection = screen.getByRole("region", { name: "Connection" });
    await user.click(within(connection).getByRole("button", { name: "Reveal" }));
    expect(await within(connection).findByText("MyOwnPassword42")).toBeInTheDocument();
  });

  it("changes a Redis Database's, and Reveal shows the new one and its Connection URL", async () => {
    const { user } = await openPage("/databases/db1", passwordApi(aRedisDatabase()));
    await user.click(screen.getByRole("button", { name: "Change password" }));
    const dialog = screen.getByRole("dialog", { name: "Change the password of main-db?" });
    const input = within(dialog).getByLabelText("New password");
    await user.clear(input);
    await user.type(input, "MyOwnPassword42");
    await user.click(within(dialog).getByRole("button", { name: "Change password" }));

    await expect.poll(() => dialog.hasAttribute("open")).toBe(false);
    const connection = screen.getByRole("region", { name: "Connection" });
    await user.click(within(connection).getByRole("button", { name: "Reveal" }));
    expect(await within(connection).findByText("MyOwnPassword42")).toBeInTheDocument();
    expect(
      within(connection).getByText("redis://default:MyOwnPassword42@main-db:6379"),
    ).toBeInTheDocument();
  });
});

describe("changing the Size", () => {
  const GiB = 2 ** 30;
  // databasePageApi whose size route changes the Size and answers the
  // Database starting again, or still stopped, at it.
  function sizeApi(fields: Partial<Database> = {}, apps: AppListItem[] = []) {
    const api = databasePageApi(fields, apps);
    let current: Database = { ...db, ...fields };
    api["GET /api/v1/databases/db1"] = () => json<Database>(current);
    api["PUT /api/v1/databases/db1/size"] = async (req) => {
      const { size } = (await req.json()) as DatabaseSize;
      const state = current.state === "stopped" ? "stopped" : "starting";
      current = { ...current, size, state };
      return json<Database>(current);
    };
    return api;
  }

  async function openSettings(api: Api) {
    const view = await openPage("/databases/db1/settings", api);
    const panel = screen.getByRole("region", { name: "Size" });
    return { ...view, panel, sizes: within(panel) };
  }

  it("shows the Size cards in Settings with the current one picked", async () => {
    const { sizes } = await openSettings(sizeApi({ size: "medium" }));

    expect(sizes.getByRole("radio", { name: /^Medium/ })).toBeChecked();
    expect(sizes.getByRole("radio", { name: /^Medium/ }).closest("label")).toHaveTextContent(
      "1 CPU · 512 MB · 50 connections",
    );
  });

  it("asks first, warning of a short outage and naming the Linked Apps, then changes it", async () => {
    const apps = [
      anAppListItem({ id: "app1", name: "web", links: ["db1"] }),
      anAppListItem({ id: "app3", name: "blog", links: [] }),
    ];
    const { user, sizes, calls } = await openSettings(sizeApi({}, apps));
    await screen.findByText("Small", { selector: "dd" });

    await user.click(sizes.getByRole("radio", { name: /^Large/ }));

    const dialog = screen.getByRole("dialog", { name: "Change the Size of main-db to Large?" });
    expect(dialog).toHaveTextContent(/short outage/);
    expect(await within(dialog).findByText(/web/)).toBeInTheDocument();
    expect(dialog).not.toHaveTextContent("blog");
    expect(dialog).not.toHaveTextContent(/connections/);
    expect(calls.some((c) => c.method === "PUT")).toBe(false);

    await user.click(within(dialog).getByRole("button", { name: "Change Size" }));

    await expect.poll(() => dialog.hasAttribute("open")).toBe(false);
    const puts = calls.filter((c) => c.method === "PUT");
    expect(puts.map((c) => c.path)).toEqual(["/api/v1/databases/db1/size"]);
    expect(await screen.findByText("Starting")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "About main-db" })).toHaveTextContent("Large");
    expect(sizes.getByRole("radio", { name: /^Large/ })).toBeChecked();
  });

  it("says a change restarts and empties a Database with Persistence off", async () => {
    const { panel } = await openSettings(sizeApi(aRedisDatabase({ persistence: false })));

    expect(panel).toHaveTextContent("A change restarts and empties this Database.");
  });

  it("notes the lower connection limit when shrinking, and Cancel keeps the Size", async () => {
    const { user, sizes, calls } = await openSettings(sizeApi({ size: "large" }));

    await user.click(sizes.getByRole("radio", { name: /^Small/ }));
    const dialog = screen.getByRole("dialog", { name: "Change the Size of main-db to Small?" });
    expect(dialog).toHaveTextContent("at most 30 connections, down from 100");

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(sizes.getByRole("radio", { name: /^Large/ })).toBeChecked();
    expect(calls.some((c) => c.method === "PUT")).toBe(false);
  });

  it("keeps a stopped Database stopped", async () => {
    const { user, sizes } = await openSettings(sizeApi({ state: "stopped" }));

    await user.click(sizes.getByRole("radio", { name: /^Medium/ }));
    const dialog = screen.getByRole("dialog", { name: "Change the Size of main-db to Medium?" });
    expect(dialog).toHaveTextContent(/stays stopped/);
    await user.click(within(dialog).getByRole("button", { name: "Change Size" }));

    await expect.poll(() => dialog.hasAttribute("open")).toBe(false);
    expect(screen.getByText("Stopped")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "About main-db" })).toHaveTextContent("Medium");
  });

  it("greys out Sizes larger than the Node and warns when all Databases would exceed its memory", async () => {
    const api = sizeApi({ size: "medium", node_id: "remote" });
    api["GET /api/v1/nodes"] = () =>
      json<NodeListItem[]>([anAppNode(), anAppNode({ id: "remote", name: "Remote" })]);
    api["GET /api/v1/nodes/remote/capacity"] = () =>
      json<NodeCapacity>({ cpus: 1, memory: 1.25 * GiB, committed_memory: 1 * GiB });
    const { user, sizes } = await openSettings(api);

    expect(await screen.findByRole("link", { name: "Remote" })).toHaveAttribute(
      "href",
      "/nodes/remote",
    );
    await waitFor(() => expect(sizes.getByRole("radio", { name: /^XLarge/ })).toBeDisabled());
    expect(sizes.getByRole("radio", { name: /^2XLarge/ })).toBeDisabled();
    expect(sizes.getByText(/larger than this Node are unavailable/)).toBeInTheDocument();

    // Its own 512 MB is replaced, not added: 1 GiB - 512 MB + 1 GiB.
    await user.click(sizes.getByRole("radio", { name: /^Large/ }));
    const dialog = screen.getByRole("dialog", { name: "Change the Size of main-db to Large?" });
    expect(dialog).toHaveTextContent(
      /All Databases and Apps together would get 1\.5 GiB, more memory than this Node has/,
    );
  });

  it("is refused while a Backup runs", async () => {
    const { sizes } = await openSettings(sizeApi({ activity: "backing_up" }));

    for (const radio of sizes.getAllByRole("radio")) expect(radio).toBeDisabled();
  });

  it("is refused while the Database starts", async () => {
    const { sizes } = await openSettings(sizeApi({ state: "starting" }));

    for (const radio of sizes.getAllByRole("radio")) expect(radio).toBeDisabled();
  });
});
