// Adding and removing an App's Domains (POST and DELETE under
// /api/v1/apps/{id}/domains). Both answer the App, which goes straight
// into the cache. A refused hostname fails with an ApiError on field
// "hostname".
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import { appKeys } from "@/api/apps";
import type { AddDomainRequest, App } from "@/api/generated/httpapi";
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

/** Adds a Domain, which serves the live Deployment at once. */
export function useAddDomain(appId: string) {
  return useAppMutation(appId, (hostname: string) =>
    request<App>(appPaths.domains(appId), {
      method: "POST",
      json: { hostname } satisfies AddDomainRequest,
    }),
  );
}

/** Removes a Domain, which stops serving at once. */
export function useRemoveDomain(appId: string) {
  return useAppMutation(appId, (hostname: string) =>
    request<App>(appPaths.domain(appId, hostname), { method: "DELETE" }),
  );
}
