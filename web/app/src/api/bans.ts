import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { SSHProtection } from "@/api/generated/domain";
import type { BanList } from "@/api/generated/httpapi";
import { banPaths } from "@/api/paths";

export function useBans(nodeId?: string) {
  return useQuery({
    queryKey: ["bans", nodeId],
    queryFn: ({ signal }) =>
      request<BanList>(nodeId ? banPaths.node(nodeId) : banPaths.list, { signal }),
    refetchOnWindowFocus: "always",
    refetchInterval: ({ state }) =>
      state.data?.shared.some((row) =>
        Object.values(row.nodes).some(
          (status) => status === "pending_enforcement" || status === "pending_removal",
        ),
      )
        ? 2_000
        : 15_000,
    retry: false,
  });
}

export type SSHUnban =
  | { kind: "local"; nodeId: string; nodeName: string; ip: string }
  | { kind: "shared"; nodeId?: string; ip: string };

export function useUnbanSSH() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ kind, nodeId, ip }: SSHUnban) =>
      kind === "shared"
        ? request<undefined>(banPaths.liftSharedSSH(ip, nodeId), { method: "DELETE" })
        : request<SSHProtection>(banPaths.unbanSSH(nodeId, ip), { method: "POST" }),
    onSettled: () => client.invalidateQueries({ queryKey: ["bans"] }),
    retry: false,
  });
}
