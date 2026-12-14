import type { App } from "@/api/generated/httpapi";
import { SourceFields, valuesOf } from "@/apps/AppForm";
import { GroupPanel } from "@/apps/SettingsPanel";

/**
 * The Settings tab's Source: a git repository and its branch, or an
 * Image and its registry login, whose Password is never shown and is
 * kept when left blank.
 */
export function SourcePanel({ app, offline }: { app: App; offline: boolean }) {
  return (
    <GroupPanel
      app={app}
      group="source"
      id="source"
      title="Source"
      offline={offline}
      note="Takes effect on the next Deployment. Saving doesn't deploy."
      saved="Saved. It applies from the next Deployment."
    >
      {(fields) => <SourceFields {...fields} initial={valuesOf(app)} />}
    </GroupPanel>
  );
}
