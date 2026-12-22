import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { AppEnv, Database, DatabaseConnection, ErrorResponse } from "@/api/generated/httpapi";
import { anAppListItem, appPageApi, appsListApi, openEnv } from "@/test/app-fixtures";
import { deploymentsServer } from "@/test/deployment-fixtures";
import { aDatabase, aDeployment, aDomain, anApp, aProject, aRedisDatabase } from "@/test/fixtures";
import { json } from "@/test/network";
import { projectPageApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";
import { secretMask } from "@/lib/format";

// The editor opens with the values hidden; show them, as the Admin does to edit.
async function showValues(dialog: HTMLElement, user: ReturnType<typeof renderApp>["user"]) {
  await user.click(await within(dialog).findByRole("button", { name: "Show values to edit" }));
  return within(dialog).getByLabelText("Env vars");
}

const app = anApp({
  id: "app7",
  name: "shop",
  env_names: ["DATABASE_URL", "STRIPE_KEY"],
});
const envText = "DATABASE_URL=postgres://db/shop\nSTRIPE_KEY=sk_live_secret\n";

/**
 * GET and PUT of app7's env vars; PUT answers `put` (by default, it stores
 * them). The App list, which the editor asks for, holds app7 alone, and
 * its Project has no Databases.
 */
function envApi(initial = envText, put?: (body: AppEnv) => Response | Promise<Response>) {
  let stored = initial;
  const sent: AppEnv[] = [];
  return {
    sent,
    api: {
      ...appsListApi([anAppListItem(app)]),
      "GET /api/v1/databases": () => json<Database[]>([]),
      "GET /api/v1/apps/app7/env": () => json<AppEnv>({ env: stored }),
      "PUT /api/v1/apps/app7/env": async (req: Request) => {
        const body = (await req.json()) as AppEnv;
        sent.push(body);
        if (put) return put(body);
        stored = body.env;
        return json<AppEnv>({ env: stored });
      },
    },
  };
}

describe("an App's Env vars tab", () => {
  it("shows their values, masks secrets until shown, and opens the editor", async () => {
    const withPlain = { ...app, env_names: ["DATABASE_URL", "GREETING", "STRIPE_KEY"] };
    const { user } = renderApp("/apps/app7/env", {
      api: {
        ...appPageApi(withPlain, [aDeployment()]),
        ...envApi("DATABASE_URL=postgres://u:pw@db/shop\nGREETING=hi\nSTRIPE_KEY=sk_live_secret\n")
          .api,
      },
    });

    const env = await screen.findByRole("region", { name: "Env vars" });
    const row = (name: string) => within(env).getByText(name).closest("tr")!;
    expect(await within(row("GREETING")).findByText("hi")).toBeInTheDocument();
    // A secret by its name, and a URL holding a password.
    expect(env).not.toHaveTextContent("sk_live_secret");
    expect(env).not.toHaveTextContent("pw@db");
    expect(within(row("STRIPE_KEY")).getByLabelText("Hidden")).toBeInTheDocument();

    await user.click(within(env).getByRole("button", { name: "Show STRIPE_KEY" }));
    expect(row("STRIPE_KEY")).toHaveTextContent("sk_live_secret");
    expect(env).not.toHaveTextContent("pw@db");
    await user.click(within(env).getByRole("button", { name: "Hide STRIPE_KEY" }));
    expect(env).not.toHaveTextContent("sk_live_secret");

    await user.click(within(env).getByRole("button", { name: "Edit env vars" }));
    expect(screen.getByRole("dialog", { name: "Env vars of shop" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/apps/app7/env");
  });

  it("says so when the App has none", async () => {
    renderApp("/apps/app7/env", {
      api: { ...appPageApi({ ...app, env_names: [] }, []), ...envApi("").api },
    });

    const env = await screen.findByRole("region", { name: "Env vars" });
    expect(env).toHaveTextContent("No env vars.");
  });

  it("don't ask for the App list: only the editor does", async () => {
    const { calls } = renderApp("/apps/app7/env", {
      api: { ...appPageApi(app, []), ...envApi().api },
    });

    const env = await screen.findByRole("region", { name: "Env vars" });
    expect(await within(env).findByText("postgres://db/shop")).toBeVisible();
    expect(env).not.toHaveTextContent("Apps in this Project");
    expect(calls.map((c) => c.path)).not.toContain("/api/v1/apps");
  });

  it("are not on the Project's Apps list, nor asked for by it", async () => {
    const { calls } = renderApp("/projects/p1", {
      api: projectPageApi(aProject(), [anAppListItem(app)]),
    });

    const list = await screen.findByRole("list", { name: "Apps" });
    expect(list).toHaveTextContent("shop");
    expect(list).not.toHaveTextContent("DATABASE_URL");
    expect(calls.map((c) => c.path)).not.toContain("/api/v1/apps/app7/env");
  });
});

describe("the env editor", () => {
  it("lists the other Apps of its Project by name, with the address to reach each at", async () => {
    const { dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      ...appsListApi([
        anAppListItem({ id: "app9", name: "worker", internal_name: "shop-worker" }),
        anAppListItem(app),
        anAppListItem({ id: "app8", name: "api", internal_name: "shop-api", port: 3000 }),
        anAppListItem({ id: "app3", project_id: "p2", name: "blog", internal_name: "blog" }),
      ]),
    });

    const list = await within(dialog).findByRole("list", { name: "Apps in this Project" });
    expect(within(list).getAllByRole("listitem")).toEqual([
      expect.toHaveTextContent(/^api\s*Internal\s*shop-api:3000(\s*Public.*)?$/),
      expect.toHaveTextContent(/^worker\s*Internal\s*shop-worker:8080(\s*Public.*)?$/),
    ]);
  });

  it("takes the port from the latest Deployment when it's set to detect, and leaves it off when unknown", async () => {
    const detect = { port: 0 };
    const { dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      ...appsListApi([
        anAppListItem(app),
        anAppListItem({ id: "a1", name: "a-set", internal_name: "set", port: 3000 }),
        anAppListItem({
          id: "a2",
          name: "b-detected",
          internal_name: "detected",
          ...detect,
          latest_deployment: aDeployment({ port: 5173 }),
        }),
        anAppListItem({ id: "a3", name: "c-failed-early", internal_name: "failed", ...detect }),
        anAppListItem({
          id: "a4",
          name: "d-never-deployed",
          internal_name: "fresh",
          ...detect,
          latest_deployment: undefined,
        }),
      ]),
    });

    const list = await within(dialog).findByRole("list", { name: "Apps in this Project" });
    expect(within(list).getAllByRole("listitem")).toEqual([
      expect.toHaveTextContent(/^a-set\s*Internal\s*set:3000(\s*Public.*)?$/),
      expect.toHaveTextContent(/^b-detected\s*Internal\s*detected:5173(\s*Public.*)?$/),
      expect.toHaveTextContent(/^c-failed-early\s*Internal\s*failed(\s*Public.*)?$/),
      expect.toHaveTextContent(/^d-never-deployed\s*Internal\s*fresh(\s*Public.*)?$/),
    ]);
  });

  it("says so when the App is alone in its Project", async () => {
    const { dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      ...appsListApi([
        anAppListItem(app),
        anAppListItem({ id: "app3", project_id: "p2", name: "blog", internal_name: "blog" }),
      ]),
    });

    expect(
      await within(dialog).findByText("No other Apps in this Project to reach by name"),
    ).toBeVisible();
    expect(within(dialog).queryByRole("list")).not.toBeInTheDocument();
  });

  it("lists them by the edited App's Project even when the App list doesn't hold it yet", async () => {
    const { dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      ...appsListApi([anAppListItem({ id: "app8", name: "api", internal_name: "shop-api" })]),
    });

    const list = await within(dialog).findByRole("list", { name: "Apps in this Project" });
    expect(list).toHaveTextContent(/^api\s*Internal\s*shop-api:8080(\s*Public.*)?$/);
  });

  it("lists them without waiting for the env vars to load", async () => {
    const { dialog } = await openEnv({
      ...appPageApi(app, []),
      ...appsListApi([anAppListItem({ id: "app8", name: "api", internal_name: "shop-api" })]),
      "GET /api/v1/apps/app7/env": () => new Promise<Response>(() => {}),
    });
    const d = within(dialog);

    const list = await d.findByRole("list", { name: "Apps in this Project" });
    expect(list).toHaveTextContent(/^api\s*Internal\s*shop-api:8080(\s*Public.*)?$/);
    expect(d.queryByLabelText("Env vars")).not.toBeInTheDocument();
  });

  it("copies an App's address and leaves the env vars text as it was", async () => {
    const { user, dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      ...appsListApi([
        anAppListItem(app),
        anAppListItem({ id: "app8", name: "api", internal_name: "shop-api", port: 3000 }),
      ]),
    });
    const d = within(dialog);

    await user.click(await d.findByRole("button", { name: "Copy shop-api:3000" }));

    expect(await navigator.clipboard.readText()).toBe("shop-api:3000");
    expect(await showValues(dialog, user)).toHaveValue(envText);
  });

  it("gives each App's public URL from its oldest serving Domain that's on, and copies it", async () => {
    const certified = { status: "issued", expires_at: "2027-03-01T00:00:00Z" };
    const { user, dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      ...appsListApi([
        anAppListItem(app),
        anAppListItem({
          id: "a1",
          name: "a-https",
          internal_name: "web",
          port: 3000,
          domains: [
            aDomain({ hostname: "old.example.com", redirect_to: "shop.example.com" }),
            aDomain({ hostname: "off.example.com", enabled: false }),
            aDomain({ hostname: "shop.example.com", certificate: certified }),
            aDomain({ hostname: "www.example.com", certificate: certified }),
          ],
        }),
        anAppListItem({ id: "a2", name: "b-http", internal_name: "api", port: 3000 }),
        anAppListItem({
          id: "a3",
          name: "c-off",
          internal_name: "off",
          domains: [aDomain({ enabled: false })],
        }),
        anAppListItem({ id: "a4", name: "d-private", internal_name: "worker", domains: [] }),
      ]),
    });
    const d = within(dialog);

    const list = await d.findByRole("list", { name: "Apps in this Project" });
    expect(within(list).getAllByRole("listitem")).toEqual([
      expect.toHaveTextContent(
        /^a-https\s*Internal\s*web:3000\s*Public\s*https:\/\/shop\.example\.com$/,
      ),
      expect.toHaveTextContent(
        /^b-http\s*Internal\s*api:3000\s*Public\s*http:\/\/hello\.example\.com$/,
      ),
      expect.toHaveTextContent(/^c-off\s*Internal\s*off:8080$/),
      expect.toHaveTextContent(/^d-private\s*Internal\s*worker:8080$/),
    ]);

    await user.click(d.getByRole("button", { name: "Copy https://shop.example.com" }));
    expect(await navigator.clipboard.readText()).toBe("https://shop.example.com");
  });

  it("lists the Databases of its Project by name, any status, with the password hidden", async () => {
    const { calls, dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      "GET /api/v1/databases": () =>
        json<Database[]>([
          aDatabase({ id: "db2", name: "orders", internal_name: "orders", state: "stopped" }),
          aDatabase({ id: "db1", name: "main-db", internal_name: "main-db", state: "starting" }),
        ]),
    });

    const list = await within(dialog).findByRole("list", { name: "Databases in this Project" });
    expect(within(list).getAllByRole("listitem")).toEqual([
      expect.toHaveTextContent(/^main-db\s*postgresql:\/\/shop:•+@main-db:5432\/app(Add)?$/),
      expect.toHaveTextContent(/^orders\s*postgresql:\/\/shop:•+@orders:5432\/app(Add)?$/),
    ]);
    // Only the edited App's Project's, and no password asked for.
    expect(calls.map((c) => c.path)).toContain("/api/v1/databases?project_id=p1");
    expect(calls.filter((c) => c.path.endsWith("/connection"))).toEqual([]);
  });

  it("lists only the Databases of the edited App's Project", async () => {
    const all = [
      aDatabase({ id: "db1", name: "main-db", internal_name: "main-db" }),
      aDatabase({ id: "db3", project_id: "p2", name: "blog-db", internal_name: "blog-db" }),
    ];
    const { dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      "GET /api/v1/databases": (req: Request) => {
        const project = new URL(req.url).searchParams.get("project_id");
        return json<Database[]>(all.filter((db) => db.project_id === project));
      },
    });

    const list = await within(dialog).findByRole("list", { name: "Databases in this Project" });
    expect(within(list).getAllByRole("listitem")).toEqual([expect.toHaveTextContent(/^main-db/)]);
  });

  it("gives a MariaDB Database's URL the mysql scheme and port 3306", async () => {
    const { dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      "GET /api/v1/databases": () =>
        json<Database[]>([aDatabase({ engine: "mariadb", version: "13.1", username: "shop" })]),
    });

    const list = await within(dialog).findByRole("list", { name: "Databases in this Project" });
    expect(list).toHaveTextContent(/^main-db\s*mysql:\/\/shop:•+@main-db:3306\/app(Add)?$/);
  });

  it("gives a Redis Database's URL its default user, and adds no DB_USER or DB_NAME", async () => {
    const url = "redis://default:s3cret@main-db:6379";
    const { user, dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi("A=1\n").api,
      "GET /api/v1/databases": () => json<Database[]>([aRedisDatabase()]),
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({ password: "s3cret", url }),
    });
    const d = within(dialog);
    const editor = await showValues(dialog, user);
    const list = await d.findByRole("list", { name: "Databases in this Project" });
    expect(list).toHaveTextContent(/^main-db\s*redis:\/\/default:•+@main-db:6379Add$/);

    await user.click(d.getByRole("button", { name: "Add main-db" }));

    const added = [
      "A=1",
      `DATABASE_URL=${url}`,
      "DB_HOST=main-db",
      "DB_PORT=6379",
      "DB_PASSWORD=s3cret",
      "",
    ].join("\n");
    await waitFor(() => expect(editor).toHaveValue(added));
  });

  it("lists a Database of an engine it doesn't know without a port, and offers no Add", async () => {
    const { dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      "GET /api/v1/databases": () => json<Database[]>([aDatabase({ engine: "oracle" })]),
    });
    await within(dialog).findByLabelText("Env vars, values hidden");

    const list = await within(dialog).findByRole("list", { name: "Databases in this Project" });
    expect(list).toHaveTextContent(/^main-db\s*oracle:\/\/shop:•+@main-db\/app$/);
    expect(within(list).queryByRole("button")).not.toBeInTheDocument();
  });

  it("says so when its Project has no Databases", async () => {
    const { dialog } = await openEnv({ ...appPageApi(app, []), ...envApi().api });

    expect(await within(dialog).findByText("No Databases in this Project")).toBeVisible();
    expect(
      within(dialog).queryByRole("list", { name: "Databases in this Project" }),
    ).not.toBeInTheDocument();
  });

  it("shows why the Databases didn't load", async () => {
    const { dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      "GET /api/v1/databases": () =>
        json<ErrorResponse>({ error: "listing databases: disk on fire" }, { status: 500 }),
    });

    expect(await within(dialog).findByText("listing databases: disk on fire")).toBeVisible();
  });

  it("lists the Databases without waiting for the env vars, saying they load until then", async () => {
    let answer: (r: Response) => void = () => {};
    const { dialog } = await openEnv({
      ...appPageApi(app, []),
      ...appsListApi([anAppListItem(app)]),
      "GET /api/v1/apps/app7/env": () => new Promise<Response>(() => {}),
      "GET /api/v1/databases": () => new Promise<Response>((resolve) => (answer = resolve)),
    });
    const section = within(dialog).getByRole("region", { name: "Databases in this Project" });
    expect(section).toHaveTextContent("Reading Databases…");

    answer(json<Database[]>([aDatabase()]));

    const list = await within(dialog).findByRole("list", { name: "Databases in this Project" });
    expect(list).toHaveTextContent(/^main-db\s*postgresql:/);
    expect(within(dialog).queryByLabelText("Env vars")).not.toBeInTheDocument();
  });

  it("adds a Database's Connection URL and its parts as six lines after the text on Add, and saves them", async () => {
    const url = "postgresql://shop:s3cret@main-db:5432/app";
    const env = envApi("# the shop\nSTRIPE_KEY=sk_live_secret");
    const { user, calls, dialog } = await openEnv({
      ...appPageApi(app, []),
      ...env.api,
      "GET /api/v1/databases": () => json<Database[]>([aDatabase()]),
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({ password: "s3cret", url }),
    });
    const d = within(dialog);
    const editor = await showValues(dialog, user);
    const list = await d.findByRole("list", { name: "Databases in this Project" });
    expect(calls.filter((c) => c.path.endsWith("/connection"))).toEqual([]);

    await user.click(within(list).getByRole("button", { name: "Add main-db" }));

    const added = [
      "# the shop",
      "STRIPE_KEY=sk_live_secret",
      `DATABASE_URL=${url}`,
      "DB_HOST=main-db",
      "DB_PORT=5432",
      "DB_USER=shop",
      "DB_PASSWORD=s3cret",
      "DB_NAME=app",
      "",
    ].join("\n");
    await waitFor(() => expect(editor).toHaveValue(added));
    expect(calls.filter((c) => c.path.endsWith("/connection")).map((c) => c.path)).toEqual([
      "/api/v1/databases/db1/connection",
    ]);

    await user.click(d.getByRole("button", { name: "Save" }));
    await d.findByRole("status");
    expect(env.sent).toEqual([{ env: added }]);
  });

  it("marks the text unsaved on Add, as typing does", async () => {
    const { user, dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      "GET /api/v1/databases": () => json<Database[]>([aDatabase()]),
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({
          password: "s3cret",
          url: "postgresql://shop:s3cret@main-db:5432/app",
        }),
    });
    const d = within(dialog);
    const editor = await showValues(dialog, user);
    await user.click(d.getByRole("button", { name: "Save" }));
    expect(await d.findByRole("status")).toHaveTextContent(/^Saved\./);

    await user.click(d.getByRole("button", { name: "Add main-db" }));

    await waitFor(() =>
      expect((editor as HTMLTextAreaElement).value).toContain("MAIN_DB_NAME=app"),
    );
    expect(d.getByRole("status")).toHaveTextContent("You have unsaved edits.");
    expect(d.queryByRole("button", { name: "Deploy" })).not.toBeInTheDocument();
  });

  it("prefixes all six names with the Internal name when one of them is already defined", async () => {
    const url = "postgresql://shop:s3cret@main-db:5432/app";
    const { user, dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi("  DB_HOST=old-db\n").api,
      "GET /api/v1/databases": () => json<Database[]>([aDatabase()]),
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({ password: "s3cret", url }),
    });
    const d = within(dialog);
    const editor = await showValues(dialog, user);

    await user.click(await d.findByRole("button", { name: "Add main-db" }));

    await waitFor(() =>
      expect(editor).toHaveValue(
        [
          "  DB_HOST=old-db",
          `MAIN_DB_URL=${url}`,
          "MAIN_DB_HOST=main-db",
          "MAIN_DB_PORT=5432",
          "MAIN_DB_USER=shop",
          "MAIN_DB_PASSWORD=s3cret",
          "MAIN_DB_NAME=app",
          "",
        ].join("\n"),
      ),
    );
  });

  it("keeps the default names when a default's line has no =, as the server reads no name there", async () => {
    const url = "postgresql://shop:s3cret@main-db:5432/app";
    const { user, dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi("DB_HOST\n").api,
      "GET /api/v1/databases": () => json<Database[]>([aDatabase()]),
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({ password: "s3cret", url }),
    });
    const d = within(dialog);
    const editor = await showValues(dialog, user);

    await user.click(await d.findByRole("button", { name: "Add main-db" }));

    await waitFor(() =>
      expect(editor).toHaveValue(
        [
          "DB_HOST",
          `DATABASE_URL=${url}`,
          "DB_HOST=main-db",
          "DB_PORT=5432",
          "DB_USER=shop",
          "DB_PASSWORD=s3cret",
          "DB_NAME=app",
          "",
        ].join("\n"),
      ),
    );
  });

  it("keeps the default names when a default is only commented out, with MariaDB's port", async () => {
    const url = "mysql://shop:s3cret@main-db:3306/app";
    const { user, dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi("# DATABASE_URL=old\n").api,
      "GET /api/v1/databases": () =>
        json<Database[]>([aDatabase({ engine: "mariadb", version: "13.1" })]),
      "GET /api/v1/databases/db1/connection": () =>
        json<DatabaseConnection>({ password: "s3cret", url }),
    });
    const d = within(dialog);
    const editor = await showValues(dialog, user);

    await user.click(await d.findByRole("button", { name: "Add main-db" }));

    await waitFor(() =>
      expect(editor).toHaveValue(
        [
          "# DATABASE_URL=old",
          `DATABASE_URL=${url}`,
          "DB_HOST=main-db",
          "DB_PORT=3306",
          "DB_USER=shop",
          "DB_PASSWORD=s3cret",
          "DB_NAME=app",
          "",
        ].join("\n"),
      ),
    );
  });

  it("shows why Add didn't get a Database's Connection URL, and leaves the text as it was", async () => {
    const { user, dialog } = await openEnv({
      ...appPageApi(app, []),
      ...envApi().api,
      "GET /api/v1/databases": () => json<Database[]>([aDatabase()]),
      "GET /api/v1/databases/db1/connection": () =>
        json<ErrorResponse>({ error: "reading the password: disk on fire" }, { status: 500 }),
    });
    const d = within(dialog);
    const editor = await showValues(dialog, user);

    await user.click(await d.findByRole("button", { name: "Add main-db" }));

    expect(await d.findByText("reading the password: disk on fire")).toBeVisible();
    expect(editor).toHaveValue(envText);
  });

  it("loads the App's env vars as text, values hidden until shown", async () => {
    const env = envApi();
    const { user, dialog } = await openEnv({ ...appPageApi(app, []), ...env.api });

    const hidden = await within(dialog).findByLabelText("Env vars, values hidden");
    expect(hidden).toHaveTextContent(`DATABASE_URL=${secretMask} STRIPE_KEY=${secretMask}`);
    expect(dialog).not.toHaveTextContent("sk_live_secret");
    expect(await showValues(dialog, user)).toHaveValue(envText);
  });

  it("shows the values at once when there are none to hide", async () => {
    const { dialog } = await openEnv({ ...appPageApi(app, []), ...envApi("").api });

    expect(await within(dialog).findByLabelText("Env vars")).toHaveValue("");
  });

  it("has no address of its own: the Env vars tab's address opens it closed", async () => {
    renderApp("/apps/app7/env", { api: { ...appPageApi(app, []), ...envApi().api } });

    await screen.findByRole("region", { name: "Env vars" });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("shows a refused line's number beside the text and keeps what was typed", async () => {
    const env = envApi(envText, () =>
      json<ErrorResponse>(
        { error: 'line 3: "oops" is not KEY=value', field: "env" },
        { status: 400 },
      ),
    );
    const { user, dialog } = await openEnv({ ...appPageApi(app, []), ...env.api });
    const d = within(dialog);
    const editor = await showValues(dialog, user);

    await user.type(editor, "oops");
    await user.click(d.getByRole("button", { name: "Save" }));

    expect(await d.findByText('line 3: "oops" is not KEY=value')).toBeVisible();
    expect(editor).toHaveAttribute("aria-invalid", "true");
    expect(editor).toHaveAccessibleDescription(/line 3: "oops" is not KEY=value/);
    expect(editor).toHaveFocus();
    expect(editor).toHaveValue(envText + "oops");
    expect(env.sent).toEqual([{ env: envText + "oops" }]);
    expect(d.queryByRole("status")).not.toBeInTheDocument();
  });

  it("keeps edits made during a save and submits them on the next save", async () => {
    const first = Promise.withResolvers<Response>();
    let submits = 0;
    const env = envApi(envText, (body) => (++submits === 1 ? first.promise : json(body)));
    const { user, dialog } = await openEnv({ ...appPageApi(app, []), ...env.api });
    const d = within(dialog);
    const editor = await showValues(dialog, user);
    const save = d.getByRole("button", { name: "Save" });

    await user.click(save);
    await waitFor(() => expect(env.sent).toEqual([{ env: envText }]));
    await user.type(editor, "NEW_KEY=next{Enter}");
    first.resolve(json<AppEnv>({ env: envText }));

    expect(await d.findByRole("status")).toHaveTextContent("You have unsaved edits.");
    expect(editor).toHaveValue(`${envText}NEW_KEY=next\n`);
    expect(d.queryByRole("button", { name: "Deploy" })).not.toBeInTheDocument();

    await user.click(save);
    await d.findByText(/Saved.*take effect/);
    expect(env.sent).toEqual([{ env: envText }, { env: `${envText}NEW_KEY=next\n` }]);
  });

  it("saves, says it takes effect on the next Deployment and offers to deploy", async () => {
    // The server keeps the pairs, not the comments.
    const env = envApi(envText, () => json<AppEnv>({ env: "GREETING=hi\n" }));
    const server = deploymentsServer(app, [aDeployment({ app_id: "app7" })]);
    // The server adds a handler per Deployment it records, so pass its own api.
    const { user, calls, dialog } = await openEnv(Object.assign(server.api, env.api));
    const d = within(dialog);
    const editor = await showValues(dialog, user);

    await user.clear(editor);
    await user.type(editor, "# the shop{Enter}GREETING=hi{Enter}");
    await user.click(d.getByRole("button", { name: "Save" }));

    const saved = await d.findByRole("status");
    expect(saved).toHaveTextContent(/Saved.*take effect on the next Deployment/);
    expect(env.sent).toEqual([{ env: "# the shop\nGREETING=hi\n" }]);
    // The editor shows what the App now holds: the comment isn't kept.
    expect(editor).toHaveValue("GREETING=hi\n");
    // Saving never deploys.
    expect(calls.filter((c) => c.path.endsWith("/deployments") && c.method === "POST")).toEqual([]);

    await user.click(within(saved).getByRole("button", { name: "Deploy" }));

    expect(
      await screen.findByRole("heading", { level: 1, name: "Deployment dep-1" }),
    ).toBeVisible();
    expect(window.location.pathname).toBe("/apps/app7/deployments/dep-1");
    expect(calls.filter((c) => c.method === "POST").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7/deployments",
    ]);
  });

  it("closes on Close, and loads what the App holds again on reopening", async () => {
    const env = envApi();
    const { user, dialog } = await openEnv({ ...appPageApi(app, []), ...env.api });
    const d = within(dialog);

    await user.type(await showValues(dialog, user), "DRAFT=1");
    await user.click(d.getByRole("button", { name: "Close" }));
    expect(dialog).not.toHaveAttribute("open");

    await user.click(screen.getByRole("button", { name: "Edit env vars" }));
    expect(await showValues(dialog, user)).toHaveValue(envText);
  });
});
