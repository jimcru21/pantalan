import { Link } from "react-router";
import { isInProgress } from "@/api/apps";
import type { Deployment } from "@/api/generated/domain";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { formatRevision, formatUTCDateTime } from "@/lib/format";

/**
 * An App's Deployments still on their way, in the order the server runs
 * them (oldest first): one at a time per App, so two quick deploys wait in
 * turn rather than race. Nothing shows when none is on its way.
 */
export function Queue({ deployments }: { deployments: Deployment[] }) {
  const queue = deployments.filter((d) => isInProgress(d.status)).reverse();
  if (queue.length === 0) return null;
  return (
    <section aria-label="Queue" className="rounded-lg border border-warn/30 bg-warn-soft shadow-xs">
      <ol className="m-0 list-none p-0">
        {queue.map((d, i) => (
          <li
            key={d.id}
            className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-warn/20 px-4 py-2.5 text-meta last:border-b-0"
          >
            {queue.length > 1 && (
              <span className="text-muted-foreground tabular-nums">{i + 1}</span>
            )}
            <span className="font-mono text-code">
              <DeploymentLink deployment={d} />
            </span>
            <DeploymentStatus status={d.status} />
            <span>
              <span className="font-mono text-code">{d.ref}</span>
              {d.commit && (
                <>
                  {" "}
                  at <span className="font-mono text-code">{formatRevision(d.commit)}</span>
                </>
              )}
              , queued {formatUTCDateTime(d.created_at)} UTC
            </span>
          </li>
        ))}
      </ol>
    </section>
  );
}

/** A link to a Deployment's page, named by its ID. */
export function DeploymentLink({ deployment }: { deployment: Deployment }) {
  return (
    <Link
      to={`/apps/${encodeURIComponent(deployment.app_id)}/deployments/${encodeURIComponent(deployment.id)}`}
    >
      {deployment.id}
    </Link>
  );
}
