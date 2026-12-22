import { useDeploy } from "@/api/deployments";
import type { Deployment } from "@/api/generated/domain";
import { useVolumeDeletionGuard } from "@/apps/useVolumeDeletionGuard";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/spinner";

/**
 * Deploys the App's branch. It is disabled while checking for Volume
 * removals and while the deploy request is in flight; once a Deployment
 * is queued, each click queues one more, which the server runs in turn.
 * A refused deploy says why next to the button. `onDeployed` gets each
 * queued Deployment.
 */
export function DeployButton({
  appId,
  what,
  onDeployed,
  offline,
  cacheBypass,
}: {
  appId: string;
  /** Pantalan can't be reached: a Deployment couldn't start. */
  offline?: boolean;
  /** What a Deployment would run, for the tooltip: "nginx:alpine". */
  what?: string;
  cacheBypass?: { descriptionId: string };
  onDeployed?: (deployment: Deployment) => void;
}) {
  const deploy = useDeploy(appId);
  const guard = useVolumeDeletionGuard(appId);
  const bypassing = deploy.isPending && deploy.variables.noCache;
  const deploying = deploy.isPending && !bypassing;
  const disabled = guard.checking || deploy.isPending || offline;

  async function start(noCache = false) {
    if (await guard.confirm()) deploy.mutate({ noCache }, { onSuccess: onDeployed });
  }
  return (
    <div className="flex flex-wrap items-center gap-2">
      {guard.notice}
      {deploy.error && (
        <span role="alert" className="text-meta text-destructive">
          Couldn't start a Deployment: {deploy.error.message}
        </span>
      )}
      <Button onClick={() => void start()} disabled={disabled} title={what && `Deploy ${what}`}>
        {deploying && <Spinner />}
        {deploying ? "Deploying…" : "Deploy"}
      </Button>
      {cacheBypass && (
        <Button
          variant="secondary"
          aria-describedby={cacheBypass.descriptionId}
          onClick={() => void start(true)}
          disabled={disabled}
        >
          {bypassing && <Spinner />}
          {bypassing ? "Deploying without cache…" : "Deploy without cache"}
        </Button>
      )}
    </div>
  );
}
