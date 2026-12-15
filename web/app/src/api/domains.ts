// Adding, changing and removing an App's Domains (POST, PATCH and DELETE
// under /api/v1/apps/{id}/domains). Each answers the App, which goes
// straight into the cache. A refused hostname fails with an ApiError on
// field "hostname", a refused redirect target on "redirect_to", and a
// DNS record conflict, unanswered, on "replace_dns_record".
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import { appKeys } from "@/api/apps";
import type { AddDomainRequest, App, UpdateDomainRequest } from "@/api/generated/httpapi";
import { appPaths } from "@/api/paths";

function useAppMutation<T>(appId: string, send: (arg: T) => Promise<App>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: send,
    onSuccess: (app) => {
      client.setQueryData(appKeys.app(appId), app);
      void client.invalidateQueries({ queryKey: appKeys.list, exact: true });
    },
  });
}

/** Adds a Domain, which serves (or redirects) at once. */
export function useAddDomain(appId: string) {
  return useAppMutation(appId, (json: AddDomainRequest) =>
    request<App>(appPaths.domains(appId), { method: "POST", json }),
  );
}

/**
 * Makes a Domain redirect to `redirect_to`, or serve when it is "", and
 * turns it on or off with `enabled`.
 */
export function useUpdateDomain(appId: string) {
  return useAppMutation(
    appId,
    ({ hostname, ...json }: UpdateDomainRequest & { hostname: string }) =>
      request<App>(appPaths.domain(appId, hostname), { method: "PATCH", json }),
  );
}

/** Requests a Domain's failed Certificate again now, its retries starting over. */
export function useRetryCertificate(appId: string) {
  return useAppMutation(appId, (hostname: string) =>
    request<App>(appPaths.certificateRetry(appId, hostname), { method: "POST" }),
  );
}

/** Replaces a Domain's DNS records in conflict with Pantalan's A record. */
export function useReplaceDNSRecord(appId: string) {
  return useAppMutation(appId, (hostname: string) =>
    request<App>(appPaths.dnsRecordReplace(appId, hostname), { method: "POST" }),
  );
}

/** Removes a Domain, which stops serving at once. */
export function useRemoveDomain(appId: string) {
  return useAppMutation(appId, (hostname: string) =>
    request<App>(appPaths.domain(appId, hostname), { method: "DELETE" }),
  );
}
