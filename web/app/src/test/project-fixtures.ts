// Stubbed endpoints for the Projects pages, typed by the generated API
// types.
import type { Project } from "@/api/generated/domain";
import type { AppListItem } from "@/api/generated/httpapi";
import { aProject } from "./fixtures";
import { json, type Api } from "./network";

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
