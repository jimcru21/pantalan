import { useId, useState } from "react";
import { ChevronDown } from "lucide-react";
import { useDeploy } from "@/api/deployments";
import type { Deployment } from "@/api/generated/domain";
import { useVolumeDeletionGuard } from "@/apps/useVolumeDeletionGuard";
import { buttonClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover";
import { cn } from "@/lib/utils";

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
  cacheBypass?: boolean;
  onDeployed?: (deployment: Deployment) => void;
}) {
  const deploy = useDeploy(appId);
  const guard = useVolumeDeletionGuard(appId);
  const [optionsOpen, setOptionsOpen] = useState(false);
  const descriptionId = useId();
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
      <div className="flex items-center gap-1">
        <Button onClick={() => void start()} disabled={disabled} title={what && `Deploy ${what}`}>
          {deploy.isPending && <Spinner />}
          {deploy.isPending
            ? deploy.variables.noCache
              ? "Deploying without cache…"
              : "Deploying…"
            : "Deploy"}
        </Button>
        {cacheBypass && (
          <Popover open={optionsOpen} onOpenChange={setOptionsOpen}>
            <PopoverTrigger
              aria-label="Deploy options"
              title="Deploy options"
              disabled={disabled}
              className={cn(buttonClass.secondary, "self-stretch px-2.5")}
            >
              <ChevronDown aria-hidden className="size-4" />
            </PopoverTrigger>
            <PopoverContent align="start" className="max-w-[calc(100vw-2rem)] gap-2 p-3">
              <PopoverTitle>Deploy options</PopoverTitle>
              <PopoverDescription id={descriptionId} className="text-meta">
                Reruns build steps. Package caches may still be reused; base Images aren’t
                force-pulled.
              </PopoverDescription>
              <Button
                variant="secondary"
                aria-describedby={descriptionId}
                disabled={disabled}
                className="self-start"
                onClick={() => {
                  setOptionsOpen(false);
                  void start(true);
                }}
              >
                Deploy without cache
              </Button>
            </PopoverContent>
          </Popover>
        )}
      </div>
    </div>
  );
}
