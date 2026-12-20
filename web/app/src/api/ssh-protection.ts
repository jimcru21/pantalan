import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import {
  SSHProtectionUnavailable,
  SSHProtectionUnban,
  type SSHProtection,
  type SSHProtectionAction,
} from "@/api/generated/domain";
import { nodePaths } from "@/api/paths";

type ProtectionChange = { action: SSHProtectionAction; ip?: string };

export function useSSHProtection(nodeId: string) {
  const client = useQueryClient();
  const queryKey = ["nodes", nodeId, "ssh-protection"];
  const path = `${nodePaths.node(nodeId)}/ssh/protection`;
  const status = useQuery({
    queryKey,
    queryFn: () => request<SSHProtection>(path),
    refetchOnWindowFocus: "always",
    refetchInterval: 15_000,
    retry: false,
  });
  const change = useMutation({
    mutationFn: async (change: ProtectionChange) => {
      await client.cancelQueries({ queryKey });
      const action = change.ip
        ? `${change.action}/${encodeURIComponent(change.ip)}`
        : change.action;
      return request<SSHProtection>(`${path}/${action}`, { method: "POST" });
    },
    retry: false,
    onSettled: async (report, _error, { action }) => {
      // An unban response reports the action's result, not a fresh coverage explanation.
      if (!report || action !== SSHProtectionUnban) {
        client.setQueryData<SSHProtection>(queryKey, report ?? { state: SSHProtectionUnavailable });
      }
      await client.invalidateQueries({ queryKey });
    },
  });
  return { status, change };
}
