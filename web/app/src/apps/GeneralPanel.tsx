import type { App } from "@/api/generated/httpapi";
import { NameField, ProjectField } from "@/apps/AppForm";
import { GroupPanel } from "@/apps/SettingsPanel";
import { Time } from "@/components/time";

/**
 * The Settings tab's General: the App's Name and Project, which apply to
 * its live Deployment at once, then its Internal name and when it was
 * created, read-only.
 */
export function GeneralPanel({ app, offline }: { app: App; offline: boolean }) {
  return (
    <GroupPanel
      app={app}
      group="general"
      id="general"
      title="General"
      offline={offline}
      note="A new Name or Project applies to the live Deployment at once. Saving doesn't deploy."
      saved="Saved."
    >
      {(fields) => (
        <>
          <div className="grid gap-4.5 sm:grid-cols-2">
            <NameField {...fields} />
            <ProjectField {...fields} />
          </div>
          <dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-6 gap-y-2 text-meta">
            {/* What other Apps in the Project reach this one by, on its network. */}
            <dt className="text-muted-foreground">Internal name</dt>
            <dd className="m-0 font-mono text-code [overflow-wrap:anywhere]">
              {app.internal_name}
            </dd>
            <dt className="text-muted-foreground">Created</dt>
            <dd className="m-0">
              <Time at={app.created_at} />
            </dd>
          </dl>
        </>
      )}
    </GroupPanel>
  );
}
