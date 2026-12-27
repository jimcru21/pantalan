import type { ReactNode } from "react";
import { Link } from "react-router";
import { isEarlier, useApp } from "@/api/apps";
import { AppStateRunning, type Deployment, DeploymentFailed } from "@/api/generated/domain";
import type { App } from "@/api/generated/httpapi";
import { DeploymentLogDeleted } from "@/api/generated/httpapi";
import { isCancellable, rollbackImageStatus } from "@/api/deployments";
import { appPaths } from "@/api/paths";
import { useIsLogStreamOpen, useLogStream } from "@/api/streams";
import { CancelButton } from "@/apps/CancelButton";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { RedeployButton } from "@/apps/RedeployButton";
import { Dialog } from "@/components/dialog";
import { buttonClass } from "@/components/form";
import {
  formatRevision,
  formatTook,
  formatUTCDateTime,
  revisionLabel,
  startedAt,
} from "@/lib/format";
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
  const path = appPaths.deploymentLogStream(appId, deploymentId);
  const stream = useLogStream(path, { keepRunning: true });
  const isStreamOpen = useIsLogStreamOpen(path);
  return (
    <LogView
      key={path}
      stream={stream}
      isStreamOpen={isStreamOpen}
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
      className="link text-meta"
    >
      Full log as plain text
    </a>
  );
}

/**
 * A Deployment's ID that opens its Deployment Log in a modal dialog, over
 * the page: a failed one's error first, then what was deployed and when,
 * the log filling the rest, and ways to redeploy or cancel it or open its
 * own page.
 */
export function DeploymentLink({
  deployment: d,
  label,
}: {
  deployment: Deployment;
  label?: string;
}) {
  const page = `/apps/${encodeURIComponent(d.app_id)}/deployments/${encodeURIComponent(d.id)}`;
  const imageStatus = rollbackImageStatus(d);
  return (
    <Dialog
      label={label ?? d.id}
      openerClass={cn(
        "inline-flex cursor-pointer items-center text-primary hover:underline max-sm:min-h-6",
        !label && "font-mono",
      )}
      width="log"
      described={d.status === DeploymentFailed}
      lazy
    >
      {({ titleId, descriptionId, close }) => (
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
          {d.status === DeploymentFailed && <Failure id={descriptionId} deployment={d} />}
          <dl className="m-0 flex flex-wrap gap-x-8 gap-y-2 border-b px-5 pb-3.5 text-meta">
            <Fact term="Ref" mono>
              {d.ref}
            </Fact>
            <Fact term={revisionLabel(d)} mono>
              {d.commit || <NotYet />}
            </Fact>
            <Fact term="Started">{formatUTCDateTime(startedAt(d))} UTC</Fact>
            <Fact term="Took">{formatTook(d) ?? <NotYet />}</Fact>
            {d.rollback_of && (
              <Fact term="Rollback of" mono>
                <RollbackTarget appId={d.app_id} targetId={d.rollback_of} />
              </Fact>
            )}
            {imageStatus && <Fact term="Rollback image">{imageStatus}</Fact>}
          </dl>
          <DeploymentLog
            appId={d.app_id}
            deploymentId={d.id} // Fills the window under the facts, over the footer.
            className="h-[calc(100dvh-17rem)] max-h-none min-h-60 px-5"
          />
          <div className="flex flex-wrap items-center justify-between gap-3 border-t px-5 py-3">
            <PlainLogLink appId={d.app_id} deploymentId={d.id} />
            <div className="flex flex-wrap gap-2">
              {d.rollback_available && (
                <RedeployButton
                  appId={d.app_id}
                  deploymentId={d.id}
                  revision="Commit"
                  rollback
                  variant="primary"
                />
              )}
              {isEarlier(d) && (
                <RedeployButton
                  appId={d.app_id}
                  deploymentId={d.id}
                  revision={revisionLabel(d)}
                  variant={d.rollback_available ? "secondary" : "primary"}
                />
              )}
              {isCancellable(d) && (
                <CancelButton appId={d.app_id} deploymentId={d.id} className={buttonClass.danger} />
              )}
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

export function RollbackTarget({ appId, targetId }: { appId: string; targetId: string }) {
  return (
    <Link
      className="link font-mono text-code"
      to={`/apps/${encodeURIComponent(appId)}/deployments/${encodeURIComponent(targetId)}`}
    >
      {targetId}
    </Link>
  );
}

function Failure({ id, deployment: d }: { id: string; deployment: Deployment }) {
  const app = useApp(d.app_id, { fastPoll: false });
  return (
    <div
      id={id}
      className="mx-5 mb-3.5 rounded-sm border border-destructive/40 bg-destructive-soft px-3.5 py-3"
    >
      <b className="block font-semibold text-destructive">{d.error || "The Deployment failed."}</b>
      <ServingAfterFailure app={app} className="mt-0.5 block" />
    </div>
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

// Not yet: the Deployment hasn't got this far. ("…" is a reading still to come.)
function NotYet() {
  return <span className="text-muted-foreground">–</span>;
}

export function ServingAfterFailure({
  app,
  className,
}: {
  app: { data: App | undefined; error: Error | null };
  className: string;
}) {
  if (app.error) {
    return <span className={className}>Couldn't check whether the App is still up.</span>;
  }
  const live = app.data?.state === AppStateRunning ? app.data.deployment_summary?.live : undefined;
  if (!live) return null;
  return (
    <span className={className}>
      The App is still up: Deployment{" "}
      <Link
        to={`/apps/${encodeURIComponent(live.app_id)}/deployments/${encodeURIComponent(live.id)}`}
      >
        {live.id}
      </Link>{" "}
      ({live.ref}
      {live.commit && <> at {formatRevision(live.commit)}</>}) is still live.
    </span>
  );
}
