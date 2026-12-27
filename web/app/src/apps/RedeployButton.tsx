import { useNavigate } from "react-router";
import { useDeploy } from "@/api/deployments";
import { useVolumeDeletionGuard } from "@/apps/useVolumeDeletionGuard";
import { Spinner } from "@/components/spinner";
import { Button } from "@/components/ui/button";

/** Queues a historical revision or image, then opens the new Deployment unless `stay` is set. */
export function RedeployButton({
  appId,
  deploymentId,
  revision,
  rollback = false,
  label = rollback ? "Roll back to this image" : `Redeploy this ${revision.toLowerCase()}`,
  variant = "small",
  stay = false,
}: {
  appId: string;
  deploymentId: string;
  revision: "Commit" | "Digest";
  rollback?: boolean;
  label?: string;
  variant?: "small" | "primary" | "secondary";
  stay?: boolean;
}) {
  const deploy = useDeploy(appId);
  const guard = useVolumeDeletionGuard(appId);
  const navigate = useNavigate();
  async function deployEarlier() {
    if (!(await guard.confirm())) return;
    deploy.mutate(rollback ? { rollbackOf: deploymentId } : { redeployOf: deploymentId }, {
      onSuccess: (dep) =>
        !stay &&
        void navigate(
          `/apps/${encodeURIComponent(appId)}/deployments/${encodeURIComponent(dep.id)}`,
        ),
    });
  }
  return (
    <div className="flex items-center gap-3">
      {guard.notice}
      {deploy.error && (
        <span role="alert" className="text-meta text-destructive">
          {rollback ? "Rollback" : "Redeploy"} failed: {deploy.error.message}
        </span>
      )}
      <Button
        onClick={() => void deployEarlier()}
        disabled={guard.checking || deploy.isPending}
        variant={variant}
        data-agent-confirm={
          rollback ? "Deploys this image with the App's current configuration" : undefined
        }
      >
        {deploy.isPending && <Spinner />}
        {deploy.isPending ? (rollback ? "Starting rollback…" : "Redeploying…") : label}
      </Button>
    </div>
  );
}
