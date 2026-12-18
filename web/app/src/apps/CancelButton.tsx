import { useCancelDeployment } from "@/api/deployments";
import { buttonClass } from "@/components/form";
import { Spinner } from "@/components/spinner";

/**
 * Cancels a queued or building Deployment, at once: no confirmation. It
 * stops a build, so it's a danger button. A refused cancel says why next
 * to the button.
 */
export function CancelButton({
  appId,
  deploymentId,
  className = buttonClass.dangerSmall,
}: {
  appId: string;
  deploymentId: string;
  className?: string;
}) {
  const cancel = useCancelDeployment(appId, deploymentId);
  return (
    <span className="flex items-center gap-3">
      {cancel.error && (
        <span role="alert" className="text-meta text-destructive">
          Cancel failed: {cancel.error.message}
        </span>
      )}
      <button
        type="button"
        onClick={() => cancel.mutate()}
        disabled={cancel.isPending}
        className={`${className} disabled:cursor-default disabled:opacity-70`}
      >
        {cancel.isPending && <Spinner />}
        {cancel.isPending ? "Cancelling…" : "Cancel Deployment"}
      </button>
    </span>
  );
}
