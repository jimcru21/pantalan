import { useDeploy } from "@/api/deployments";
import type { Deployment } from "@/api/generated/domain";
import { buttonClass } from "@/components/form";
import { Spinner } from "@/components/spinner";

/**
 * Deploys the App's branch. It is disabled, with a spinner, only while its
 * request is in flight, so a double click queues one Deployment; once that
 * is queued, each click queues one more, which the server runs in turn.
 * A refused deploy says why next to the button. `onDeployed` gets each
 * queued Deployment.
 */
export function DeployButton({
  appId,
  what,
  onDeployed,
  offline,
}: {
  appId: string;
  /** Pantalan can't be reached: a Deployment couldn't start. */
  offline?: boolean;
  /** What a Deployment would run, for the tooltip: "nginx:alpine". */
  what?: string;
  onDeployed?: (deployment: Deployment) => void;
}) {
  const deploy = useDeploy(appId);
  return (
    <span className="flex items-center gap-3">
      {deploy.error && (
        <span role="alert" className="text-meta text-destructive">
          Couldn't start a Deployment: {deploy.error.message}
        </span>
      )}
      <button
        type="button"
        onClick={() => deploy.mutate({}, { onSuccess: onDeployed })}
        disabled={deploy.isPending || offline}
        title={what && `Deploy ${what}`}
        className={buttonClass.primary}
      >
        {deploy.isPending && <Spinner />}
        {deploy.isPending ? "Deploying…" : "Deploy"}
      </button>
    </span>
  );
}
