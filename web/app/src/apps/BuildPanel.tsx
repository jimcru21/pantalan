import { BuildImage } from "@/api/generated/domain";
import type { App } from "@/api/generated/httpapi";
import { BuildTypeField, DockerfileFields } from "@/apps/AppFields";
import { GroupPanel } from "@/apps/SettingsPanel";

/**
 * The Settings tab's Build: the build type and, for a Dockerfile build,
 * its path, context and stage. None while the App's saved Source is an
 * Image, which is never built.
 */
export function BuildPanel({ app, offline }: { app: App; offline: boolean }) {
  if (app.build_type === BuildImage) return null;
  return (
    <GroupPanel app={app} group="build" title="Build" offline={offline}>
      {(fields) => (
        <>
          <BuildTypeField {...fields} />
          <DockerfileFields {...fields} />
        </>
      )}
    </GroupPanel>
  );
}
