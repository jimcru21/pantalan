import type { ReactNode } from "react";
import { useBackupDestination } from "@/api/backup-destination";
import { useCloudflareConnection } from "@/api/cloudflare";
import { useDashboardDomain } from "@/api/dashboard-domain";
import { useUpgrade } from "@/api/upgrade";
import { Release } from "@/components/release";
import { useFocusAnchor } from "@/lib/focus-anchor";
import { BackupDestinationPanel } from "@/settings/BackupDestinationPanel";
import { CloudflareConnectionPanel } from "@/settings/CloudflareConnectionPanel";
import { DashboardDomainPanel } from "@/settings/DashboardDomainPanel";
import { PasswordPanel } from "@/settings/PasswordPanel";
import { UpgradesPanel } from "@/settings/UpgradesPanel";
import { MetaReserve, Page } from "@/shell/Page";

/**
 * The Dashboard's settings. Each section is an anchor that Notifications can link to.
 */
export function SettingsPage() {
  // Scrolls to an anchor once the rows above it are read and have their height.
  const reads = [
    useUpgrade(),
    useDashboardDomain(),
    useCloudflareConnection(),
    useBackupDestination(),
  ];
  useFocusAnchor(reads.every((q) => !q.isPending));
  return (
    <Page title="Settings" meta={<Summary />}>
      <div className="grid max-w-[60.5rem] divide-y">
        <UpgradesPanel />
        <DashboardDomainPanel />
        <CloudflareConnectionPanel />
        <BackupDestinationPanel />
        <PasswordPanel />
      </div>
    </Page>
  );
}

/** The Release, the Dashboard Domain and the Cloudflare account, as read so far. */
function Summary() {
  const upgrade = useUpgrade().data;
  const domain = useDashboardDomain().data;
  const cloudflare = useCloudflareConnection().data;
  const facts: [string, ReactNode][] = [];
  if (upgrade)
    facts.push([
      "Release",
      <>
        <Release name={upgrade.running} />
        {upgrade.newer && (
          <>
            , <Release name={upgrade.latest} /> available
          </>
        )}
      </>,
    ]);
  if (domain)
    facts.push([
      "Dashboard Domain",
      domain.hostname ? <span className="font-mono text-code">{domain.hostname}</span> : "None",
    ]);
  if (cloudflare)
    facts.push(["Cloudflare", cloudflare.connection?.account_name ?? "Not connected"]);
  if (!facts.length) return <MetaReserve />;
  return (
    <dl className="m-0 flex min-h-5 flex-wrap items-center gap-x-5 gap-y-1 text-meta text-muted-foreground">
      {facts.map(([term, value]) => (
        <div key={term} className="flex min-w-0 flex-wrap items-baseline gap-x-1.5">
          <dt className="whitespace-nowrap">{term}</dt>
          <dd className="m-0 min-w-0 text-foreground [overflow-wrap:anywhere]">{value}</dd>
        </div>
      ))}
    </dl>
  );
}
