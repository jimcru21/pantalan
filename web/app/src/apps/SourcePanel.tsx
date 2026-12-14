import type { App } from "@/api/generated/httpapi";
import { SourceFields } from "@/apps/AppFields";
import { GroupPanel } from "@/apps/SettingsPanel";

/**
 * The Settings tab's Source: a git repository and its branch, or an
 * Image and its registry login, whose Password is never shown and is
 * kept when left blank.
 */
export function SourcePanel({ app, offline }: { app: App; offline: boolean }) {
  return (
    <GroupPanel app={app} group="source" title="Source" offline={offline}>
      {(fields, saved) => <SourceFields {...fields} initial={saved} />}
    </GroupPanel>
  );
}
