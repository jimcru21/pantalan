import { useEffect, type ReactNode } from "react";
import { useParams } from "react-router";
import { useQueryClient } from "@tanstack/react-query";
import { type Deployment, DeploymentFailed } from "@/api/generated/domain";
import {
  appKeys,
  isEarlier,
  isInProgress,
  isNotFound,
  liveOf,
  useApp,
  useDeployments,
} from "@/api/apps";
import { isCancellable, useDeployment } from "@/api/deployments";
import { CancelButton } from "@/apps/CancelButton";
import { DeploymentLog, PlainLogLink, StillServing } from "@/apps/DeploymentLog";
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
  const app = useApp(appId);
  const deployment = useDeployment(appId, deploymentId);
  const deployments = useDeployments(appId);
  const finished = deployment.data !== undefined && !isInProgress(deployment.data.status);

  // Once it's final the App's other Deployments may have moved too (the
  // one it replaced is superseded): read them again.
  const client = useQueryClient();
  useEffect(() => {
    if (finished)
      void client.invalidateQueries({ queryKey: appKeys.deployments(appId), exact: true });
  }, [finished, client, appId]);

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
          <Loading what="the Deployment" />
        )}
      </Page>
    );
  }

  const live = liveOf(deployments.data);
  return (
    <Page title={title} up={up}>
      <Panel
        title="Deployment"
        action={
          isEarlier(deployment.data) ? (
            <RedeployButton
              appId={appId}
              deploymentId={deploymentId}
              revision={revisionLabel(deployment.data)}
            />
          ) : (
            isCancellable(deployment.data) && (
              <CancelButton appId={appId} deploymentId={deploymentId} />
            )
          )
        }
      >
        <Facts facts={facts(deployment.data)} />
        {deployment.data.status === DeploymentFailed && live && (
          <p className="m-0 border-t px-4 py-3">
            <StillServing live={live} />
          </p>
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
