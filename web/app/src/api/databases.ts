// The Databases API as TanStack queries and mutations. A refused create
// fails with an ApiError whose `field` names the setting it's about.
import { type QueryClient, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { retryUnlessAnswered, useApps } from "@/api/apps";
import { request } from "@/api/client";
import { BackupRunning, DatabaseStarting, type Backup } from "@/api/generated/domain";
import type {
  BackupSchedule,
  ContainerStats,
  Database,
  DatabaseConnection,
  DatabasePassword,
  DatabaseS3RestoreRequest,
  DatabaseSettings,
  DatabaseSize,
  DatabaseStorage,
  DatabaseUsage,
} from "@/api/generated/httpapi";
import { nodeCapacityKey } from "@/api/nodes";
import { databasePaths } from "@/api/paths";
import { useKeptError } from "@/api/read";
import type { StateAction } from "@/components/state-buttons";

export const databaseKeys = {
  all: ["databases"] as const,
  project: (projectId: string) => ["databases", "project", projectId] as const,
  one: (id: string) => ["databases", id] as const,
  connection: (id: string) => ["databases", id, "connection"] as const,
  storage: (id: string) => ["databases", id, "storage"] as const,
  stats: (id: string) => ["databases", id, "stats"] as const,
  backups: (id: string) => ["databases", id, "backups"] as const,
};

/**
 * A Project's Databases, polled every 5 s like the Apps list, and every
 * 2 s while one is starting, so it turns running or failed on screen.
 */
export function useProjectDatabases(projectId: string) {
  return useKeptError(
    useQuery({
      queryKey: databaseKeys.project(projectId),
      queryFn: () =>
        request<Database[]>(
          `${databasePaths.databases}?project_id=${encodeURIComponent(projectId)}`,
        ),
      retry: false,
      refetchInterval: (query) =>
        query.state.data?.some((db) => db.state === DatabaseStarting) ? 2_000 : 5_000,
    }),
  );
}

/**
 * One Database, by ID. An unknown ID fails at once with a 404
 * (isNotFound). Polled like the list, so its state moves on screen. No
 * retries: the next poll is the retry.
 */
export function useDatabase(id: string) {
  const client = useQueryClient();
  // From a Project's Databases list already read, so the page has its name at once.
  const listed = () =>
    client
      .getQueryCache()
      .findAll({ queryKey: ["databases", "project"] })
      .find((q) => (q.state.data as Database[] | undefined)?.some((db) => db.id === id));
  const query = useQuery({
    queryKey: databaseKeys.one(id),
    initialData: () => (listed()?.state.data as Database[] | undefined)?.find((db) => db.id === id),
    initialDataUpdatedAt: () => listed()?.state.dataUpdatedAt,
    queryFn: () => request<Database>(databasePaths.database(id)),
    retry: false,
    refetchInterval: (query) =>
      query.state.data?.state === DatabaseStarting || query.state.data?.activity ? 2_000 : 5_000,
  });
  return useKeptError(query);
}

/** The Database's Backups, newest first: every 2 s while one runs. */
export function useDatabaseBackups(id: string, enabled = true) {
  return useQuery({
    queryKey: databaseKeys.backups(id),
    queryFn: () => request<Backup[]>(databasePaths.backups(id)),
    enabled,
    retry: false,
    refetchInterval: (query) =>
      query.state.data?.some((b) => b.state === BackupRunning) ? 2_000 : 10_000,
  });
}

/** POST a Backup now. It runs on; the Database shows it as its activity. */
export function useBackUpNow(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<Backup>(databasePaths.backups(id), { method: "POST" }),
    onSuccess: () => void client.invalidateQueries({ queryKey: databaseKeys.one(id) }),
  });
}

/** PUT the daily Backup switch and keep-last number. Resolves to the Database so set. */
export function useSetBackupSchedule(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: BackupSchedule) =>
      request<Database>(databasePaths.backupSchedule(id), { method: "PUT", json: body }),
    onSuccess: (db) => {
      client.setQueryData(databaseKeys.one(id), db);
      void client.invalidateQueries({ queryKey: databaseKeys.all });
    },
  });
}

/**
 * POST a restore of one of the Database's Backups. It runs on, after a
 * "Before restore" Backup; the Database shows it as its activity and,
 * should it fail, why as its restore_error.
 */
export function useRestoreBackup(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (backupId: string) =>
      request<Database>(databasePaths.restore(id, backupId), { method: "POST" }),
    onSuccess: () => void client.invalidateQueries({ queryKey: databaseKeys.one(id) }),
  });
}

/** Restore from S3 without putting read credentials in a mutation cache. */
export async function restoreDatabaseFromS3(
  client: QueryClient,
  id: string,
  body: DatabaseS3RestoreRequest,
) {
  const database = await request<Database>(databasePaths.restoreS3(id), {
    method: "POST",
    json: body,
  });
  void client.invalidateQueries({ queryKey: databaseKeys.one(id) });
  return database;
}

/** DELETE one of the Database's Backups, and its file. */
export function useDeleteBackup(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (backupId: string) =>
      request<void>(databasePaths.backup(id, backupId), { method: "DELETE" }),
    onSuccess: () => void client.invalidateQueries({ queryKey: databaseKeys.backups(id) }),
  });
}

/** How many bytes the Database's data takes: slow to read, so once a minute. */
export function useDatabaseStorage(id: string) {
  return useQuery({
    queryKey: databaseKeys.storage(id),
    queryFn: () => request<DatabaseStorage>(databasePaths.storage(id)),
    retry: retryUnlessAnswered,
    refetchInterval: 60_000,
  });
}

/**
 * The running Database's memory and CPU, every 5 s like the Node's
 * containers. Not fetched while `enabled` is false.
 */
export function useDatabaseStats(id: string, enabled: boolean) {
  return useQuery({
    queryKey: databaseKeys.stats(id),
    queryFn: () => request<ContainerStats>(databasePaths.stats(id)),
    retry: false,
    refetchInterval: 5_000,
    enabled,
  });
}

/** The Database's Usage history over range, every minute, as an App's (useAppUsage). */
export function useDatabaseUsage(id: string, range: string) {
  return useQuery({
    queryKey: [...databaseKeys.one(id), "usage", range],
    queryFn: () => request<DatabaseUsage>(databasePaths.usage(id, range)),
    retry: retryUnlessAnswered,
    refetchInterval: 60_000,
  });
}

/** DELETE the notice that the Database ran out of memory. */
export function useDismissOutOfMemory(id: string) {
  return useDismiss(id, databasePaths.outOfMemory(id));
}

/** DELETE why the Database's last restore failed. */
export function useDismissRestoreError(id: string) {
  return useDismiss(id, databasePaths.restoreError(id));
}

function useDismiss(id: string, path: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<void>(path, { method: "DELETE" }),
    onSuccess: () => void client.invalidateQueries({ queryKey: databaseKeys.one(id) }),
  });
}

/**
 * The one answer holding the Database's password: it and the connection
 * URL. Not fetched while `enabled` is false.
 */
export function useDatabaseConnection(id: string, enabled = true) {
  return useQuery({
    queryKey: databaseKeys.connection(id),
    queryFn: () => request<DatabaseConnection>(databasePaths.connection(id)),
    retry: retryUnlessAnswered,
    enabled,
  });
}

/**
 * The Database's connection, fetched once per call to mutate: for a click
 * that needs the password then, not before.
 */
export function useFetchDatabaseConnection() {
  return useMutation({
    mutationFn: (db: Database) => request<DatabaseConnection>(databasePaths.connection(db.id)),
  });
}

/**
 * POST a new password for the running Database. The engine takes it,
 * then the connection answers it; Apps' env vars are left as they are.
 */
export function useChangePassword(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: DatabasePassword) =>
      request<void>(databasePaths.password(id), { method: "POST", json: body }),
    onSuccess: () => void client.invalidateQueries({ queryKey: databaseKeys.connection(id) }),
  });
}

/**
 * PUT another Size. Resolves to the Database starting again in a new
 * container at it, or still stopped.
 */
export function useChangeSize(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: DatabaseSize) =>
      request<Database>(databasePaths.size(id), { method: "PUT", json: body }),
    onSuccess: (db) => {
      client.setQueryData(databaseKeys.one(id), db);
      void client.invalidateQueries({ queryKey: databaseKeys.all });
      void client.invalidateQueries({ queryKey: nodeCapacityKey(db.node_id) });
    },
  });
}

/** The Apps of the Database's Project whose env vars address it (ADR 0007); undefined while loading. */
export function useLinkedApps(db: Database) {
  return useApps().data?.filter((a) => a.project_id === db.project_id && a.links.includes(db.id));
}

/** POST stop, start or restart. Resolves to the Database as the action left it. */
export function useDatabaseAction(id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (action: StateAction) =>
      request<Database>(databasePaths.action(id, action), { method: "POST" }),
    onSuccess: (db) => {
      client.setQueryData(databaseKeys.one(id), db);
      void client.invalidateQueries({ queryKey: databaseKeys.all });
    },
  });
}

/**
 * DELETE /api/v1/databases/{id}: removes the Database, its container and
 * its data. The caller leaves the Database's page, then drops its queries
 * with forgetDatabase.
 */
export function useDeleteDatabase(id: string) {
  return useMutation({
    mutationFn: () => request<void>(databasePaths.database(id), { method: "DELETE" }),
  });
}

/** Drops a deleted Database's queries, and refreshes the lists it was in. */
export function forgetDatabase(client: QueryClient, id: string) {
  const db = client.getQueryData<Database>(databaseKeys.one(id));
  client.removeQueries({ queryKey: databaseKeys.one(id) });
  void client.invalidateQueries({ queryKey: databaseKeys.all });
  if (db) void client.invalidateQueries({ queryKey: nodeCapacityKey(db.node_id) });
}

/** POST /api/v1/databases. Resolves to the new Database, which starts on its own. */
export function useCreateDatabase() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (settings: DatabaseSettings) =>
      request<Database>(databasePaths.databases, { method: "POST", json: settings }),
    onSuccess: (db) => {
      void client.invalidateQueries({ queryKey: databaseKeys.all });
      void client.invalidateQueries({ queryKey: nodeCapacityKey(db.node_id) });
    },
  });
}
