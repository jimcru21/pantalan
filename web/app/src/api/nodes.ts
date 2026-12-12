// The Nodes list (GET /api/v1/nodes), polled at the Node overview's
// cadence so its readings agree with the Overview's, and one Node's page.
import { useQuery } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { NodeDetail, NodeListItem, NodeUsage } from "@/api/generated/httpapi";
import { nodePaths } from "@/api/paths";

/** Every Node with its role, status and current readings, every 5 s. */
export function useNodes() {
  return useQuery({
    queryKey: ["nodes"],
    queryFn: () => request<NodeListItem[]>(nodePaths.nodes),
    refetchInterval: 5_000,
  });
}

/** One Node with its Docker version, every 5 s. */
export function useNodeDetail(nodeId: string) {
  return useQuery({
    queryKey: ["nodes", nodeId],
    queryFn: () => request<NodeDetail>(nodePaths.node(nodeId)),
    refetchInterval: 5_000,
  });
}

/**
 * A Node's Usage over range, every minute, its memory_limit being its
 * memory, as the Overview's Usage tab has the first Node's.
 */
export function useNodeUsageOf(nodeId: string, range: string) {
  return useQuery({
    queryKey: ["nodes", nodeId, "usage", range],
    queryFn: () => request<NodeUsage>(nodePaths.usage(nodeId, range)),
    select: (u) => ({
      ...u,
      buckets: u.buckets.map((b) => ({ ...b, memory_limit: b.memory_total })),
    }),
    refetchInterval: 60_000,
  });
}
