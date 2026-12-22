import { useNavigate } from "react-router";
import { useDeploy } from "@/api/deployments";
import { useVolumeDeletionGuard } from "@/apps/useVolumeDeletionGuard";
import { buttonClass } from "@/components/form";
import { Spinner } from "@/components/spinner";

/**
 * Rolls back: starts a new Deployment of the exact commit or digest
 * `deploymentId` resolved (`revision` names which), then lands on the new Deployment's page so the Admin watches
 * it go live; with `stay`, on a page that shows it on its way already, it stays, as Deploy does. The earlier Deployment stays as it was in the history. A
 * refused redeploy says why next to the button.
 */
export function RedeployButton({
  appId,
  deploymentId,
  revision,
  label = `Redeploy this ${revision.toLowerCase()}`,
  className = buttonClass.small,
  stay = false,
}: {
  appId: string;
  deploymentId: string;
  revision: "Commit" | "Digest";
  label?: string;
  className?: string;
  stay?: boolean;
}) {
  const deploy = useDeploy(appId);
  const guard = useVolumeDeletionGuard(appId);
  const navigate = useNavigate();
  async function redeploy() {
    if (!(await guard.confirm())) return;
    deploy.mutate(
      { redeployOf: deploymentId },
      {
        onSuccess: (dep) =>
          !stay &&
          void navigate(
            `/apps/${encodeURIComponent(appId)}/deployments/${encodeURIComponent(dep.id)}`,
          ),
      },
    );
  }
  return (
    <div className="flex items-center gap-3">
      {guard.notice}
      {deploy.error && (
        <span role="alert" className="text-meta text-destructive">
          Redeploy failed: {deploy.error.message}
        </span>
      )}
      <button
        type="button"
        onClick={() => void redeploy()}
        disabled={guard.checking || deploy.isPending}
        className={`${className} disabled:cursor-default disabled:opacity-70`}
      >
        {deploy.isPending && <Spinner />}
        {deploy.isPending ? "Redeploying…" : label}
      </button>
    </div>
  );
}
