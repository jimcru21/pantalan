// The Apps API (GET /api/v1/apps and an App's own routes), as TanStack
// queries. Apps are addressed by ID: names aren't unique.
import {
  matchQuery,
  type QueryClient,
  type QueryFilters,
  replaceEqualDeep,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { ApiError, request } from "@/api/client";
import {
  type AppState,
  AppStateRunning,
  AppStateStopped,
  CertificatePending,
  type Deployment,
  DeploymentBuilding,
  DeploymentCancelled,
  DeploymentFailed,
  DeploymentQueued,
  DeploymentStarting,
  DeploymentSuperseded,
} from "@/api/generated/domain";
import type { App, AppListItem, AppUsage, ContainerStats } from "@/api/generated/httpapi";
import { appPaths } from "@/api/paths";
import { useKeptError } from "@/api/read";

const deploymentsKey = (appId: string) => ["apps", appId, "deployments"] as const;

/** Query keys, so mutations can invalidate what they change. */
export const appKeys = {
  list: ["apps"] as const,
  app: (appId: string) => ["apps", appId] as const,
  deployments: deploymentsKey,
  deployment: (appId: string, id: string) => [...deploymentsKey(appId), id] as const,
  volumes: (appId: string) => ["apps", appId, "volumes"] as const,
  stats: (appId: string) => ["apps", appId, "stats"] as const,
};

/** True for the API's 404: no App (or Deployment) has that ID. */
export function isNotFound(err: unknown): boolean {
  return err instanceof ApiError && err.status === 404;
}

/**
 * The Apps list with each App's latest Deployment, every 5 s so the Admin
 * can watch Deployments finish. The interval pauses while the browser tab
 * is hidden and catches up when it's shown again (TanStack's focus
 * handling). No retries: the next poll is the retry. `poll: false` reads
 * it once, for a page that never polls (the env editor).
 */
export function useApps({ poll = true } = {}) {
  return useKeptError(
    useQuery({
      queryKey: appKeys.list,
      queryFn: ({ signal }) => request<AppListItem[]>(appPaths.apps, { signal }),
      refetchInterval: poll && 5_000,
      retry: false,
    }),
  );
}

/**
 * Retries once, and only what may pass next time: a network error or a
 * 5xx. A 4xx (an unknown ID, a signed-out session) answers the same again.
 * Once, so a page says soon that Pantalan can't be reached. The default
 * `retry` of a read; a polled one has none: the next poll is the retry.
 */
export function retryUnlessAnswered(failures: number, err: Error): boolean {
  if (err instanceof ApiError && err.status < 500) return false;
  return failures < 1;
}

export function appPollMs(app: App | undefined, fastPoll = true): number {
  if (fastPoll && app?.deployment_summary?.active.length) return statusPollMs;
  if (fastPoll && app?.domains.some((d) => d.certificate.status === CertificatePending))
    return 3_000;
  return 5_000;
}

// Detail keeps the ordinary App refresh; its selected Deployment has its own fast poll.
export function useApp(appId: string, { fastPoll = true } = {}) {
  const client = useQueryClient();
  const query = useQuery({
    queryKey: appKeys.app(appId),
    // From the Apps list while it's read, so the page has its name at once.
    initialData: () =>
      client.getQueryData<AppListItem[]>(appKeys.list)?.find((a) => a.id === appId),
    initialDataUpdatedAt: () => client.getQueryState(appKeys.list)?.dataUpdatedAt,
    queryFn: async ({ signal }) => {
      const result = await request<App>(appPaths.app(appId), { signal });
      if (signal.aborted) return result;
      const before = client.getQueryData<App>(appKeys.app(appId))?.deployment_summary;
      const after = replaceEqualDeep(before, result.deployment_summary);
      if (before && after && before !== after) {
        const active = new Set(after.active.map((d) => d.id));
        const liveChanged = before.live?.id !== after.live?.id;
        if (liveChanged || before.active.some((d) => !active.has(d.id))) {
          refreshAppDeployments(client, appId, { fromApp: true });
        } else {
          void refreshQueries(client, { queryKey: appKeys.deployments(appId), exact: true });
        }
        if (liveChanged) {
          void client.invalidateQueries({ queryKey: appKeys.stats(appId), exact: true });
        }
      }
      return result;
    },
    retry: false,
    refetchInterval: (query) => appPollMs(query.state.data, fastPoll),
  });
  return useKeptError(query);
}

// Refresh the observers affected by a Deployment action or completion, without
// fetching inactive history. Skip the observer that already saw the change.
export function refreshAppDeployments(
  client: QueryClient,
  appId: string,
  { fromApp = false, deploymentId }: { fromApp?: boolean; deploymentId?: string } = {},
) {
  if (!fromApp) void refreshQueries(client, { queryKey: appKeys.app(appId), exact: true });
  void refreshQueries(client, { queryKey: appKeys.list, exact: true });
  const selected = deploymentId && appKeys.deployment(appId, deploymentId);
  void refreshQueries(client, {
    queryKey: appKeys.deployments(appId),
    predicate: (query) => !selected || !matchQuery({ queryKey: selected, exact: true }, query),
  });
}

async function refreshQueries(client: QueryClient, filters: QueryFilters) {
  // Invalidation alone reuses an in-flight first read, even if it predates the change.
  await client.cancelQueries(filters);
  await client.invalidateQueries(filters);
}

// Full history is observed only on the Deployments tab, not used as current state.
export function useDeployments(appId: string) {
  return useQuery({
    queryKey: appKeys.deployments(appId),
    queryFn: ({ signal }) => request<Deployment[]>(appPaths.deployments(appId), { signal }),
    retry: retryUnlessAnswered,
  });
}

/**
 * The memory and CPU of the App's live container, every 5 s like the
 * Node's containers. Not fetched while `enabled` is false.
 */
export function useAppStats(appId: string, enabled: boolean) {
  return useQuery({
    queryKey: appKeys.stats(appId),
    queryFn: () => request<ContainerStats>(appPaths.stats(appId)),
    retry: false,
    refetchInterval: 5_000,
    enabled,
  });
}

/**
 * The App's Usage history over range, every minute, as it is recorded;
 * TanStack pauses the interval while the browser tab is hidden.
 */
export function useAppUsage(appId: string, range: string) {
  return useQuery({
    queryKey: [...appKeys.app(appId), "usage", range],
    queryFn: () => request<AppUsage>(appPaths.usage(appId, range)),
    retry: retryUnlessAnswered,
    refetchInterval: 60_000,
  });
}

/** How often a Deployment on its way is polled for its status. */
export const statusPollMs = 2_000;

/** True for a Deployment on its way: queued, building or starting. */
export function isInProgress(status: Deployment["status"]): boolean {
  return (
    status === DeploymentQueued || status === DeploymentBuilding || status === DeploymentStarting
  );
}

/**
 * An earlier Deployment, which the App can go back to: one that was
 * replaced, failed or cancelled, and resolved a commit to deploy again.
 * Not the live one (it's serving already), nor one still on its way.
 */
export function isEarlier(d: Deployment): boolean {
  return (
    (d.status === DeploymentSuperseded ||
      d.status === DeploymentFailed ||
      d.status === DeploymentCancelled) &&
    d.commit !== ""
  );
}

/** Whether an App in state has a live Deployment: it runs, or the Admin stopped it. */
export function hasLiveDeployment(state: AppState): boolean {
  return state === AppStateRunning || state === AppStateStopped;
}

/**
 * Where an App goes in a list, trouble first: its latest Deployment
 * failed (0), then on its way (1), then the rest, never deployed and
 * stopped (2).
 */
export function troubleRank(app: AppListItem): number {
  if (app.state === AppStateStopped) return 2;
  const status = app.latest_deployment?.status;
  return status === DeploymentFailed ? 0 : status && isInProgress(status) ? 1 : 2;
}
