import { useIsMutating, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type {
  Catalog,
  InternalNamePreview,
  InternalNamePreviewRequest,
  TemplateReview,
} from "@/api/generated/httpapi";

const path = "/api/v1/catalog";
const key = ["catalog"] as const;
const refreshKey = ["catalog", "refresh"] as const;

export function useCatalog(open: boolean) {
  return useQuery({
    queryKey: key,
    queryFn: async ({ signal }) => (await request<Catalog | undefined>(path, { signal })) ?? null,
    enabled: open,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: false,
  });
}

export function useTemplateReview(projectId: string, slug: string) {
  return useQuery({
    queryKey: ["template-review", projectId, slug],
    queryFn: ({ signal }) =>
      request<TemplateReview>(
        `/api/v1/projects/${encodeURIComponent(projectId)}/templates/${encodeURIComponent(slug)}/review`,
        { method: "POST", signal },
      ),
    gcTime: 0,
    refetchOnMount: "always",
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: false,
  });
}

export function useInternalNamePreview(name: string) {
  const json = { name } satisfies InternalNamePreviewRequest;
  return useQuery({
    queryKey: ["internal-name-preview", name],
    queryFn: ({ signal }) =>
      request<InternalNamePreview>("/api/v1/internal-name-preview", {
        method: "POST",
        json,
        signal,
      }),
    enabled: !!name.trim(),
    staleTime: Infinity,
    gcTime: 0,
    retry: false,
  });
}

export function useRefreshCatalog() {
  const client = useQueryClient();
  const isRefreshing = useIsMutating({ mutationKey: refreshKey }) > 0;
  const refresh = useMutation({
    mutationKey: refreshKey,
    scope: { id: "catalog-refresh" },
    mutationFn: async () => {
      const current = client.getQueryData<Catalog | null>(key);
      const catalog = await request<Catalog>(`${path}/refresh`, { method: "POST" });
      const changed = current
        ? current.repository !== catalog.repository ||
          current.tag !== catalog.tag ||
          current.sha256 !== catalog.sha256
        : undefined;
      return { catalog, changed };
    },
    onSuccess: async ({ catalog }) => {
      await client.cancelQueries({ queryKey: key, exact: true });
      client.setQueryData(key, catalog);
    },
  });
  return { ...refresh, isRefreshing };
}
