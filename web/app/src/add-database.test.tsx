import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type {
  Database,
  DatabaseConnection,
  DatabaseSettings,
  ErrorResponse,
  GitHubConnection,
  NodeListItem,
} from "@/api/generated/httpapi";
import type { NodeCapacity } from "@/api/generated/domain";
import { anAppListItem } from "@/test/app-fixtures";
import { aDatabase, aProject, aRedisDatabase } from "@/test/fixtures";
import { json, type Api } from "@/test/network";
import { anAppNode } from "@/test/node-fixtures";
import { openAddChoice, projectPageApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

const noConnections: Api = {
  "GET /api/v1/github-connections": () => json<GitHubConnection[]>([]),
};

describe("the Add button on a Project", () => {
  it("offers GitHub repository, Docker image, Database and Templates", async () => {
    const { user } = renderApp("/projects/p1", {
      api: { ...projectPageApi(aProject(), [anAppListItem()]), ...noConnections },
    });

    const add = await screen.findByRole("button", { name: "Add" });
    expect(add).toHaveAttribute("aria-expanded", "false");
    await user.click(add);

    expect(add).toHaveAttribute("aria-expanded", "true");
    const menu = screen.getByRole("list", { name: "Add" });
    expect(
      within(menu)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["GitHub repository", "Docker image", "Database", "Templates"]);
  });

  it("opens the New App form on GitHub repository, and on Docker image with the Image tab", async () => {
    const { user } = renderApp("/projects/p1", {
      api: { ...projectPageApi(aProject(), [anAppListItem()]), ...noConnections },
    });

    await user.click(await screen.findByRole("button", { name: "Add" }));
    await user.click(screen.getByRole("button", { name: "GitHub repository" }));
    let dialog = screen.getByRole("dialog", { name: "New App" });
    expect(await within(dialog).findByLabelText("Repository")).toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "Add" })).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.getByRole("button", { name: "Add" })).toHaveFocus();

    await user.click(screen.getByRole("button", { name: "Add" }));
    await user.click(screen.getByRole("button", { name: "Docker image" }));
    dialog = screen.getByRole("dialog", { name: "New App" });
    expect(await within(dialog).findByLabelText("Image")).toBeInTheDocument();
    expect(within(dialog).queryByLabelText("Repository")).not.toBeInTheDocument();
  });

  it("closes its menu on Escape", async () => {
    const { user } = renderApp("/projects/p1", {
      api: projectPageApi(aProject(), [anAppListItem()]),
    });

    await user.click(await screen.findByRole("button", { name: "Add" }));
    await user.keyboard("{Escape}");

    expect(screen.queryByRole("list", { name: "Add" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add" })).toHaveFocus();
  });
});

const MiB = 2 ** 20;
const GiB = 2 ** 30;
const username = /^[a-z][a-z0-9_]*$/;
const password = /^[A-Za-z0-9]{32}$/;

async function openNewDatabase(api: Api = {}) {
  const r = renderApp("/projects/p1", { api: { ...projectPageApi(aProject(), []), ...api } });
  await openAddChoice(r.user, "Database");
  return { ...r, dialog: screen.getByRole("dialog", { name: "New Database" }) };
}

describe("New Database", () => {
  it("requires a choice among eligible App Nodes and uses the selected Node's capacity", async () => {
    let selected: DatabaseSettings | undefined;
    const { user, dialog } = await openNewDatabase({
      "GET /api/v1/nodes": () =>
        json<NodeListItem[]>([
          anAppNode(),
          anAppNode({ id: "remote", name: "Remote" }),
          anAppNode({ id: "offline", name: "Offline", can_place_app: false }),
          anAppNode({ id: "build", name: "Build", role: "build", can_place_app: false }),
        ]),
      "GET /api/v1/nodes/remote/capacity": () =>
        json<NodeCapacity>({ cpus: 1, memory: 512 * MiB, committed_memory: 400 * MiB }),
      "POST /api/v1/databases": async (req) => {
        selected = (await req.json()) as DatabaseSettings;
        return json(aDatabase({ node_id: "remote", state: "starting" }), { status: 201 });
      },
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({ password: "x", url: "postgresql://x" }),
    });
    const d = within(dialog);
    const nodes = await d.findByRole("combobox", { name: "App Node" });
    await d.findByRole("option", { name: "Remote" });
    expect(nodes).toHaveValue("");
    expect(d.queryByRole("option", { name: "Offline" })).not.toBeInTheDocument();
    expect(d.queryByRole("option", { name: "Build" })).not.toBeInTheDocument();
    await user.type(d.getByLabelText("Name"), "main-db");
    const submit = d.getByRole("button", { name: "Create Database" });
    expect(submit).toBeDisabled();

    await user.selectOptions(nodes, "remote");
    await waitFor(() => expect(d.getByRole("radio", { name: /^Large/ })).toBeDisabled());
    expect(d.getByText(/more memory than this Node has/)).toBeInTheDocument();
    await user.click(submit);
    expect(await d.findByLabelText("Connection URL")).toBeInTheDocument();
    expect(selected).toMatchObject({ node_id: "remote" });
  });

  it("opens on PostgreSQL's newest version and Small, with credentials filled in", async () => {
    const { dialog } = await openNewDatabase();
    const d = within(dialog);

    await waitFor(() => expect(d.getByRole("combobox", { name: "App Node" })).toHaveValue("node"));
    expect(d.getByRole("radio", { name: "PostgreSQL" })).toBeChecked();
    expect(d.getByRole("img", { name: "PostgreSQL logo" })).toBeInTheDocument();
    expect(d.getByRole("radio", { name: "19" })).toBeChecked();
    expect(d.getByRole("radio", { name: /^Small/ })).toBeChecked();
    expect(d.getByRole("radio", { name: /^Small/ })).toHaveAccessibleName(
      "Small 0.5 CPU · 256 MB · 30 connections",
    );
    expect(d.getByLabelText("Name")).toHaveValue("");
    expect((d.getByLabelText("Username") as HTMLInputElement).value).toMatch(username);
    expect((d.getByLabelText("Password") as HTMLInputElement).value).toMatch(password);
    expect(d.getByLabelText("Database name")).toHaveValue("app");
  });

  it("generates a new username or password, or both at once", async () => {
    const { user, dialog } = await openNewDatabase();
    const d = within(dialog);
    const value = (label: string) => (d.getByLabelText(label) as HTMLInputElement).value;

    let [u, p] = [value("Username"), value("Password")];
    await user.click(d.getByRole("button", { name: "Generate username" }));
    expect(value("Username")).not.toBe(u);
    expect(value("Username")).toMatch(username);
    expect(value("Password")).toBe(p);

    u = value("Username");
    await user.click(d.getByRole("button", { name: "Generate password" }));
    expect(value("Password")).not.toBe(p);
    expect(value("Password")).toMatch(password);
    expect(value("Username")).toBe(u);

    p = value("Password");
    await user.click(d.getByRole("button", { name: "Regenerate both" }));
    expect(value("Username")).not.toBe(u);
    expect(value("Password")).not.toBe(p);
    expect(value("Password")).toMatch(password);
  });

  it("offers MariaDB with its logo and versions, newest first and chosen", async () => {
    const { user, dialog } = await openNewDatabase();
    const d = within(dialog);

    expect(d.getByRole("img", { name: "MariaDB logo" })).toBeInTheDocument();
    await user.click(d.getByRole("radio", { name: "MariaDB" }));

    expect(d.getByRole("radio", { name: "MariaDB" })).toBeChecked();
    expect(d.getByRole("radio", { name: "13.1" })).toBeChecked();
    const versions = within(d.getByRole("group", { name: "Version" }))
      .getAllByRole("radio")
      .map((r) => r.closest("label")!.textContent);
    expect(versions).toEqual(["13.1", "12.3", "11.8", "11.4", "10.11"]);
  });

  it("offers Redis with its logo and versions, newest first and chosen, with a password as its only credential", async () => {
    const { user, dialog } = await openNewDatabase();
    const d = within(dialog);

    expect(d.getByRole("img", { name: "Redis logo" })).toBeInTheDocument();
    await user.click(d.getByRole("radio", { name: "Redis" }));

    expect(d.getByRole("radio", { name: "8.12" })).toBeChecked();
    const versions = within(d.getByRole("group", { name: "Version" }))
      .getAllByRole("radio")
      .map((r) => r.closest("label")!.textContent);
    expect(versions).toEqual(["8.12", "8.10", "8.8", "8.6", "8.4"]);
    expect((d.getByLabelText("Password") as HTMLInputElement).value).toMatch(password);
    expect(d.getByRole("button", { name: "Generate password" })).toBeInTheDocument();
    expect(d.queryByLabelText("Username")).not.toBeInTheDocument();
    expect(d.queryByLabelText("Database name")).not.toBeInTheDocument();
    expect(d.queryByRole("button", { name: "Regenerate both" })).not.toBeInTheDocument();

    await user.click(d.getByRole("radio", { name: "PostgreSQL" }));
    expect((d.getByLabelText("Username") as HTMLInputElement).value).toMatch(username);
    expect(d.getByLabelText("Database name")).toHaveValue("app");
  });

  it("shows each Size with its CPU, memory and connections only", async () => {
    const { dialog } = await openNewDatabase();

    const names = within(within(dialog).getByRole("group", { name: "Size" }))
      .getAllByRole("radio")
      .map((r) => r.closest("label")!.textContent);
    expect(names).toEqual([
      "Small 0.5 CPU · 256 MB · 30 connections",
      "Medium 1 CPU · 512 MB · 50 connections",
      "Large 1 CPU · 1 GB · 100 connections",
      "XLarge 2 CPU · 2 GB · 150 connections",
      "2XLarge 2 CPU · 4 GB · 200 connections",
    ]);
  });

  it.each([
    ["CPUs", { cpus: 1, memory: 16 * GiB }, ["Small", "Medium", "Large"]],
    ["memory", { cpus: 8, memory: 1.5 * GiB }, ["Small", "Medium", "Large"]],
    ["memory, at a Size's exact limit", { cpus: 8, memory: 512 * MiB }, ["Small", "Medium"]],
  ])("makes the Sizes larger than the Node's %s unavailable", async (_, node, available) => {
    const { dialog } = await openNewDatabase({
      "GET /api/v1/nodes/node/capacity": () => json<NodeCapacity>({ ...node, committed_memory: 0 }),
    });
    const group = within(within(dialog).getByRole("group", { name: "Size" }));

    await waitFor(() => expect(group.getByRole("radio", { name: /^2XLarge/ })).toBeDisabled());
    const enabled = group
      .getAllByRole("radio")
      .filter((r) => !(r as HTMLInputElement).disabled)
      .map((r) => r.closest("label")!.textContent!.split(" ")[0]);
    expect(enabled).toEqual(available);
    expect(group.getByText(/larger than this Node are unavailable/)).toBeInTheDocument();
  });

  it("warns, and still creates, when all Databases' memory together would exceed the Node's", async () => {
    let sent: DatabaseSettings | undefined;
    const { user, dialog } = await openNewDatabase({
      "GET /api/v1/nodes/node/capacity": () =>
        json<NodeCapacity>({ cpus: 8, memory: 2 * GiB, committed_memory: 1.5 * GiB }),
      "POST /api/v1/databases": async (req) => {
        sent = (await req.json()) as DatabaseSettings;
        return json<Database>(aDatabase({ state: "starting" }), { status: 201 });
      },
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({ password: "x", url: "postgresql://x" }),
    });
    const d = within(dialog);
    const warning = /more memory than this Node has/;

    await waitFor(() => expect(d.getByRole("radio", { name: /^Large/ })).toBeEnabled());
    expect(d.queryByText(warning)).not.toBeInTheDocument();
    await user.click(d.getByRole("radio", { name: /^Large/ }));
    expect(d.getByText(warning)).toHaveTextContent(
      "All Databases and Apps together would get 2.5 GiB, more memory than this Node has (2.0 GiB). They may be killed when they use it all.",
    );

    await user.type(d.getByLabelText("Name"), "main-db");
    await user.click(d.getByRole("button", { name: "Create Database" }));
    expect(await d.findByLabelText("Connection URL")).toBeInTheDocument();
    expect(sent).toMatchObject({ size: "large" });
  });

  it("takes typed credentials instead", async () => {
    const { user, dialog } = await openNewDatabase();
    const d = within(dialog);

    await user.clear(d.getByLabelText("Password"));
    await user.type(d.getByLabelText("Password"), "mine");
    expect(d.getByLabelText("Password")).toHaveValue("mine");
  });
});

describe("creating a Database", () => {
  const url = "postgresql://shop:s3cret@main-db:5432/app";

  it("sends the choices and credentials, then shows the connection URL to copy", async () => {
    let sent: DatabaseSettings | undefined;
    const { user, dialog } = await openNewDatabase({
      "POST /api/v1/databases": async (req) => {
        sent = (await req.json()) as DatabaseSettings;
        return json<Database>(aDatabase({ state: "starting" }), { status: 201 });
      },
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({ password: "s3cret", url }),
    });
    const d = within(dialog);
    await user.type(d.getByLabelText("Name"), "main-db");
    await user.clear(d.getByLabelText("Username"));
    await user.type(d.getByLabelText("Username"), "shop");
    await user.clear(d.getByLabelText("Password"));
    await user.type(d.getByLabelText("Password"), "s3cret");
    await user.click(d.getByRole("button", { name: "Create Database" }));

    expect(await d.findByLabelText("Connection URL")).toHaveValue(url);
    expect(sent).toEqual({
      project_id: "p1",
      node_id: "node",
      name: "main-db",
      engine: "postgresql",
      version: "19",
      size: "small",
      username: "shop",
      database_name: "app",
      password: "s3cret",
    } satisfies DatabaseSettings);
    expect(d.getByRole("heading", { name: "main-db is starting" })).toBeInTheDocument();
    expect(dialog).toHaveTextContent(
      'Add the Connection URL in an App\'s env vars, under "Databases in this Project".',
    );
    await user.click(d.getByRole("button", { name: `Copy ${url}` }));
    expect(await navigator.clipboard.readText()).toBe(url);

    await user.click(d.getByRole("button", { name: "Done" }));
    expect(dialog).not.toHaveAttribute("open");
  });

  it("sends MariaDB and its version when chosen", async () => {
    let sent: DatabaseSettings | undefined;
    const { user, dialog } = await openNewDatabase({
      "POST /api/v1/databases": async (req) => {
        sent = (await req.json()) as DatabaseSettings;
        return json<Database>(aDatabase({ state: "starting", engine: "mariadb" }), { status: 201 });
      },
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({ password: "x", url: "mysql://shop:x@main-db:3306/app" }),
    });
    const d = within(dialog);
    await user.click(d.getByRole("radio", { name: "MariaDB" }));
    await user.click(d.getByRole("radio", { name: "11.8" }));
    await user.type(d.getByLabelText("Name"), "main-db");
    await user.click(d.getByRole("button", { name: "Create Database" }));

    expect(await d.findByLabelText("Connection URL")).toHaveValue(
      "mysql://shop:x@main-db:3306/app",
    );
    expect(sent).toMatchObject({ engine: "mariadb", version: "11.8" });
  });

  it("sends Redis with Persistence on and no username or database name", async () => {
    let sent: DatabaseSettings | undefined;
    const { user, dialog } = await openNewDatabase({
      "POST /api/v1/databases": async (req) => {
        sent = (await req.json()) as DatabaseSettings;
        return json<Database>(aRedisDatabase({ state: "starting" }), { status: 201 });
      },
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({
          password: "s3cret",
          url: "redis://default:s3cret@main-db:6379",
        }),
    });
    const d = within(dialog);
    await user.click(d.getByRole("radio", { name: "Redis" }));
    await user.type(d.getByLabelText("Name"), "main-db");
    await user.clear(d.getByLabelText("Password"));
    await user.type(d.getByLabelText("Password"), "s3cret");
    await user.click(d.getByRole("button", { name: "Create Database" }));

    expect(await d.findByLabelText("Connection URL")).toHaveValue(
      "redis://default:s3cret@main-db:6379",
    );
    expect(sent).toEqual({
      project_id: "p1",
      node_id: "node",
      name: "main-db",
      engine: "redis",
      version: "8.12",
      size: "small",
      password: "s3cret",
      persistence: true,
    } satisfies DatabaseSettings);
  });

  it("asks for Persistence for Redis only, on unless the Admin picks off, and sends the choice", async () => {
    let sent: DatabaseSettings | undefined;
    const { user, dialog } = await openNewDatabase({
      "POST /api/v1/databases": async (req) => {
        sent = (await req.json()) as DatabaseSettings;
        return json<Database>(aRedisDatabase({ state: "starting", persistence: false }), {
          status: 201,
        });
      },
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({ password: "x", url: "redis://default:x@main-db:6379" }),
    });
    const d = within(dialog);
    expect(d.queryByRole("group", { name: "Persistence" })).not.toBeInTheDocument();
    await user.click(d.getByRole("radio", { name: "MariaDB" }));
    expect(d.queryByRole("group", { name: "Persistence" })).not.toBeInTheDocument();

    await user.click(d.getByRole("radio", { name: "Redis" }));
    const persistence = within(d.getByRole("group", { name: "Persistence" }));
    expect(persistence.getByRole("radio", { name: /^On/ })).toBeChecked();
    expect(persistence.getByRole("radio", { name: /^On/ })).toHaveAccessibleName(
      "On Its data survives restarts. Once its memory is full, writes fail.",
    );
    expect(persistence.getByRole("radio", { name: /^Off/ })).toHaveAccessibleName(
      "Off A cache: its data is lost when it stops, restarts or is resized. Once its memory is full, the least recently used data is dropped.",
    );
    await user.click(persistence.getByRole("radio", { name: /^Off/ }));
    await user.type(d.getByLabelText("Name"), "main-db");
    await user.click(d.getByRole("button", { name: "Create Database" }));

    await d.findByLabelText("Connection URL");
    expect(sent).toMatchObject({ engine: "redis", persistence: false });
  });

  it("sends no Persistence for another engine picked after Redis", async () => {
    let sent: DatabaseSettings | undefined;
    const { user, dialog } = await openNewDatabase({
      "POST /api/v1/databases": async (req) => {
        sent = (await req.json()) as DatabaseSettings;
        return json<Database>(aDatabase({ state: "starting" }), { status: 201 });
      },
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({ password: "x", url: "postgresql://shop:x@main-db:5432/app" }),
    });
    const d = within(dialog);
    await user.click(d.getByRole("radio", { name: "Redis" }));
    await user.click(d.getByRole("radio", { name: /^Off/ }));
    await user.click(d.getByRole("radio", { name: "PostgreSQL" }));
    await user.type(d.getByLabelText("Name"), "main-db");
    await user.click(d.getByRole("button", { name: "Create Database" }));

    await d.findByLabelText("Connection URL");
    expect(sent).toMatchObject({ engine: "postgresql" });
    expect(sent).not.toHaveProperty("persistence");
  });

  it.each([
    ["name", "Name", 409, "app main-db in this Project has the Internal name main-db"],
    [
      "database_name",
      "Database name",
      400,
      "database_name postgres is reserved by the database engines; pick another",
    ],
  ])(
    "shows a refused %s beside its field, keeping what was typed",
    async (field, label, code, error) => {
      const { user, dialog } = await openNewDatabase({
        "POST /api/v1/databases": () => json<ErrorResponse>({ error, field }, { status: code }),
      });
      const d = within(dialog);
      await user.type(d.getByLabelText("Name"), "main-db");
      await user.click(d.getByRole("button", { name: "Create Database" }));

      expect(await d.findByText(error)).toBeInTheDocument();
      expect(d.getByLabelText(label)).toHaveAttribute("aria-invalid", "true");
      expect(d.getByLabelText(label)).toHaveFocus();
      expect(d.getByLabelText("Name")).toHaveValue("main-db");
      expect(d.queryByRole("alert")).not.toBeInTheDocument();
    },
  );

  it("shows an error that names no field above the form", async () => {
    const { user, dialog } = await openNewDatabase({
      "POST /api/v1/databases": () =>
        json<ErrorResponse>({ error: "no Project has the ID p1" }, { status: 404 }),
    });
    const d = within(dialog);
    await user.type(d.getByLabelText("Name"), "main-db");
    await user.click(d.getByRole("button", { name: "Create Database" }));

    expect(await d.findByRole("alert")).toHaveTextContent("no Project has the ID p1");
  });
});

describe("Databases on the Project's canvas", () => {
  it("are cards beside the Apps, with the engine's logo, state and Size, linking to their page", async () => {
    const { calls } = renderApp("/projects/p1", {
      api: projectPageApi(
        aProject(),
        [anAppListItem({ name: "web" })],
        [
          aDatabase({ state: "starting" }),
          aDatabase({
            id: "db2",
            name: "Old DB",
            internal_name: "old-db",
            version: "16",
            state: "failed",
          }),
          aDatabase({ id: "db3", name: "Spare", internal_name: "spare", state: "stopped" }),
          aDatabase({
            id: "db4",
            name: "Legacy",
            internal_name: "legacy",
            engine: "mariadb",
            version: "11.8",
          }),
        ],
      ),
    });

    const canvas = await screen.findByRole("list", { name: "Apps" });
    const card = (name: string) =>
      within(within(canvas).getByRole("link", { name }).closest("li")!);
    expect(card("web").queryByRole("img", { name: "PostgreSQL logo" })).not.toBeInTheDocument();
    const main = card("main-db");
    expect(main.getByRole("img", { name: "PostgreSQL logo" })).toBeInTheDocument();
    expect(main.getByText("Starting")).toBeInTheDocument();
    expect(main.getByText("Small")).toBeInTheDocument();
    expect(main.getByText("PostgreSQL 19")).toBeInTheDocument();
    expect(main.getByText("Private: main-db")).toBeInTheDocument();
    expect(within(canvas).getByRole("link", { name: "main-db" })).toHaveAttribute(
      "href",
      "/databases/db1",
    );
    expect(card("Old DB").getByText("Failed")).toBeInTheDocument();
    expect(card("Spare").getByText("Stopped")).toBeInTheDocument();
    expect(card("Legacy").getByRole("img", { name: "MariaDB logo" })).toBeInTheDocument();
    expect(card("Legacy").getByText("MariaDB 11.8")).toBeInTheDocument();
    expect(main.queryByRole("img", { name: "MariaDB logo" })).not.toBeInTheDocument();
    expect(calls.some((c) => c.path === "/api/v1/databases?project_id=p1")).toBe(true);
  });

  it("warn on a Database whose last scheduled Backup failed", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(
        aProject(),
        [],
        [
          aDatabase({ scheduled_backup_failed: true }),
          aDatabase({ id: "db2", name: "Fine", internal_name: "fine" }),
        ],
      ),
    });

    const canvas = await screen.findByRole("list", { name: "Apps" });
    const card = (name: string) =>
      within(within(canvas).getByRole("link", { name }).closest("li")!);
    expect(card("main-db").getByText("Last daily Backup failed")).toBeInTheDocument();
    expect(card("Fine").queryByText("Last daily Backup failed")).not.toBeInTheDocument();
  });

  it("take the place of the empty state: a Project with only a Database has Add in its header", async () => {
    renderApp("/projects/p1", { api: projectPageApi(aProject(), [], [aDatabase()]) });

    expect(await screen.findByRole("link", { name: "main-db" })).toBeInTheDocument();
    expect(screen.queryByText("No Apps in this Project yet.")).not.toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Add" })).toHaveLength(1);
  });

  it("show a Database created from the empty state once Done", async () => {
    let databases: Database[] = [];
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(aProject(), []),
        "GET /api/v1/databases": () => json<Database[]>(databases),
        "POST /api/v1/databases": () => {
          databases = [aDatabase({ state: "starting" })];
          return json<Database>(databases[0]!, { status: 201 });
        },
        "GET /api/v1/databases/db1/connection": () =>
          json<DatabaseConnection>({ password: "x", url: "postgresql://x" }),
      },
    });
    await openAddChoice(user, "Database");
    const d = within(screen.getByRole("dialog", { name: "New Database" }));
    await user.type(d.getByLabelText("Name"), "main-db");
    await user.click(d.getByRole("button", { name: "Create Database" }));
    await user.click(await d.findByRole("button", { name: "Done" }));

    expect(await screen.findByRole("link", { name: "main-db" })).toHaveAttribute(
      "href",
      "/databases/db1",
    );
  });
});
