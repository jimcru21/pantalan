// Creating an App, editing its settings and deleting it, as TanStack
// mutations (the queries are in apps.ts; env vars and Deployments have
// their own modules). A refused create or edit fails with an ApiError
// whose `field` names the setting it's about (see components/form.tsx
// for showing it beside that field).
import {
  type QueryClient,
  useIsMutating,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { request } from "@/api/client";
import { appKeys, refreshAppDeployments } from "@/api/apps";
import type {
  App,
  AppListItem,
  AppSettings,
  CreateAppRequest,
  MoveAppRequest,
} from "@/api/generated/httpapi";
import { appPaths } from "@/api/paths";
import type { StateAction } from "@/components/state-buttons";

// Mutation responses have settings and state, but no current Deployment snapshot.
export function cacheApp(client: QueryClient, app: App) {
  client.setQueryData<App>(appKeys.app(app.id), (before) => ({
    ...app,
    deployment_summary: before?.deployment_summary,
    serving_public_ip: before?.deployment_summary?.live ? before.serving_public_ip : app.public_ip,
  }));
}

/** POST /api/v1/apps. Resolves to the new App, already in the cache. */
export function useCreateApp() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (req: CreateAppRequest) =>
      request<App>(appPaths.apps, { method: "POST", json: req }),
    onSuccess: (app) => {
      cacheApp(client, app);
      void client.invalidateQueries({ queryKey: appKeys.list, exact: true });
    },
  });
}

/**
 * DELETE /api/v1/apps/{id}: removes the App, what it left on the Node and
 * its Deployments. Refused with a 409 while a Deployment of it runs. On
 * success the App is gone from the cached Apps list; the caller leaves
 * the App's page, then drops its queries with forgetApp.
 */
export function useDeleteApp(appId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<void>(appPaths.app(appId), { method: "DELETE" }),
    onSuccess: () => {
      client.setQueryData<AppListItem[]>(appKeys.list, (apps) =>
        apps?.filter((a) => a.id !== appId),
      );
      void client.invalidateQueries({ queryKey: appKeys.list, exact: true });
    },
  });
}

/** Drops every cached query of a deleted App (it, its Deployments, its env). */
export function forgetApp(client: QueryClient, appId: string) {
  client.removeQueries({ queryKey: appKeys.app(appId) });
}

/**
 * POST /api/v1/apps/{id}/stop (or start, or restart): acts on the App's live
 * container and resolves to the App with its run state, already in the
 * cache. Refused with a 409 when nothing is live.
 */
export function useAppAction(appId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (action: StateAction) =>
      request<App>(appPaths.action(appId, action), { method: "POST" }),
    onSuccess: (app) => {
      cacheApp(client, app);
      void client.invalidateQueries({ queryKey: appKeys.list, exact: true });
    },
  });
}

export function useMoveApp(appId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (json: MoveAppRequest) =>
      request<App>(appPaths.move(appId), { method: "POST", json }),
    onSuccess: (app) => {
      cacheApp(client, app);
      refreshAppDeployments(client, appId);
    },
  });
}

/** DELETE the notice that the App was killed for running out of memory. */
export function useDismissAppOutOfMemory(appId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<void>(appPaths.outOfMemory(appId), { method: "DELETE" }),
    onSuccess: () => void client.invalidateQueries({ queryKey: appKeys.app(appId), exact: true }),
  });
}

/**
 * PUT /api/v1/apps/{id}: replaces the App's settings (never its env vars)
 * and resolves to the App, already in the cache. It starts no Deployment.
 */
export function useUpdateApp(appId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationKey: updateKey(appId),
    mutationFn: (settings: AppSettings) =>
      request<App>(appPaths.app(appId), { method: "PUT", json: settings }),
    onSuccess: (app) => {
      cacheApp(client, app);
      void client.invalidateQueries({ queryKey: appKeys.list, exact: true });
    },
  });
}

const updateKey = (appId: string) => [...appKeys.app(appId), "update"];

/** True while a PUT of the App's settings, from any form of it, is on its way. */
export const useUpdatingApp = (appId: string) =>
  useIsMutating({ mutationKey: updateKey(appId) }) > 0;
