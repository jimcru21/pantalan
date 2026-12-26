import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { RecoveryChecklistResponse } from "@/api/generated/httpapi";
import type { RecoveryDecision, RecoveryDomainReview } from "@/api/generated/service";
import { recoveryDomainPath, recoveryPath } from "@/api/paths";

const queryKey = ["recovery"];

export function useRecovery() {
  return useQuery({
    queryKey,
    queryFn: ({ signal }) => request<RecoveryChecklistResponse>(recoveryPath, { signal }),
  });
}

export function useRecoveryDomain(hostname: string, enabled: boolean) {
  return useQuery({
    queryKey: [...queryKey, hostname],
    queryFn: ({ signal }) =>
      request<RecoveryDomainReview>(recoveryDomainPath(hostname), { signal }),
    enabled,
  });
}

export async function refreshRecovery(client: QueryClient) {
  await client.cancelQueries({ queryKey });
  await client.invalidateQueries({ queryKey });
}

export function useRecoveryDecision() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (json: RecoveryDecision) =>
      request<void>(`${recoveryPath}/actions`, { method: "POST", json }),
    onSettled: () => refreshRecovery(client),
  });
}
