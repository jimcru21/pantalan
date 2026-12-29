// Pantalan's Upgrades (under /api/v1/upgrade): the running Release and
// the newest one.
import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import { UpgradeIdle } from "@/api/generated/domain";
import type { AutomaticUpgrades, ResumeAutomaticUpgrades, Upgrade } from "@/api/generated/httpapi";
import {
  upgradeAutomaticPath,
  upgradeCheckPath,
  upgradePath,
  upgradeResumePath,
} from "@/api/paths";

const key = ["upgrade"];

export function refreshUpgrade(client: QueryClient) {
  return client.invalidateQueries({ queryKey: key });
}

/**
 * The running Release, whether this install can Upgrade, and the newest
 * Release. Polled while an Upgrade is under way, through the restart: a
 * failed read keeps the last answer, so the polling goes on.
 */
export function useUpgrade() {
  return useQuery({
    queryKey: key,
    queryFn: () => request<Upgrade>(upgradePath),
    refetchInterval: (query) => {
      const upgrade = query.state.data;
      return (
        !!upgrade && (upgrade.state !== UpgradeIdle || upgrade.resume_pending) && upgradePollMs
      );
    },
  });
}

const upgradePollMs = 2_000;

/** Request the confirmed Release, not an offer that may have changed since then. */
export function useRequestUpgrade() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (release: string) =>
      request<Upgrade>(upgradePath, { method: "POST", json: { release } }),
    onSuccess: (upgrade) => client.setQueryData(key, upgrade),
    onError: () => refreshUpgrade(client),
  });
}

/** Checks for a newer Release now; a failed check answers its reason in check_error. */
export function useCheckReleases() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<Upgrade>(upgradeCheckPath, { method: "POST" }),
    onSuccess: (upgrade) => client.setQueryData(key, upgrade),
  });
}

export function useResumeAutomaticUpgrades() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: ResumeAutomaticUpgrades) =>
      request<Upgrade>(upgradeResumePath, { method: "POST", json: body }),
    onSuccess: (upgrade) => client.setQueryData(key, upgrade),
    onError: () => refreshUpgrade(client),
  });
}

/** Turns automatic Upgrades, the daily check's, on or off. */
export function useSetAutomaticUpgrades() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: AutomaticUpgrades) =>
      request<Upgrade>(upgradeAutomaticPath, { method: "PUT", json: body }),
    onSuccess: (upgrade) => client.setQueryData(key, upgrade),
  });
}
