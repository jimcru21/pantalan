import type { ReactNode } from "react";
import { Link } from "react-router";
import { type AppListItem, type Node, StatusOK } from "@/api/generated/httpapi";
import { isEarlier, useApps } from "@/api/apps";
import {
  AppStateRunning,
  AppStateStopped,
  CertificateFailed,
  type Domain,
  DeploymentFailed,
} from "@/api/generated/domain";
import { useRetryCertificate } from "@/api/domains";
import { useProjectName } from "@/api/projects";
import { DeploymentLink } from "@/apps/DeploymentLog";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { RedeployButton } from "@/apps/RedeployButton";
import { pillClass } from "@/components/status-pill";
import { nodeLevels } from "@/components/node-level";
import { formatAge, revisionLabel } from "@/lib/format";
import { buttonClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";
import { explainCertificateError, explainDeployError } from "@/lib/explain";
import { nodeInventoryPath } from "@/lib/node-inventory";
import { EditAppButton } from "@/apps/EditAppButton";

/**
 * What needs the Admin, in words, one row each with its fix: every App
 * whose latest Deployment failed (but a stopped one), every Domain that's
 * on whose Certificate failed, then each reason the Node isn't ok.
 * Not rendered when there is nothing.
 */
export function Attention({ node }: { node?: Node }) {
  const apps = useApps();
  const failed = (apps.data ?? []).filter(
    (a) => a.latest_deployment?.status === DeploymentFailed && a.state !== AppStateStopped,
  );
  const certificates = (apps.data ?? []).flatMap((app) =>
    app.domains
      .filter((d) => d.enabled && d.certificate.status === CertificateFailed)
      .map((domain) => ({ app, domain })),
  );
  const projectName = useProjectName({ enabled: failed.length > 0 });

  const rows: ReactNode[] = failed.map((app) => (
    <FailedApp key={app.id} app={app} project={projectName(app.project_id)} />
  ));
  for (const { app, domain } of certificates) {
    rows.push(<FailedCertificate key={domain.hostname} app={app} domain={domain} />);
  }
  if (node && node.status.level !== StatusOK) {
    for (const reason of node.status.reasons) {
      rows.push(
        <Row
          key={reason}
          pill={
            <span className={cn(pillClass, "text-warn")}>
              {nodeLevels[node.status.level]?.label}
            </span>
          }
        >
          <p className="m-0 min-w-0 flex-1 max-sm:w-full">{reason}</p>
          {/* shortcut: reasons are plain strings, so a full disk is told by its wording; match a kind once the API has one */}
          {reason.startsWith("Disk ") && (
            <Link to={`${nodeInventoryPath}?tab=docker#disk-usage`}>Open Docker disk usage</Link>
          )}
        </Row>,
      );
    }
  }
  if (rows.length === 0) return null;
  return (
    <section
      aria-label="Needs attention"
      className="min-w-0 overflow-hidden rounded-md border border-warn bg-card shadow-card"
    >
      <h2 className="m-0 bg-warn-soft px-4 py-3 text-sm font-semibold text-warn">
        {rows.length === 1 ? "1 thing needs attention" : `${rows.length} things need attention`}
      </h2>
      <ul className="m-0 list-none p-0">{rows}</ul>
    </section>
  );
}

function Row({ pill, children }: { pill: ReactNode; children: ReactNode }) {
  return (
    // Stacked on a phone, so the words get the full width.
    <li className="grid justify-items-start gap-2 border-t border-hairline px-4 py-3 sm:flex sm:flex-wrap sm:items-center sm:gap-x-3">
      {pill}
      {children}
    </li>
  );
}

function FailedApp({ app, project }: { app: AppListItem; project: string }) {
  const d = app.latest_deployment!;
  const explained = explainDeployError(d.error);
  return (
    <Row pill={<DeploymentStatus status={DeploymentFailed} />}>
      <p className="m-0 min-w-0 flex-1 max-sm:w-full">
        <Link to={`/apps/${encodeURIComponent(app.id)}`} className="font-semibold hover:underline">
          {app.name}
        </Link>{" "}
        in {project} failed to deploy {formatAge(d.finished_at ?? d.created_at)}
        {explained ? (
          <>. {explained.says}</>
        ) : d.error ? (
          <>
            : <span className="text-destructive">{d.error}</span>.
          </>
        ) : (
          "."
        )}
        {app.state === AppStateRunning && " The previous Deployment is still live."}
        {explained && (
          <span className="block font-mono text-code [overflow-wrap:anywhere] text-muted-foreground">
            {d.error}
          </span>
        )}
      </p>
      {explained?.edit && (
        <EditAppButton app={app} fix={{ label: explained.edit, failure: explained.says }} />
      )}
      <DeploymentLink deployment={d} label="View Deployment Log" />
      {isEarlier(d) && (
        <RedeployButton appId={app.id} deploymentId={d.id} revision={revisionLabel(d)} />
      )}
    </Row>
  );
}

// A Domain that's on whose Certificate failed: browsers warn on it, or
// soon will, while the rest of the board can look fine.
function FailedCertificate({ app, domain: d }: { app: AppListItem; domain: Domain }) {
  const retry = useRetryCertificate(app.id);
  return (
    <Row pill={<span className={cn(pillClass, "text-destructive")}>Certificate failed</span>}>
      <p className="m-0 min-w-0 flex-1 max-sm:w-full">
        <Link
          to={`/apps/${encodeURIComponent(app.id)}/domains`}
          className="font-semibold hover:underline"
        >
          {app.name}
        </Link>{" "}
        couldn't get a Certificate for <span className="font-mono text-code">{d.hostname}</span>.
        {explainCertificateError(d.certificate.error) && (
          <> {explainCertificateError(d.certificate.error)}</>
        )}
        {d.certificate.error && (
          <span className="block font-mono text-code [overflow-wrap:anywhere] text-muted-foreground">
            {d.certificate.error}
          </span>
        )}
      </p>
      <button
        type="button"
        aria-label={`${retry.isPending ? "Retrying" : "Retry now"}: ${d.hostname}`}
        disabled={retry.isPending}
        onClick={() => retry.mutate(d.hostname)}
        className={buttonClass.small}
      >
        {retry.isPending && <Spinner />}
        {retry.isPending ? "Retrying…" : "Retry now"}
      </button>
      {retry.error && (
        <p role="alert" className="m-0 basis-full text-meta text-destructive">
          Couldn't retry the Certificate: {retry.error.message}
        </p>
      )}
    </Row>
  );
}
