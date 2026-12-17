// A Zone's DNS records (under /api/v1/zones/{zone}/records), read from
// and written straight to Cloudflare: Pantalan keeps no copy (ADR 0016),
// so neither does the cache once nothing shows them. A record refused
// fails with an ApiError on the field it is about ("type", "name",
// "content", "ttl", "priority" or "proxied").
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { appKeys } from "@/api/apps";
import { request } from "@/api/client";
import type { ZoneRecord } from "@/api/generated/domain";
import type { ZoneRecordRequest } from "@/api/generated/httpapi";
import { zonePaths } from "@/api/paths";

const key = (zone: string) => ["zones", zone, "records"] as const;

/** Every DNS record of the Zone named zone, read again each time it is shown. */
export function useZoneRecords(zone: string) {
  return useQuery({
    queryKey: key(zone),
    queryFn: () => request<ZoneRecord[]>(zonePaths.records(zone)),
    gcTime: 0,
  });
}

// A write can change how a Domain's DNS record stands, which the Apps show.
function useZoneMutation<T, R>(zone: string, send: (arg: T) => Promise<R>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: send,
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: key(zone) });
      void client.invalidateQueries({ queryKey: appKeys.list });
    },
  });
}

/** Adds a record to the Zone, or changes the one with `id`. */
export function useSaveZoneRecord(zone: string) {
  return useZoneMutation(zone, ({ id, ...json }: ZoneRecordRequest & { id?: string }) =>
    id
      ? request<ZoneRecord>(zonePaths.record(zone, id), { method: "PUT", json })
      : request<ZoneRecord>(zonePaths.records(zone), { method: "POST", json }),
  );
}

/** Deletes a record of the Zone. */
export function useDeleteZoneRecord(zone: string) {
  return useZoneMutation(zone, (id: string) =>
    request<void>(zonePaths.record(zone, id), { method: "DELETE" }),
  );
}
