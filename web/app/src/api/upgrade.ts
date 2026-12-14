// Pantalan's Upgrades (under /api/v1/upgrade): the running Release and
// the newest one.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { Upgrade } from "@/api/generated/httpapi";
import { upgradeCheckPath, upgradePath } from "@/api/paths";

const key = ["upgrade"];

/** The running Release, whether this install can Upgrade, and the newest Release. */
export function useUpgrade() {
  return useQuery({ queryKey: key, queryFn: () => request<Upgrade>(upgradePath) });
}

/** Checks for a newer Release now; a failed check answers its reason in check_error. */
export function useCheckReleases() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<Upgrade>(upgradeCheckPath, { method: "POST" }),
    onSuccess: (upgrade) => client.setQueryData(key, upgrade),
  });
}
