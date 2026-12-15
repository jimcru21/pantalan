// The Dashboard Domain (under /api/v1/dashboard-domain): the Dashboard's
// own public hostname, its Certificate, and the GitHub Connections still
// on a hostname it had. Each change answers how it stands now. A refused
// hostname fails with an ApiError on field "hostname".
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import { CertificatePending } from "@/api/generated/domain";
import type { DashboardDomain, DashboardDomainRequest } from "@/api/generated/httpapi";
import { dashboardDomainPaths } from "@/api/paths";

const key = ["dashboard-domain"];
const pendingPollMs = 2_000;

/** How the Dashboard Domain stands, polled while its Certificate is pending. */
export function useDashboardDomain() {
  return useQuery({
    queryKey: key,
    queryFn: () => request<DashboardDomain>(dashboardDomainPaths.dashboardDomain),
    refetchInterval: (query) =>
      query.state.data?.certificate.status === CertificatePending && pendingPollMs,
  });
}

function useDashboardDomainMutation<T>(send: (arg: T) => Promise<DashboardDomain>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: send,
    onSuccess: (d) => client.setQueryData(key, d),
  });
}

/** Sets or changes the Dashboard Domain; the old hostname stops serving at once. */
export function useSetDashboardDomain() {
  return useDashboardDomainMutation((json: DashboardDomainRequest) =>
    request<DashboardDomain>(dashboardDomainPaths.dashboardDomain, { method: "PUT", json }),
  );
}

/** Removes the Dashboard Domain, which stops serving at once. */
export function useRemoveDashboardDomain() {
  return useDashboardDomainMutation(() =>
    request<DashboardDomain>(dashboardDomainPaths.dashboardDomain, { method: "DELETE" }),
  );
}

/** Requests the Dashboard Domain's failed Certificate again now, its retries starting over. */
export function useRetryDashboardCertificate() {
  return useDashboardDomainMutation(() =>
    request<DashboardDomain>(dashboardDomainPaths.certificateRetry, { method: "POST" }),
  );
}
