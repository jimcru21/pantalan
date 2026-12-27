import { useOutletContext } from "react-router";
import type { App } from "@/api/generated/httpapi";
import { HealthFields } from "@/apps/AppFields";
import { AppNodePanel } from "@/apps/AppNodePanel";
import { BuildPanel } from "@/apps/BuildPanel";
import { DeleteAppButton } from "@/apps/DeleteAppButton";
import { GeneralPanel } from "@/apps/GeneralPanel";
import { LimitsPanel } from "@/apps/LimitsPanel";
import { PortPanel } from "@/apps/PortPanel";
import { RateLimitPanel } from "@/apps/RateLimitPanel";
import { GroupPanel } from "@/apps/SettingsPanel";
import { SourcePanel } from "@/apps/SourcePanel";
import { CopyButton } from "@/components/copy-button";
import { docs } from "@/lib/docs";
import { useFocusAnchor } from "@/lib/focus-anchor";
import type { AppTab } from "@/pages/AppPage";
import { SettingsDraftGuard } from "@/settings/SettingsDraftGuard";
import { SettingsSection } from "@/settings/SettingsSection";

export function AppSettingsTab() {
  const { app, offline } = useOutletContext<AppTab>();
  useFocusAnchor();
  const live = app.deployment_summary?.live;
  return (
    <SettingsDraftGuard key={app.id} title="App Settings">
      <div className="grid max-w-[60.5rem] gap-6">
        <div className="grid divide-y">
          <GeneralPanel app={app} offline={offline} />
          <AppNodePanel app={app} offline={offline} />
          <SourcePanel app={app} offline={offline} />
          <BuildPanel app={app} offline={offline} />
          <PortPanel app={app} detected={live?.port} offline={offline} />
          <GroupPanel
            app={app}
            group="health-check"
            title="Health check"
            offline={offline}
            note="Applies to future Deployments only. Saving doesn't deploy or change queued work."
          >
            {(fields) => (
              <HealthFields
                {...fields}
                hasServingDomain={app.domains.some((d) => !d.redirect_to)}
              />
            )}
          </GroupPanel>
          <LimitsPanel app={app} offline={offline} />
          <RateLimitPanel app={app} offline={offline} />
          <ApiPanel app={app} />
        </div>
        <section
          aria-label="Delete this App"
          className="rounded-md border border-destructive/30 bg-card shadow-card"
        >
          <h2 className="m-0 border-b border-destructive/30 px-4 py-3 text-sm font-semibold text-destructive">
            Delete this App
          </h2>
          <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
            <p className="m-0 max-w-[70ch] text-meta text-muted-foreground">
              Removes its container, images, routes, Domains, Volumes and their files, Deployment
              Logs, history, settings and env vars from this Node. This can't be undone.
            </p>
            <DeleteAppButton app={app} deployments={app.deployment_summary?.total} />
          </div>
        </section>
      </div>
    </SettingsDraftGuard>
  );
}

function ApiPanel({ app }: { app: App }) {
  const curl = `curl -X POST ${window.location.origin}/api/v1/apps/${app.id}/deployments -H "Authorization: Bearer $PANTALAN_ADMIN_TOKEN"`;
  return (
    <SettingsSection
      id="api"
      title="API"
      description={
        <p className="[overflow-wrap:anywhere]">
          Deploy from a script or CI with the Admin Token, kept as PANTALAN_ADMIN_TOKEN in{" "}
          <span className="font-mono text-code">/etc/pantalan/pantalan.env</span> on the Node.{" "}
          <a href={docs.adminAccount} target="_blank" rel="noreferrer">
            Learn more
          </a>
        </p>
      }
    >
      <div className="p-4 text-meta">
        <div className="flex items-start gap-2 rounded-sm border bg-background px-3 py-2">
          <code className="min-w-0 flex-1 font-mono text-code [overflow-wrap:anywhere]">
            {curl}
          </code>
          <CopyButton text={curl} />
        </div>
      </div>
    </SettingsSection>
  );
}
