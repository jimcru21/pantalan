import {
  type AppState,
  AppStateDeploying,
  AppStateFailed,
  AppStateNotDeployed,
  AppStateRunning,
  AppStateStopped,
  type Deployment,
  DeploymentFailed,
  type DeploymentStatus as Status,
} from "@/api/generated/domain";
import { hasLiveDeployment, isInProgress } from "@/api/apps";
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

/** Each App state's pill: its label and colours. */
export const appLooks: Record<AppState, { label: string; className: string }> = {
  [AppStateNotDeployed]: { label: "Not deployed", className: "bg-secondary text-muted-foreground" },
  [AppStateDeploying]: { label: "Deploying", className: "bg-progress-soft text-progress" },
  [AppStateRunning]: { label: "Running", className: "bg-ok-soft text-ok" },
  [AppStateStopped]: { label: "Stopped", className: "bg-secondary text-muted-foreground" },
  [AppStateFailed]: { label: "Failed", className: "bg-destructive-soft text-destructive" },
};

/**
 * An App's pill, from its state, the same wherever the App shows. While
 * it has a live Deployment (running or stopped), its newest Deployment's
 * pill shows beside it when that one is on its way or failed, saying it's
 * the deploy's ("Deploy failed"), not the App's.
 */
export function AppStatus({
  state,
  newest,
  large,
}: {
  state: AppState;
  newest?: Deployment;
  large?: boolean;
}) {
  // The App's header shows it larger: it's the page's first fact.
  const size = large ? "px-2.5 py-0.5 text-meta" : undefined;
  const look = appLooks[state];
  const newer =
    hasLiveDeployment(state) &&
    newest &&
    (newest.status === DeploymentFailed || isInProgress(newest.status));
  return (
    <span className="inline-flex flex-wrap items-center gap-1">
      <span className={cn(pillClass, look?.className ?? statusClass(undefined), size)}>
        {state === AppStateDeploying && <Spinner className="size-3" />}
        {look?.label ?? state}
      </span>
      {newer && (
        <DeploymentStatus
          status={newest.status}
          label={`Deploy ${(looks[newest.status]?.label ?? newest.status).toLowerCase()}`}
          className={size}
        />
      )}
    </span>
  );
}

/**
 * A Deployment's status as a pill: green when live, red when failed, the
 * in-progress colour with a spinner on the way there, grey once
 * superseded. With no status, the App has never been deployed.
 */
export function DeploymentStatus({
  status,
  label,
  className,
}: {
  status?: Status;
  label?: string;
  className?: string;
}) {
  label ??= status === undefined ? "Not deployed" : (looks[status]?.label ?? status);
  return (
    <span className={cn(pillClass, statusClass(status), className)}>
      {status !== undefined && isInProgress(status) && <Spinner className="size-3" />}
      {label}
    </span>
  );
}
