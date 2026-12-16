// Projects: the list, one Project, and creating, renaming and deleting
// one, as TanStack queries and mutations. A refused create or rename fails
// with an ApiError whose `field` is "name".
import { type QueryClient, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { retryUnlessAnswered } from "@/api/apps";
import { request } from "@/api/client";
import type { Project } from "@/api/generated/domain";
import type { NewProject, ProjectSettings } from "@/api/generated/httpapi";
import { projectPaths } from "@/api/paths";

export const projectKeys = {
  list: ["projects"] as const,
  project: (projectId: string) => ["projects", projectId] as const,
};

export function useProjects({ enabled = true }: { enabled?: boolean } = {}) {
  return useQuery({
    enabled,
    queryKey: projectKeys.list,
    queryFn: () => request<Project[]>(projectPaths.projects),
  });
}

/**
 * Names a Project by ID from the Projects list, asked for only when
 * enabled; "…" until the list is read, "" if it hasn't the Project.
 */
export function useProjectName({ enabled = true }: { enabled?: boolean } = {}) {
  const { data } = useProjects({ enabled });
  // "…" while the list loads.
  return (id: string) => (data ? (data.find((p) => p.id === id)?.name ?? "") : "…");
}

/**
 * One Project, by ID. An unknown ID fails at once with a 404 (isNotFound).
 * An empty ID asks nothing, until it's known.
 */
export function useProject(projectId: string) {
  const client = useQueryClient();
  return useQuery({
    enabled: projectId !== "",
    queryKey: projectKeys.project(projectId),
    // From the Projects list while it's read, so a page has its name at once.
    initialData: () =>
      client.getQueryData<Project[]>(projectKeys.list)?.find((p) => p.id === projectId),
    initialDataUpdatedAt: () => client.getQueryState(projectKeys.list)?.dataUpdatedAt,
    queryFn: () => request<Project>(projectPaths.project(projectId)),
    retry: retryUnlessAnswered,
  });
}

// Caches the Project a create or rename answered, and refreshes the list.
function saved(client: QueryClient) {
  return (project: Project) => {
    client.setQueryData(projectKeys.project(project.id), project);
    void client.invalidateQueries({ queryKey: projectKeys.list, exact: true });
  };
}

/**
 * POST /api/v1/projects, on the App Node with ID nodeId, "" for the Node
 * Pantalan is installed on. Resolves to the new Project.
 */
export function useCreateProject(nodeId = "") {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (name: string) =>
      request<Project>(projectPaths.projects, {
        method: "POST",
        json: (nodeId ? { name, node_id: nodeId } : { name }) satisfies NewProject,
      }),
    onSuccess: saved(client),
  });
}

/**
 * PUT /api/v1/projects/{id}: renames the Project, sending its current
 * Upload limit, uploadLimitMB, along so that it is kept.
 */
export function useRenameProject(projectId: string, uploadLimitMB: number) {
  return useSaveSettings(projectId, (name: string) => ({ name, upload_limit_mb: uploadLimitMB }));
}

/**
 * PUT /api/v1/projects/{id}: sets the Project's Upload limit, in MB,
 * sending its current name along so that it is kept. A refused limit
 * fails with an ApiError whose `field` is "upload_limit_mb".
 */
export function useSetUploadLimit(projectId: string, name: string) {
  return useSaveSettings(projectId, (uploadLimitMB: number) => ({
    name,
    upload_limit_mb: uploadLimitMB,
  }));
}

// PUT replaces both settings, so each change sends the other's current value.
function useSaveSettings<V>(projectId: string, settings: (value: V) => ProjectSettings) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (value: V) =>
      request<Project>(projectPaths.project(projectId), { method: "PUT", json: settings(value) }),
    onSuccess: saved(client),
  });
}

/**
 * DELETE /api/v1/projects/{id}. Refused with a 409 while the Project has
 * Apps. On success the Project is gone from the cached list; the caller
 * leaves its page, then drops its query with forgetProject.
 */
export function useDeleteProject(projectId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<void>(projectPaths.project(projectId), { method: "DELETE" }),
    onSuccess: () => {
      client.setQueryData<Project[]>(projectKeys.list, (projects) =>
        projects?.filter((p) => p.id !== projectId),
      );
      void client.invalidateQueries({ queryKey: projectKeys.list, exact: true });
    },
  });
}

export function forgetProject(client: QueryClient, projectId: string) {
  client.removeQueries({ queryKey: projectKeys.project(projectId) });
}
