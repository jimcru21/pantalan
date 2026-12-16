import { Link } from "react-router";
import { useApps } from "@/api/apps";
import { useCloudflareConnection } from "@/api/cloudflare";
import {
  DNSRecordConflict,
  DNSRecordFailed,
  DNSRecordManual,
  type Domain,
} from "@/api/generated/domain";
import { useNodes } from "@/api/nodes";
import { useProjects } from "@/api/projects";
import { DNSRecordBadge, zoneOf } from "@/apps/Domains";
import { CopyButton } from "@/components/copy-button";
import { Table, Td } from "@/components/panel";
import { ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { Page } from "@/shell/Page";

const needsAttention = (d: Domain) =>
  d.dns_record.status === DNSRecordConflict || d.dns_record.status === DNSRecordFailed;

/**
 * Every DNS record Pantalan keeps through Cloudflare, across the Apps: the
 * Cloudflare zone it is in, those needing attention (a conflict, or a write
 * that failed) first, then by hostname. Each Domain links to its App's
 * Domains tab, where it is changed. Beside them: the Public IPs A records
 * point at, the zones the Cloudflare Connection sees, and what a Domain in
 * none of them needs.
 */
export function DNSPage() {
  const query = useApps();
  const cf = useCloudflareConnection().data?.connection;
  const zones = cf?.zones ?? [];
  const projects = useProjects().data;
  const nodes = useNodes().data;
  const all = (query.data ?? [])
    .flatMap((app) => app.domains.map((domain) => ({ app, domain })))
    .sort(
      (a, b) =>
        Number(needsAttention(b.domain)) - Number(needsAttention(a.domain)) ||
        a.domain.hostname.localeCompare(b.domain.hostname),
    );
  // The table lists only the DNS records Pantalan keeps through Cloudflare.
  const rows = all.filter((r) => r.domain.dns_record.status !== DNSRecordManual);
  // The Public IPs of the App Nodes the Apps run on; the Apps list leaves them out.
  const ips = [
    ...new Set(
      all.map(
        ({ app }) =>
          nodes?.find((n) => n.id === projects?.find((p) => p.id === app.project_id)?.node_id)
            ?.public_ip,
      ),
    ),
  ].filter((ip): ip is string => !!ip);
  const counts = zones.map((z) => ({
    zone: z.name,
    domains: all.filter((r) => zoneOf(zones, r.domain.hostname) === z.name).length,
  }));

  return (
    <Page
      title="DNS"
      meta={
        <p className="m-0 text-meta text-muted-foreground">
          {cf ? (
            `Pantalan keeps DNS records through the Cloudflare Connection to ${cf.account_name}, in ${zones.length === 1 ? "1 zone" : `${zones.length} zones`}.`
          ) : (
            <>
              No Cloudflare Connection, so you set every DNS record by hand.{" "}
              <Link to="/settings#cloudflare">Set one up</Link>
            </>
          )}
        </p>
      }
    >
      {!query.data && !query.error && <Loading what="the Domains" />}
      <ReadError query={query} what="the Domains" />
      {query.data && (
        <div className="grid items-start gap-5 min-[72rem]:grid-cols-[minmax(0,1fr)_19rem]">
          {rows.length === 0 ? (
            <p className="m-0 text-muted-foreground">
              {all.length === 0
                ? "No Domains yet. An App's Domains tab adds one."
                : "No DNS record kept through Cloudflare. Every Domain's is set by hand."}
            </p>
          ) : (
            <Table label="DNS records" head={["Domain", "App", "Zone", "DNS record"]} stack>
              {rows.map(({ app, domain: d }) => (
                <tr key={d.hostname}>
                  <Td mono>
                    <Link to={`/apps/${app.id}/domains`}>{d.hostname}</Link>
                  </Td>
                  <Td>{app.name}</Td>
                  <Td mono muted>
                    {zoneOf(zones, d.hostname) || <span className="font-sans">None</span>}
                  </Td>
                  <Td>
                    <DNSRecordBadge status={d.dns_record.status} />
                  </Td>
                </tr>
              ))}
            </Table>
          )}
          <aside
            aria-label="Where DNS records point"
            className="grid gap-4 rounded-md border bg-card p-4 shadow-card"
          >
            <div className="grid gap-1">
              <h2 className="m-0 text-sm font-semibold">A records point at</h2>
              {ips.length > 0 ? (
                <ul className="m-0 grid list-none gap-1 p-0">
                  {ips.map((ip) => (
                    <li key={ip} className="flex items-center gap-1 font-mono">
                      {ip}
                      <CopyButton text={ip} />
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="m-0 text-meta">Not known yet.</p>
              )}
              <p className="m-0 text-meta text-muted-foreground">
                The Public IP of the App Node each App runs on.
              </p>
            </div>
            <div className="grid gap-1 border-t border-hairline pt-4">
              <h2 className="m-0 text-sm font-semibold">Cloudflare zones</h2>
              {counts.length > 0 ? (
                <ul className="m-0 grid list-none gap-1 p-0">
                  {counts.map((c) => (
                    <li key={c.zone} className="flex items-baseline justify-between gap-3">
                      <span className="font-mono text-code">{c.zone}</span>
                      <span className="text-meta text-muted-foreground">
                        {c.domains === 1 ? "1 Domain" : `${c.domains} Domains`}
                      </span>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="m-0 text-meta text-muted-foreground">
                  {cf ? "The Cloudflare Connection sees no zone." : "No Cloudflare Connection."}{" "}
                  <Link to="/settings#cloudflare">{cf ? "Check its token" : "Set one up"}</Link>
                </p>
              )}
            </div>
            <div className="grid gap-1 border-t border-hairline pt-4">
              <h2 className="m-0 text-sm font-semibold">Set by hand</h2>
              <p className="m-0 text-meta text-muted-foreground">
                A Domain in no zone the Connection sees keeps the DNS record you set. Make it an{" "}
                <span className="font-mono">A</span> record at the Public IP above.
              </p>
            </div>
          </aside>
        </div>
      )}
    </Page>
  );
}
