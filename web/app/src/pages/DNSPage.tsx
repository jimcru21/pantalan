import { useState } from "react";
import { Link } from "react-router";
import { useApps } from "@/api/apps";
import { useCloudflareConnection } from "@/api/cloudflare";
import { useReplaceDNSRecord } from "@/api/domains";
import {
  CloudflareDNSEdit,
  DNSRecordConflict,
  DNSRecordFailed,
  DNSRecordManaged,
  DNSRecordManual,
  type Domain,
} from "@/api/generated/domain";
import { useNodes } from "@/api/nodes";
import { useProjects } from "@/api/projects";
import { DNSRecordBadge, zoneOf } from "@/apps/Domains";
import { CopyButton } from "@/components/copy-button";
import { Dialog } from "@/components/dialog";
import { buttonClass, FormAlert, inputClass } from "@/components/form";
import { Panel, Table, Td } from "@/components/panel";
import { ReadError } from "@/components/read-error";
import { Loading, Spinner } from "@/components/spinner";
import { type AppDomain, count, ZoneDialog } from "@/dns/ZoneDialog";
import { cn } from "@/lib/utils";
import { MetaReserve, Page } from "@/shell/Page";

const needsAttention = (d: Domain) =>
  d.dns_record.status === DNSRecordConflict || d.dns_record.status === DNSRecordFailed;
const byHostname = (a: AppDomain, b: AppDomain) =>
  a.domain.hostname.localeCompare(b.domain.hostname);

// A link in a row, tall enough to hit.
const rowLink = "inline-flex min-h-6 items-center font-medium text-primary hover:underline";

/**
 * DNS across the Apps, through the Cloudflare Connection: the Domains
 * whose record needs attention, with what to do; the Zones it sees, each
 * opening its records to change (ZoneDialog, ADR 0016); and the Domains
 * whose record the Admin sets by hand, with where it must point.
 */
export function DNSPage() {
  const query = useApps();
  const cfQuery = useCloudflareConnection();
  const cf = cfQuery.data?.connection;
  const zones = cf?.zones ?? [];
  const projects = useProjects().data;
  const nodes = useNodes().data;
  const [filter, setFilter] = useState("");

  const all: AppDomain[] = (query.data ?? []).flatMap((app) =>
    app.domains.map((domain) => ({ app, domain })),
  );
  const attention = all.filter((r) => needsAttention(r.domain)).sort(byHostname);
  const kept = all.filter((r) => r.domain.dns_record.status === DNSRecordManaged);
  const byHand = all.filter((r) => r.domain.dns_record.status === DNSRecordManual).sort(byHostname);
  const canEdit = !cf?.missing_permissions.includes(CloudflareDNSEdit);
  // The Public IP of the App Node an App runs on; the Apps list leaves it out.
  const ipOf = (app: { project_id: string }) =>
    nodes?.find((n) => n.id === projects?.find((p) => p.id === app.project_id)?.node_id)?.public_ip;

  const f = filter.trim().toLowerCase();
  const zoneRows = zones
    .map((z) => {
      const domains = all.filter((r) => zoneOf(zones, r.domain.hostname) === z.name.toLowerCase());
      return {
        zone: z.name,
        domains,
        attention: domains.filter((r) => needsAttention(r.domain)).length,
      };
    })
    .filter(
      (z) =>
        !f ||
        z.zone.toLowerCase().includes(f) ||
        z.domains.some((r) => r.domain.hostname.includes(f)),
    )
    .sort((a, b) => b.domains.length - a.domains.length || a.zone.localeCompare(b.zone));

  return (
    <Page
      title="DNS"
      actions={
        cfQuery.data &&
        !cf && (
          <Link to="/settings#cloudflare" className={buttonClass.primary}>
            Set up a Cloudflare Connection
          </Link>
        )
      }
      meta={
        !cfQuery.data ? (
          <MetaReserve />
        ) : (
          <p className="m-0 text-meta text-muted-foreground">
            {cf
              ? [
                  count(zones.length, "Zone"),
                  `${count(kept.length, "Domain")} kept`,
                  attention.length === 0
                    ? "none need attention"
                    : `${attention.length} need attention`,
                ].join(" · ")
              : "No Cloudflare Connection, so you set every Domain's DNS record by hand."}
          </p>
        )
      }
    >
      {cf && !canEdit && (
        <p role="alert" className="m-0 rounded-md bg-warn-soft px-4 py-3 text-meta text-warn">
          The Cloudflare token lacks DNS Edit, so Pantalan can't keep the Domains' DNS records or
          change a Zone's.{" "}
          <Link to="/settings#cloudflare" className="font-medium underline">
            Give it Zone, DNS, Edit and save it again
          </Link>
        </p>
      )}
      {!query.data && !query.error && <Loading what="the Domains" />}
      <ReadError query={query} what="the Domains" />
      <ReadError query={cfQuery} what="the Cloudflare Connection" />
      {query.data && (
        <>
          {attention.length > 0 && (
            <Panel title={`Needs attention (${attention.length})`}>
              <Table
                bare
                stack
                label="Domains needing attention"
                head={["Domain", "App", "DNS record", "Action"]}
              >
                {attention.map((r) => (
                  <AttentionRow key={r.domain.hostname} {...r} />
                ))}
              </Table>
            </Panel>
          )}
          {cf && (
            <Panel
              title="Zones"
              action={
                zones.length > 6 && (
                  <input
                    type="search"
                    value={filter}
                    onChange={(e) => setFilter(e.target.value)}
                    aria-label="Filter Zones"
                    placeholder="Filter Zones and Domains"
                    className={cn(inputClass, "w-[min(16rem,100%)] py-1.5")}
                  />
                )
              }
            >
              {zones.length === 0 ? (
                <p className="m-0 px-4 py-3 text-meta text-muted-foreground">
                  The Cloudflare Connection sees no Zone.{" "}
                  <Link
                    to="/settings#cloudflare"
                    className="font-medium text-primary hover:underline"
                  >
                    Check its token
                  </Link>
                </p>
              ) : zoneRows.length === 0 ? (
                <p className="m-0 px-4 py-3 text-meta text-muted-foreground">
                  No Zone or Domain matches “{filter.trim()}”.
                </p>
              ) : (
                <ul className="m-0 list-none p-0 [&>li:last-child>button]:border-b-0">
                  {zoneRows.map((z) => (
                    <li key={z.zone}>
                      <ZoneDialog
                        zone={z.zone}
                        domains={z.domains}
                        attention={z.attention}
                        canEdit={canEdit}
                      />
                    </li>
                  ))}
                </ul>
              )}
            </Panel>
          )}
          {byHand.length > 0 && (
            <Panel title="Set by hand">
              <p className="m-0 border-b px-4 py-3 text-meta text-muted-foreground">
                Pantalan doesn't keep these Domains' DNS records: each needs an{" "}
                <span className="font-mono">A</span> record at its App Node's Public IP, set where
                its DNS is.
              </p>
              <Table
                bare
                stack
                label="Domains set by hand"
                head={["Domain", "App", "A record points at", "Action"]}
              >
                {byHand.map((r) => (
                  <ByHandRow
                    key={r.domain.hostname}
                    {...r}
                    ip={ipOf(r.app)}
                    inZone={!!cf && canEdit && zoneOf(zones, r.domain.hostname) !== ""}
                  />
                ))}
              </Table>
            </Panel>
          )}
          {all.length === 0 && (
            <p className="m-0 text-muted-foreground">
              No Domains yet. An App's Domains tab adds one.
            </p>
          )}
        </>
      )}
    </Page>
  );
}

function DomainCell({ app, domain }: AppDomain) {
  return (
    <Td mono>
      <span className="inline-flex items-center gap-1">
        <Link to={`/apps/${app.id}/domains`} className={rowLink}>
          {domain.hostname}
        </Link>
        <CopyButton text={domain.hostname} />
      </span>
    </Td>
  );
}

function AppCell({ app }: { app: { id: string; name: string } }) {
  return (
    <Td>
      <Link to={`/apps/${app.id}`} className={rowLink}>
        {app.name}
      </Link>
    </Td>
  );
}

/** A Domain whose record failed or is in conflict: why, and what fixes it. */
function AttentionRow({ app, domain }: AppDomain) {
  const replace = useReplaceDNSRecord(app.id);
  const conflict = domain.dns_record.status === DNSRecordConflict;
  return (
    <tr>
      <DomainCell app={app} domain={domain} />
      <AppCell app={app} />
      <td className="border-b border-hairline px-4 py-2 align-top text-meta whitespace-normal">
        <span className="grid justify-items-start gap-1">
          <DNSRecordBadge status={domain.dns_record.status} />
          <span className="max-w-[48ch] text-muted-foreground">
            {conflict ? (
              <>
                It already has{" "}
                <span className="font-mono text-code">{domain.dns_record.conflict}</span>.
              </>
            ) : (
              domain.dns_record.error
            )}
          </span>
          {replace.error && <FormAlert>{replace.error.message}</FormAlert>}
        </span>
      </td>
      <Td>
        <button
          type="button"
          disabled={replace.isPending}
          onClick={() => replace.mutate(domain.hostname)}
          aria-label={`${conflict ? "Replace it" : "Try again"}: ${domain.hostname}`}
          className={buttonClass.small}
        >
          {replace.isPending && <Spinner />}
          {replace.isPending ? "Replacing…" : conflict ? "Replace it" : "Try again"}
        </button>
      </Td>
    </tr>
  );
}

/**
 * A Domain whose record the Admin sets by hand: where it must point and,
 * in a Zone the Connection sees, a way to let Pantalan keep it again.
 */
function ByHandRow({ app, domain, ip, inZone }: AppDomain & { ip?: string; inZone: boolean }) {
  const replace = useReplaceDNSRecord(app.id);
  return (
    <tr>
      <DomainCell app={app} domain={domain} />
      <AppCell app={app} />
      <Td mono>
        {ip ? (
          <span className="inline-flex items-center gap-1">
            {ip}
            <CopyButton text={ip} />
          </span>
        ) : (
          <span className="font-sans text-muted-foreground">Not known yet</span>
        )}
      </Td>
      <Td>
        {inZone && (
          <Dialog
            label="Let Pantalan keep it"
            openerClass={buttonClass.small}
            openerLabel={`Let Pantalan keep it: ${domain.hostname}`}
            width="sm"
            described
            lazy
          >
            {({ titleId, descriptionId, close }) => (
              <div className="grid gap-4 p-5">
                <h2 id={titleId} className="m-0 text-base font-semibold">
                  Let Pantalan keep the DNS record of{" "}
                  <span className="font-mono">{domain.hostname}</span>?
                </h2>
                <p id={descriptionId} className="m-0 text-meta">
                  Pantalan replaces its <span className="font-mono">A</span>,{" "}
                  <span className="font-mono">AAAA</span> and{" "}
                  <span className="font-mono">CNAME</span> records with its own{" "}
                  <span className="font-mono">A</span> record at the Public IP of the App Node, and
                  keeps it pointed there from then on.
                </p>
                {replace.error && <FormAlert>{replace.error.message}</FormAlert>}
                <div className="flex flex-wrap justify-end gap-2">
                  <button type="button" onClick={close} className={buttonClass.secondary}>
                    Cancel
                  </button>
                  <button
                    type="button"
                    disabled={replace.isPending}
                    onClick={() => replace.mutate(domain.hostname, { onSuccess: close })}
                    className={buttonClass.primary}
                  >
                    {replace.isPending && <Spinner />}
                    {replace.isPending ? "Replacing…" : "Let Pantalan keep it"}
                  </button>
                </div>
              </div>
            )}
          </Dialog>
        )}
      </Td>
    </tr>
  );
}
