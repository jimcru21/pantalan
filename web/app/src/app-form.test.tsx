import { screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Project } from "@/api/generated/domain";
import type {
  App,
  AppListItem,
  AppSettings,
  CreateAppRequest,
  ErrorResponse,
  GitHubConnection,
} from "@/api/generated/httpapi";
import { anAppListItem, appPageApi, unknownAppApi } from "@/test/app-fixtures";
import { anApp, aProject } from "@/test/fixtures";
import { json, type Api } from "@/test/network";
import { openNewApp, projectPageApi, projectsListApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

const created = anApp({
  id: "app9",
  name: "shop",
  repo_url: "https://github.com/example/shop.git",
  branch: "release",
  build_type: "dockerfile",
  domain: "shop.example.com",
  port: 3000,
  dockerfile_path: "services/shop/Dockerfile",
  docker_context: ".",
  build_stage: "runtime",
});

// Fills the create form with created's settings.
async function fillIn(user: ReturnType<typeof renderApp>["user"], dialog: HTMLElement) {
  const d = within(dialog);
  await user.type(d.getByLabelText("Name"), "shop");
  await user.type(await d.findByLabelText("Repository"), "https://github.com/example/shop.git");
  await user.clear(d.getByLabelText("Branch"));
  await user.type(d.getByLabelText("Branch"), "release");
  await user.type(d.getByLabelText("Domain"), "shop.example.com");
  await user.type(d.getByLabelText("Port"), "3000");
  await user.type(d.getByLabelText("Dockerfile path"), "services/shop/Dockerfile");
  await user.type(d.getByLabelText("Docker context"), ".");
  await user.type(d.getByLabelText("Build stage"), "runtime");
}

function expectTyped(dialog: HTMLElement) {
  const d = within(dialog);
  expect(d.getByLabelText("Name")).toHaveValue("shop");
  expect(d.getByLabelText("Repository")).toHaveValue("https://github.com/example/shop.git");
  expect(d.getByLabelText("Branch")).toHaveValue("release");
  expect(d.getByLabelText("Domain")).toHaveValue("shop.example.com");
  expect(d.getByLabelText("Port")).toHaveValue("3000");
  expect(d.getByLabelText("Dockerfile path")).toHaveValue("services/shop/Dockerfile");
  expect(d.getByLabelText("Docker context")).toHaveValue(".");
  expect(d.getByLabelText("Build stage")).toHaveValue("runtime");
}

// No GitHub Connection: the form opens on the Git URL tab.
const noConnections: Api = {
  "GET /api/v1/github-connections": () => json<GitHubConnection[]>([]),
};

const fieldError = (status: number, field: string, error: string) => () =>
  json<ErrorResponse>({ error, field }, { status });

describe("creating an App", () => {
  it("opens a New App dialog over its Project's page, fetching nothing until then", async () => {
    const { user, calls } = renderApp("/projects/p1", {
      api: { ...projectPageApi(aProject(), [anAppListItem()]), ...noConnections },
    });

    const newApp = await screen.findByRole("button", { name: "New App" });
    expect(calls.some((c) => c.path.includes("github-connections"))).toBe(false);
    await user.click(newApp);

    const dialog = screen.getByRole("dialog", { name: "New App" });
    expect(await within(dialog).findByLabelText("Repository")).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects/p1");
  });

  it("has no address of its own: the old one is not found", async () => {
    renderApp("/projects/p1/apps/new", { api: {} });

    expect(await screen.findByRole("heading", { name: "Page not found" })).toBeInTheDocument();
  });

  it("sends /apps/new to the Projects page, where Projects start", async () => {
    renderApp("/apps/new", { api: projectsListApi([]) });

    expect(await screen.findByRole("heading", { level: 1, name: "Projects" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects");
  });

  it("starts on branch main and a Dockerfile build", async () => {
    const { dialog } = await openNewApp(noConnections);
    const d = within(dialog);

    expect(await d.findByLabelText("Branch")).toHaveValue("main");
    expect(d.getByLabelText("Build type")).toHaveValue("dockerfile");
    expect(d.getByLabelText("Port")).toHaveAttribute("placeholder", "Detect automatically");
  });

  it("says a private GitHub repo needs a GitHub Connection, linking to the GitHub page", async () => {
    const { dialog } = await openNewApp(noConnections);

    const repo = await within(dialog).findByLabelText("Repository");
    expect(repo).toHaveAccessibleDescription(
      expect.stringContaining("Private GitHub repos need a GitHub Connection."),
    );
    expect(within(dialog).getByRole("link", { name: "GitHub Connection" })).toHaveAttribute(
      "href",
      "/github-connections",
    );
  });

  it("follows the GitHub Connection link to its page, closing the dialog", async () => {
    const { user, dialog } = await openNewApp(noConnections);

    await user.click(await within(dialog).findByRole("link", { name: "GitHub Connection" }));

    expect(await screen.findByRole("heading", { level: 1, name: "GitHub" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/github-connections");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("builds from a Dockerfile, with its path, context and stage empty, or with Railpack", async () => {
    const { dialog } = await openNewApp(noConnections);
    const d = within(dialog);

    const buildType = d.getByLabelText("Build type");
    expect(
      within(buildType)
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual(["Dockerfile", "Railpack"]);
    for (const label of ["Dockerfile path", "Docker context", "Build stage"]) {
      expect(d.getByLabelText(label)).toHaveValue("");
    }
  });

  it("has no fields for Railpack, and says its build sees the App's env vars", async () => {
    const { user, dialog } = await openNewApp(noConnections);
    const d = within(dialog);

    await user.selectOptions(d.getByLabelText("Build type"), "railpack");

    expect(d.getByLabelText("Build type")).toHaveAccessibleDescription(
      "Builds from the repository root. The build sees the App's env vars, as build secrets.",
    );
    for (const label of ["Dockerfile path", "Docker context", "Build stage"]) {
      expect(d.queryByLabelText(label)).not.toBeInTheDocument();
    }
  });

  it("keeps a Railpack build across a visit to the Docker image tab", async () => {
    const { user, dialog } = await openNewApp(noConnections);
    const d = within(dialog);

    await user.selectOptions(d.getByLabelText("Build type"), "railpack");
    await user.click(d.getByRole("tab", { name: "Docker image" }));
    await user.click(d.getByRole("tab", { name: "Git URL" }));

    expect(d.getByLabelText("Build type")).toHaveValue("railpack");
  });

  it("creates the App in its Project and lands on its page, deploying nothing", async () => {
    const { user, calls, dialog } = await openNewApp({
      ...noConnections,
      "POST /api/v1/apps": () => json<App>(created, { status: 201 }),
      ...appPageApi(created, []),
    });

    await fillIn(user, dialog);
    await user.click(within(dialog).getByRole("button", { name: "Create App" }));

    expect(await screen.findByRole("heading", { level: 1, name: "shop" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/apps/app9");
    const posts = calls.filter((c) => c.method === "POST");
    expect(posts.map((c) => c.path)).toEqual(["/api/v1/apps"]);
    expect(await posts[0]?.request.json()).toEqual({
      project_id: "p1",
      name: "shop",
      repo_url: "https://github.com/example/shop.git",
      branch: "release",
      build_type: "dockerfile",
      image: "",
      registry_username: "",
      registry_password: "",
      domain: "shop.example.com",
      port: 3000,
      dockerfile_path: "services/shop/Dockerfile",
      docker_context: ".",
      build_stage: "runtime",
    } satisfies CreateAppRequest);
  });

  it("shows a validation error beside its field, staying open with what was typed", async () => {
    let answer = fieldError(409, "domain", "domain shop.example.com is used by app blog");
    const { user, dialog } = await openNewApp({
      "POST /api/v1/apps": () => answer(),
      ...appPageApi(created, []),
      ...noConnections,
    });
    const d = within(dialog);

    await fillIn(user, dialog);
    await user.click(d.getByRole("button", { name: "Create App" }));

    const domain = d.getByLabelText("Domain");
    expect(await d.findByText("domain shop.example.com is used by app blog")).toBeVisible();
    expect(domain).toHaveAttribute("aria-invalid", "true");
    expect(domain).toHaveAccessibleDescription(/domain shop\.example\.com is used by app blog/);
    expect(domain).toHaveFocus();
    expect(d.getByLabelText("Name")).not.toHaveAttribute("aria-invalid", "true");
    expect(d.getByLabelText("Port")).not.toHaveAccessibleDescription(/used by app/);
    expectTyped(dialog);
    expect(screen.getByRole("dialog", { name: "New App" })).toBe(dialog);
    expect(window.location.pathname).toBe("/projects/p1");

    answer = () => json<App>({ ...created, domain: "shop2.example.com" }, { status: 201 });
    await user.clear(domain);
    await user.type(domain, "shop2.example.com");
    await user.click(d.getByRole("button", { name: "Create App" }));
    expect(await screen.findByRole("heading", { level: 1, name: "shop" })).toBeInTheDocument();
  });

  it("shows an error that names no field at the top of the dialog, keeping what was typed", async () => {
    const { user, dialog } = await openNewApp({
      ...noConnections,
      "POST /api/v1/apps": () => json<ErrorResponse>({ error: "internal error" }, { status: 500 }),
    });

    await fillIn(user, dialog);
    await user.click(within(dialog).getByRole("button", { name: "Create App" }));

    expect(await within(dialog).findByRole("alert")).toHaveTextContent("internal error");
    expectTyped(dialog);
  });

  it("closes on Cancel, and on Escape, staying on the Project page and focusing New App", async () => {
    const { user, dialog } = await openNewApp(noConnections);

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "New App" })).toHaveFocus();
    expect(window.location.pathname).toBe("/projects/p1");

    await user.keyboard("{Enter}");
    await user.click(
      within(screen.getByRole("dialog", { name: "New App" })).getByLabelText("Name"),
    );
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "New App" })).toHaveFocus();
    expect(window.location.pathname).toBe("/projects/p1");
  });

  it("stays on the Project page when closed while creating, listing the new App", async () => {
    let apps: AppListItem[] = [];
    let respond: (answer: Response) => void = () => {};
    const { user, dialog } = await openNewApp({
      ...noConnections,
      "GET /api/v1/apps": () => json<AppListItem[]>(apps),
      "POST /api/v1/apps": () => new Promise<Response>((resolve) => (respond = resolve)),
    });
    await fillIn(user, dialog);
    await user.click(within(dialog).getByRole("button", { name: "Create App" }));
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    apps = [anAppListItem({ ...created, latest_deployment: undefined })];
    respond(json<App>(created, { status: 201 }));

    const list = await screen.findByRole("list", { name: "Apps" });
    expect(within(list).getByRole("link", { name: "shop" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects/p1");
  });

  it("deploys a Docker image: one Image field, no build fields, sending build_type image", async () => {
    const image = anApp({
      ...created,
      repo_url: "",
      branch: "",
      build_type: "image",
      image: "ghcr.io/example/shop:1.4",
      dockerfile_path: "",
      docker_context: "",
      build_stage: "",
    });
    const { user, calls, dialog } = await openNewApp({
      ...noConnections,
      "POST /api/v1/apps": () => json<App>(image, { status: 201 }),
      ...appPageApi(image, []),
    });
    const d = within(dialog);
    await d.findByLabelText("Repository");

    await user.click(d.getByRole("tab", { name: "Docker image" }));

    const field = d.getByLabelText("Image");
    expect(field).toHaveAccessibleDescription(
      expect.stringContaining("Include the registry unless it is on Docker Hub"),
    );
    for (const label of [
      "Repository",
      "Branch",
      "Build type",
      "Dockerfile path",
      "Docker context",
      "Build stage",
    ]) {
      expect(d.queryByLabelText(label)).not.toBeInTheDocument();
    }
    await user.type(d.getByLabelText("Name"), "shop");
    await user.type(field, "ghcr.io/example/shop:1.4");
    await user.type(d.getByLabelText("Domain"), "shop.example.com");
    await user.click(d.getByRole("button", { name: "Create App" }));

    expect(await screen.findByRole("heading", { level: 1, name: "shop" })).toBeInTheDocument();
    const posts = calls.filter((c) => c.method === "POST");
    expect(posts.map((c) => c.path)).toEqual(["/api/v1/apps"]);
    expect(await posts[0]?.request.json()).toMatchObject({
      name: "shop",
      build_type: "image",
      image: "ghcr.io/example/shop:1.4",
      domain: "shop.example.com",
    } satisfies Partial<CreateAppRequest>);
  });

  it("sends a private Image's registry username and password", async () => {
    const image = anApp({ ...created, build_type: "image", image: "ghcr.io/example/shop:1.4" });
    const { user, calls, dialog } = await openNewApp({
      ...noConnections,
      "POST /api/v1/apps": () => json<App>(image, { status: 201 }),
      ...appPageApi(image, []),
    });
    const d = within(dialog);
    await d.findByLabelText("Repository");
    await user.click(d.getByRole("tab", { name: "Docker image" }));

    expect(d.getByLabelText("Password")).toHaveAttribute("type", "password");
    await user.type(d.getByLabelText("Name"), "shop");
    await user.type(d.getByLabelText("Image"), "ghcr.io/example/shop:1.4");
    await user.type(d.getByLabelText("Username"), "example-bot");
    await user.type(d.getByLabelText("Password"), "ghp_token");
    await user.type(d.getByLabelText("Domain"), "shop.example.com");
    await user.click(d.getByRole("button", { name: "Create App" }));

    await screen.findByRole("heading", { level: 1, name: "shop" });
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toMatchObject({
      build_type: "image",
      image: "ghcr.io/example/shop:1.4",
      registry_username: "example-bot",
      registry_password: "ghp_token",
    } satisfies Partial<CreateAppRequest>);
  });

  it("shows a half-given registry login beside its field", async () => {
    const { user, dialog } = await openNewApp({
      ...noConnections,
      "POST /api/v1/apps": fieldError(
        400,
        "registry_password",
        "a registry username needs its password",
      ),
    });
    const d = within(dialog);
    await d.findByLabelText("Repository");
    await user.click(d.getByRole("tab", { name: "Docker image" }));
    await user.type(d.getByLabelText("Name"), "shop");
    await user.type(d.getByLabelText("Image"), "ghcr.io/example/shop");
    await user.type(d.getByLabelText("Username"), "example-bot");
    await user.click(d.getByRole("button", { name: "Create App" }));

    expect(await d.findByText("a registry username needs its password")).toBeVisible();
    const password = d.getByLabelText("Password");
    expect(password).toHaveAttribute("aria-invalid", "true");
    expect(password).toHaveFocus();
    expect(d.getByLabelText("Username")).toHaveValue("example-bot");
  });

  it("shows a refused Image beside the Image field, keeping what was typed", async () => {
    const { user, dialog } = await openNewApp({
      ...noConnections,
      "POST /api/v1/apps": fieldError(400, "image", "image must not contain whitespace"),
    });
    const d = within(dialog);
    await d.findByLabelText("Repository");
    await user.click(d.getByRole("tab", { name: "Docker image" }));
    await user.type(d.getByLabelText("Name"), "shop");
    await user.type(d.getByLabelText("Image"), "nginx latest");
    await user.click(d.getByRole("button", { name: "Create App" }));

    expect(await d.findByText("image must not contain whitespace")).toBeVisible();
    const field = d.getByLabelText("Image");
    expect(field).toHaveAttribute("aria-invalid", "true");
    expect(field).toHaveFocus();
    expect(field).toHaveValue("nginx latest");
    expect(d.getByLabelText("Name")).toHaveValue("shop");
    expect(d.getByRole("tab", { name: "Docker image" })).toHaveAttribute("aria-selected", "true");
  });

  it("starts empty again on reopening, with no earlier error", async () => {
    const { user, dialog } = await openNewApp({
      ...noConnections,
      "POST /api/v1/apps": () => json<ErrorResponse>({ error: "internal error" }, { status: 500 }),
    });
    await fillIn(user, dialog);
    await user.click(within(dialog).getByRole("button", { name: "Create App" }));
    await within(dialog).findByRole("alert");

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await user.click(screen.getByRole("button", { name: "New App" }));

    const d = within(screen.getByRole("dialog", { name: "New App" }));
    expect(await d.findByLabelText("Repository")).toHaveValue("");
    expect(d.getByLabelText("Name")).toHaveValue("");
    expect(d.getByLabelText("Branch")).toHaveValue("main");
    expect(d.queryByRole("alert")).not.toBeInTheDocument();
  });
});

describe("editing an App", () => {
  const app = anApp({
    id: "app7",
    name: "shop",
    repo_url: "https://github.com/example/shop.git",
    branch: "main",
    build_type: "dockerfile",
    domain: "shop.example.com",
    port: 3000,
    dockerfile_path: "web/Dockerfile",
    env_names: ["DATABASE_URL"],
  });
  const blog = aProject({ id: "p2", name: "Blog" });
  // What the edit page fetches: the App's page and the Projects to move it to.
  const editApi = (a: App) => ({
    ...appPageApi(a, []),
    ...projectsListApi([aProject(), blog]),
    ...noConnections,
  });

  it("is reached from the App's page", async () => {
    const { user } = renderApp("/apps/app7", { api: editApi(app) });

    const settings = await screen.findByRole("region", { name: "Settings" });
    await user.click(within(settings).getByRole("link", { name: "Edit" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Edit shop" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/apps/app7/edit");
  });

  it("starts from the App's settings, saves the changes and lands on its page", async () => {
    let current = app;
    let sent: unknown;
    const { user, calls } = renderApp("/apps/app7/edit", {
      api: {
        ...editApi(app),
        "GET /api/v1/apps/app7": () => json<App>(current),
        "PUT /api/v1/apps/app7": async (req) => {
          sent = await req.json();
          current = { ...app, ...(sent as AppSettings) } as App;
          return json<App>(current);
        },
      },
    });

    expect(await screen.findByLabelText("Name")).toHaveValue("shop");
    expect(await screen.findByLabelText("Repository")).toHaveValue(
      "https://github.com/example/shop.git",
    );
    expect(screen.getByLabelText("Branch")).toHaveValue("main");
    expect(screen.getByLabelText("Build type")).toHaveValue("dockerfile");
    expect(screen.getByLabelText("Domain")).toHaveValue("shop.example.com");
    expect(screen.getByLabelText("Port")).toHaveValue("3000");
    expect(screen.getByLabelText("Dockerfile path")).toHaveValue("web/Dockerfile");
    expect(screen.getByText(/take effect on the next Deployment/)).toBeInTheDocument();

    await user.clear(screen.getByLabelText("Branch"));
    await user.type(screen.getByLabelText("Branch"), "release");
    await user.clear(screen.getByLabelText("Port"));
    await user.type(screen.getByLabelText("Port"), "8080");
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(await screen.findByRole("heading", { level: 1, name: "shop" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/apps/app7");
    const settings = screen.getByRole("region", { name: "Settings" });
    expect(settings).toHaveTextContent("release");
    expect(settings).toHaveTextContent("8080");
    // The settings only: never env vars, the ID or the creation time.
    expect(sent).toEqual({
      project_id: "p1",
      name: "shop",
      repo_url: "https://github.com/example/shop.git",
      branch: "release",
      build_type: "dockerfile",
      image: "",
      registry_username: "",
      registry_password: "",
      domain: "shop.example.com",
      port: 8080,
      dockerfile_path: "web/Dockerfile",
      docker_context: "",
      build_stage: "",
    } satisfies AppSettings);
    // Editing never starts a Deployment.
    expect(calls.filter((c) => c.method === "POST")).toEqual([]);
  });

  it("leaves the port empty, to be detected, when the App sets none", async () => {
    renderApp("/apps/app7/edit", { api: editApi({ ...app, port: 0 }) });

    const port = await screen.findByLabelText("Port");
    expect(port).toHaveValue("");
    expect(port).toHaveAttribute("placeholder", "Detect automatically");
  });

  it("shows a validation error beside its field and keeps what was typed", async () => {
    const { user } = renderApp("/apps/app7/edit", {
      api: {
        ...editApi(app),
        "PUT /api/v1/apps/app7": fieldError(400, "port", "port must be between 1 and 65535"),
      },
    });

    const port = await screen.findByLabelText("Port");
    await user.clear(port);
    await user.type(port, "70000");
    await user.clear(screen.getByLabelText("Name"));
    await user.type(screen.getByLabelText("Name"), "store");
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(await screen.findByText("port must be between 1 and 65535")).toBeVisible();
    expect(port).toHaveAttribute("aria-invalid", "true");
    expect(port).toHaveAccessibleDescription(/port must be between 1 and 65535/);
    expect(port).toHaveValue("70000");
    expect(screen.getByLabelText("Name")).toHaveValue("store");
    expect(window.location.pathname).toBe("/apps/app7/edit");
  });

  it("moves the App to another Project with the same PUT", async () => {
    let sent: unknown;
    let current = app;
    const { user } = renderApp("/apps/app7/edit", {
      api: {
        ...editApi(app),
        "GET /api/v1/apps/app7": () => json<App>(current),
        "PUT /api/v1/apps/app7": async (req) => {
          sent = await req.json();
          current = { ...app, project_id: "p2" };
          return json<App>(current);
        },
        "GET /api/v1/projects/p2": () => json<Project>(blog),
      },
    });

    const project = await screen.findByLabelText("Project");
    expect(project).toHaveValue("p1");
    expect(project).toHaveAccessibleDescription(/live container/);
    await screen.findByRole("option", { name: "Blog" });
    await user.selectOptions(project, "Blog");
    await user.click(screen.getByRole("button", { name: "Save" }));

    await vi.waitFor(() => expect(window.location.pathname).toBe("/apps/app7"));
    expect(sent).toMatchObject({ project_id: "p2", name: "shop" });
    // Its page now links up to the Project it moved to.
    expect(await screen.findByRole("link", { name: "Blog" })).toHaveAttribute(
      "href",
      "/projects/p2",
    );
  });

  it("shows a refused move on the Project field and stays open", async () => {
    const { user } = renderApp("/apps/app7/edit", {
      api: {
        ...editApi(app),
        "PUT /api/v1/apps/app7": fieldError(
          409,
          "project_id",
          "endpoint with name shop already exists",
        ),
      },
    });

    const project = await screen.findByLabelText("Project");
    await screen.findByRole("option", { name: "Blog" });
    await user.selectOptions(project, "Blog");
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(await screen.findByText("endpoint with name shop already exists")).toBeVisible();
    expect(project).toHaveAttribute("aria-invalid", "true");
    expect(project).toHaveFocus();
    expect(project).toHaveValue("p2");
    expect(window.location.pathname).toBe("/apps/app7/edit");
  });

  it("opens a saved Image App on the Docker image tab, with its Image filled in", async () => {
    const image = anApp({
      ...app,
      repo_url: "",
      branch: "",
      build_type: "image",
      image: "nginx:1.27",
    });
    renderApp("/apps/app7/edit", { api: editApi(image) });

    expect(await screen.findByLabelText("Image")).toHaveValue("nginx:1.27");
    expect(screen.getByRole("tab", { name: "Docker image" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.queryByLabelText("Build type")).not.toBeInTheDocument();
  });

  it("shows a saved Image App's registry username, never its password, and keeps it when left blank", async () => {
    let sent: unknown;
    const image = anApp({
      ...app,
      repo_url: "",
      branch: "",
      build_type: "image",
      image: "ghcr.io/example/shop:1",
      registry_username: "example-bot",
    });
    const { user } = renderApp("/apps/app7/edit", {
      api: {
        ...editApi(image),
        "PUT /api/v1/apps/app7": async (req) => {
          sent = await req.json();
          return json<App>(image);
        },
      },
    });

    expect(await screen.findByLabelText("Username")).toHaveValue("example-bot");
    const password = screen.getByLabelText("Password");
    expect(password).toHaveValue("");
    expect(password).toHaveAccessibleDescription(/Leave it empty to keep the saved one/);
    await user.click(screen.getByRole("button", { name: "Save" }));

    await vi.waitFor(() => expect(window.location.pathname).toBe("/apps/app7"));
    expect(sent).toMatchObject({ registry_username: "example-bot", registry_password: "" });
  });

  it("switches a git App to an Image and back to a git build", async () => {
    const sent: unknown[] = [];
    const { user } = renderApp("/apps/app7/edit", {
      api: {
        ...editApi(app),
        "PUT /api/v1/apps/app7": async (req) => {
          sent.push(await req.json());
          return json<ErrorResponse>({ error: "internal error" }, { status: 500 });
        },
      },
    });

    await screen.findByLabelText("Repository");
    await user.click(screen.getByRole("tab", { name: "Docker image" }));
    await user.type(screen.getByLabelText("Image"), "ghcr.io/example/shop:2");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByRole("alert");
    expect(sent[0]).toMatchObject({ build_type: "image", image: "ghcr.io/example/shop:2" });

    await user.click(screen.getByRole("tab", { name: "Git URL" }));
    expect(screen.getByLabelText("Build type")).toHaveValue("dockerfile");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await vi.waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]).toMatchObject({
      build_type: "dockerfile",
      repo_url: "https://github.com/example/shop.git",
    });
  });

  it("switches a saved Image App to a git Source", async () => {
    let sent: unknown;
    const image = anApp({ ...app, repo_url: "", branch: "", build_type: "image", image: "nginx" });
    const { user } = renderApp("/apps/app7/edit", {
      api: {
        ...editApi(image),
        "PUT /api/v1/apps/app7": async (req) => {
          sent = await req.json();
          return json<App>(app);
        },
      },
    });

    await screen.findByLabelText("Image");
    await user.click(screen.getByRole("tab", { name: "Git URL" }));
    await user.type(screen.getByLabelText("Repository"), "https://github.com/example/shop.git");
    await user.type(screen.getByLabelText("Branch"), "main");
    await user.click(screen.getByRole("button", { name: "Save" }));

    await vi.waitFor(() => expect(window.location.pathname).toBe("/apps/app7"));
    expect(sent).toMatchObject({
      build_type: "dockerfile",
      repo_url: "https://github.com/example/shop.git",
      branch: "main",
    });
  });

  it("shows a not-found page for an unknown App ID", async () => {
    renderApp("/apps/nosuch/edit", { api: unknownAppApi("nosuch") });

    expect(await screen.findByRole("heading", { name: "App not found" })).toBeInTheDocument();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("goes back to the App's page on Cancel", async () => {
    const { user } = renderApp("/apps/app7/edit", { api: editApi(app) });

    await user.click(await screen.findByRole("link", { name: "Cancel" }));

    expect(await screen.findByRole("heading", { level: 1, name: "shop" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/apps/app7");
  });
});
