// The Node overview API (GET /api/v1/node and its tabs), as TanStack
// queries with the overview's polling cadence. An interval pauses while
// the browser tab is hidden, and a query that is due refetches as soon as
// the tab is shown again (TanStack's focus handling), so a background tab
// doesn't load the Node.
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ApiError, request } from "@/api/client";
import { useKeptError } from "@/api/read";
import type {
  Node,
  NodeContainerPage,
  NodeDockerInfo,
  NodeEventLog,
  NodeImagePage,
  NodeUsage,
} from "@/api/generated/httpapi";

/** True for the 503 the Docker reads answer while Docker is unreachable. */
export function isDockerUnreachable(err: unknown): boolean {
  return err instanceof ApiError && err.status === 503;
}

// Polled queries don't retry: the next poll is the retry, and a failure
// (Docker going down) shows at once instead of after the backoff.
const polled = { retry: false } as const;

/** The top bar, the Node health panel and the sidebar's Node status, every 5 s. */
export function useNode() {
  return useKeptError(
    useQuery({
      ...polled,
      queryKey: ["node"],
      queryFn: () => request<Node>("/api/v1/node"),
      refetchInterval: 5_000,
    }),
  );
}

type InventoryParams = { page: number; q: string; state: string; sort?: string };

function useInventoryPage<T>(
  kind: "containers" | "images",
  { page, q, state, sort }: InventoryParams,
  refetchInterval: number,
) {
  const params = new URLSearchParams({ page: String(page) });
  const search = q.trim();
  if (search) params.set("q", search);
  if (state) params.set("state", state);
  if (sort) params.set("sort", sort);
  const url = `/api/v1/node/${kind}?${params}`;
  const query = useQuery({
    ...polled,
    queryKey: ["node", kind, url],
    queryFn: ({ signal }) => request<T>(url, { signal }),
    refetchInterval,
  });

  // Keep the error during retries of this page, not during the first read of a different page.
  const [last, setLast] = useState({ url, error: query.error });
  const error =
    query.error ?? (last.url === url && query.isPending && query.isFetching ? last.error : null);
  if (last.url !== url || last.error !== error) setLast({ url, error });
  return error === query.error ? query : { ...query, error };
}

/** The Containers tab, every 5 s while it is open. */
export function useNodeContainers(params: Omit<InventoryParams, "sort">) {
  return useInventoryPage<NodeContainerPage>("containers", params, 5_000);
}

/** The Images tab, every 30 s while it is open. */
export function useNodeImages(params: InventoryParams) {
  return useInventoryPage<NodeImagePage>("images", params, 30_000);
}

/** The Events tab, every 5 s while it is open. */
export function useNodeEvents() {
  return useKeptError(
    useQuery({
      ...polled,
      queryKey: ["node", "events"],
      queryFn: () => request<NodeEventLog>("/api/v1/node/events"),
      refetchInterval: 5_000,
    }),
  );
}

/**
 * The Docker tab: system/df is slow, so it loads only when the Admin asks,
 * by opening the tab or with refetch() (Refresh). It never polls and
 * doesn't refetch when the browser tab is shown again.
 */
export function useNodeDocker() {
  return useQuery({
    ...polled,
    queryKey: ["node", "docker"],
    queryFn: () => request<NodeDockerInfo>("/api/v1/node/docker"),
    refetchOnMount: "always",
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
}

/**
 * The Usage tab: the Node's Usage history over range, every minute while
 * it is open. Its memory_limit is its memory, as the Usage charts draw
 * memory against memory_limit.
 */
export function useNodeUsage(range: string) {
  return useQuery({
    ...polled,
    queryKey: ["node", "usage", range],
    queryFn: () => request<NodeUsage>(`/api/v1/node/usage?range=${encodeURIComponent(range)}`),
    select: (u) => ({
      ...u,
      buckets: u.buckets.map((b) => ({ ...b, memory_limit: b.memory_total })),
    }),
    refetchInterval: 60_000,
  });
}
