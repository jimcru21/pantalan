import { screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import {
  BuildImage,
  EngineMariaDB,
  EnginePostgreSQL,
  type DeploymentStatus,
  type Project,
} from "@/api/generated/domain";
import type {
  App,
  ErrorResponse,
  GitHubConnection,
  NewProject,
  NodeListItem,
  ProjectSettings,
} from "@/api/generated/httpapi";
import { anAppListItem } from "@/test/app-fixtures";
import {
  aDatabase,
  aDeployment,
  aDomain,
  aProject,
  aRedisDatabase,
  appWithDeployments,
} from "@/test/fixtures";
import { json, status } from "@/test/network";
import { anAppNode } from "@/test/node-fixtures";
import { openAddChoice, projectPageApi, projectsListApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

const shop = aProject({ id: "p1", name: "Shop" });
const blog = aProject({ id: "p2", name: "Blog" });

describe("the Projects page", () => {
  it("lists every Project, each linking to its page", async () => {
    renderApp("/projects", { api: projectsListApi([blog, shop]) });

    const table = await screen.findByRole("table", { name: "Projects" });
    expect(within(table).getByRole("link", { name: "Shop" })).toHaveAttribute(
      "href",
      "/projects/p1",
    );
    expect(within(table).getByRole("link", { name: "Blog" })).toHaveAttribute(
      "href",
      "/projects/p2",
    );
  });

  it("counts each Project's Apps, and how many are in each state", async () => {
    const app = (id: string, project_id: string, state: App["state"], newest?: DeploymentStatus) =>
      anAppListItem({
        id,
        project_id,
        state,
        latest_deployment: newest ? aDeployment({ app_id: id, status: newest }) : undefined,
      });
    renderApp("/projects", {
      api: projectsListApi(
        [blog, shop],
        [
          app("a1", "p1", "running", "live"),
          // Its redeploy failed, but the live one still serves it.
          app("a2", "p1", "running", "failed"),
          app("a3", "p1", "failed", "failed"),
          app("a4", "p1", "not_deployed"),
          app("a5", "p2", "deploying", "building"),
          app("a6", "p2", "deploying", "queued"),
          app("a7", "p2", "stopped", "live"),
        ],
      ),
    });

    const table = await screen.findByRole("table", { name: "Projects" });
    const cells = (name: string) =>
      within(within(table).getByRole("row", { name: new RegExp(name) })).getAllByRole("cell");
    const row = (name: string) => within(table).getByRole("row", { name: new RegExp(name) });
    await vi.waitFor(() => expect(cells("Shop")[1]).toHaveTextContent("4"));
    expect(within(row("Shop")).getByText("2 running")).toHaveClass("text-ok");
    expect(within(row("Shop")).getByText("1 failed")).toHaveClass("text-destructive");
    expect(cells("Shop")[2]).not.toHaveTextContent(/deploying|stopped|not deployed/i);
    expect(cells("Blog")[1]).toHaveTextContent("3");
    expect(within(row("Blog")).getByText("2 deploying")).toHaveClass("text-progress");
    expect(within(row("Blog")).getByText("1 stopped")).toHaveClass("text-muted-foreground");
    expect(cells("Blog")[2]).not.toHaveTextContent(/failed|running/);
  });

  it("counts a stopped App as stopped while a new Deployment of it builds", async () => {
    renderApp("/projects", {
      api: projectsListApi(
        [shop],
        [
          anAppListItem({
            id: "a2",
            project_id: "p1",
            state: "stopped",
            latest_deployment: aDeployment({ app_id: "a2", status: "building" }),
          }),
        ],
      ),
    });

    const row = await screen.findByRole("row", { name: /Shop/ });
    expect(await within(row).findByText("1 stopped")).toBeInTheDocument();
    expect(row).not.toHaveTextContent(/deploying|building/i);
  });

  it("lists Projects with a failed or in-progress App first, the rest in creation order", async () => {
    const project = (id: string, name: string, day: number) =>
      aProject({ id, name, created_at: `2026-11-0${day}T08:00:00Z` });
    const stateOf = { live: "running", failed: "failed", starting: "deploying" } as const;
    const app = (id: string, project_id: string, status: "live" | "failed" | "starting") =>
      anAppListItem({
        id,
        project_id,
        state: stateOf[status],
        latest_deployment: aDeployment({ app_id: id, status }),
      });
    renderApp("/projects", {
      // The API lists Projects by name.
      api: projectsListApi(
        [
          project("p3", "Archive", 3),
          project("p1", "Blog", 1),
          project("p4", "Docs", 4),
          project("p2", "Ops", 2),
          project("p5", "Shop", 5),
        ],
        [app("a1", "p1", "live"), app("a2", "p4", "failed"), app("a3", "p2", "starting")],
      ),
    });

    const table = await screen.findByRole("table", { name: "Projects" });
    await within(table).findByText("1 failed");
    expect(
      within(table)
        .getAllByRole("link")
        .map((l) => l.textContent),
    ).toEqual(["Ops", "Docs", "Blog", "Archive", "Shop"]);
  });

  it("says when a Project has no Apps, or none deployed", async () => {
    renderApp("/projects", {
      api: projectsListApi(
        [blog, shop],
        [
          anAppListItem({
            id: "a1",
            project_id: "p1",
            state: "not_deployed",
            latest_deployment: undefined,
          }),
        ],
      ),
    });

    const table = await screen.findByRole("table", { name: "Projects" });
    const row = (name: string) => within(table).getByRole("row", { name: new RegExp(name) });
    expect(await within(row("Shop")).findByText("Not deployed")).toBeInTheDocument();
    expect(within(row("Blog")).getByText("No Apps")).toBeInTheDocument();
  });

  it("narrows the list by Project name as the Admin types, case ignored", async () => {
    const { user } = renderApp("/projects", {
      api: projectsListApi([blog, shop, aProject({ id: "p3", name: "Workshop" })]),
    });

    const table = await screen.findByRole("table", { name: "Projects" });
    await user.type(screen.getByRole("searchbox", { name: "Filter Projects" }), "SHOP");

    expect(within(table).getByRole("link", { name: "Shop" })).toBeInTheDocument();
    expect(within(table).getByRole("link", { name: "Workshop" })).toBeInTheDocument();
    expect(within(table).queryByRole("link", { name: "Blog" })).not.toBeInTheDocument();
  });

  it("says when the filter matches no Project, and clears it", async () => {
    const { user } = renderApp("/projects", { api: projectsListApi([blog, shop]) });

    const filter = await screen.findByRole("searchbox", { name: "Filter Projects" });
    await user.type(filter, "docs");

    const table = screen.getByRole("table", { name: "Projects" });
    expect(within(table).getByText(/No Project's name contains “docs”/)).toBeInTheDocument();
    await user.click(within(table).getByRole("button", { name: "Clear the filter" }));

    expect(filter).toHaveValue("");
    expect(filter).toHaveFocus();
    expect(within(table).getByRole("link", { name: "Shop" })).toBeInTheDocument();
    expect(within(table).getByRole("link", { name: "Blog" })).toBeInTheDocument();
  });

  it("shows an empty state with New Project on a fresh Node", async () => {
    renderApp("/projects", { api: projectsListApi([]) });

    expect(await screen.findByText(/No Projects yet/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "New Project" })).toBeInTheDocument();
  });

  it("creates a Project with New Project and lands on its page", async () => {
    const created = aProject({ id: "p9", name: "Docs" });
    const { user, calls } = renderApp("/projects", {
      api: {
        ...projectsListApi([]),
        "POST /api/v1/projects": () => json<Project>(created, { status: 201 }),
        ...projectPageApi(created),
      },
    });

    await user.click(await screen.findByRole("button", { name: "New Project" }));
    const dialog = screen.getByRole("dialog", { name: "New Project" });
    await user.type(within(dialog).getByLabelText("Name"), "Docs");
    await user.click(within(dialog).getByRole("button", { name: "Create Project" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Docs" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects/p9");
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toEqual({ name: "Docs" } satisfies NewProject);
    expect(screen.queryByLabelText("App Node")).not.toBeInTheDocument();
  });

  it("asks which App Node a new Project runs on once there are several, the first Node first", async () => {
    const created = aProject({ id: "p9", name: "Docs", node_id: "a1" });
    const { user, calls } = renderApp("/projects", {
      api: {
        ...projectsListApi([]),
        "POST /api/v1/projects": () => json<Project>(created, { status: 201 }),
        ...projectPageApi(created),
        "GET /api/v1/nodes": () =>
          json<NodeListItem[]>([
            anAppNode(),
            anAppNode({ id: "b1", role: "build", name: "build-1" }),
            anAppNode({ id: "a1", name: "app-1" }),
            anAppNode({ id: "a2", name: "app-2", status: { level: "setting_up", reasons: [] } }),
          ]),
      },
    });

    await user.click(await screen.findByRole("button", { name: "New Project" }));
    const dialog = screen.getByRole("dialog", { name: "New Project" });
    const node = await within(dialog).findByLabelText("App Node");
    expect(
      within(node)
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual(["node-1", "app-1"]);
    expect(node).toHaveValue("node");
    await user.type(within(dialog).getByLabelText("Name"), "Docs");
    await user.selectOptions(node, "app-1");
    await user.click(within(dialog).getByRole("button", { name: "Create Project" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Docs" })).toBeInTheDocument();
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toEqual({
      name: "Docs",
      node_id: "a1",
    } satisfies NewProject);
  });

  it("shows a name clash beside the name and keeps the dialog open", async () => {
    const { user } = renderApp("/projects", {
      api: {
        ...projectsListApi([shop]),
        "POST /api/v1/projects": () =>
          json<ErrorResponse>(
            { error: "a Project named shop already exists", field: "name" },
            { status: 409 },
          ),
      },
    });

    await user.click(await screen.findByRole("button", { name: "New Project" }));
    const dialog = screen.getByRole("dialog", { name: "New Project" });
    const name = within(dialog).getByLabelText("Name");
    await user.type(name, "shop");
    await user.click(within(dialog).getByRole("button", { name: "Create Project" }));

    expect(await within(dialog).findByText("a Project named shop already exists")).toBeVisible();
    expect(name).toHaveAttribute("aria-invalid", "true");
    expect(name).toHaveValue("shop");
    expect(window.location.pathname).toBe("/projects");
  });
});

describe("a Project's page", () => {
  it("lists its own Apps as cards, under breadcrumbs: Projects, the Project", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [
        anAppListItem({ id: "a1", project_id: "p1", name: "web" }),
        anAppListItem({ id: "a3", project_id: "p1", name: "api" }),
        anAppListItem({ id: "a2", project_id: "p2", name: "blog-web" }),
      ]),
    });

    expect(await screen.findByRole("heading", { level: 1, name: "Shop" })).toBeInTheDocument();
    const crumbs = within(screen.getByRole("navigation", { name: "Breadcrumb" }));
    expect(crumbs.getByRole("link", { name: "Projects" })).toHaveAttribute("href", "/projects");
    expect(crumbs.getAllByRole("link")).toHaveLength(1);
    expect(crumbs.getByText("Shop")).toHaveAttribute("aria-current", "page");
    const list = await screen.findByRole("list", { name: "Apps" });
    const cards = within(list).getAllByRole("listitem");
    expect(cards).toHaveLength(2);
    expect(within(cards[0]!).getByRole("link", { name: "web" })).toHaveAttribute(
      "href",
      "/apps/a1",
    );
    expect(within(cards[1]!).getByRole("link", { name: "api" })).toHaveAttribute(
      "href",
      "/apps/a3",
    );
    expect(within(list).queryByText("blog-web")).not.toBeInTheDocument();
  });

  it("says on each card which Apps it links to, and nothing about Links when it has none", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [
        anAppListItem({ id: "a1", project_id: "p1", name: "web", links: ["a2", "a3"] }),
        anAppListItem({ id: "a2", project_id: "p1", name: "api", links: ["a3"] }),
        anAppListItem({ id: "a3", project_id: "p1", name: "redis" }),
      ]),
    });

    const list = await screen.findByRole("list", { name: "Apps" });
    const [web, api, redis] = within(list).getAllByRole("listitem");
    expect(web).toHaveTextContent("Links to api, redis");
    expect(api).toHaveTextContent("Links to redis");
    expect(redis).not.toHaveTextContent(/links/i);
  });

  it("explains the dashed arrow when its Apps link to each other", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [
        anAppListItem({ id: "a1", project_id: "p1", name: "web", links: ["a2"] }),
        anAppListItem({ id: "a2", project_id: "p1", name: "api" }),
      ]),
    });

    expect(await screen.findByText(/A dashed arrow is a Link/)).toHaveTextContent(
      "the App at its tail addresses the other by Internal name",
    );
  });

  it("has no arrow to explain when its Apps don't link to each other", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [anAppListItem({ id: "a1", project_id: "p1", name: "web" })]),
    });

    await screen.findByRole("list", { name: "Apps" });
    expect(screen.queryByText(/dashed arrow/)).not.toBeInTheDocument();
  });

  it("keeps its Apps a list in creation order, whatever links to what, two Apps linking each other included", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [
        anAppListItem({ id: "a1", project_id: "p1", name: "db" }),
        anAppListItem({ id: "a2", project_id: "p1", name: "web", links: ["a1", "a3"] }),
        anAppListItem({ id: "a3", project_id: "p1", name: "worker", links: ["a4"] }),
        anAppListItem({ id: "a4", project_id: "p1", name: "queue", links: ["a3"] }),
      ]),
    });

    const list = await screen.findByRole("list", { name: "Apps" });
    expect(
      within(list)
        .getAllByRole("listitem")
        .map((card) => within(card).getAllByRole("link")[0]!.textContent),
    ).toEqual(["db", "web", "worker", "queue"]);
  });

  it("shows a git App's card: its Source, Domain, status, age, branch and revision", async () => {
    const twoHoursAgo = new Date(Date.now() - 2 * 3600_000).toISOString();
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [
        anAppListItem({
          id: "a1",
          project_id: "p1",
          name: "web",
          domains: [aDomain({ hostname: "web.example.com" })],
          branch: "release",
          latest_deployment: aDeployment({
            app_id: "a1",
            status: "live",
            commit: "abc1234def5678abc1234def5678abc1234def56",
            created_at: twoHoursAgo,
          }),
        }),
      ]),
    });

    const card = within(
      within(await screen.findByRole("list", { name: "Apps" })).getByRole("listitem"),
    );
    expect(card.getByRole("img", { name: "Git repository" })).toBeInTheDocument();
    expect(card.getByRole("link", { name: "web" })).toHaveAttribute("href", "/apps/a1");
    const domain = card.getByRole("link", { name: "web.example.com" });
    expect(domain).toHaveAttribute("href", "http://web.example.com");
    expect(domain).toHaveAttribute("target", "_blank");
    expect(card.getByText("Running")).toBeInTheDocument();
    expect(card.getByText("2h ago")).toBeInTheDocument();
    expect(card.getByText("Branch")).toBeInTheDocument();
    expect(card.getByText("release")).toBeInTheDocument();
    expect(card.getByText("abc1234")).toBeInTheDocument();
  });

  it("shows a stopped App's card as Stopped, not Live", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [
        anAppListItem({
          id: "a1",
          project_id: "p1",
          name: "web",
          state: "stopped",
          latest_deployment: aDeployment({ app_id: "a1", status: "live" }),
        }),
      ]),
    });

    const card = within(
      within(await screen.findByRole("list", { name: "Apps" })).getByRole("listitem"),
    );
    expect(card.getByText("Stopped")).toHaveClass("text-muted-foreground");
    expect(card.queryByText("Live")).not.toBeInTheDocument();
  });

  it("says what a failed App's error means on its card, and opens its Deployment Log from there", async () => {
    const failed = aDeployment({
      id: "dep-bad",
      app_id: "a2",
      status: "failed",
      error:
        "build: docker buildx build --tag pantalan/a2:dep-bad --load /var/lib/pantalan/builds/dep-bad: exit status 1",
    });
    const workerApp = anAppListItem({
      id: "a2",
      project_id: "p1",
      name: "worker",
      state: "failed",
      latest_deployment: failed,
    });
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, [
          anAppListItem({ id: "a1", project_id: "p1", name: "web" }),
          workerApp,
        ]),
        "GET /api/v1/apps/a2": () => json(appWithDeployments(workerApp, [failed])),
      },
    });

    const [web, worker] = within(await screen.findByRole("list", { name: "Apps" })).getAllByRole(
      "listitem",
    );
    expect(web).not.toHaveTextContent("Deployment Log");
    // The docker command line is for the Deployment Log, not a card.
    expect(worker).toHaveTextContent("The build failed: its Deployment Log shows which step.");
    expect(worker).not.toHaveTextContent("docker buildx build");
    await user.click(within(worker!).getByRole("button", { name: "View Deployment Log" }));

    const dialog = await screen.findByRole("dialog", { name: /Deployment dep-bad/ });
    expect(within(dialog).getByRole("log", { name: "Deployment Log" })).toBeInTheDocument();
    expect(dialog).not.toHaveTextContent(/The App is still up/);
  });

  it("shows an Image App's card: its Source, Internal name, Image and digest", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [
        anAppListItem({
          id: "a1",
          project_id: "p1",
          name: "cache",
          internal_name: "cache",
          build_type: BuildImage,
          repo_url: "",
          branch: "",
          image: "redis:7",
          domains: [],
          latest_deployment: aDeployment({
            app_id: "a1",
            build_type: BuildImage,
            ref: "redis:7",
            commit: "sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
            created_at: new Date(Date.now() - 5 * 60_000).toISOString(),
          }),
        }),
      ]),
    });

    const card = within(
      within(await screen.findByRole("list", { name: "Apps" })).getByRole("listitem"),
    );
    expect(card.getByRole("img", { name: "Image" })).toBeInTheDocument();
    expect(card.getByText("Private: cache")).toBeInTheDocument();
    expect(card.getByText("5m ago")).toBeInTheDocument();
    expect(card.getByText("Image")).toBeInTheDocument();
    expect(card.getByText("redis:7")).toBeInTheDocument();
    expect(card.getByText("9f86d08")).toBeInTheDocument();
    expect(card.queryByText("Branch")).not.toBeInTheDocument();
  });

  it("says a never-deployed App's card is not deployed, with no age or revision", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [
        anAppListItem({
          id: "a1",
          project_id: "p1",
          name: "api",
          domains: [aDomain({ enabled: false })],
          state: "not_deployed",
          latest_deployment: undefined,
        }),
      ]),
    });

    const item = within(await screen.findByRole("list", { name: "Apps" })).getByRole("listitem");
    const card = within(item);
    expect(card.getByText("Not deployed")).toBeInTheDocument();
    expect(card.getByText("Off")).toBeInTheDocument();
    expect(card.getByText("Branch")).toBeInTheDocument();
    expect(card.getByText("main")).toBeInTheDocument();
    expect(item).not.toHaveTextContent(/ago/);
    expect(item).not.toHaveTextContent(/0123456/);
  });

  it("shows an in-progress spinner beside a queued, building or starting Deployment only", async () => {
    const statuses = ["queued", "building", "starting", "live", "failed", "superseded"] as const;
    renderApp("/projects/p1", {
      api: projectPageApi(
        shop,
        statuses.map((s) =>
          anAppListItem({
            id: s,
            project_id: "p1",
            name: s,
            latest_deployment: aDeployment({ app_id: s, status: s }),
          }),
        ),
      ),
    });

    const list = await screen.findByRole("list", { name: "Apps" });
    const card = (name: string) =>
      within(list)
        .getAllByRole("listitem")
        .find((c) => within(c).queryByRole("link", { name }))!;
    for (const s of ["queued", "building", "starting"]) {
      expect(within(card(s)).getByRole("img", { name: "In progress" })).toBeInTheDocument();
    }
    for (const s of ["live", "failed", "superseded"]) {
      expect(within(card(s)).queryByRole("img", { name: "In progress" })).not.toBeInTheDocument();
    }
  });

  it("says it is loading the Project, not a bare title, while it first loads", async () => {
    let answer: (r: Response) => void = () => {};
    renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, []),
        "GET /api/v1/projects/p1": () => new Promise<Response>((resolve) => (answer = resolve)),
      },
    });

    expect(await screen.findByText("Reading the Project…")).toHaveAttribute("role", "status");
    answer(json<Project>(shop));
    expect(await screen.findByRole("heading", { level: 1, name: "Shop" })).toBeInTheDocument();
    expect(screen.queryByText("Reading the Project…")).not.toBeInTheDocument();
  });

  it("offers Add in its empty state when it has no Apps", async () => {
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, []),
        "GET /api/v1/github-connections": () => json<GitHubConnection[]>([]),
      },
    });

    const empty = await screen.findByRole("region", { name: "No Apps in this Project yet." });
    expect(screen.queryByRole("list", { name: "Apps" })).not.toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Add" })).toHaveLength(1);
    await user.click(within(empty).getByRole("button", { name: "Add" }));
    await user.click(within(empty).getByRole("button", { name: "GitHub repository" }));

    const dialog = screen.getByRole("dialog", { name: "New App" });
    expect(within(dialog).getByRole("button", { name: "Create App" })).toBeInTheDocument();
  });

  it("shows an error loading its Apps", async () => {
    renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, []),
        "GET /api/v1/apps": () =>
          json<ErrorResponse>({ error: "the database is unavailable" }, { status: 500 }),
      },
    });

    expect(await screen.findByRole("alert")).toHaveTextContent("the database is unavailable");
    expect(screen.queryByText("No Apps in this Project yet.")).not.toBeInTheDocument();
  });

  it("opens the App form for this Project in a dialog from Add", async () => {
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, []),
        "GET /api/v1/github-connections": () => json<GitHubConnection[]>([]),
      },
    });

    await openAddChoice(user, "GitHub repository");

    const dialog = screen.getByRole("dialog", { name: "New App" });
    expect(within(dialog).getByRole("button", { name: "Create App" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects/p1");
  });

  it("says which App Node it runs on", async () => {
    renderApp("/projects/p1", {
      api: {
        ...projectPageApi(aProject({ node_id: "a1" })),
        "GET /api/v1/nodes": () =>
          json<NodeListItem[]>([anAppNode(), anAppNode({ id: "a1", name: "app-1" })]),
      },
    });

    expect(await screen.findByText("App Node")).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "app-1" })).toHaveAttribute("href", "/nodes/a1");
  });

  it("renames the Project, keeping its Upload limit", async () => {
    const kept = { ...shop, upload_limit_mb: 100 };
    let current = kept;
    let sent: unknown;
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(kept, []),
        "GET /api/v1/projects/p1": () => json<Project>(current),
        "PUT /api/v1/projects/p1": async (req) => {
          sent = await req.json();
          current = { ...kept, name: (sent as ProjectSettings).name };
          return json<Project>(current);
        },
      },
    });

    await user.click(await screen.findByRole("button", { name: "Rename" }));
    const dialog = screen.getByRole("dialog", { name: "Rename Shop" });
    const name = within(dialog).getByLabelText("Name");
    expect(name).toHaveValue("Shop");
    await user.clear(name);
    await user.type(name, "Store");
    await user.click(within(dialog).getByRole("button", { name: "Rename" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Store" })).toBeInTheDocument();
    expect(sent).toEqual({ name: "Store", upload_limit_mb: 100 } satisfies ProjectSettings);
    expect(dialog).not.toHaveAttribute("open");
  });

  it("shows its Upload limit while it has a MariaDB Database", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [], [aDatabase({ engine: EngineMariaDB })]),
    });
    expect(await screen.findByRole("button", { name: "Upload limit: 512 MB" })).toBeInTheDocument();
  });

  it("says on a Redis Database's card its version and Persistence", async () => {
    renderApp("/projects/p1", { api: projectPageApi(shop, [], [aRedisDatabase()]) });
    expect(await screen.findByText("Redis 8.12 · Persistence on")).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "Redis logo" })).toBeInTheDocument();
  });

  it("says on a Redis Database's card that its Persistence is off", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [], [aRedisDatabase({ persistence: false })]),
    });
    expect(await screen.findByText("Redis 8.12 · Persistence off")).toBeInTheDocument();
  });

  it("offers no Upload limit without a MariaDB Database", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [], [aDatabase({ engine: EnginePostgreSQL })]),
    });
    expect(await screen.findAllByText("main-db")).not.toHaveLength(0);
    expect(screen.queryByRole("button", { name: /Upload limit/ })).not.toBeInTheDocument();
  });

  it("sets the Project's Upload limit, keeping its name", async () => {
    let current = shop;
    let sent: unknown;
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, [], [aDatabase({ engine: EngineMariaDB })]),
        "GET /api/v1/projects/p1": () => json<Project>(current),
        "PUT /api/v1/projects/p1": async (req) => {
          sent = await req.json();
          current = { ...shop, upload_limit_mb: (sent as ProjectSettings).upload_limit_mb };
          return json<Project>(current);
        },
      },
    });

    await user.click(await screen.findByRole("button", { name: "Upload limit: 512 MB" }));
    const dialog = screen.getByRole("dialog", { name: "Upload limit of Shop" });
    const limit = within(dialog).getByLabelText("Upload limit (MB)");
    expect(limit).toHaveValue(512);
    expect(limit).toHaveAccessibleDescription(/From 2 to 10240 MB/);
    expect(dialog).toHaveTextContent("Saving closes this Project's phpMyAdmin if it is open.");
    await user.clear(limit);
    await user.type(limit, "1024");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(
      await screen.findByRole("button", { name: "Upload limit: 1024 MB" }),
    ).toBeInTheDocument();
    expect(sent).toEqual({ name: "Shop", upload_limit_mb: 1024 } satisfies ProjectSettings);
    expect(dialog).not.toHaveAttribute("open");
  });

  it("shows a refused Upload limit beside it and keeps the dialog open", async () => {
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, [], [aDatabase({ engine: EngineMariaDB })]),
        "PUT /api/v1/projects/p1": () =>
          json<ErrorResponse>(
            { error: "the Upload limit must be from 2 to 10240 MB", field: "upload_limit_mb" },
            { status: 400 },
          ),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Upload limit: 512 MB" }));
    const dialog = screen.getByRole("dialog", { name: "Upload limit of Shop" });
    const limit = within(dialog).getByLabelText("Upload limit (MB)");
    await user.clear(limit);
    await user.type(limit, "1");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(
      await within(dialog).findByText("the Upload limit must be from 2 to 10240 MB"),
    ).toBeInTheDocument();
    expect(limit).toHaveAttribute("aria-invalid", "true");
    expect(limit).toHaveValue(1);
    expect(dialog).toHaveAttribute("open");
  });

  it("shows a decimal Upload limit's error beside it without sending it", async () => {
    const { user, calls } = renderApp("/projects/p1", {
      api: projectPageApi(shop, [], [aDatabase({ engine: EngineMariaDB })]),
    });

    await user.click(await screen.findByRole("button", { name: "Upload limit: 512 MB" }));
    const dialog = screen.getByRole("dialog", { name: "Upload limit of Shop" });
    const limit = within(dialog).getByLabelText("Upload limit (MB)");
    expect(limit).toHaveAttribute("step", "1");
    await user.clear(limit);
    await user.type(limit, "100.5");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(
      await within(dialog).findByText("the Upload limit must be from 2 to 10240 MB"),
    ).toBeInTheDocument();
    expect(limit).toHaveAttribute("aria-invalid", "true");
    expect(dialog).toHaveAttribute("open");
    expect(calls.filter((c) => c.method === "PUT")).toEqual([]);
  });

  it("deletes the Project and returns to the Projects list", async () => {
    let projects = [shop, blog];
    const { user, calls } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, []),
        "GET /api/v1/projects": () => json<Project[]>(projects),
        "DELETE /api/v1/projects/p1": () => {
          projects = [blog];
          return status(204);
        },
      },
    });

    await user.click(await screen.findByRole("button", { name: "Delete" }));
    const dialog = screen.getByRole("dialog", { name: "Delete Shop?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete Project" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Projects" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects");
    const table = await screen.findByRole("table", { name: "Projects" });
    expect(within(table).queryByText("Shop")).not.toBeInTheDocument();
    expect(calls.filter((c) => c.method === "DELETE").map((c) => c.path)).toEqual([
      "/api/v1/projects/p1",
    ]);
  });

  it("shows a spinner on Delete while it is pending and ignores a second press", async () => {
    const { promise, resolve } = Promise.withResolvers<Response>();
    const { user, calls } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, []),
        "GET /api/v1/projects": () => json<Project[]>([]),
        "DELETE /api/v1/projects/p1": () => promise,
      },
    });

    await user.click(await screen.findByRole("button", { name: "Delete" }));
    const dialog = screen.getByRole("dialog", { name: "Delete Shop?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete Project" }));

    const pending = await within(dialog).findByRole("button", { name: /Deleting…/ });
    expect(within(pending).getByRole("img", { name: "In progress" })).toBeInTheDocument();
    expect(pending).toBeDisabled();
    await user.click(pending);
    expect(calls.filter((c) => c.method === "DELETE")).toHaveLength(1);
    resolve(status(204));
    expect(await screen.findByRole("heading", { level: 1, name: "Projects" })).toBeVisible();
  });

  it("shows why a Project that still has Apps can't be deleted", async () => {
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, [anAppListItem({ project_id: "p1" })]),
        "DELETE /api/v1/projects/p1": () =>
          json<ErrorResponse>(
            { error: "conflict: the Project still has Apps; delete them first" },
            { status: 409 },
          ),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Delete" }));
    const dialog = screen.getByRole("dialog", { name: "Delete Shop?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete Project" }));

    expect(await within(dialog).findByRole("alert")).toHaveTextContent("still has Apps");
    expect(dialog).toHaveAttribute("open");
    expect(window.location.pathname).toBe("/projects/p1");
  });

  it("shows a not-found page for an unknown Project ID", async () => {
    renderApp("/projects/nosuch", {
      api: {
        "GET /api/v1/projects/nosuch": () =>
          json<ErrorResponse>({ error: "project nosuch: not found" }, { status: 404 }),
        "GET /api/v1/apps": () => json([]),
        "GET /api/v1/databases": () => json([]),
      },
    });

    expect(await screen.findByRole("heading", { name: "Project not found" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to Projects" })).toHaveAttribute(
      "href",
      "/projects",
    );
  });
});
