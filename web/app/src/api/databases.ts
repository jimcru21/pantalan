// The Databases API as TanStack queries and mutations. A refused create
// fails with an ApiError whose `field` names the setting it's about.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { retryUnlessAnswered } from "@/api/apps";
import { request } from "@/api/client";
import { DatabaseStarting } from "@/api/generated/domain";
import type {
  Database,
  DatabaseCapacity,
  DatabaseConnection,
  DatabaseSettings,
} from "@/api/generated/httpapi";
import { databasePaths } from "@/api/paths";

export const databaseKeys = {
  all: ["databases"] as const,
  project: (projectId: string) => ["databases", "project", projectId] as const,
  connection: (id: string) => ["databases", id, "connection"] as const,
  capacity: ["databases", "capacity"] as const,
};

/**
 * A Project's Databases, polled every 5 s like the Apps list, and every
 * 2 s while one is starting, so it turns running or failed on screen.
 */
export function useProjectDatabases(projectId: string) {
  return useQuery({
    queryKey: databaseKeys.project(projectId),
    queryFn: () =>
      request<Database[]>(`${databasePaths.databases}?project_id=${encodeURIComponent(projectId)}`),
    retry: false,
    refetchInterval: (query) =>
      query.state.data?.some((db) => db.state === DatabaseStarting) ? 2_000 : 5_000,
  });
}

/** The one answer holding the Database's password: it and the connection URL. */
export function useDatabaseConnection(id: string) {
  return useQuery({
    queryKey: databaseKeys.connection(id),
    queryFn: () => request<DatabaseConnection>(databasePaths.connection(id)),
    retry: retryUnlessAnswered,
  });
}

/** The Node's CPUs and memory, and the memory all Databases' Sizes add up to. */
export function useDatabaseCapacity() {
  return useQuery({
    queryKey: databaseKeys.capacity,
    queryFn: () => request<DatabaseCapacity>(databasePaths.capacity),
    retry: retryUnlessAnswered,
  });
}

/** POST /api/v1/databases. Resolves to the new Database, which starts on its own. */
export function useCreateDatabase() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (settings: DatabaseSettings) =>
      request<Database>(databasePaths.databases, { method: "POST", json: settings }),
    onSuccess: () => void client.invalidateQueries({ queryKey: databaseKeys.all }),
  });
}
