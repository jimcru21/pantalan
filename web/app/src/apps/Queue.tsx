import { isInProgress } from "@/api/apps";
import type { Deployment } from "@/api/generated/domain";
import { DeploymentLink } from "@/apps/DeploymentLog";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { formatRevision, formatUTCDateTime, formatUTCTime } from "@/lib/format";
import { cn } from "@/lib/utils";

const steps = ["Queued", "Building", "Starting", "Live"] as const;
const current = { queued: 0, building: 1, starting: 2 } as Partial<
  Record<Deployment["status"], number>
>;

/**
 * An App's Deployments still on their way, in the order the server runs
 * them (oldest first): one at a time per App, so two quick deploys wait in
 * turn rather than race. The running one shows as its steps, the ones
 * behind it as a list. Nothing shows when none is on its way.
 */
export function Queue({ deployments, port }: { deployments: Deployment[]; port?: number }) {
  const [running, ...queue] = deployments.filter((d) => isInProgress(d.status)).reverse();
  if (!running) return null;
  const at = current[running.status] ?? 0;
  const live = deployments.find((d) => d.status === "live");
  const health = port || running.port;
  const notes = [
    `${formatUTCTime(running.created_at)} UTC`,
    "",
    health ? `Health check on port ${health}` : "",
    live?.commit ? `Replaces ${formatRevision(live.commit)}` : "",
  ];
  return (
    <>
      <section
        aria-label="Deployment in progress"
        className="flex flex-col gap-3.5 rounded-md border border-progress/30 bg-progress-soft p-4 shadow-card"
      >
        <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-2">
          <h2 className="m-0 text-sm font-semibold">
            Deploying <span className="font-mono text-code">{running.ref}</span>
            {running.commit && (
              <>
                {" "}
                at <span className="font-mono text-code">{formatRevision(running.commit)}</span>
              </>
            )}
          </h2>
          <DeploymentLink deployment={running} label="View Deployment Log" />
        </div>
        <ol className="m-0 flex list-none flex-wrap gap-x-4 gap-y-3 p-0">
          {steps.map((step, i) => (
            <li
              key={step}
              aria-current={i === at ? "step" : undefined}
              className="flex flex-[1_1_130px] items-center gap-2.5"
            >
              <span
                aria-hidden
                className={cn(
                  "grid size-6.5 flex-none place-items-center rounded-full border-2 text-meta font-bold",
                  i < at && "border-progress bg-progress text-card",
                  i === at && "border-progress bg-card text-progress",
                  i > at && "border-progress/30 bg-card text-muted-foreground",
                )}
              >
                {i < at ? "✓" : i + 1}
              </span>
              <span>
                <b className={cn("block font-semibold", i > at && "text-muted-foreground")}>
                  {step}
                  {i < at && <span className="sr-only">, done</span>}
                </b>
                {notes[i] && (
                  <span className="block text-meta text-muted-foreground">{notes[i]}</span>
                )}
              </span>
            </li>
          ))}
        </ol>
      </section>
      {queue.length > 0 && (
        <section
          aria-label="Queue"
          className="rounded-md border border-progress/30 bg-progress-soft shadow-card"
        >
          <ol className="m-0 list-none p-0">
            {queue.map((d, i) => (
              <li
                key={d.id}
                className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-progress/20 px-4 py-2.5 text-meta last:border-b-0"
              >
                <span className="text-muted-foreground tabular-nums">{i + 1}</span>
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
      )}
    </>
  );
}
