import { useDeploy } from "@/api/deployments";
import type { Deployment } from "@/api/generated/domain";
import { Button } from "@/components/ui/button";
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
  cacheHintId,
}: {
  appId: string;
  /** Pantalan can't be reached: a Deployment couldn't start. */
  offline?: boolean;
  /** What a Deployment would run, for the tooltip: "nginx:alpine". */
  what?: string;
  /** When set, offer a cache bypass described by this hint. */
  cacheHintId?: string;
  onDeployed?: (deployment: Deployment) => void;
}) {
  const deploy = useDeploy(appId);
  const bypassing = deploy.isPending && deploy.variables.noCache;
  const deploying = deploy.isPending && !bypassing;
  return (
    <span className="flex flex-wrap items-center gap-2">
      {deploy.error && (
        <span role="alert" className="text-meta text-destructive">
          Couldn't start a Deployment: {deploy.error.message}
        </span>
      )}
      <Button
        onClick={() => deploy.mutate({}, { onSuccess: onDeployed })}
        disabled={deploy.isPending || offline}
        title={what && `Deploy ${what}`}
      >
        {deploying && <Spinner />}
        {deploying ? "Deploying…" : "Deploy"}
      </Button>
      {cacheHintId && (
        <Button
          variant="secondary"
          aria-describedby={cacheHintId}
          onClick={() => deploy.mutate({ noCache: true }, { onSuccess: onDeployed })}
          disabled={deploy.isPending || offline}
        >
          {bypassing && <Spinner />}
          {bypassing ? "Deploying without cache…" : "Deploy without cache"}
        </Button>
      )}
    </span>
  );
}
