import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import {
  SSHProtectionUnavailable,
  type SSHProtection,
  type SSHProtectionAction,
} from "@/api/generated/domain";
import { nodePaths } from "@/api/paths";

export function useSSHProtection(nodeId: string) {
  const client = useQueryClient();
  const queryKey = ["nodes", nodeId, "ssh-protection"];
  const path = nodePaths.sshProtection(nodeId);
  const status = useQuery({
    queryKey,
    queryFn: () => request<SSHProtection>(path),
    refetchOnWindowFocus: "always",
    refetchInterval: 15_000,
    retry: false,
  });
  const change = useMutation({
    mutationFn: async (action: SSHProtectionAction) => {
      await client.cancelQueries({ queryKey });
      return request<SSHProtection>(`${path}/${action}`, { method: "POST" });
    },
    retry: false,
    onSettled: async (report) => {
      client.setQueryData<SSHProtection>(queryKey, report ?? { state: SSHProtectionUnavailable });
      await Promise.all([
        client.invalidateQueries({ queryKey }),
        client.invalidateQueries({ queryKey: ["bans"] }),
      ]);
    },
  });
  return { status, change };
}
