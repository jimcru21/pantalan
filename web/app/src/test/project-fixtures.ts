// Stubbed endpoints for the Projects pages, typed by the generated API
// types.
import { screen } from "@testing-library/react";
import type { NodeCapacity, Project } from "@/api/generated/domain";
import type { AppListItem, Database, NodeListItem } from "@/api/generated/httpapi";
import { aProject } from "./fixtures";
import { anAppNode } from "./node-fixtures";
import { json, type Api } from "./network";
import { renderApp } from "./render";

/** Clicks the Project page's Add, then one of its choices. */
export async function openAddChoice(user: ReturnType<typeof renderApp>["user"], choice: string) {
  // The first Project navigation loads a lazy route on a busy CI runner.
  await user.click(await screen.findByRole("button", { name: "Add" }, { timeout: 3000 }));
  await user.click(screen.getByRole("button", { name: choice }));
}

/**
 * What the Projects page fetches: the Projects, the Apps list and the
 * Nodes, of which only the Node Pantalan is installed on runs Apps.
 */
export function projectsListApi(projects: Project[] = [], apps: AppListItem[] = []): Api {
  return {
    "GET /api/v1/projects": () => json<Project[]>(projects),
    "GET /api/v1/apps": () => json<AppListItem[]>(apps),
    "GET /api/v1/nodes": () => json<NodeListItem[]>([anAppNode()]),
  };
}

/**
 * What a Project's page fetches: the Project, the Apps list, its
 * Databases and the Nodes, and for New Database, a Node with room for
 * every Size.
 */
export function projectPageApi(
  project: Project = aProject(),
  apps: AppListItem[] = [],
  databases: Database[] = [],
): Api {
  return {
    [`GET /api/v1/projects/${project.id}`]: () => json<Project>(project),
    [`GET /api/v1/projects/${project.id}/template-setups`]: () => json([]),
    "GET /api/v1/apps": () => json<AppListItem[]>(apps),
    "GET /api/v1/databases": () => json<Database[]>(databases),
    "GET /api/v1/nodes": () => json<NodeListItem[]>([anAppNode()]),
    "GET /api/v1/nodes/node/capacity": () =>
      json<NodeCapacity>({ cpus: 8, memory: 16 * 2 ** 30, committed_memory: 0 }),
  };
}

/** Project p1's page, with no Apps, and Add, GitHub repository clicked: dialog is the New App dialog, open. */
export async function openNewApp(api: Api) {
  const r = renderApp("/projects/p1", { api: { ...projectPageApi(aProject(), []), ...api } });
  await openAddChoice(r.user, "GitHub repository");
  return { ...r, dialog: screen.getByRole("dialog", { name: "New App" }) };
}
