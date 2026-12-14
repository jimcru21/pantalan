import type { App } from "@/api/generated/httpapi";
import { NameField, ProjectField } from "@/apps/AppFields";
import { GroupPanel } from "@/apps/SettingsPanel";
import { Facts } from "@/components/panel";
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
          <Facts
            className="p-0 text-meta"
            facts={[
              // What other Apps in the Project reach this one by, on its network.
              ["Internal name", <span className="font-mono text-code">{app.internal_name}</span>],
              ["Created", <Time at={app.created_at} />],
            ]}
          />
        </>
      )}
    </GroupPanel>
  );
}
