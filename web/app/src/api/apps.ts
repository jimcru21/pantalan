// The Apps API (GET /api/v1/apps and an App's own routes), as TanStack
// queries. Apps are addressed by ID: names aren't unique.
import { useQuery } from "@tanstack/react-query";
import { ApiError, request } from "@/api/client";
import {
  AppStopped,
  CertificatePending,
  type Deployment,
  DeploymentBuilding,
  DeploymentFailed,
  DeploymentLive,
  DeploymentQueued,
  DeploymentStarting,
  DeploymentSuperseded,
} from "@/api/generated/domain";
import type { App, AppListItem, ContainerStats } from "@/api/generated/httpapi";
import { appPaths } from "@/api/paths";

/** Query keys, so mutations can invalidate what they change. */
export const appKeys = {
  list: ["apps"] as const,
  app: (appId: string) => ["apps", appId] as const,
  deployments: (appId: string) => ["apps", appId, "deployments"] as const,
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
  return useQuery({
    queryKey: appKeys.list,
    queryFn: () => request<AppListItem[]>(appPaths.apps),
    refetchInterval: poll && 5_000,
    retry: false,
  });
}

/**
 * Retries only what may pass next time: a network error or a 5xx. A 4xx
 * (an unknown ID, a signed-out session) answers the same again. For the
 * `retry` of a query that reads by ID.
 */
export function retryUnlessAnswered(failures: number, err: Error): boolean {
  if (err instanceof ApiError && err.status < 500) return false;
  return failures < 3;
}

/**
 * One App, by ID. An unknown ID fails at once with a 404 (isNotFound).
 * Polled every 3 s while a Domain's Certificate is pending, so it turns
 * issued or failed on screen.
 */
export function useApp(appId: string) {
  return useQuery({
    queryKey: appKeys.app(appId),
    queryFn: () => request<App>(appPaths.app(appId)),
    retry: retryUnlessAnswered,
    refetchInterval: (query) =>
      query.state.data?.domains.some((d) => d.certificate.status === CertificatePending)
        ? 3_000
        : false,
  });
}

/**
 * An App's Deployments, newest first. Polled every 2 s while any of them is
 * on its way (queued, building or starting), so status moves on screen;
 * once all are final the polling stops.
 */
export function useDeployments(appId: string) {
  return useQuery({
    queryKey: appKeys.deployments(appId),
    queryFn: () => request<Deployment[]>(appPaths.deployments(appId)),
    retry: retryUnlessAnswered,
    refetchInterval: (query) =>
      query.state.data?.some((d) => isInProgress(d.status)) ? statusPollMs : false,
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
    retry: retryUnlessAnswered,
    refetchInterval: 5_000,
    enabled,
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
 * replaced or failed, and resolved a commit to deploy again. Not the live
 * one (it's serving already), nor one still on its way.
 */
export function isEarlier(d: Deployment): boolean {
  return (d.status === DeploymentSuperseded || d.status === DeploymentFailed) && d.commit !== "";
}

/** The App's live Deployment, the one serving it, among its Deployments. */
export function liveOf(deployments: Deployment[] | undefined): Deployment | undefined {
  return deployments?.find((d) => d.status === DeploymentLive);
}

/**
 * Whether the Admin stopped the App: shown Stopped, and no trouble,
 * whatever a newer Deployment of it is doing. A run state only means
 * something while the App has a live Deployment, and a stopped one always
 * has: it's recorded only while one is live, and the next one going live
 * records the App running. So a list row, whose latest Deployment can't
 * say whether one is live, needs nothing more.
 */
export function isStopped(app: App): boolean {
  return app.run_state === AppStopped;
}

/**
 * Where an App goes in a list, trouble first: its latest Deployment
 * failed (0), then on its way (1), then the rest, never deployed and
 * stopped (2).
 */
export function troubleRank(app: AppListItem): number {
  if (isStopped(app)) return 2;
  const status = app.latest_deployment?.status;
  return status === DeploymentFailed ? 0 : status && isInProgress(status) ? 1 : 2;
}
