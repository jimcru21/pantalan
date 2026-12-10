import { act, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Project } from "@/api/generated/domain";
import type { Backup } from "@/api/generated/domain";
import type {
  AppListItem,
  Database,
  DatabaseConnection,
  DatabasePassword,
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
function databasePageApi(
  fields: Partial<Database> = {},
  apps: AppListItem[] = [],
  backups: Backup[] = [],
) {
  let current: Database = { ...db, ...fields };
  const api: Api = {
    "GET /api/v1/databases/db1": () => json<Database>(current),
    "GET /api/v1/databases/db1/backups": () => json<Backup[]>(backups),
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
      error: "the dump exited with 1; its last lines:\npg_dump: error: out of memory",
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

describe("changing the password", () => {
  // databasePageApi whose password route takes a new password and whose
  // connection route then answers it.
  function passwordApi(fields: Partial<Database> = {}, apps: AppListItem[] = []) {
    const api = databasePageApi(fields, apps);
    let current = password;
    api["GET /api/v1/databases/db1/connection"] = () =>
      json<DatabaseConnection>({
        password: current,
        url: `postgresql://shop:${current}@main-db:5432/app`,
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
});
