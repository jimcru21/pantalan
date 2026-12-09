// Stubbed endpoints for the Projects pages, typed by the generated API
// types.
import { screen } from "@testing-library/react";
import type { Project } from "@/api/generated/domain";
import type { AppListItem } from "@/api/generated/httpapi";
import { aProject } from "./fixtures";
import { json, type Api } from "./network";
import { renderApp } from "./render";

/** What the Projects page fetches: the Projects and the Apps list. */
export function projectsListApi(projects: Project[] = [], apps: AppListItem[] = []): Api {
  return {
    "GET /api/v1/projects": () => json<Project[]>(projects),
    "GET /api/v1/apps": () => json<AppListItem[]>(apps),
  };
}

/** What a Project's page fetches: the Project and the Apps list. */
export function projectPageApi(project: Project = aProject(), apps: AppListItem[] = []): Api {
  return {
    [`GET /api/v1/projects/${project.id}`]: () => json<Project>(project),
    "GET /api/v1/apps": () => json<AppListItem[]>(apps),
  };
}

/** Project p1's page, with no Apps, and New App clicked: dialog is the New App dialog, open. */
export async function openNewApp(api: Api) {
  const r = renderApp("/projects/p1", { api: { ...projectPageApi(aProject(), []), ...api } });
  await r.user.click(await screen.findByRole("button", { name: "New App" }));
  return { ...r, dialog: screen.getByRole("dialog", { name: "New App" }) };
}
