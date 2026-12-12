// The Nodes list (GET /api/v1/nodes), polled at the Node overview's
// cadence so its readings agree with the Overview's.
import { useQuery } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { NodeListItem } from "@/api/generated/httpapi";
import { nodePaths } from "@/api/paths";

/** Every Node with its role, status and current readings, every 5 s. */
export function useNodes() {
  return useQuery({
    queryKey: ["nodes"],
    queryFn: () => request<NodeListItem[]>(nodePaths.nodes),
    refetchInterval: 5_000,
  });
}
