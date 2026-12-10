import type { DeploymentStatus as Status } from "@/api/generated/domain";
import type { AppListItem } from "@/api/generated/httpapi";
import { isInProgress, isStopped } from "@/api/apps";
import { Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";

/** The shape of a status pill; its colours come from the status. */
export const pillClass =
  "inline-flex items-center gap-1 rounded-full px-2 py-px text-2xs font-semibold whitespace-nowrap";

const looks: Record<string, { label: string; className: string }> = {
  queued: { label: "Queued", className: "bg-progress-soft text-progress" },
  building: { label: "Building", className: "bg-progress-soft text-progress" },
  starting: { label: "Starting", className: "bg-progress-soft text-progress" },
  live: { label: "Live", className: "bg-ok-soft text-ok" },
  failed: { label: "Failed", className: "bg-destructive-soft text-destructive" },
  superseded: { label: "Superseded", className: "bg-secondary text-muted-foreground" },
};

/** A status pill's colours; with no status, the never-deployed grey. */
export function statusClass(status: Status | undefined): string {
  return (status !== undefined && looks[status]?.className) || "bg-secondary text-muted-foreground";
}

/** A stopped App's pill, in place of its live Deployment's: grey, as it isn't trouble. */
export function StoppedPill() {
  return <span className={cn(pillClass, "bg-secondary text-muted-foreground")}>Stopped</span>;
}

/** An App's pill in a list: Stopped while the Admin has it stopped, else its latest Deployment's. */
export function AppStatus({ app }: { app: AppListItem }) {
  return isStopped(app) ? (
    <StoppedPill />
  ) : (
    <DeploymentStatus status={app.latest_deployment?.status} />
  );
}

/**
 * A Deployment's status as a pill: green when live, red when failed, the
 * in-progress colour with a spinner on the way there, grey once
 * superseded. With no status, the App has never been deployed.
 */
export function DeploymentStatus({ status }: { status?: Status }) {
  const label = status === undefined ? "Not deployed" : (looks[status]?.label ?? status);
  return (
    <span className={cn(pillClass, statusClass(status))}>
      {status !== undefined && isInProgress(status) && <Spinner className="size-3" />}
      {label}
    </span>
  );
}
