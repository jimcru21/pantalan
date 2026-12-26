import { useQuery } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { InstallationBackupKeys } from "@/api/generated/domain";
import type {
  ConfirmRecoveryKitRequest,
  GeneratedRecoveryKit,
  GenerateRecoveryKitRequest,
} from "@/api/generated/httpapi";
import { installationBackupKeysPath } from "@/api/paths";

export const installationBackupKeysQuery = ["installation-backup-keys"];

export function useInstallationBackupKeys() {
  return useQuery({
    queryKey: installationBackupKeysQuery,
    queryFn: ({ signal }) =>
      request<InstallationBackupKeys>(installationBackupKeysPath, { signal }),
  });
}

// Keep the one-time response out of the Query and mutation caches.
export function generateRecoveryKit(json: GenerateRecoveryKitRequest) {
  return request<GeneratedRecoveryKit>(installationBackupKeysPath, { method: "POST", json });
}

export function confirmRecoveryKit(json: ConfirmRecoveryKitRequest) {
  return request<void>(`${installationBackupKeysPath}/confirm`, { method: "POST", json });
}
