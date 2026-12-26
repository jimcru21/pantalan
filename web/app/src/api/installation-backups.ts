import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { InstallationBackup, InstallationBackupStatus } from "@/api/generated/domain";
import { installationBackupsPath } from "@/api/paths";

const queryKey = ["installation-backups"];

const backupPath = (id: string) => `${installationBackupsPath}/${encodeURIComponent(id)}`;
export const installationBackupDownload = (id: string) => `${backupPath(id)}/download`;

export function useInstallationBackups() {
  return useQuery({
    queryKey,
    queryFn: ({ signal }) => request<InstallationBackupStatus>(installationBackupsPath, { signal }),
    refetchInterval: 15_000,
  });
}

export async function refreshInstallationBackups(client: QueryClient) {
  // Cancel a pre-change read even if it is still the query's first request.
  await client.cancelQueries({ queryKey });
  await client.invalidateQueries({ queryKey });
}

type Change =
  | { kind: "create"; destination: InstallationBackup["destination"] }
  | { kind: "schedule"; daily: boolean }
  | { kind: "delete"; id: string };

export function useChangeInstallationBackups() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (change: Change) => {
      switch (change.kind) {
        case "create":
          await request<InstallationBackup>(installationBackupsPath, {
            method: "POST",
            json: { destination: change.destination },
          });
          break;
        case "schedule":
          await request<void>(`${installationBackupsPath}/schedule`, {
            method: "PUT",
            json: { daily: change.daily },
          });
          break;
        case "delete":
          await request<void>(backupPath(change.id), { method: "DELETE" });
          break;
      }
    },
    onSettled: () => refreshInstallationBackups(client),
  });
}
