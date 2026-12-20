import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { SSHProtection } from "@/api/generated/domain";
import { nodePaths } from "@/api/paths";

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
    mutationFn: async (action: "enable" | "disable") => {
      await client.cancelQueries({ queryKey });
      return request<SSHProtection>(`${path}/${action}`, { method: "POST" });
    },
    retry: false,
    onSettled: async (report) => {
      client.setQueryData<SSHProtection>(queryKey, report ?? { state: "unavailable" });
      await client.invalidateQueries({ queryKey });
    },
  });
  return { status, change };
}
