import type { ReactNode } from "react";
import { Link } from "react-router";
import type { Deployment } from "@/api/generated/domain";
import { DeploymentLogDeleted } from "@/api/generated/httpapi";
import { appPaths } from "@/api/paths";
import { useLogStream } from "@/api/streams";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { Dialog } from "@/components/dialog";
import { buttonClass } from "@/components/form";
import { formatDuration, formatUTCDateTime, revisionLabel } from "@/lib/format";
import { cn } from "@/lib/utils";
import { LogView } from "@/logs/LogView";

/**
 * A Deployment's own output, streamed live while it runs. The stream
 * keeps going while the Admin is elsewhere, until it's done.
 */
export function DeploymentLog({
  appId,
  deploymentId,
  className,
}: {
  appId: string;
  deploymentId: string;
  className?: string;
}) {
  const stream = useLogStream(appPaths.deploymentLogStream(appId, deploymentId), {
    keepRunning: true,
  });
  return (
    <LogView
      stream={stream}
      label="Deployment Log"
      className={className}
      end={
        stream.done === DeploymentLogDeleted
          ? "The Deployment was deleted with its App."
          : undefined
      }
    />
  );
}

/** Opens a Deployment's whole log as plain text, in a new tab. */
export function PlainLogLink({ appId, deploymentId }: { appId: string; deploymentId: string }) {
  return (
    <a
      href={appPaths.deploymentLog(appId, deploymentId)}
      target="_blank"
      rel="noreferrer"
      className="text-meta"
    >
      Full log as plain text
    </a>
  );
}

/**
 * A Deployment's ID that opens its Deployment Log in a modal dialog, over
 * the page: what was deployed and when on top, the log filling the rest,
 * and a way to the Deployment's own page.
 */
export function DeploymentLink({
  deployment: d,
  label,
}: {
  deployment: Deployment;
  label?: string;
}) {
  const page = `/apps/${encodeURIComponent(d.app_id)}/deployments/${encodeURIComponent(d.id)}`;
  return (
    <Dialog
      label={label ?? d.id}
      openerClass={cn("cursor-pointer text-primary hover:underline", !label && "font-mono")}
      width="log"
      lazy
    >
      {({ titleId, close }) => (
        <div>
          <div className="flex items-start justify-between gap-3 px-5 pt-4 pb-3">
            <h2
              id={titleId}
              className="m-0 flex flex-wrap items-center gap-2.5 text-base font-semibold"
            >
              <DeploymentStatus status={d.status} />
              Deployment <span className="font-mono text-code break-all">{d.id}</span>
            </h2>
            <button
              type="button"
              onClick={close}
              aria-label="Close"
              className="-mt-1 -mr-2 cursor-pointer rounded-sm px-2 text-xl leading-8 text-muted-foreground hover:bg-secondary hover:text-foreground"
            >
              ×
            </button>
          </div>
          <dl className="m-0 flex flex-wrap gap-x-8 gap-y-2 border-b px-5 pb-3.5 text-meta">
            <Fact term="Ref" mono>
              {d.ref}
            </Fact>
            <Fact term={revisionLabel(d)} mono>
              {d.commit || <Pending />}
            </Fact>
            <Fact term="Started">{formatUTCDateTime(d.created_at)} UTC</Fact>
            <Fact term="Took">
              {d.finished_at ? (
                formatDuration((Date.parse(d.finished_at) - Date.parse(d.created_at)) / 1000)
              ) : (
                <Pending />
              )}
            </Fact>
            {d.error && (
              <Fact term="Error">
                <span className="text-destructive">{d.error}</span>
              </Fact>
            )}
          </dl>
          <DeploymentLog
            appId={d.app_id}
            deploymentId={d.id} // Fills the window under the facts, over the footer.
            className="h-[calc(100dvh-17rem)] max-h-none min-h-60 px-5"
          />
          <div className="flex flex-wrap items-center justify-between gap-3 border-t px-5 py-3">
            <PlainLogLink appId={d.app_id} deploymentId={d.id} />
            <div className="flex gap-2">
              <Link to={page} className={buttonClass.secondary}>
                Open Deployment page
              </Link>
              <button type="button" onClick={close} className={buttonClass.secondary}>
                Close
              </button>
            </div>
          </div>
        </div>
      )}
    </Dialog>
  );
}

function Fact({ term, mono, children }: { term: string; mono?: boolean; children: ReactNode }) {
  return (
    <div className="grid gap-0.5">
      <dt className="text-muted-foreground">{term}</dt>
      <dd className={mono ? "m-0 font-mono text-code" : "m-0"}>{children}</dd>
    </div>
  );
}

function Pending() {
  return <span className="text-muted-foreground">–</span>;
}
