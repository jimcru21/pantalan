import { useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { BackupDestinationRequest, BackupDestinationSettings } from "@/api/generated/httpapi";
import { refreshInstallationBackups } from "@/api/installation-backups";
import { backupDestinationPath } from "@/api/paths";

const key = ["backup-destination"];

export function useBackupDestination() {
  return useQuery({
    queryKey: key,
    queryFn: ({ signal }) => request<BackupDestinationSettings>(backupDestinationPath, { signal }),
  });
}

export function useUpdateBackupDestination() {
  const client = useQueryClient();
  // Don't put write-only credentials in React Query's mutation cache.
  return async (json?: BackupDestinationRequest) => {
    const settings = await request<BackupDestinationSettings>(backupDestinationPath, {
      method: json ? "PUT" : "DELETE",
      json,
    });
    await client.cancelQueries({ queryKey: key });
    client.setQueryData(key, settings);
    await refreshInstallationBackups(client);
  };
}
