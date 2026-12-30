import type { ReactNode } from "react";
import { Link, Navigate, useLocation, useMatch } from "react-router";
import { useCloudflareConnection } from "@/api/cloudflare";
import { useDashboardDomain } from "@/api/dashboard-domain";
import { CertificateFailed, CertificateIssued } from "@/api/generated/domain";
import { useCurrentSession } from "@/api/sessions";
import { useUpgrade } from "@/api/upgrade";
import { ReadError } from "@/components/read-error";
import { Release } from "@/components/release";
import { Loading } from "@/components/spinner";
import { useFocusAnchor } from "@/lib/focus-anchor";
import { AuthenticatorPanel } from "@/settings/AuthenticatorPanel";
import { BackupDestinationPanel } from "@/settings/BackupDestinationPanel";
import { CloudflareConnectionPanel } from "@/settings/CloudflareConnectionPanel";
import { DashboardDomainPanel } from "@/settings/DashboardDomainPanel";
import { InstallationBackupKeysPanel } from "@/settings/InstallationBackupKeysPanel";
import { InstallationBackupsPanel } from "@/settings/InstallationBackupsPanel";
import { InstallationBackupVerificationPanel } from "@/settings/InstallationBackupVerificationPanel";
import { PasswordPanel } from "@/settings/PasswordPanel";
import { SettingsDraftGuard } from "@/settings/SettingsDraftGuard";
import { UpgradesPanel } from "@/settings/UpgradesPanel";
import { Page } from "@/shell/Page";
import { Tabs, type Tab } from "@/shell/Tabs";

const networkPath = "/settings/network";
const accountPath = "/settings/account";
const settingsTabs: Tab[] = [
  ["/settings", "System"],
  [networkPath, "Network"],
  [accountPath, "Account"],
];

/**
 * The Dashboard's settings. Each section is an anchor that Notifications can link to.
 */
export function SettingsPage() {
  const onNetwork = useMatch(networkPath) !== null;
  const onAccount = useMatch(accountPath) !== null;
  const { hash, search } = useLocation();

  // Preserve section links from before the Settings tabs.
  if (!onNetwork && !onAccount) {
    const pathname =
      hash === "#dashboard-domain" || hash === "#cloudflare"
        ? networkPath
        : hash === "#password"
          ? accountPath
          : null;
    if (pathname) return <Navigate to={{ pathname, search, hash }} replace />;
  }

  return (
    <SettingsDraftGuard title="Settings">
      <Page
        title="Settings"
        meta={!onAccount && <Summary />}
        tabs={<Tabs label="Settings" tabs={settingsTabs} />}
      >
        <div className="@container/settings max-w-[60.5rem]">
          {!onNetwork && !onAccount && (
            <Link
              to="#backup-destination"
              className="link mb-3 inline-flex min-h-6 items-center text-meta @min-[44rem]/settings:hidden"
            >
              Jump to Backup destination
            </Link>
          )}
          {onAccount ? (
            <AccountSettings />
          ) : (
            <SettingsGroup>
              {onNetwork ? (
                <>
                  <DashboardDomainPanel />
                  <CloudflareConnectionPanel />
                </>
              ) : (
                <>
                  <UpgradesPanel />
                  <BackupDestinationPanel />
                  <InstallationBackupKeysPanel />
                  <InstallationBackupsPanel />
                  <InstallationBackupVerificationPanel />
                </>
              )}
            </SettingsGroup>
          )}
        </div>
      </Page>
    </SettingsDraftGuard>
  );
}

function AccountSettings() {
  const session = useCurrentSession();
  useFocusAnchor();
  return (
    <>
      <Link
        to="#authenticator"
        className="link mb-3 inline-flex min-h-8 items-center text-meta @min-[44rem]/settings:hidden"
      >
        Jump to two-factor sign-in
      </Link>
      {session.error ? (
        <div className="mb-4">
          <ReadError query={session} what="Account status" inline />
        </div>
      ) : session.isPending ? (
        <Loading what="Account status" />
      ) : null}
      <div className="grid divide-y [--input:color-mix(in_srgb,var(--muted-foreground)_75%,var(--card))]">
        <PasswordPanel session={session.data} />
        <AuthenticatorPanel enabled={session.data?.authenticator_enabled} />
      </div>
    </>
  );
}

function SettingsGroup({ children }: { children: ReactNode }) {
  // Wait for the header summary and any rows above the anchor to have their height.
  const upgrade = useUpgrade();
  const domain = useDashboardDomain();
  const cloudflare = useCloudflareConnection();
  useFocusAnchor(!upgrade.isPending && !domain.isPending && !cloudflare.isPending);
  return <div className="grid divide-y">{children}</div>;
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
      domain.hostname ? (
        <>
          <span className="font-mono text-code">{domain.hostname}</span>
          {domain.certificate.status === CertificateFailed
            ? " (Certificate failed)"
            : domain.certificate.status !== CertificateIssued && " (HTTPS not ready)"}
        </>
      ) : (
        "None"
      ),
    ]);
  if (cloudflare)
    facts.push(["Cloudflare", cloudflare.connection?.account_name ?? "Not connected"]);
  return (
    <dl className="m-0 flex min-h-5 flex-wrap items-start gap-x-5 gap-y-1 text-meta text-muted-foreground max-sm:grid max-sm:min-h-17 max-sm:grid-cols-[auto_minmax(0,1fr)] max-sm:content-start max-sm:gap-x-3">
      {facts.map(([term, value]) => (
        <div
          key={term}
          className="flex min-w-0 items-baseline gap-x-1.5 max-sm:col-span-2 max-sm:grid max-sm:grid-cols-subgrid"
        >
          <dt className="whitespace-nowrap">{term}</dt>
          <dd className="m-0 min-w-0 text-foreground wrap-anywhere">{value}</dd>
        </div>
      ))}
    </dl>
  );
}
