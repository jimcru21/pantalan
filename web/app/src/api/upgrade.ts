// Pantalan's Upgrades (under /api/v1/upgrade): the running Release.
import { useQuery } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { Upgrade } from "@/api/generated/httpapi";
import { upgradePath } from "@/api/paths";

/** The running Release and whether this install can Upgrade. */
export function useUpgrade() {
  return useQuery({ queryKey: ["upgrade"], queryFn: () => request<Upgrade>(upgradePath) });
}
