import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Project } from "@/api/generated/domain";
import type { NodeListItem } from "@/api/generated/httpapi";
import { anAppListItem, appPageApi, appsListApi } from "@/test/app-fixtures";
import { aDeployment, aProject } from "@/test/fixtures";
import { json } from "@/test/network";
import { anAppNode, overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString();

const projects = [aProject({ id: "p1", name: "Shop" }), aProject({ id: "p2", name: "storefront" })];
const projectsApi = { "GET /api/v1/projects": () => json<Project[]>(projects) };

const list = () => screen.findByRole("region", { name: "Apps" });

// The App rows of the list, after its header row.
async function rows() {
  const region = await list();
  await within(region).findAllByText(/Shop|storefront/);
  return within(region).getAllByRole("row").slice(1);
}

describe("the Overview's App list", () => {
  it("lists Apps across all Projects with their Domain and latest Deployment attempt", async () => {
    renderApp("/", {
      api: {
        ...overviewApi(),
        ...projectsApi,
        ...appsListApi([
          anAppListItem({
            latest_deployment: aDeployment({ created_at: minutesAgo(12), finished_at: undefined }),
          }),
          anAppListItem({
            id: "app2",
            project_id: "p2",
            name: "api",
            domains: [],
            latest_deployment: aDeployment({
              id: "dep2",
              app_id: "app2",
              created_at: minutesAgo(90),
              finished_at: undefined,
            }),
          }),
        ]),
      },
    });

    const region = await list();
    expect(region).toHaveTextContent("Across all Projects");
    expect(
      within(region).getByRole("columnheader", { name: "Latest Deployment attempt revision" }),
    ).toBeInTheDocument();
    expect(
      within(region).getByRole("columnheader", { name: "Latest attempt time" }),
    ).toBeInTheDocument();
    const [hello, api] = await rows();
    expect(hello).toHaveTextContent("hello");
    expect(hello).toHaveTextContent("hello.example.com");
    expect(hello).toHaveTextContent("Shop");
    expect(hello).toHaveTextContent("main @ 0123456");
    expect(hello).toHaveTextContent("12m ago");
    expect(api).toHaveTextContent("api");
    expect(api).toHaveTextContent("Private");
    expect(api).toHaveTextContent("storefront");
    expect(api).toHaveTextContent("1h ago");
  });

  it("lists failed Apps first, then those in progress, then the rest by newest Deployment", async () => {
    const app = (name: string, status: string, ago: number) =>
      anAppListItem({
        id: name,
        name,
        latest_deployment: aDeployment({
          id: `dep-${name}`,
          app_id: name,
          status: status as "live",
          created_at: minutesAgo(ago),
        }),
      });
    renderApp("/", {
      api: {
        ...overviewApi(),
        ...projectsApi,
        ...appsListApi([
          app("old-live", "live", 300),
          app("new-live", "live", 5),
          app("building", "building", 60),
          anAppListItem({ id: "never", name: "never", latest_deployment: undefined }),
          app("failed", "failed", 200),
          app("mid-live", "superseded", 30),
        ]),
      },
    });

    const names = (await rows()).map((r) => within(r).getAllByRole("link")[0]!.textContent);
    expect(names).toEqual(["failed", "building", "new-live", "mid-live", "old-live", "never"]);
  });

  it("shows a stopped App as Stopped, below failed Apps: stopping isn't trouble", async () => {
    renderApp("/", {
      api: {
        ...overviewApi(),
        ...projectsApi,
        ...appsListApi([
          anAppListItem({
            id: "failed",
            name: "failed",
            latest_deployment: aDeployment({ id: "dep-f", app_id: "failed", status: "failed" }),
          }),
          anAppListItem({
            id: "stopped",
            name: "stopped",
            state: "stopped",
            latest_deployment: aDeployment({
              id: "dep-s",
              app_id: "stopped",
              status: "live",
              created_at: minutesAgo(1),
            }),
          }),
        ]),
        "GET /api/v1/apps/failed/deployments": () => json([]),
      },
    });

    const [failed, stopped] = await rows();
    expect(within(failed!).getAllByRole("link")[0]).toHaveTextContent("failed");
    expect(within(stopped!).getAllByRole("link")[0]).toHaveTextContent("stopped");
    expect(within(stopped!).getByText("Stopped")).toHaveClass("text-muted-foreground");
    expect(stopped).not.toHaveTextContent("Live");
  });

  it("shows a stopped App as Stopped beside its newer failed Deployment, and no trouble", async () => {
    renderApp("/", {
      api: {
        ...overviewApi(),
        ...projectsApi,
        ...appsListApi([
          anAppListItem({
            id: "stopped",
            name: "stopped",
            state: "stopped",
            latest_deployment: aDeployment({
              id: "dep-s",
              app_id: "stopped",
              status: "failed",
              created_at: minutesAgo(1),
            }),
          }),
          anAppListItem({
            id: "building",
            name: "building",
            latest_deployment: aDeployment({
              id: "dep-b",
              app_id: "building",
              status: "building",
              created_at: minutesAgo(5),
            }),
          }),
        ]),
      },
    });

    const [building, stopped] = await rows();
    expect(within(building!).getAllByRole("link")[0]).toHaveTextContent("building");
    expect(within(stopped!).getAllByRole("link")[0]).toHaveTextContent("stopped");
    expect(within(stopped!).getByText("Stopped")).toBeInTheDocument();
    expect(within(stopped!).getByText("New Deployment: failed")).toBeInTheDocument();
  });

  it("caps the preview but finds omitted Apps by name across all Projects", async () => {
    const many = Array.from({ length: 12 }, (_, p) =>
      aProject({ id: `p${p}`, name: `project-${p}` }),
    );
    const apps = many.flatMap((p, i) =>
      [0, 1].map((j) =>
        anAppListItem({
          id: `app-${i}-${j}`,
          project_id: p.id,
          name: j === 0 ? "shared" : `app-${i}-${j}`,
          latest_deployment: aDeployment({ created_at: minutesAgo(i * 2 + j) }),
        }),
      ),
    );
    const { user } = renderApp("/", {
      api: {
        ...overviewApi(),
        ...appsListApi(apps),
        "GET /api/v1/projects": () => json<Project[]>(many),
        "GET /api/v1/nodes": () => json<NodeListItem[]>([anAppNode()]),
      },
    });

    const region = await list();
    await within(region).findAllByText(/project-0/);
    expect(within(region).getAllByRole("row").slice(1)).toHaveLength(8);
    expect(region).toHaveTextContent("Showing 8 of 24 Apps");
    expect(within(region).queryByRole("link", { name: "app-11-1" })).not.toBeInTheDocument();

    const search = within(region).getByRole("searchbox", { name: "Find App by name" });
    search.focus();
    await user.keyboard("APP-11-1");
    const omitted = within(region).getByRole("link", { name: "app-11-1" });
    expect(omitted).toHaveAttribute("href", "/apps/app-11-1");
    expect(omitted.closest("tr")).toHaveTextContent("project-11");

    await user.clear(search);
    await user.type(search, "shared");
    expect(within(region).getAllByRole("link", { name: "shared" })).toHaveLength(8);
    await user.click(within(region).getByRole("button", { name: "Next matches" }));
    expect(within(region).getAllByRole("link", { name: "shared" })).toHaveLength(4);
    expect(within(region).getByRole("row", { name: /shared.*project-11/ })).toBeVisible();

    await user.clear(search);
    await user.type(search, "not-an-app");
    expect(within(region).getByText("No Apps match that name.")).toBeVisible();
    await user.click(within(region).getByRole("link", { name: "All Projects" }));
    expect(await screen.findByRole("heading", { level: 1, name: "Projects" })).toBeInTheDocument();
  });

  it.each([
    { state: "name unavailable", answer: () => json({ error: "Offline" }, { status: 500 }) },
    { state: "not found", answer: () => json<Project[]>([]) },
  ])("identifies Projects while loading and when $state", async ({ state, answer }) => {
    const { promise, resolve } = Promise.withResolvers<Response>();
    renderApp("/", {
      api: {
        ...overviewApi(),
        ...appsListApi([
          anAppListItem({ id: "app1", name: "shared", project_id: "p1" }),
          anAppListItem({ id: "app2", name: "shared", project_id: "p2" }),
        ]),
        "GET /api/v1/projects": () => promise,
      },
    });

    const region = within(await list());
    expect(await region.findByRole("cell", { name: "Project p1 (loading name…)" })).toBeVisible();
    resolve(answer());
    expect(await region.findByRole("cell", { name: `Project p1 (${state})` })).toBeVisible();
    expect(region.getByRole("cell", { name: `Project p2 (${state})` })).toBeVisible();
  });

  it("links to Projects to add the first App", async () => {
    const { user } = renderApp("/", {
      api: {
        ...overviewApi(),
        "GET /api/v1/projects": () => json<Project[]>([]),
        "GET /api/v1/nodes": () => json<NodeListItem[]>([anAppNode()]),
      },
    });

    const region = within(await list());
    expect(await region.findByText("No Apps yet.")).toBeVisible();
    await user.click(region.getByRole("link", { name: "Go to Projects" }));
    expect(await screen.findByRole("button", { name: "New Project" })).toBeVisible();
  });

  it("opens an App from its row", async () => {
    const { user } = renderApp("/", {
      api: { ...overviewApi(), ...projectsApi, ...appsListApi([anAppListItem()]), ...appPageApi() },
    });

    const [row] = await rows();
    await user.click(within(row!).getByRole("link", { name: "hello" }));
    expect(await screen.findByRole("heading", { level: 1, name: "hello" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/apps/app1");
  });
});

describe("the Overview's Node health panel", () => {
  it("sits above the App list, with no Docker tabs on the Overview", async () => {
    renderApp("/", {
      api: { ...overviewApi(), ...projectsApi, ...appsListApi([anAppListItem()]) },
    });

    const health = await screen.findByRole("region", { name: "Node health" });
    expect(within(health).getByRole("heading", { name: "Node health" })).toBeInTheDocument();
    expect(within(health).getByText("last 10 minutes")).toBeInTheDocument();
    const follows = (a: Element, b: Element) =>
      Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
    expect(follows(health, await list())).toBe(true);
    expect(screen.queryByRole("tablist")).not.toBeInTheDocument();
  });
});
