import { useQuery, type QueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { InstallationBackupVerification } from "@/api/generated/domain";
import type { SetInstallationBackupVerifierRequest } from "@/api/generated/httpapi";
import { installationBackupVerificationPath as path } from "@/api/paths";
import { refreshUpgrade } from "@/api/upgrade";

const queryKey = ["installation-backup-verification"];

export function useInstallationBackupVerification() {
  return useQuery({
    queryKey,
    queryFn: ({ signal }) => request<InstallationBackupVerification>(path, { signal }),
    refetchInterval: 15_000,
  });
}

export async function refreshInstallationBackupVerification(client: QueryClient) {
  await client.cancelQueries({ queryKey });
  await Promise.all([client.invalidateQueries({ queryKey }), refreshUpgrade(client)]);
}

export function setInstallationBackupVerifier(json: SetInstallationBackupVerifierRequest) {
  return request<InstallationBackupVerification>(`${path}/verifier`, { method: "PUT", json });
}

export function importInstallationBackupReceipt(json: unknown) {
  return request<InstallationBackupVerification>(path, { method: "POST", json });
}

/** The Recovery Kit goes first: the server needs its key to read the copy as it arrives. */
export function verifyInstallationBackupCopy(recoveryKit: File, backup: File) {
  const form = new FormData();
  form.append("recovery_kit", recoveryKit);
  form.append("backup", backup);
  return request<InstallationBackupVerification>(`${path}/copy`, { method: "POST", form });
}
