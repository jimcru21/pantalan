import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { appKeys, refreshAppDeployments } from "@/api/apps";
import { request } from "@/api/client";
import {
  type VolumeBackup,
  VolumeBackupCleaning,
  VolumeBackupRunning,
  type VolumeBackupSchedule,
} from "@/api/generated/domain";
import type {
  DiscardVolumeBackupRequest,
  VolumeBackupRequest,
  VolumeBackupScheduleRequest,
  VolumeRestoreConfirmation,
  VolumeRestorePreviewRequest,
  VolumeRestoreStatus,
  VolumeSetConfirmation,
} from "@/api/generated/httpapi";
import type { VolumeRestorePreview } from "@/api/generated/service";
import { appPaths } from "@/api/paths";
import { refreshRecovery } from "@/api/recovery";

const keys = {
  history: (appId: string) => [...appKeys.app(appId), "volume-backups"],
  schedule: (appId: string) => [...appKeys.app(appId), "volume-backup-schedule"],
  restore: (appId: string) => [...appKeys.app(appId), "volume-restore"],
};

export const backupBusy = (backup: VolumeBackup) =>
  backup.status === VolumeBackupRunning || backup.phase === VolumeBackupCleaning;

export function useVolumeBackups(appId: string, enabled = true, poll = true) {
  return useQuery({
    queryKey: keys.history(appId),
    queryFn: ({ signal }) => request<VolumeBackup[]>(appPaths.volumeBackups(appId), { signal }),
    enabled,
    refetchInterval: poll
      ? (query) => (query.state.data?.some(backupBusy) ? 2_000 : 10_000)
      : false,
    retry: false,
  });
}

export function useVolumeBackupSchedule(appId: string) {
  return useQuery({
    queryKey: keys.schedule(appId),
    queryFn: ({ signal }) =>
      request<VolumeBackupSchedule>(appPaths.volumeBackupSchedule(appId), { signal }),
    refetchInterval: 10_000,
    retry: false,
  });
}

export function useVolumeRestoreStatus(appId: string) {
  return useQuery({
    queryKey: keys.restore(appId),
    queryFn: ({ signal }) =>
      request<VolumeRestoreStatus>(appPaths.volumeRestore(appId), { signal }),
    refetchInterval: 5_000,
    retry: false,
  });
}

async function refresh(client: QueryClient, queryKey: readonly string[]) {
  await client.cancelQueries({ queryKey, exact: true });
  await client.invalidateQueries({ queryKey, exact: true });
}

export function useSaveVolumeBackupSchedule(appId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (json: VolumeBackupScheduleRequest) =>
      request<VolumeBackupSchedule>(appPaths.volumeBackupSchedule(appId), { method: "PUT", json }),
    onSuccess: async (schedule) => {
      const queryKey = keys.schedule(appId);
      await client.cancelQueries({ queryKey, exact: true });
      client.setQueryData(queryKey, schedule);
    },
  });
}

export type VolumeBackupAction =
  { action: "capture" } | { action: "retry" | "discard" | "forget"; id: string };

export function useVolumeBackupAction(appId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (change: VolumeBackupAction) => {
      const base = appPaths.volumeBackups(appId);
      if (change.action === "capture") {
        return request<VolumeBackup>(base, {
          method: "POST",
          json: { allow_downtime: true } satisfies VolumeBackupRequest,
        });
      }
      const row = `${base}/${encodeURIComponent(change.id)}`;
      if (change.action === "forget") return request<void>(row, { method: "DELETE" });
      return request<VolumeBackup>(`${row}/${change.action}`, {
        method: "POST",
        json:
          change.action === "discard"
            ? ({ confirm: true } satisfies DiscardVolumeBackupRequest)
            : undefined,
      });
    },
    onSettled: () =>
      Promise.all([refresh(client, keys.history(appId)), refresh(client, keys.schedule(appId))]),
  });
}

// A Recovery Key and read credentials must never enter a Query or mutation cache.
export function previewVolumeRestore(
  appId: string,
  json: VolumeRestorePreviewRequest,
  signal: AbortSignal,
) {
  return request<VolumeRestorePreview>(`${appPaths.volumeRestore(appId)}/preview`, {
    method: "POST",
    json,
    signal,
  });
}

export function cancelVolumePreview(appId: string, json: VolumeRestoreConfirmation) {
  return request<void>(`${appPaths.volumeRestore(appId)}/preview/cancel`, {
    method: "POST",
    json,
    keepalive: true,
  });
}

export function restoreVolumes(
  appId: string,
  json: VolumeRestoreConfirmation,
  signal: AbortSignal,
) {
  return request<void>(appPaths.volumeRestore(appId), { method: "POST", json, signal });
}

export function refreshVolumeRestore(client: QueryClient, appId: string, inRecovery: boolean) {
  refreshAppDeployments(client, appId);
  void refresh(client, appKeys.volumes(appId));
  void refresh(client, keys.schedule(appId));
  if (inRecovery) void refreshRecovery(client);
  return refresh(client, keys.restore(appId));
}

export function useChangeVolumeSet(appId: string, inRecovery: boolean) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({
      id,
      action,
      fencedNodeID,
    }: {
      id: string;
      action: "rollback" | "discard" | "reconcile" | "abandon";
      fencedNodeID?: string;
    }) =>
      request<void>(`${appPaths.volumeRestore(appId)}/${encodeURIComponent(id)}/${action}`, {
        method: "POST",
        json: { confirm: true, fenced_node_id: fencedNodeID } satisfies VolumeSetConfirmation,
      }),
    onSettled: () => refreshVolumeRestore(client, appId, inRecovery),
  });
}
