import type { App } from "@/api/generated/httpapi";
import { PortField } from "@/apps/AppFields";
import { GroupPanel } from "@/apps/SettingsPanel";

/**
 * The Settings tab's Port: the port the App listens on, empty to detect
 * it, with the port its live Deployment detected when it sets none.
 */
export function PortPanel({
  app,
  detected,
  offline,
}: {
  app: App;
  detected?: number;
  offline: boolean;
}) {
  return (
    <GroupPanel app={app} group="port" title="Port" offline={offline}>
      {(fields) => (
        <>
          <PortField {...fields} />
          {!app.port && !!detected && (
            <p className="m-0 text-meta">
              Its live Deployment detected port{" "}
              <span className="font-mono text-code">{detected}</span>.
            </p>
          )}
        </>
      )}
    </GroupPanel>
  );
}
