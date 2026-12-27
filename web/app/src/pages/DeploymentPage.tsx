import type { ReactNode } from "react";
import { useParams } from "react-router";
import { type Deployment, DeploymentFailed } from "@/api/generated/domain";
import { isEarlier, isNotFound, useApp } from "@/api/apps";
import { isCancellable, rollbackImageStatus, useDeployment } from "@/api/deployments";
import { CancelButton } from "@/apps/CancelButton";
import {
  DeploymentLog,
  PlainLogLink,
  RollbackTarget,
  ServingAfterFailure,
} from "@/apps/DeploymentLog";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { RedeployButton } from "@/apps/RedeployButton";
import { Facts, Panel } from "@/components/panel";
import { ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { formatTook, formatUTCDateTime, revisionLabel } from "@/lib/format";
import { NotFoundPage, Page } from "@/shell/Page";

/**
 * A Deployment's page, nested under its App: what was deployed (ref,
 * commit, image), when, and how it ended. Its status moves on screen while
 * it's on its way. A failed Deployment says whether the App's live
 * Deployment is still serving.
 */
export function DeploymentPage() {
  const { appId = "", deploymentId = "" } = useParams();
  const app = useApp(appId, { fastPoll: false });
  const deployment = useDeployment(appId, deploymentId);

  const up = { to: `/apps/${encodeURIComponent(appId)}`, label: app.data?.name ?? "App" };
  if (isNotFound(deployment.error)) {
    return (
      <NotFoundPage
        title="Deployment not found"
        back={
          isNotFound(app.error)
            ? { to: "/projects", label: "Back to Projects" }
            : { ...up, label: "Back to the App" }
        }
      >
        No Deployment of this App has the ID{" "}
        <code className="font-mono text-code">{deploymentId}</code>.
      </NotFoundPage>
    );
  }

  const title = `Deployment ${deploymentId}`;
  if (!deployment.data) {
    return (
      <Page title={title} up={up}>
        {deployment.error ? (
          <ReadError query={deployment} what="the Deployment" />
        ) : (
          <Loading what="the Deployment" layout="panel" />
        )}
      </Page>
    );
  }

  return (
    <Page title={title} up={up}>
      <Panel
        title="Deployment"
        action={
          <div className="flex flex-wrap gap-2">
            {deployment.data.rollback_available && (
              <RedeployButton
                appId={appId}
                deploymentId={deploymentId}
                revision="Commit"
                rollback
              />
            )}
            {isEarlier(deployment.data) && (
              <RedeployButton
                appId={appId}
                deploymentId={deploymentId}
                revision={revisionLabel(deployment.data)}
              />
            )}
            {isCancellable(deployment.data) && (
              <CancelButton appId={appId} deploymentId={deploymentId} />
            )}
          </div>
        }
      >
        <Facts facts={facts(deployment.data)} />
        {deployment.data.status === DeploymentFailed && (
          <ServingAfterFailure app={app} className="block border-t px-4 py-3" />
        )}
      </Panel>
      <DeploymentLogPanel appId={appId} deploymentId={deploymentId} />
    </Page>
  );
}

function DeploymentLogPanel({ appId, deploymentId }: { appId: string; deploymentId: string }) {
  return (
    <Panel
      title="Deployment Log"
      action={<PlainLogLink appId={appId} deploymentId={deploymentId} />}
    >
      <DeploymentLog appId={appId} deploymentId={deploymentId} />
    </Panel>
  );
}

function facts(d: Deployment): [string, ReactNode][] {
  const rows: [string, ReactNode][] = [
    ["Status", <DeploymentStatus status={d.status} />],
    ["Ref", <Mono>{d.ref}</Mono>],
    [revisionLabel(d), d.commit ? <Mono>{d.commit}</Mono> : <NotYet />],
    ["Image", d.image ? <Mono>{d.image}</Mono> : <NotYet />],
    ["Queued", utc(d.created_at)],
    ["Started", d.started_at ? utc(d.started_at) : <NotYet />],
    ["Finished", d.finished_at ? utc(d.finished_at) : <NotYet />],
  ];
  const imageStatus = rollbackImageStatus(d);
  if (imageStatus) rows.push(["Rollback image", imageStatus]);
  if (d.rollback_of)
    rows.push(["Rollback of", <RollbackTarget appId={d.app_id} targetId={d.rollback_of} />]);
  const took = formatTook(d);
  if (took) rows.push(["Took", took]);
  if (d.error) rows.push(["Error", <span className="text-destructive">{d.error}</span>]);
  return rows;
}

function utc(rfc3339: string) {
  return `${formatUTCDateTime(rfc3339)} UTC`;
}

// Not yet: the Deployment hasn't got this far. ("…" is a reading still to come.)
function NotYet() {
  return <span className="text-muted-foreground">–</span>;
}

function Mono({ children }: { children: ReactNode }) {
  return <span className="font-mono text-code">{children}</span>;
}
