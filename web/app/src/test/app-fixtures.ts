// Fixtures and stubbed endpoints for the Apps pages, typed by the
// generated API types.
import { screen, within } from "@testing-library/react";
import type { NodeCapacity, Deployment, Project } from "@/api/generated/domain";
import type {
  App,
  AppListItem,
  ContainerStats,
  Database,
  GitHubConnection,
  Node,
  NodeListItem,
} from "@/api/generated/httpapi";
import { aDeployment, anApp, aProject, appWithDeployments } from "./fixtures";
import { json, type Api } from "./network";
import { aNode, anAppNode } from "./node-fixtures";
import { renderApp } from "./render";

/** A row of GET /api/v1/apps: anApp, live by default. */
export function anAppListItem(fields: Partial<AppListItem> = {}): AppListItem {
  return {
    ...anApp(),
    latest_deployment: aDeployment(),
    links: [],
    ...fields,
  };
}

/** GET /api/v1/apps answering items. */
export function appsListApi(items: AppListItem[] = []): Api {
  return { "GET /api/v1/apps": () => json<AppListItem[]>(items) };
}

/**
 * What an App's page fetches: the App, its Deployments, newest first, its
 * Project, the Projects (just its own) for the General panel, its live
 * container's usage, and the Node (with no Public IP)
 * for the Domains tab; no Databases, for the Project's page its
 * breadcrumb leads to; and the Node's capacity, with nothing committed,
 * for the Limits panel.
 */
export function appPageApi(
  app: App = anApp(),
  deployments: Deployment[] = [aDeployment()],
  project: Project = aProject({ id: app.project_id }),
): Api {
  return {
    [`GET /api/v1/projects/${project.id}`]: () => json<Project>(project),
    "GET /api/v1/projects": () => json<Project[]>([project]),
    [`GET /api/v1/apps/${app.id}`]: () => json<App>(appWithDeployments(app, deployments)),
    [`GET /api/v1/apps/${app.id}/deployments`]: () => json<Deployment[]>(deployments),
    [`GET /api/v1/apps/${app.id}/stats`]: () =>
      json<ContainerStats>({ memory_used: 100 * 2 ** 20, memory_limit: 256 * 2 ** 20, cpu: 0.125 }),
    "GET /api/v1/node": () => json<Node>(aNode()),
    "GET /api/v1/nodes": () => json<NodeListItem[]>([anAppNode()]),
    "GET /api/v1/databases": () => json<Database[]>([]),
    "GET /api/v1/databases/capacity": () =>
      json<NodeCapacity>({ cpus: 8, memory: 16 * 2 ** 30, committed_memory: 0 }),
    [`GET /api/v1/nodes/${app.node_id}/capacity`]: () =>
      json<NodeCapacity>({ cpus: 8, memory: 16 * 2 ** 30, committed_memory: 0 }),
    // The Settings tab's Source panel reads them; none, so it opens on Git URL.
    "GET /api/v1/github-connections": () => json<GitHubConnection[]>([]),
  };
}

/** What an App's page fetches for an ID no App has: the API's 404s. */
export function unknownAppApi(id: string): Api {
  const notFound = () => json({ error: `app ${id}: not found` }, { status: 404 });
  return {
    [`GET /api/v1/apps/${id}`]: notFound,
    [`GET /api/v1/apps/${id}/deployments`]: notFound,
  };
}

/**
 * Opens app7's page at `path` (one of its tabs) on `api` and clicks
 * `button` in its `region`, which opens a dialog: its Edit env vars.
 */
async function openAppDialog(api: Api, path: string, region: string, button: string) {
  const r = renderApp(path, { api });
  const panel = await screen.findByRole("region", { name: region });
  await r.user.click(within(panel).getByRole("button", { name: button }));
  return { ...r, dialog: screen.getByRole("dialog") };
}

/** app7's Env vars tab with its env editor open. */
export const openEnv = (api: Api) =>
  openAppDialog(api, "/apps/app7/env", "Env vars", "Edit env vars");
