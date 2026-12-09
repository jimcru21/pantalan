import { screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { BuildImage, type Project } from "@/api/generated/domain";
import type { ErrorResponse, GitHubConnection, ProjectSettings } from "@/api/generated/httpapi";
import { anAppListItem } from "@/test/app-fixtures";
import { aDeployment, aDomain, aProject } from "@/test/fixtures";
import { json, status } from "@/test/network";
import { projectPageApi, projectsListApi } from "@/test/project-fixtures";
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

  it("shows each Project's number of Apps and how their latest Deployments went", async () => {
    const app = (id: string, project_id: string, status?: "live" | "failed" | "building") =>
      anAppListItem({
        id,
        project_id,
        latest_deployment: status && aDeployment({ app_id: id, status }),
      });
    renderApp("/projects", {
      api: projectsListApi(
        [blog, shop],
        [
          app("a1", "p1", "live"),
          app("a2", "p1", "live"),
          app("a3", "p1", "failed"),
          app("a4", "p1"),
          app("a5", "p2", "building"),
        ],
      ),
    });

    const table = await screen.findByRole("table", { name: "Projects" });
    const cells = (name: string) =>
      within(within(table).getByRole("row", { name: new RegExp(name) })).getAllByRole("cell");
    await vi.waitFor(() => expect(cells("Shop")[1]).toHaveTextContent("4"));
    expect(cells("Shop")[2]).toHaveTextContent("2 live, 1 failed");
    expect(cells("Blog")[1]).toHaveTextContent("1");
    expect(cells("Blog")[2]).toHaveTextContent("None live or failed");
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
    expect(await post?.request.json()).toEqual({ name: "Docs" } satisfies ProjectSettings);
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
  it("lists its own Apps as cards, under an All Projects link", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [
        anAppListItem({ id: "a1", project_id: "p1", name: "web" }),
        anAppListItem({ id: "a3", project_id: "p1", name: "api" }),
        anAppListItem({ id: "a2", project_id: "p2", name: "blog-web" }),
      ]),
    });

    expect(await screen.findByRole("heading", { level: 1, name: "Shop" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "All Projects" })).toHaveAttribute("href", "/projects");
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
    expect(card.getByText("Live")).toBeInTheDocument();
    expect(card.getByText("2h ago")).toBeInTheDocument();
    expect(card.getByText("Branch")).toBeInTheDocument();
    expect(card.getByText("release")).toBeInTheDocument();
    expect(card.getByText("abc1234")).toBeInTheDocument();
  });

  it("shows an Image App's card: its Source, Private, Image and digest", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [
        anAppListItem({
          id: "a1",
          project_id: "p1",
          name: "cache",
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
    expect(card.getByText("Private")).toBeInTheDocument();
    expect(card.getByText("5m ago")).toBeInTheDocument();
    expect(card.getByText("Image")).toBeInTheDocument();
    expect(card.getByText("redis:7")).toBeInTheDocument();
    expect(card.getByText("9f86d08")).toBeInTheDocument();
    expect(card.queryByText("Branch")).not.toBeInTheDocument();
  });

  it("says a never-deployed App's card was never deployed, with no age or revision", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(shop, [
        anAppListItem({
          id: "a1",
          project_id: "p1",
          name: "api",
          domains: [aDomain({ enabled: false })],
          latest_deployment: undefined,
        }),
      ]),
    });

    const item = within(await screen.findByRole("list", { name: "Apps" })).getByRole("listitem");
    const card = within(item);
    expect(card.getByText("Never deployed")).toBeInTheDocument();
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

  it("shows a spinner, not a bare title, while it first loads", async () => {
    let answer: (r: Response) => void = () => {};
    renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, []),
        "GET /api/v1/projects/p1": () => new Promise<Response>((resolve) => (answer = resolve)),
      },
    });

    expect(await screen.findByRole("img", { name: "In progress" })).toBeInTheDocument();
    answer(json<Project>(shop));
    expect(await screen.findByRole("heading", { level: 1, name: "Shop" })).toBeInTheDocument();
    expect(screen.queryByRole("img", { name: "In progress" })).not.toBeInTheDocument();
  });

  it("offers New App in its empty state when it has no Apps", async () => {
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, []),
        "GET /api/v1/github-connections": () => json<GitHubConnection[]>([]),
      },
    });

    const empty = await screen.findByRole("region", { name: "No Apps in this Project yet." });
    expect(screen.queryByRole("list", { name: "Apps" })).not.toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "New App" })).toHaveLength(1);
    await user.click(within(empty).getByRole("button", { name: "New App" }));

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

  it("opens the App form for this Project in a dialog from New App", async () => {
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, []),
        "GET /api/v1/github-connections": () => json<GitHubConnection[]>([]),
      },
    });

    await user.click(await screen.findByRole("button", { name: "New App" }));

    const dialog = screen.getByRole("dialog", { name: "New App" });
    expect(within(dialog).getByRole("button", { name: "Create App" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects/p1");
  });

  it("renames the Project", async () => {
    let current = shop;
    let sent: unknown;
    const { user } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, []),
        "GET /api/v1/projects/p1": () => json<Project>(current),
        "PUT /api/v1/projects/p1": async (req) => {
          sent = await req.json();
          current = { ...shop, name: (sent as ProjectSettings).name };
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
    expect(sent).toEqual({ name: "Store" } satisfies ProjectSettings);
    expect(dialog).not.toHaveAttribute("open");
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
    let answer: (r: Response) => void = () => {};
    const { user, calls } = renderApp("/projects/p1", {
      api: {
        ...projectPageApi(shop, []),
        "DELETE /api/v1/projects/p1": () => new Promise<Response>((resolve) => (answer = resolve)),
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
    answer(status(204));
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
      },
    });

    expect(await screen.findByRole("heading", { name: "Project not found" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to Projects" })).toHaveAttribute(
      "href",
      "/projects",
    );
  });
});
