import type { Deployment } from "@/api/generated/domain";
import { DeploymentLink } from "@/apps/DeploymentLog";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { useEffect, useState } from "react";
import { formatDuration, formatRevision, formatUTCDateTime } from "@/lib/format";
import { cn } from "@/lib/utils";

const steps = ["Queued", "Building", "Starting", "Live"] as const;
const stepOf = { queued: 0, building: 1, starting: 2 } as Partial<
  Record<Deployment["status"], number>
>;

/**
 * An App's Deployments still on their way, in the order the server runs
 * them (oldest first): one at a time per App, so two quick deploys wait in
 * turn rather than race. The running one shows as its steps, the ones
 * behind it as a list. Nothing shows when none is on its way.
 */
export function DeploymentsInProgress({ deployments }: { deployments: Deployment[] }) {
  const [running, ...queue] = [...deployments].reverse();
  if (!running) return null;
  const current = stepOf[running.status] ?? 0;
  return (
    <>
      <section
        aria-label="Deployment in progress"
        className="flex flex-col gap-3.5 rounded-md border border-progress/30 bg-progress-soft p-4 shadow-card motion-safe:deployment-banner-arrival"
      >
        <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-2">
          <div className="flex flex-wrap items-baseline gap-x-3">
            <h2 className="m-0 text-sm font-semibold">
              Deploying <span className="font-mono text-code">{running.ref}</span>
              {running.commit && (
                <>
                  {" "}
                  at <span className="font-mono text-code">{formatRevision(running.commit)}</span>
                </>
              )}
            </h2>
            <Elapsed startedAt={running.started_at} />
          </div>
          <DeploymentLink deployment={running} label="View Deployment Log" />
        </div>
        <ol className="m-0 flex list-none flex-wrap gap-x-4 gap-y-3 p-0">
          {steps.map((step, i) => (
            <li
              key={step}
              aria-current={i === current ? "step" : undefined}
              className="flex flex-[1_1_130px] items-center gap-2.5"
            >
              <span
                key={running.id}
                aria-hidden
                className={cn(
                  "grid size-6.5 flex-none place-items-center rounded-full border-2 text-meta font-bold",
                  i < current && "border-progress bg-progress text-card",
                  i === current &&
                    "border-progress bg-card text-progress motion-safe:deployment-step-arrival",
                  i > current && "border-progress/30 bg-card text-muted-foreground",
                )}
              >
                {i < current ? "✓" : i + 1}
              </span>
              <b className={cn("font-semibold", i > current && "text-muted-foreground")}>
                {step}
                {i < current && <span className="sr-only">, done</span>}
              </b>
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

// The time since the Deployment started, ticking each second; "Queued" until it starts.
function Elapsed({ startedAt }: { startedAt?: string }) {
  const now = useNow(startedAt !== undefined);
  return (
    <span
      role="timer"
      aria-label="Elapsed"
      className="text-meta text-muted-foreground tabular-nums"
    >
      {startedAt ? formatDuration((now - Date.parse(startedAt)) / 1000) : "Queued"}
    </span>
  );
}

// The time now, moving on each second while ticking.
function useNow(ticking: boolean) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!ticking) return;
    const tick = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(tick);
  }, [ticking]);
  return now;
}
