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
import { idle, largePill, pillClass, spinning } from "@/components/status-pill";
import { cn } from "@/lib/utils";

const looks: Record<string, { label: string; className: string; soft: string }> = {
  queued: { label: "Queued", className: "text-progress", soft: "bg-progress-soft" },
  building: { label: "Building", className: "text-progress", soft: "bg-progress-soft" },
  starting: { label: "Starting", className: "text-progress", soft: "bg-progress-soft" },
  live: { label: "Live", className: "text-ok", soft: "bg-ok-soft" },
  failed: { label: "Failed", className: "text-destructive", soft: "bg-destructive-soft" },
  superseded: { label: "Superseded", className: idle, soft: "bg-secondary" },
  cancelled: { label: "Cancelled", className: idle, soft: "bg-secondary" },
};

/** A status badge's colours; with no status, the never-deployed grey. */
export function statusClass(status: Status | undefined, large?: boolean): string {
  const look = status !== undefined ? looks[status] : undefined;
  if (!look) return cn(idle, large && "bg-secondary");
  return cn(look.className, large && look.soft);
}

/** Each App state's badge: its label, colours, and tint for the large one. */
export const appLooks: Record<AppState, { label: string; className: string; soft: string }> = {
  [AppStateNotDeployed]: { label: "Not deployed", className: idle, soft: "bg-secondary" },
  [AppStateDeploying]: { label: "Deploying", className: "text-progress", soft: "bg-progress-soft" },
  [AppStateRunning]: { label: "Running", className: "text-ok", soft: "bg-ok-soft" },
  [AppStateStopped]: { label: "Stopped", className: idle, soft: "bg-secondary" },
  [AppStateFailed]: {
    label: "Failed",
    className: "text-destructive",
    soft: "bg-destructive-soft",
  },
};

/**
 * An App's pill, from its state, the same wherever the App shows. While
 * it has a live Deployment (running or stopped), its newest Deployment's
 * pill shows beside it when that one is on its way or failed, saying it's
 * the new Deployment's ("New Deployment: failed"), not the App's.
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
  // The App's header shows it larger, on a tint: it's the page's first fact.
  const look = appLooks[state];
  const newer =
    hasLiveDeployment(state) &&
    newest &&
    (newest.status === DeploymentFailed || isInProgress(newest.status));
  return (
    <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
      <span
        className={cn(
          pillClass,
          look ? [look.className, large && [largePill, look.soft]] : statusClass(undefined, large),
          large && !look && largePill,
          state === AppStateDeploying && spinning,
        )}
      >
        {state === AppStateDeploying && <Spinner className="size-3" />}
        {look?.label ?? state}
      </span>
      {newer && (
        <DeploymentStatus
          status={newest.status}
          label={`New Deployment: ${(looks[newest.status]?.label ?? newest.status).toLowerCase()}`}
          large={large}
        />
      )}
    </span>
  );
}

/**
 * A Deployment's status as a badge: green when live, red when failed, the
 * in-progress colour with a spinner on the way there, grey once
 * superseded or cancelled. With no status, the App has never been
 * deployed.
 */
export function DeploymentStatus({
  status,
  label,
  large,
}: {
  status?: Status;
  label?: string;
  large?: boolean;
}) {
  label ??= status === undefined ? "Not deployed" : (looks[status]?.label ?? status);
  const busy = status !== undefined && isInProgress(status);
  return (
    <span
      className={cn(pillClass, statusClass(status, large), large && largePill, busy && spinning)}
    >
      {busy && <Spinner className="size-3" />}
      {label}
    </span>
  );
}
