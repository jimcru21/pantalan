import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { Catalog } from "@/api/generated/httpapi";

const path = "/api/v1/catalog";
const key = ["catalog"] as const;

export function useCatalog(open: boolean) {
  return useQuery({
    queryKey: key,
    queryFn: async ({ signal }) => (await request<Catalog | undefined>(path, { signal })) ?? null,
    enabled: open,
    staleTime: Infinity,
    retry: false,
  });
}

export function useRefreshCatalog() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<Catalog>(`${path}/refresh`, { method: "POST" }),
    onSuccess: (catalog) => client.setQueryData(key, catalog),
  });
}
