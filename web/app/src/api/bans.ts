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
      state.data &&
      (state.data.nodes.some((node) => node.pending_ssh_bans?.length) ||
        [...state.data.shared, ...state.data.apps].some((row) =>
          Object.values(row.nodes).some(
            (status) => status === "pending_enforcement" || status === "pending_removal",
          ),
        ))
        ? 2_000
        : 15_000,
    retry: false,
  });
}

export type Unban =
  | { kind: "local"; nodeId: string; nodeName: string; ip: string }
  | { kind: "shared"; nodeId?: string; ip: string }
  | { kind: "app"; appId: string; appName: string; nodeId?: string; ip: string };

export function useUnban() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (ban: Unban) => {
      const { kind, nodeId, ip } = ban;
      if (kind === "local") {
        return request<SSHProtection>(banPaths.unbanSSH(nodeId, ip), { method: "POST" });
      }
      const path =
        kind === "app"
          ? banPaths.liftApp(ban.appId, ip, nodeId)
          : banPaths.liftSharedSSH(ip, nodeId);
      return request<undefined>(path, { method: "DELETE" });
    },
    onSettled: () => client.invalidateQueries({ queryKey: ["bans"] }),
    retry: false,
  });
}
