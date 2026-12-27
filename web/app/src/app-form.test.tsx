import { focusManager } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Deployment, NodeCapacity, Project } from "@/api/generated/domain";
import type {
  App,
  AppListItem,
  AppSettings,
  CreateAppRequest,
  ErrorResponse,
  GitHubConnection,
} from "@/api/generated/httpapi";
import { anAppListItem, appPageApi } from "@/test/app-fixtures";
import { aDeployment, aDomain, anApp, aProject } from "@/test/fixtures";
import { json, type Api } from "@/test/network";
import { anAppNode, overviewApi } from "@/test/node-fixtures";
import {
  openAddChoice,
  openNewApp,
  projectPageApi,
  projectsListApi,
} from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

const created = anApp({
  id: "app9",
  name: "shop",
  repo_url: "https://github.com/example/shop.git",
  branch: "release",
  build_type: "dockerfile",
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
  expect(d.getByLabelText("Port")).toHaveValue("3000");
  expect(d.queryByLabelText("Domain")).not.toBeInTheDocument(); // Domains have their own tab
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
  it("creates an App with a readiness path and custom timings from the collapsed health settings", async () => {
    const { dialog, user, calls } = await openNewApp({
      ...noConnections,
      ...appPageApi(created),
      "POST /api/v1/apps": () => json(created, { status: 201 }),
    });
    const d = within(dialog);
    await fillIn(user, dialog);
    const disclosure = d.getByText("Health check");
    expect(d.getByLabelText("Readiness path")).not.toBeVisible();
    await user.click(disclosure);
    expect(d.getByText(/Timing settings are saved but inactive/)).toBeVisible();

    const path = d.getByRole("textbox", { name: "Readiness path" });
    const timeout = d.getByRole("textbox", { name: "Timeout (seconds)" });
    const grace = d.getByRole("textbox", { name: "Startup grace period (seconds)" });
    expect(path).toHaveAttribute("placeholder", "No custom path");
    expect(timeout).toHaveAttribute("placeholder", "60");
    expect(grace).toHaveAttribute("placeholder", "0");

    const create = d.getByRole("button", { name: "Create App" });
    await user.type(path, "/");
    await user.type(timeout, "601");
    await user.click(disclosure);
    await user.click(create);
    expect(timeout).toBeVisible();
    expect(timeout).toHaveFocus();
    expect(timeout).toHaveAttribute("aria-invalid", "true");
    expect(calls.some((call) => call.method === "POST")).toBe(false);

    await user.clear(timeout);
    await user.type(timeout, "600");
    await user.type(grace, "300");
    expect(d.queryByText(/Timing settings are saved but inactive/)).not.toBeInTheDocument();
    await user.click(create);

    expect(await screen.findByRole("heading", { name: created.name })).toBeVisible();
    const post = calls.find((call) => call.method === "POST");
    expect(await post?.request.json()).toMatchObject({
      http_health_path: "/",
      http_health_timeout_seconds: 600,
      http_health_grace_seconds: 300,
    });
  });

  it("preselects the sole available App Node, not a Build Node", async () => {
    const { dialog } = await openNewApp({
      ...noConnections,
      "GET /api/v1/nodes": () =>
        json([
          anAppNode(),
          anAppNode({ id: "build", name: "build", role: "build", can_place_app: false }),
        ]),
    });
    const node = await within(dialog).findByLabelText("App Node");
    expect(node).toHaveValue("node");
    expect(within(node).queryByRole("option", { name: "build" })).not.toBeInTheDocument();
  });

  it("requires a choice of App Node and submits the selected assignment", async () => {
    const node = anAppNode({ id: "b2", name: "node-2" });
    const app = { ...created, node_id: "b2" };
    const { dialog, user, calls } = await openNewApp({
      ...noConnections,
      ...appPageApi(app),
      "GET /api/v1/nodes": () => json([anAppNode(), node]),
      "GET /api/v1/nodes/b2/capacity": () =>
        json({ cpus: 4, memory: 8 * 2 ** 30, committed_memory: 3 * 2 ** 30 }),
      "POST /api/v1/apps": () => json<App>(app, { status: 201 }),
    });
    const d = within(dialog);
    await fillIn(user, dialog);
    const select = d.getByLabelText("App Node");
    expect(select).toHaveValue("");
    expect(d.getByRole("button", { name: "Create App" })).toBeDisabled();
    await user.selectOptions(select, "b2");
    expect(await d.findByText("4 CPU · 8.0 GiB of memory · 3.0 GiB committed")).toBeVisible();
    await user.click(d.getByRole("button", { name: "Create App" }));
    expect(await screen.findByRole("heading", { name: app.name })).toBeInTheDocument();
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toMatchObject({ node_id: "b2" });
  });

  it("shows the App's assigned Node by name in Settings", async () => {
    const app = { ...created, node_id: "b2" };
    renderApp(`/apps/${app.id}/settings`, {
      api: {
        ...appPageApi(app),
        "GET /api/v1/nodes": () => json([anAppNode(), anAppNode({ id: "b2", name: "node-2" })]),
      },
    });
    expect(await screen.findByRole("link", { name: "node-2" })).toHaveAttribute(
      "href",
      "/nodes/b2",
    );
  });

  it("opens a New App dialog over its Project's page, fetching nothing until then", async () => {
    const { user, calls } = renderApp("/projects/p1", {
      api: { ...projectPageApi(aProject(), [anAppListItem()]), ...noConnections },
    });

    await screen.findByRole("button", { name: "Add" });
    expect(calls.some((c) => c.path.includes("github-connections"))).toBe(false);
    await openAddChoice(user, "GitHub repository");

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

    await waitFor(() => expect(window.location.pathname).toBe("/projects"));
    expect(screen.getByRole("heading", { level: 1, name: "Projects" })).toBeInTheDocument();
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

    await waitFor(() => expect(window.location.pathname).toBe("/github-connections"));
    expect(screen.getByRole("heading", { level: 1, name: "GitHub" })).toBeInTheDocument();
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

  it("says a Dockerfile build sees the App's env vars as build secrets, and how to read one", async () => {
    const { dialog } = await openNewApp(noConnections);
    const d = within(dialog);

    expect(d.getByLabelText("Build type")).toHaveAccessibleDescription(
      "The build sees the App's env vars as build secrets. Read one with RUN --mount=type=secret,id=NAME,env=NAME, after ARG PANTALAN_ENV_HASH so a changed value rebuilds that step.",
    );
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
      node_id: "node",
      name: "shop",
      repo_url: "https://github.com/example/shop.git",
      branch: "release",
      build_type: "dockerfile",
      image: "",
      registry_username: "",
      registry_password: "",
      port: 3000,
      dockerfile_path: "services/shop/Dockerfile",
      docker_context: ".",
      build_stage: "runtime",
    } satisfies CreateAppRequest);
  });

  it("shows a validation error beside its field, staying open with what was typed", async () => {
    let answer = fieldError(409, "name", "app blog in this Project has the Internal name shop");
    const { user, dialog } = await openNewApp({
      "POST /api/v1/apps": () => answer(),
      ...appPageApi(created, []),
      ...noConnections,
    });
    const d = within(dialog);

    await fillIn(user, dialog);
    await user.click(d.getByRole("button", { name: "Create App" }));

    const name = d.getByLabelText("Name");
    expect(await d.findByText("app blog in this Project has the Internal name shop")).toBeVisible();
    expect(name).toHaveAttribute("aria-invalid", "true");
    expect(name).toHaveAccessibleDescription(/app blog in this Project has the Internal name shop/);
    expect(name).toHaveFocus();
    expect(d.getByLabelText("Port")).not.toHaveAttribute("aria-invalid", "true");
    expect(d.getByLabelText("Port")).not.toHaveAccessibleDescription(/Internal name/);
    expectTyped(dialog);
    expect(screen.getByRole("dialog", { name: "New App" })).toBe(dialog);
    expect(window.location.pathname).toBe("/projects/p1");

    answer = () => json<App>(created, { status: 201 });
    await user.clear(name);
    await user.type(name, "shop");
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

  it("closes on Cancel, and on Escape, staying on the Project page and focusing Add", async () => {
    const { user, dialog } = await openNewApp(noConnections);

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add" })).toHaveFocus();
    expect(window.location.pathname).toBe("/projects/p1");

    await user.keyboard("{Enter}");
    await user.click(screen.getByRole("button", { name: "GitHub repository" }));
    await user.click(
      within(screen.getByRole("dialog", { name: "New App" })).getByLabelText("Name"),
    );
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add" })).toHaveFocus();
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
    await user.click(d.getByRole("button", { name: "Create App" }));

    expect(await screen.findByRole("heading", { level: 1, name: "shop" })).toBeInTheDocument();
    const posts = calls.filter((c) => c.method === "POST");
    expect(posts.map((c) => c.path)).toEqual(["/api/v1/apps"]);
    expect(await posts[0]?.request.json()).toMatchObject({
      name: "shop",
      build_type: "image",
      image: "ghcr.io/example/shop:1.4",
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
    await openAddChoice(user, "GitHub repository");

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
    port: 3000,
    dockerfile_path: "web/Dockerfile",
    env_names: ["DATABASE_URL"],
  });
  const editApi = (a: App = app): Api => ({
    ...appPageApi(a, []),
    ...projectsListApi([aProject()]),
    ...noConnections,
  });

  it("edits directly in the Settings tab, without an Edit button or dialog", async () => {
    renderApp("/apps/app7/settings", { api: editApi() });

    const general = await screen.findByRole("region", { name: "General" });
    expect(within(general).getByLabelText("Name")).toHaveValue(app.name);
    expect(screen.queryByRole("region", { name: "Settings" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("has no address of its own: the old one is not found", async () => {
    renderApp("/apps/app7/edit", { api: editApi() });

    expect(await screen.findByRole("heading", { name: "Page not found" })).toBeInTheDocument();
  });

  it("switches the Source to an Image and back before saving, keeping the git Source", async () => {
    let sent: unknown;
    const { user } = renderApp("/apps/app7/settings", {
      api: {
        ...editApi(),
        "PUT /api/v1/apps/app7": async (req) => {
          sent = await req.json();
          return json<App>(app);
        },
      },
    });
    const p = within(await screen.findByRole("region", { name: "Source" }));

    await p.findByLabelText("Repository");
    await user.click(p.getByRole("tab", { name: "Docker image" }));
    await user.type(p.getByLabelText("Image"), "ghcr.io/example/shop:2");
    await user.click(p.getByRole("tab", { name: "Git URL" }));
    await user.click(p.getByRole("button", { name: "Save Source" }));

    expect(await p.findByRole("status")).toHaveTextContent("Saved");
    expect(sent).toMatchObject({
      build_type: "dockerfile",
      repo_url: "https://github.com/example/shop.git",
      branch: "main",
      dockerfile_path: "web/Dockerfile",
    });
  });
});

describe("fixing a failed Deployment", () => {
  const app = anApp({ id: "app7", name: "shop", project_id: "p1", port: 3000, cpu_limit: 1.5 });
  const failed = aDeployment({
    id: "dep2",
    app_id: "app7",
    status: "failed",
    error: "health check on port 3000 failed",
  });
  // Answers the PUT with the App as saved and the deploy with a queued
  // Deployment, keeping the order they came in.
  const fixing = (sent: { order: string[]; body?: unknown }): Api => ({
    "PUT /api/v1/apps/app7": async (req) => {
      sent.order.push("save");
      sent.body = await req.json();
      return json<App>({ ...app, ...(sent.body as AppSettings) } as App);
    },
    "POST /api/v1/apps/app7/deployments": () => {
      sent.order.push("deploy");
      return json<Deployment>(aDeployment({ id: "dep3", app_id: "app7", status: "queued" }));
    },
  });

  // Changes the port in the open dialog and saves it, which deploys too.
  async function fixPort(user: ReturnType<typeof renderApp>["user"], dialog: HTMLElement) {
    const d = within(dialog);
    expect(d.getByText(/Saving starts a new Deployment/)).toBeInTheDocument();
    expect(d.queryByLabelText(/CPU limit/)).not.toBeInTheDocument();
    const port = await d.findByLabelText("Port");
    await user.clear(port);
    await user.type(port, "8080");
    await user.click(d.getByRole("button", { name: "Save and deploy" }));
    await vi.waitFor(() => expect(dialog).not.toHaveAttribute("open"));
  }

  it("opens a dialog from the Overview whose Save saves, then deploys", async () => {
    const sent = { order: [] as string[], body: undefined as unknown };
    const { user } = renderApp("/apps/app7", {
      api: {
        ...appPageApi(app, [failed]),
        ...projectsListApi([aProject()]),
        ...noConnections,
        ...fixing(sent),
      },
    });

    const panel = await screen.findByRole("region", { name: "Newest Deployment failed" });
    await user.click(within(panel).getByRole("button", { name: "Change the port" }));
    await fixPort(user, screen.getByRole("dialog"));

    expect(sent.order).toEqual(["save", "deploy"]);
    // The Limits aren't on it, and go back as they are.
    expect(sent.body).toMatchObject({ port: 8080, cpu_limit: 1.5 });
    expect(window.location.pathname).toBe("/apps/app7");
  });

  it("corrects a failed readiness check before explicitly deploying again", async () => {
    const sent = { order: [] as string[], body: undefined as unknown };
    const { user } = renderApp("/apps/app7", {
      api: {
        ...appPageApi({ ...app, http_health_path: "/bad" }, [
          { ...failed, error: "readiness check on port 3000: not healthy after 1m0s: status 404" },
        ]),
        ...projectsListApi([aProject()]),
        ...noConnections,
        ...fixing(sent),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Change the health check" }));
    const dialog = screen.getByRole("dialog");
    const editor = within(dialog);
    await user.click(editor.getByText("Health check", { exact: true }));
    const path = editor.getByRole("textbox", { name: "Readiness path" });
    expect(path).toHaveValue("/bad");
    await user.clear(path);
    await user.type(path, "/ready");
    await user.click(editor.getByRole("button", { name: "Save and deploy" }));
    await vi.waitFor(() => expect(dialog).not.toHaveAttribute("open"));

    expect(sent.order).toEqual(["save", "deploy"]);
    expect(sent.body).toMatchObject({ http_health_path: "/ready" });
  });

  it("leaves settings and deployments unchanged if Volume deletion is cancelled", async () => {
    const sent = { order: [] as string[] };
    const pending = {
      ...app,
      volumes: [{ id: "v1", path: "/uploads", removed: true, created_at: app.created_at }],
    };
    const { user } = renderApp("/apps/app7", {
      api: {
        ...appPageApi(pending, [failed]),
        ...projectsListApi([aProject()]),
        ...noConnections,
        ...fixing(sent),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Change the port" }));
    const editor = screen.getByRole("dialog", { name: "Edit shop" });
    const port = await within(editor).findByLabelText("Port");
    await user.clear(port);
    await user.type(port, "8080");
    await user.click(within(editor).getByRole("button", { name: "Save and deploy" }));

    const prompt = await screen.findByRole("dialog", { name: "Deploy and delete Volume files?" });
    expect(within(prompt).getByText("/uploads")).toBeVisible();
    await user.click(within(prompt).getByRole("button", { name: "Cancel" }));

    expect(sent.order).toEqual([]);
    expect(editor).toHaveAttribute("open");
    expect(port).toHaveValue("8080");
  });

  it("opens the same dialog from the Overview's needs-attention block", async () => {
    const sent = { order: [] as string[], body: undefined as unknown };
    const { user } = renderApp("/", {
      api: {
        ...overviewApi(),
        ...appPageApi(app, [failed]),
        ...projectsListApi([aProject()], [anAppListItem({ ...app, latest_deployment: failed })]),
        ...noConnections,
        ...fixing(sent),
      },
    });

    const attention = await screen.findByRole("region", { name: "Needs attention" });
    await user.click(await within(attention).findByRole("button", { name: "Change the port" }));
    await fixPort(user, screen.getByRole("dialog"));

    expect(sent.order).toEqual(["save", "deploy"]);
    expect(sent.body).toMatchObject({ port: 8080, cpu_limit: 1.5 });
  });
});

describe("an App's Limits", () => {
  const MiB = 2 ** 20;
  const app = anApp({ id: "app7", name: "shop", cpu_limit: 1.5, memory_limit_mb: null });
  const limitsApi = (a: App, capacity?: NodeCapacity): Api => ({
    ...appPageApi(a, []),
    ...projectsListApi([aProject()]),
    ...noConnections,
    ...(capacity && {
      [`GET /api/v1/nodes/${a.node_id}/capacity`]: () => json<NodeCapacity>(capacity),
    }),
  });
  async function openLimits(api: Api) {
    const view = renderApp("/apps/app7/settings", { api });
    const panel = await screen.findByRole("region", { name: "Limits" });
    return { ...view, panel, p: within(panel) };
  }

  it("aren't on the New App form", async () => {
    const { dialog } = await openNewApp(noConnections);

    expect(await within(dialog).findByLabelText("Name")).toBeInTheDocument();
    expect(within(dialog).queryByLabelText(/CPU limit/)).not.toBeInTheDocument();
    expect(within(dialog).queryByLabelText(/Memory limit/)).not.toBeInTheDocument();
  });

  it("are edited in the Settings tab's Limits panel, each on its own, from the next Deployment", async () => {
    let sent: unknown;
    const { user, p } = await openLimits({
      ...limitsApi(app),
      "PUT /api/v1/apps/app7": async (req) => {
        sent = await req.json();
        return json<App>({ ...app, ...(sent as AppSettings) } as App);
      },
    });

    const cpu = p.getByLabelText(/CPU limit/);
    const memory = p.getByLabelText(/Memory limit/);
    expect(cpu).toHaveValue("1.5");
    expect(memory).toHaveValue("");
    expect(memory).toHaveAccessibleDescription(/next Deployment/);

    await user.clear(cpu);
    await user.type(memory, "512");
    await user.click(p.getByRole("button", { name: "Save Limits" }));

    expect(await p.findByRole("status")).toHaveTextContent("Saved");
    // The rest of the settings go back as they are.
    expect(sent).toMatchObject({ name: "shop", memory_limit_mb: 512 });
    expect(sent).not.toHaveProperty("cpu_limit");
  });

  it("shows a refused Limit beside its field", async () => {
    const { user, p } = await openLimits({
      ...limitsApi(app),
      "PUT /api/v1/apps/app7": fieldError(
        400,
        "memory_limit_mb",
        "memory_limit_mb must be from 6 to the Node's 16384 MB",
      ),
    });

    const memory = p.getByLabelText(/Memory limit/);
    await user.type(memory, "5");
    await user.click(p.getByRole("button", { name: "Save Limits" }));

    expect(await p.findByText(/memory_limit_mb must be from 6/)).toBeVisible();
    expect(memory).toHaveAttribute("aria-invalid", "true");
    expect(memory).toHaveFocus();
  });

  it("refuse a Limit that isn't a number beside its field, sending nothing", async () => {
    const { user, p, calls } = await openLimits(limitsApi(app));

    const cpu = p.getByLabelText(/CPU limit/);
    await user.clear(cpu);
    await user.type(cpu, "two");
    await user.click(p.getByRole("button", { name: "Save Limits" }));

    expect(await p.findByText("Enter CPU limit as a number, or leave it empty.")).toBeVisible();
    expect(cpu).toHaveAttribute("aria-invalid", "true");
    expect(cpu).toHaveFocus();
    expect(p.getByLabelText(/Memory limit/)).not.toHaveAttribute("aria-invalid", "true");
    expect(calls.some((c) => c.method === "PUT")).toBe(false);
    await user.clear(cpu);
    expect(cpu).not.toHaveAttribute("aria-invalid");
  });

  it("warn, without refusing, when Databases and Apps would get more memory than the Node has", async () => {
    // 1.5 GiB committed, 256 MB of it this App's own Limit.
    const limited = { ...app, node_id: "b2", memory_limit_mb: 256 };
    const { user, p } = await openLimits(
      limitsApi(limited, { cpus: 8, memory: 2 * 2 ** 30, committed_memory: 1536 * MiB }),
    );
    const warning = /more memory than this Node has/;

    const memory = p.getByLabelText(/Memory limit/);
    await user.clear(memory);
    await user.type(memory, "768");
    expect(p.queryByText(warning)).not.toBeInTheDocument();
    await user.clear(memory);
    await user.type(memory, "1024");
    expect(await p.findByText(warning)).toHaveTextContent(
      "All Databases and Apps together would get 2.3 GiB, more memory than this Node has (2.0 GiB).",
    );
    expect(p.getByRole("button", { name: "Save Limits" })).toBeEnabled();
  });
});

describe("an App's General", () => {
  const app = anApp({
    id: "app7",
    name: "shop",
    internal_name: "shop-internal",
    created_at: "2026-11-02T03:04:05Z",
    port: 3000,
    cpu_limit: 1.5,
  });
  const generalApi = (): Api => ({
    ...appPageApi(app),
    ...projectsListApi([aProject(), aProject({ id: "p2", name: "staging" })]),
    ...noConnections,
  });
  async function openGeneral(api: Api, path = "/apps/app7/settings") {
    const view = renderApp(path, { api });
    const panel = await screen.findByRole("region", { name: "General" });
    return { ...view, panel, p: within(panel) };
  }
  // Answers a PUT with the App as saved, keeping what was sent in sent.
  const saving = (sent: { body?: unknown }): Api => ({
    "PUT /api/v1/apps/app7": async (req) => {
      sent.body = await req.json();
      return json<App>({ ...app, ...(sent.body as AppSettings) } as App);
    },
  });

  it("renames the App in place, saving every other setting as it is and deploying nothing", async () => {
    const sent: { body?: unknown } = {};
    const { user, p, calls } = await openGeneral({ ...generalApi(), ...saving(sent) });

    const name = within(p.getByRole("form", { name: "General" })).getByRole("textbox", {
      name: "Name",
    });
    expect(name).toHaveValue("shop");
    expect(p.getByText(/applies to the live Deployment at once/)).toBeInTheDocument();
    await user.clear(name);
    await user.type(name, "store");
    await user.click(p.getByRole("button", { name: "Save General" }));

    expect(await p.findByRole("status")).toHaveTextContent("Saved");
    expect(sent.body).toEqual({
      project_id: "p1",
      name: "store",
      repo_url: "https://github.com/example/hello.git",
      branch: "main",
      build_type: "dockerfile",
      image: "",
      registry_username: "",
      registry_password: "",
      port: 3000,
      dockerfile_path: "",
      docker_context: "",
      build_stage: "",
      cpu_limit: 1.5,
    } satisfies AppSettings);
    expect(await screen.findByRole("heading", { level: 1, name: "store" })).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(calls.filter((c) => c.method !== "GET").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7",
    ]);
  });

  it("changes Projects without offering to move its Node or change its Domains", async () => {
    const sent: { body?: unknown } = {};
    const { user, p, calls } = await openGeneral({
      ...generalApi(),
      ...saving(sent),
      "GET /api/v1/projects/p2": () => json<Project>(aProject({ id: "p2", name: "staging" })),
    });

    await user.selectOptions(await p.findByRole("combobox", { name: "Project" }), "staging");
    await user.click(p.getByRole("button", { name: "Save General" }));

    expect(p.getByText(/Changing Projects switches private access/)).toBeVisible();
    expect(await p.findByRole("status")).toHaveTextContent(/^Saved\.$/);
    expect(sent.body).toMatchObject({ project_id: "p2", name: "shop", port: 3000 });
    expect(sent.body).not.toHaveProperty("node_id");
    expect(calls.filter((c) => c.method !== "GET").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7",
    ]);
    expect(await screen.findByRole("link", { name: "staging" })).toHaveAttribute(
      "href",
      "/projects/p2",
    );
  });

  it("shows a refused move on the Project field", async () => {
    const { user, p } = await openGeneral({
      ...generalApi(),
      "PUT /api/v1/apps/app7": fieldError(
        409,
        "project_id",
        "staging already has an App named shop",
      ),
    });

    const project = await p.findByRole("combobox", { name: "Project" });
    await user.selectOptions(project, "staging");
    await user.click(p.getByRole("button", { name: "Save General" }));

    expect(await p.findByText("staging already has an App named shop")).toBeVisible();
    expect(project).toHaveAttribute("aria-invalid", "true");
    expect(project).toHaveValue("p2");
    expect(screen.getByRole("link", { name: /^Shop$/ })).toHaveAttribute("href", "/projects/p1");
    expect(p.getByRole("status")).toBeEmptyDOMElement();
    expect(p.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows the Internal name and when it was created, read-only", async () => {
    const { p } = await openGeneral(generalApi());

    expect(p.getByText("Internal name")).toBeInTheDocument();
    expect(p.getByText("shop-internal")).toBeInTheDocument();
    expect(p.getByText("Created")).toBeInTheDocument();
    expect(p.queryByRole("textbox", { name: /Internal name|Created/ })).not.toBeInTheDocument();
    expect(p.getAllByRole("textbox")).toHaveLength(1); // Name, the only text it edits
  });

  it("shows a refused Name beside its field, keeping what was typed", async () => {
    const { user, p } = await openGeneral({
      ...generalApi(),
      "PUT /api/v1/apps/app7": fieldError(
        409,
        "name",
        "app blog in this Project has the Internal name shop",
      ),
    });

    const name = p.getByRole("textbox", { name: "Name" });
    await user.clear(name);
    await user.type(name, "blog");
    await user.click(p.getByRole("button", { name: "Save General" }));

    expect(await p.findByText("app blog in this Project has the Internal name shop")).toBeVisible();
    expect(name).toHaveAttribute("aria-invalid", "true");
    expect(name).toHaveFocus();
    expect(name).toHaveValue("blog");
  });

  it("turns Save off while saving", async () => {
    const { user, p } = await openGeneral({
      ...generalApi(),
      "PUT /api/v1/apps/app7": () => new Promise<Response>(() => {}),
    });

    await user.click(p.getByRole("button", { name: "Save General" }));

    await vi.waitFor(() => expect(p.getByRole("button", { name: /Save General/ })).toBeDisabled());
  });

  it("is off while Pantalan can't be reached", async () => {
    const api = generalApi();
    const route = "GET /api/v1/apps/app7";
    let down = false;
    const { p } = await openGeneral({
      ...api,
      [route]: (request: Request) => {
        if (down) throw new TypeError("Failed to fetch");
        return api[route]!(request);
      },
    });
    expect(p.getByRole("button", { name: "Save General" })).toBeEnabled();

    down = true;
    act(() => focusManager.setFocused(true)); // refetch now, as the next poll would
    act(() => focusManager.setFocused(undefined));

    await vi.waitFor(() => expect(p.getByRole("button", { name: "Save General" })).toBeDisabled());
    expect(p.getByRole("textbox", { name: "Name" })).toBeDisabled();
  });

  it("has an address: opening the tab at #general focuses the Name field", async () => {
    const { p } = await openGeneral(generalApi(), "/apps/app7/settings#general");

    await vi.waitFor(() => expect(p.getByRole("textbox", { name: "Name" })).toHaveFocus());
  });
});

describe("an App's health check", () => {
  it.each([
    { route: "serving", domain: aDomain(), active: true },
    { route: "off", domain: aDomain({ enabled: false }), active: true },
    { route: "redirect", domain: aDomain({ redirect_to: "https://example.com" }), active: false },
  ])("determines whether timings are active for a $route Domain", async ({ domain, active }) => {
    const app = anApp({ domains: [domain] });
    const { user } = renderApp(`/apps/${app.id}/settings`, {
      api: { ...appPageApi(app), ...noConnections, ...projectsListApi([aProject()]) },
    });
    const panel = within(await screen.findByRole("region", { name: "Health check" }));
    await user.click(panel.getByText("Configure health check"));
    const message = active
      ? /A serving Domain enables HTTP checks even when switched off/
      : /Timing settings are saved but inactive/;
    expect(panel.getByText(message)).toBeVisible();
  });

  it("validates and resets a Template readiness path and timings without deploying", async () => {
    const app = anApp({
      domains: [],
      http_health_path: "/template-ready",
      http_health_timeout_seconds: 90,
      http_health_grace_seconds: 25,
    });
    const { user, calls } = renderApp(`/apps/${app.id}/settings`, {
      api: {
        ...appPageApi(app),
        ...noConnections,
        ...projectsListApi([aProject()]),
        [`PUT /api/v1/apps/${app.id}`]: () => json(anApp({ domains: [] })),
      },
    });
    const panel = within(await screen.findByRole("region", { name: "Health check" }));
    await user.click(panel.getByText("Configure health check"));
    const path = panel.getByRole("textbox", { name: "Readiness path" });
    const timeout = panel.getByRole("textbox", { name: "Timeout (seconds)" });
    const grace = panel.getByRole("textbox", { name: "Startup grace period (seconds)" });
    const save = panel.getByRole("button", { name: "Save Health check" });
    expect(path).toHaveValue("/template-ready");
    expect(timeout).toHaveValue("90");
    expect(grace).toHaveValue("25");

    await user.clear(path);
    await user.type(path, "//invalid");
    await user.click(save);
    expect(path).toHaveFocus();
    expect(path).toHaveAttribute("aria-invalid", "true");
    await user.clear(path);
    await user.clear(timeout);
    await user.type(timeout, "1.5");
    await user.click(save);
    expect(timeout).toHaveFocus();
    expect(timeout).toHaveAttribute("aria-invalid", "true");
    expect(calls.filter((call) => call.method !== "GET")).toHaveLength(0);

    await user.clear(timeout);
    await user.clear(grace);
    await user.click(save);
    expect(await panel.findByText("Saved. It applies from the next Deployment.")).toBeVisible();
    expect(panel.getByText(/Timing settings are saved but inactive/)).toBeVisible();
    const writes = calls.filter((call) => call.method !== "GET");
    expect(writes.map((call) => [call.method, call.path])).toEqual([
      ["PUT", `/api/v1/apps/${app.id}`],
    ]);
    expect(await writes[0]?.request.json()).toMatchObject({
      http_health_path: "",
      http_health_timeout_seconds: 60,
      http_health_grace_seconds: 0,
    });
  });
});

describe("an App's Port", () => {
  const app = anApp({ id: "app7", name: "shop", port: 3000, cpu_limit: 1.5 });
  const live = aDeployment({ app_id: "app7", port: 8080 });
  const portApi = (a: App = app): Api => ({
    ...appPageApi(a, [live]),
    ...projectsListApi([aProject()]),
    ...noConnections,
  });
  async function openPort(api: Api, path = "/apps/app7/settings") {
    const view = renderApp(path, { api });
    const panel = await screen.findByRole("region", { name: "Port" });
    return { ...view, panel, p: within(panel) };
  }
  // Answers a PUT with the App as saved, keeping what was sent in sent.
  const saving = (sent: { body?: unknown }, a: App = app): Api => ({
    "PUT /api/v1/apps/app7": async (req) => {
      sent.body = await req.json();
      return json<App>({ ...a, ...(sent.body as AppSettings) } as App);
    },
  });

  it("is edited in place on the Settings tab, saving every other setting as it is and deploying nothing", async () => {
    const sent: { body?: unknown } = {};
    const { user, p, calls } = await openPort({ ...portApi(), ...saving(sent) });

    expect(
      within(p.getByRole("form", { name: "Port" })).getByRole("textbox", { name: "Port" }),
    ).toHaveValue("3000");
    expect(p.getByText(/Takes effect on the next Deployment/)).toBeInTheDocument();
    await user.clear(p.getByRole("textbox", { name: "Port" }));
    await user.type(p.getByRole("textbox", { name: "Port" }), "4000");
    await user.click(p.getByRole("button", { name: "Save Port" }));

    expect(await p.findByRole("status")).toHaveTextContent("Saved");
    expect(sent.body).toEqual({
      project_id: "p1",
      name: "shop",
      repo_url: "https://github.com/example/hello.git",
      branch: "main",
      build_type: "dockerfile",
      image: "",
      registry_username: "",
      registry_password: "",
      port: 4000,
      dockerfile_path: "",
      docker_context: "",
      build_stage: "",
      cpu_limit: 1.5,
    } satisfies AppSettings);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(calls.filter((c) => c.method !== "GET").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7",
    ]);
  });

  it("is empty when the App sets none, shows the port its live Deployment detected, and saves empty as detect", async () => {
    const detecting = { ...app, port: 0 };
    const sent: { body?: unknown } = {};
    const { user, p } = await openPort({ ...portApi(detecting), ...saving(sent, detecting) });

    expect(p.getByRole("textbox", { name: "Port" })).toHaveValue("");
    expect(p.getByText(/Its live Deployment detected port/)).toHaveTextContent(
      "Its live Deployment detected port 8080.",
    );
    await user.click(p.getByRole("button", { name: "Save Port" }));

    expect(await p.findByRole("status")).toHaveTextContent("Saved");
    expect(sent.body).toMatchObject({ port: 0 });
  });

  it("rejects invalid Port values without saving or changing what was typed", async () => {
    const { user, p, calls } = await openPort(portApi());
    const port = p.getByRole("textbox", { name: "Port" });
    const save = p.getByRole("button", { name: "Save Port" });

    for (const bad of ["not-a-port", "0", "1.5", "65536", "0x50"]) {
      await user.clear(port);
      await user.type(port, bad);
      await user.click(save);
      expect(port).toHaveAccessibleDescription(/Enter a whole number from 1 to 65535/);
      expect(port).toHaveFocus();
      expect(port).toHaveValue(bad);
    }

    expect(calls.some((call) => call.method === "PUT")).toBe(false);
    await user.clear(port);
    expect(port).not.toHaveAttribute("aria-invalid");
  });

  it("shows an error naming no field at the top of the panel", async () => {
    const { user, p } = await openPort({
      ...portApi(),
      "PUT /api/v1/apps/app7": () =>
        json<ErrorResponse>({ error: "the Node is busy" }, { status: 409 }),
    });

    await user.click(p.getByRole("button", { name: "Save Port" }));

    expect(await p.findByRole("alert")).toHaveTextContent("the Node is busy");
    expect(screen.getByRole("region", { name: "Limits" })).not.toHaveTextContent(
      "the Node is busy",
    );
  });

  it("turns Save off while saving", async () => {
    const { user, p } = await openPort({
      ...portApi(),
      "PUT /api/v1/apps/app7": () => new Promise<Response>(() => {}),
    });

    await user.click(p.getByRole("button", { name: "Save Port" }));

    await vi.waitFor(() => expect(p.getByRole("button", { name: /Save Port/ })).toBeDisabled());
  });

  it("is off while Pantalan can't be reached", async () => {
    const api = portApi();
    const route = "GET /api/v1/apps/app7";
    let down = false;
    const { p } = await openPort({
      ...api,
      [route]: (request: Request) => {
        if (down) throw new TypeError("Failed to fetch");
        return api[route]!(request);
      },
    });
    expect(p.getByRole("button", { name: "Save Port" })).toBeEnabled();

    down = true;
    act(() => focusManager.setFocused(true)); // refetch now, as the next poll would
    act(() => focusManager.setFocused(undefined));

    await vi.waitFor(() => expect(p.getByRole("button", { name: "Save Port" })).toBeDisabled());
    expect(p.getByRole("textbox", { name: "Port" })).toBeDisabled();
  });
});

describe("an App's Source", () => {
  const app = anApp({
    id: "app7",
    name: "shop",
    repo_url: "https://github.com/example/shop.git",
    branch: "main",
    port: 3000,
    cpu_limit: 1.5,
  });
  const image = anApp({
    ...app,
    repo_url: "",
    branch: "",
    build_type: "image",
    image: "ghcr.io/example/shop:1",
    registry_username: "example-bot",
  });
  const sourceApi = (a: App = app): Api => ({
    ...appPageApi(a, []),
    ...projectsListApi([aProject()]),
    ...noConnections,
  });
  async function openSource(api: Api, path = "/apps/app7/settings") {
    const view = renderApp(path, { api });
    const panel = await screen.findByRole("region", { name: "Source" });
    return { ...view, panel, p: within(panel) };
  }
  // Answers a PUT with the App as saved, keeping each body sent in sent.
  const saving = (sent: AppSettings[], a: App = app): Api => ({
    "PUT /api/v1/apps/app7": async (req) => {
      const body = (await req.json()) as AppSettings;
      sent.push(body);
      return json<App>({ ...a, ...body } as App);
    },
  });

  it("is edited in place on the Settings tab, saving every other setting as it is and deploying nothing", async () => {
    const sent: AppSettings[] = [];
    const { user, p, calls } = await openSource({ ...sourceApi(), ...saving(sent) });

    const form = within(p.getByRole("form", { name: "Source" }));
    expect(await form.findByLabelText("Repository")).toHaveValue(
      "https://github.com/example/shop.git",
    );
    expect(p.getByText(/Takes effect on the next Deployment/)).toBeInTheDocument();
    await user.clear(p.getByLabelText("Repository"));
    await user.type(p.getByLabelText("Repository"), "https://github.com/example/store.git");
    await user.clear(p.getByLabelText("Branch"));
    await user.type(p.getByLabelText("Branch"), "release");
    await user.click(p.getByRole("button", { name: "Save Source" }));

    expect(await p.findByRole("status")).toHaveTextContent("Saved");
    expect(sent).toEqual([
      {
        project_id: "p1",
        name: "shop",
        repo_url: "https://github.com/example/store.git",
        branch: "release",
        build_type: "dockerfile",
        image: "",
        registry_username: "",
        registry_password: "",
        port: 3000,
        dockerfile_path: "",
        docker_context: "",
        build_stage: "",
        cpu_limit: 1.5,
      } satisfies AppSettings,
    ]);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(calls.filter((c) => c.method !== "GET").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7",
    ]);
  });

  it("opens a saved Image App on the Image side, its registry login shown but never its Password, which saving blank keeps", async () => {
    const sent: AppSettings[] = [];
    const { user, p } = await openSource({ ...sourceApi(image), ...saving(sent, image) });

    expect(await p.findByLabelText("Image")).toHaveValue("ghcr.io/example/shop:1");
    expect(p.getByRole("tab", { name: "Docker image" })).toHaveAttribute("aria-selected", "true");
    expect(p.getByLabelText("Username")).toHaveValue("example-bot");
    const password = p.getByLabelText("Password");
    expect(password).toHaveValue("");
    expect(password).toHaveAccessibleDescription(/Leave it empty to keep the saved one/);
    await user.click(p.getByRole("button", { name: "Save Source" }));

    expect(await p.findByRole("status")).toHaveTextContent("Saved");
    expect(sent[0]).toMatchObject({
      build_type: "image",
      image: "ghcr.io/example/shop:1",
      registry_username: "example-bot",
      registry_password: "",
    });
  });

  it("switches a git App to an Image", async () => {
    const sent: AppSettings[] = [];
    const { user, p } = await openSource({ ...sourceApi(), ...saving(sent) });

    await p.findByLabelText("Repository");
    await user.click(p.getByRole("tab", { name: "Docker image" }));
    await user.type(p.getByLabelText("Image"), "ghcr.io/example/shop:2");
    await user.click(p.getByRole("button", { name: "Save Source" }));

    expect(await p.findByRole("status")).toHaveTextContent("Saved");
    expect(sent[0]).toMatchObject({ build_type: "image", image: "ghcr.io/example/shop:2" });
  });

  it("switches a saved Image App to a git Source", async () => {
    const sent: AppSettings[] = [];
    const { user, p } = await openSource({ ...sourceApi(image), ...saving(sent, image) });

    await p.findByLabelText("Image");
    await user.click(p.getByRole("tab", { name: "Git URL" }));
    await user.type(p.getByLabelText("Repository"), "https://github.com/example/shop.git");
    await user.type(p.getByLabelText("Branch"), "main");
    await user.click(p.getByRole("button", { name: "Save Source" }));

    expect(await p.findByRole("status")).toHaveTextContent("Saved");
    expect(sent[0]).toMatchObject({
      build_type: "dockerfile",
      repo_url: "https://github.com/example/shop.git",
      branch: "main",
    });
  });

  it.each([
    [
      "Repository",
      app,
      "Repository",
      "repo_url",
      "https://example.com/nope",
      "repo_url must be a git URL",
    ],
    ["Image", image, "Image", "image", "nginx:", "image is not a valid reference"],
    [
      "half-given registry login",
      image,
      "Username",
      "registry_password",
      "other-bot",
      "a registry username needs its password",
    ],
  ] as const)(
    "shows a refused %s beside its field, keeping what was typed",
    async (_, a, label, field, typed, error) => {
      const { user, p } = await openSource({
        ...sourceApi(a),
        "PUT /api/v1/apps/app7": fieldError(400, field, error),
      });

      const input = await p.findByLabelText(label);
      await user.clear(input);
      await user.type(input, typed);
      await user.click(p.getByRole("button", { name: "Save Source" }));

      expect(await p.findByText(error)).toBeVisible();
      const refused = p.getByRole("form", { name: "Source" }).querySelector(`[name=${field}]`);
      expect(refused).toHaveAttribute("aria-invalid", "true");
      expect(refused).toHaveFocus();
      expect(input).toHaveValue(typed);
      expect(p.queryByRole("alert")).not.toBeInTheDocument();
    },
  );

  it("turns Save off while saving", async () => {
    const { user, p } = await openSource({
      ...sourceApi(),
      "PUT /api/v1/apps/app7": () => new Promise<Response>(() => {}),
    });

    await p.findByLabelText("Repository");
    await user.click(p.getByRole("button", { name: "Save Source" }));

    await vi.waitFor(() => expect(p.getByRole("button", { name: /Save Source/ })).toBeDisabled());
  });

  it("is off while Pantalan can't be reached", async () => {
    const api = sourceApi();
    const route = "GET /api/v1/apps/app7";
    let down = false;
    const { p } = await openSource({
      ...api,
      [route]: (request: Request) => {
        if (down) throw new TypeError("Failed to fetch");
        return api[route]!(request);
      },
    });
    const repo = await p.findByLabelText("Repository");
    expect(p.getByRole("button", { name: "Save Source" })).toBeEnabled();

    down = true;
    act(() => focusManager.setFocused(true)); // refetch now, as the next poll would
    act(() => focusManager.setFocused(undefined));

    await vi.waitFor(() => expect(p.getByRole("button", { name: "Save Source" })).toBeDisabled());
    expect(repo).toBeDisabled();
  });
});

describe("an App's Build", () => {
  const app = anApp({
    id: "app7",
    name: "shop",
    port: 3000,
    dockerfile_path: "Dockerfile",
    cpu_limit: 1.5,
  });
  const buildApi = (a: App = app): Api => ({
    ...appPageApi(a),
    ...projectsListApi([aProject()]),
    ...noConnections,
  });
  async function openBuild(api: Api) {
    const view = renderApp("/apps/app7/settings", { api });
    const panel = await screen.findByRole("region", { name: "Build" });
    return { ...view, panel, p: within(panel) };
  }
  // Answers a PUT with the App as saved, keeping what was sent in sent.
  const saving = (sent: { body?: unknown }): Api => ({
    "PUT /api/v1/apps/app7": async (req) => {
      sent.body = await req.json();
      return json<App>({ ...app, ...(sent.body as AppSettings) } as App);
    },
  });

  it("is edited in place on the Settings tab, saving every other setting as it is and deploying nothing", async () => {
    const sent: { body?: unknown } = {};
    const { user, p, calls } = await openBuild({ ...buildApi(), ...saving(sent) });

    expect(
      within(p.getByRole("form", { name: "Build" })).getByRole("combobox", { name: "Build type" }),
    ).toHaveValue("dockerfile");
    expect(p.getByText(/Takes effect on the next Deployment/)).toBeInTheDocument();
    await user.clear(p.getByRole("textbox", { name: "Dockerfile path" }));
    await user.type(p.getByRole("textbox", { name: "Dockerfile path" }), "web/Dockerfile");
    await user.type(p.getByRole("textbox", { name: "Docker context" }), ".");
    await user.type(p.getByRole("textbox", { name: "Build stage" }), "runtime");
    await user.click(p.getByRole("button", { name: "Save Build" }));

    expect(await p.findByRole("status")).toHaveTextContent("Saved");
    expect(sent.body).toEqual({
      project_id: "p1",
      name: "shop",
      repo_url: "https://github.com/example/hello.git",
      branch: "main",
      build_type: "dockerfile",
      image: "",
      registry_username: "",
      registry_password: "",
      port: 3000,
      dockerfile_path: "web/Dockerfile",
      docker_context: ".",
      build_stage: "runtime",
      cpu_limit: 1.5,
    } satisfies AppSettings);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(calls.filter((c) => c.method !== "GET").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7",
    ]);
  });

  it("shows no Dockerfile fields for a Railpack build, and saves the switch to it", async () => {
    const sent: { body?: unknown } = {};
    const { user, p } = await openBuild({ ...buildApi(), ...saving(sent) });

    await user.selectOptions(p.getByRole("combobox", { name: "Build type" }), "Railpack");

    expect(p.queryByRole("textbox", { name: "Dockerfile path" })).not.toBeInTheDocument();
    expect(p.queryByRole("textbox", { name: "Docker context" })).not.toBeInTheDocument();
    expect(p.queryByRole("textbox", { name: "Build stage" })).not.toBeInTheDocument();
    await user.click(p.getByRole("button", { name: "Save Build" }));

    expect(await p.findByRole("status")).toHaveTextContent("Saved");
    expect(sent.body).toMatchObject({ build_type: "railpack", port: 3000, name: "shop" });
  });

  it("is not there for an App whose Source is an Image", async () => {
    const image = anApp({ id: "app7", name: "shop", build_type: "image", image: "nginx:1.27" });
    renderApp("/apps/app7/settings", { api: buildApi(image) });

    await screen.findByRole("region", { name: "Port" });
    expect(screen.queryByRole("region", { name: "Build" })).not.toBeInTheDocument();
  });

  it("shows a refused field beside it, keeping what was typed", async () => {
    const { user, p } = await openBuild({
      ...buildApi(),
      "PUT /api/v1/apps/app7": fieldError(
        400,
        "build_stage",
        "build stage is not in the Dockerfile",
      ),
    });

    const stage = p.getByRole("textbox", { name: "Build stage" });
    await user.type(stage, "nope");
    await user.click(p.getByRole("button", { name: "Save Build" }));

    expect(await p.findByText("build stage is not in the Dockerfile")).toBeVisible();
    expect(stage).toHaveAttribute("aria-invalid", "true");
    expect(stage).toHaveFocus();
    expect(stage).toHaveValue("nope");
    expect(p.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("turns Save off while saving", async () => {
    const { user, p } = await openBuild({
      ...buildApi(),
      "PUT /api/v1/apps/app7": () => new Promise<Response>(() => {}),
    });

    await user.click(p.getByRole("button", { name: "Save Build" }));

    await vi.waitFor(() => expect(p.getByRole("button", { name: /Save Build/ })).toBeDisabled());
  });

  it("is off while Pantalan can't be reached", async () => {
    const api = buildApi();
    const route = "GET /api/v1/apps/app7";
    let down = false;
    const { p } = await openBuild({
      ...api,
      [route]: (request: Request) => {
        if (down) throw new TypeError("Failed to fetch");
        return api[route]!(request);
      },
    });
    expect(p.getByRole("button", { name: "Save Build" })).toBeEnabled();

    down = true;
    act(() => focusManager.setFocused(true)); // refetch now, as the next poll would
    act(() => focusManager.setFocused(undefined));

    await vi.waitFor(() => expect(p.getByRole("button", { name: "Save Build" })).toBeDisabled());
    expect(p.getByRole("combobox", { name: "Build type" })).toBeDisabled();
  });
});

describe("the Settings tab's panels", () => {
  const app = anApp({ id: "app7", name: "shop" });
  const api = { ...appPageApi(app), ...projectsListApi([aProject()]), ...noConnections };

  it("each have an address: opening the tab at #port focuses the Port field", async () => {
    renderApp("/apps/app7/settings#port", { api });

    const port = within(await screen.findByRole("region", { name: "Port" })).getByRole("textbox", {
      name: "Port",
    });
    await vi.waitFor(() => expect(port).toHaveFocus());
  });

  it("each have an address: opening the tab at #source focuses its first field", async () => {
    renderApp("/apps/app7/settings#source", { api });

    const source = await screen.findByRole("region", { name: "Source" });
    await vi.waitFor(() => expect(within(source).getByLabelText("Repository")).toHaveFocus());
  });

  it("each have an address: opening the tab at #build focuses the Build type", async () => {
    renderApp("/apps/app7/settings#build", { api });

    const build = await screen.findByRole("region", { name: "Build" });
    await vi.waitFor(() =>
      expect(within(build).getByRole("combobox", { name: "Build type" })).toHaveFocus(),
    );
  });

  it("each have an address: opening the tab at #limits focuses the CPU limit field", async () => {
    renderApp("/apps/app7/settings#limits", { api });

    const limits = await screen.findByRole("region", { name: "Limits" });
    await vi.waitFor(() => expect(within(limits).getByLabelText(/CPU limit/)).toHaveFocus());
  });

  it("each save only their own settings, even when saved while another panel saves", async () => {
    const sent: AppSettings[] = [];
    let answerFirst = () => {};
    const { user } = renderApp("/apps/app7/settings", {
      api: {
        ...api,
        "PUT /api/v1/apps/app7": async (req) => {
          const body = (await req.json()) as AppSettings;
          sent.push(body);
          if (sent.length === 1) await new Promise<void>((answer) => (answerFirst = answer));
          return json<App>({ ...app, ...body } as App);
        },
      },
    });
    const general = within(await screen.findByRole("region", { name: "General" }));
    const port = within(screen.getByRole("region", { name: "Port" }));

    await user.clear(general.getByRole("textbox", { name: "Name" }));
    await user.type(general.getByRole("textbox", { name: "Name" }), "store");
    await user.click(general.getByRole("button", { name: "Save General" }));
    await vi.waitFor(() => expect(general.getByRole("status")).toHaveTextContent("Saving"));
    expect(general.getByRole("textbox", { name: "Name" })).toBeDisabled();
    await user.clear(port.getByRole("textbox", { name: "Port" }));
    await user.type(port.getByRole("textbox", { name: "Port" }), "9000");
    await vi.waitFor(() => expect(sent).toHaveLength(1));
    await user.click(port.getByRole("button", { name: "Save Port" }));
    answerFirst();
    expect(await general.findByRole("status")).toHaveTextContent("Saved");
    await user.click(port.getByRole("button", { name: "Save Port" }));

    expect(await port.findByRole("status")).toHaveTextContent("Saved");
    expect(sent).toHaveLength(2);
    expect(sent[1]).toMatchObject({ name: "store", port: 9000 });
  });

  it("keeps a draft when staying and discards it only after confirming the tab change", async () => {
    const { user } = renderApp("/apps/app7/settings", { api });
    const panel = within(await screen.findByRole("region", { name: "Port" }));
    const port = panel.getByRole("textbox", { name: "Port" });
    await user.clear(port);
    await user.type(port, "8123");
    const overview = within(screen.getByRole("navigation", { name: "App" })).getByRole("link", {
      name: "Overview",
    });

    await user.click(overview);
    let dialog = within(await screen.findByRole("dialog", { name: "Leave App Settings?" }));
    await user.click(dialog.getByRole("button", { name: "Keep editing" }));
    expect(port).toHaveValue("8123");
    expect(location.pathname).toBe("/apps/app7/settings");

    await user.click(overview);
    dialog = within(await screen.findByRole("dialog", { name: "Leave App Settings?" }));
    await user.click(dialog.getByRole("button", { name: "Discard and leave" }));
    await vi.waitFor(() => expect(overview).toHaveAttribute("aria-current", "page"));
    expect(location.pathname).toBe("/apps/app7");
    await user.click(
      within(screen.getByRole("navigation", { name: "App" })).getByRole("link", {
        name: "Settings",
      }),
    );
    expect(
      within(await screen.findByRole("region", { name: "Port" })).getByRole("textbox", {
        name: "Port",
      }),
    ).toHaveValue(app.port ? String(app.port) : "");
  });

  it("requires resolving a Build draft before saving an Image source that hides Build", async () => {
    const { user } = renderApp("/apps/app7/settings", { api });
    const build = within(await screen.findByRole("region", { name: "Build" }));
    const source = within(screen.getByRole("region", { name: "Source" }));
    await user.type(build.getByLabelText("Dockerfile path"), "services/Dockerfile");
    await user.click(source.getByRole("tab", { name: "Docker image" }));
    await user.type(source.getByLabelText("Image"), "nginx:stable");

    const save = source.getByRole("button", { name: "Save Source" });
    expect(save).toBeDisabled();
    expect(source.getByText(/Save or discard the Build changes/)).toBeVisible();
    await user.click(build.getByRole("button", { name: "Discard changes to Build" }));

    expect(build.getByLabelText("Dockerfile path")).not.toHaveValue("services/Dockerfile");
    expect(save).toBeEnabled();
    expect(source.getByLabelText("Image")).toHaveValue("nginx:stable");
  });

  it("follow the App's saved settings when it changes elsewhere", async () => {
    let current = app;
    let sent: unknown;
    const { user } = renderApp("/apps/app7/settings", {
      api: {
        ...api,
        "GET /api/v1/apps/app7": () => json<App>(current),
        "PUT /api/v1/apps/app7": async (req) => {
          sent = await req.json();
          return json<App>({ ...current, ...(sent as AppSettings) } as App);
        },
      },
    });
    const general = within(await screen.findByRole("region", { name: "General" }));
    const name = general.getByRole("textbox", { name: "Name" });
    expect(name).toHaveValue("shop");

    current = { ...app, name: "store" };
    act(() => focusManager.setFocused(true)); // refetch now, as the next poll would
    act(() => focusManager.setFocused(undefined));

    await vi.waitFor(() => expect(name).toHaveValue("store"));
    await user.click(general.getByRole("button", { name: "Save General" }));
    expect(await general.findByRole("status")).toHaveTextContent("Saved");
    expect(sent).toMatchObject({ name: "store" });
  });
});
