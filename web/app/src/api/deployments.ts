// Deploying an App, and one Deployment by its App and ID.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import {
  BuildImage,
  type Deployment,
  DeploymentBuilding,
  DeploymentLive,
  DeploymentQueued,
  DeploymentSuperseded,
} from "@/api/generated/domain";
import {
  appKeys,
  isInProgress,
  refreshAppDeployments,
  retryUnlessAnswered,
  statusPollMs,
} from "@/api/apps";
import { appPaths } from "@/api/paths";

/**
 * One of an App's Deployments, by ID. Polled every 2 s while it's queued,
 * building or starting; the polling stops once it's live, failed,
 * superseded or cancelled. An unknown ID (or another App's Deployment)
 * fails at once with a 404 (isNotFound).
 */
export function useDeployment(appId: string, id: string) {
  const client = useQueryClient();
  const key = appKeys.deployment(appId, id);
  return useQuery({
    queryKey: key,
    queryFn: async ({ signal }) => {
      const result = await request<Deployment>(appPaths.deployment(appId, id), { signal });
      if (!signal.aborted && !isInProgress(result.status)) {
        const before = client.getQueryData<Deployment>(key);
        if (before && isInProgress(before.status)) {
          refreshAppDeployments(client, appId, { deploymentId: id });
        }
      }
      return result;
    },
    retry: retryUnlessAnswered,
    refetchInterval: (query) =>
      query.state.data && isInProgress(query.state.data.status) ? statusPollMs : false,
  });
}

/** Queues a new Deployment, a redeploy of an earlier revision, or an exact-image rollback. */
export function useDeploy(appId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({
      redeployOf,
      rollbackOf,
      noCache,
    }: {
      redeployOf?: string;
      rollbackOf?: string;
      noCache?: boolean;
    }) =>
      request<Deployment>(
        rollbackOf
          ? appPaths.rollback(appId, rollbackOf)
          : redeployOf
            ? appPaths.redeploy(appId, redeployOf)
            : appPaths.deployments(appId),
        {
          method: "POST",
          json: !redeployOf && !rollbackOf && noCache ? { no_cache: true } : undefined,
        },
      ),
    onSuccess: (dep) => {
      client.setQueryData(appKeys.deployment(appId, dep.id), dep);
      refreshAppDeployments(client, appId, { deploymentId: dep.id });
    },
  });
}

export function rollbackImageStatus(d: Deployment) {
  if (
    d.build_type === BuildImage ||
    (d.status !== DeploymentLive && d.status !== DeploymentSuperseded)
  )
    return;
  return d.image_retained ? "Retained for rollback" : "Image availability not guaranteed";
}

/** True for a Deployment the Admin can still cancel: queued or building. */
export function isCancellable(d: Deployment): boolean {
  return d.status === DeploymentQueued || d.status === DeploymentBuilding;
}

/**
 * Cancels one of an App's Deployments while it's queued or building. The
 * server answers once it has ended, cancelled; that answer goes into the
 * Deployment at once.
 */
export function useCancelDeployment(appId: string, id: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<Deployment>(appPaths.cancel(appId, id), { method: "POST" }),
    onSuccess: async (dep) => {
      const queryKey = appKeys.deployment(appId, id);
      await client.cancelQueries({ queryKey, exact: true });
      client.setQueryData(queryKey, dep);
      refreshAppDeployments(client, appId, { deploymentId: id });
    },
  });
}
