import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { SSHProtection } from "@/api/generated/domain";
import type { NodeBans } from "@/api/generated/httpapi";
import { banPaths } from "@/api/paths";

export function useBans(nodeId?: string) {
  return useQuery({
    queryKey: ["bans", nodeId],
    queryFn: ({ signal }) =>
      request<NodeBans[]>(nodeId ? banPaths.node(nodeId) : banPaths.list, { signal }),
    refetchOnWindowFocus: "always",
    refetchInterval: 15_000,
    retry: false,
  });
}

export function useUnbanSSH() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ nodeId, ip }: { nodeId: string; nodeName: string; ip: string }) =>
      request<SSHProtection>(banPaths.unbanSSH(nodeId, ip), { method: "POST" }),
    onSettled: () => client.invalidateQueries({ queryKey: ["bans"] }),
    retry: false,
  });
}
