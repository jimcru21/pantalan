import type { ReactNode } from "react";
import { Link } from "react-router";
import type { AppListItem, Node } from "@/api/generated/httpapi";
import { useApps, useDeployments } from "@/api/apps";
import { useProjects } from "@/api/projects";
import { DeploymentLink } from "@/apps/DeploymentLog";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { RedeployButton } from "@/apps/RedeployButton";
import { formatAge, revisionLabel } from "@/lib/format";
import { isEarlier } from "@/pages/DeploymentPage";

/**
 * What needs the Admin, in words, one row each with its fix: every App
 * whose latest Deployment failed, then each reason the Node isn't ok.
 * Not rendered when there is nothing.
 */
export function Attention({ node, onOpenDocker }: { node?: Node; onOpenDocker: () => void }) {
  const apps = useApps();
  const failed = (apps.data ?? []).filter((a) => a.latest_deployment?.status === "failed");
  const projects = useProjects({ enabled: failed.length > 0 });
  const projectName = (id: string) => projects.data?.find((p) => p.id === id)?.name ?? "";

  const rows: ReactNode[] = failed.map((app) => (
    <FailedApp key={app.id} app={app} project={projectName(app.project_id)} />
  ));
  if (node && node.status.level !== "ok") {
    for (const reason of node.status.reasons) {
      rows.push(
        <Row key={reason} pill={<Pill>{levelPill[node.status.level] ?? "Warning"}</Pill>}>
          <p className="m-0 min-w-0 flex-1">{reason}</p>
          {/* shortcut: reasons are plain strings, so a full disk is told by its wording; match a kind once the API has one */}
          {reason.startsWith("Disk ") && (
            <a href="#docker" onClick={onOpenDocker}>
              Open Docker disk usage
            </a>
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

const levelPill: Record<string, string> = { warn: "Warning", down: "Down", off: "Unknown" };

function Pill({ children }: { children: ReactNode }) {
  return (
    <span className="rounded-full bg-warn-soft px-2 py-px text-2xs font-semibold whitespace-nowrap text-warn">
      {children}
    </span>
  );
}

function Row({ pill, children }: { pill: ReactNode; children: ReactNode }) {
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t border-hairline px-4 py-3">
      {pill}
      {children}
    </li>
  );
}

function FailedApp({ app, project }: { app: AppListItem; project: string }) {
  const d = app.latest_deployment!;
  // The list carries only the newest Deployment: the App's own list says
  // whether an earlier one is still serving.
  const deployments = useDeployments(app.id);
  const live = deployments.data?.some((dep) => dep.status === "live");
  return (
    <Row pill={<DeploymentStatus status="failed" />}>
      <p className="m-0 min-w-0 flex-1">
        <Link to={`/apps/${encodeURIComponent(app.id)}`} className="font-semibold">
          {app.name}
        </Link>{" "}
        in {project} failed to deploy {formatAge(d.finished_at ?? d.created_at)}
        {d.error ? (
          <>
            : <span className="text-destructive">{d.error}</span>.
          </>
        ) : (
          "."
        )}
        {live && " The previous Deployment is still live."}
      </p>
      <DeploymentLink deployment={d} label="View Deployment Log" />
      {isEarlier(d) && (
        <RedeployButton appId={app.id} deploymentId={d.id} revision={revisionLabel(d)} />
      )}
    </Row>
  );
}
