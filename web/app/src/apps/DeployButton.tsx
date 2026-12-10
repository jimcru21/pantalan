import { useDeploy } from "@/api/deployments";
import type { Deployment } from "@/api/generated/domain";
import { buttonClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";

/**
 * Deploys the App's branch. It is disabled, with a spinner, only while its
 * request is in flight, so a double click queues one Deployment; once that
 * is queued, each click queues one more, which the server runs in turn.
 * A refused deploy says why next to the button. `onDeployed` gets each
 * queued Deployment.
 */
export function DeployButton({
  appId,
  onDeployed,
}: {
  appId: string;
  onDeployed?: (deployment: Deployment) => void;
}) {
  const deploy = useDeploy(appId);
  return (
    <span className="flex items-center gap-3">
      {deploy.error && (
        <span role="alert" className="text-meta text-destructive">
          Deploy failed: {deploy.error.message}
        </span>
      )}
      <button
        type="button"
        onClick={() => deploy.mutate({}, { onSuccess: onDeployed })}
        disabled={deploy.isPending}
        className={cn(
          buttonClass.primary,
          "px-3 py-1.25 disabled:cursor-default disabled:opacity-70",
        )}
      >
        {deploy.isPending && <Spinner />}
        {deploy.isPending ? "Deploying…" : "Deploy"}
      </button>
    </span>
  );
}
