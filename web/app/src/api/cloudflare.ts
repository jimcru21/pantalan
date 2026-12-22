// The Cloudflare Connection (under /api/v1/cloudflare-connection): one
// Cloudflare account's API token, never answered back, and what
// Cloudflare said it can do. A refused token fails with an ApiError on
// field "token".
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { CloudflareConnection as Checked } from "@/api/generated/domain";
import type { CloudflareConnection, CloudflareTokenRequest } from "@/api/generated/httpapi";
import { cloudflarePaths } from "@/api/paths";

const key = ["cloudflare-connection"];

/** The Cloudflare Connection; its connection is null when none is set up. */
export function useCloudflareConnection() {
  return useQuery({
    queryKey: key,
    queryFn: () => request<CloudflareConnection>(cloudflarePaths.connection),
  });
}

/** Asks Cloudflare what a token can do, saving nothing. */
export function useCheckCloudflareToken() {
  return useMutation({
    mutationFn: (json: CloudflareTokenRequest) =>
      request<Checked>(cloudflarePaths.check, { method: "POST", json }),
  });
}

function useConnectionMutation<T>(send: (arg: T) => Promise<CloudflareConnection>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: send,
    onSuccess: (c) => client.setQueryData(key, c),
  });
}

/** Saves a token as the Cloudflare Connection, replacing the one there was. */
export function useSaveCloudflareConnection() {
  return useConnectionMutation((json: CloudflareTokenRequest) =>
    request<CloudflareConnection>(cloudflarePaths.connection, { method: "PUT", json }),
  );
}

export function useRefreshCloudflareConnection() {
  return useConnectionMutation(() =>
    request<CloudflareConnection>(cloudflarePaths.refresh, { method: "POST" }),
  );
}

/** Removes the Cloudflare Connection. */
export function useRemoveCloudflareConnection() {
  return useConnectionMutation(() =>
    request<CloudflareConnection>(cloudflarePaths.connection, { method: "DELETE" }),
  );
}
