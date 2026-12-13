import { type Node, type NodeStatus, StatusOff } from "@/api/generated/httpapi";
import { pillClass } from "@/apps/DeploymentStatus";
import { focusRing } from "@/components/form";
import { nodeLevels } from "@/components/node-level";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { formatLoad, formatUptime } from "@/lib/format";
import { cn } from "@/lib/utils";

/** The Overview header's line naming the Node, with its status dot. */
export function NodeSummary({ node }: { node: Node | undefined }) {
  const host = node?.host;
  return (
    <section
      aria-label="Node"
      className="flex min-h-5 min-w-0 flex-wrap items-center gap-x-5 gap-y-1 text-meta text-muted-foreground"
    >
      {node && (
        <>
          <div className="flex min-w-0 items-center gap-2.5">
            <StatusDot status={node.status} />
            {host ? (
              <>
                <span className="font-mono text-code font-semibold whitespace-nowrap text-foreground">
                  {host.hostname}
                </span>
                <span className="min-w-0 truncate font-mono text-code">
                  {node.public_ip ?? node.ip} · {host.os} · {node.arch}
                </span>
              </>
            ) : (
              <b className="text-foreground">Node information unavailable</b>
            )}
          </div>
          {host && (
            <div className="flex gap-5 whitespace-nowrap">
              <span>
                up <span className="text-foreground">{formatUptime(host.uptime_seconds)}</span>
              </span>
              <span>
                load <span className="text-foreground">{host.load.map(formatLoad).join(" ")}</span>
              </span>
            </div>
          )}
        </>
      )}
    </section>
  );
}

// A status badge: its level in words, in its colour; the reasons are in
// its name and its tooltip, one per line. A button so a keyboard can
// reach the tooltip.
export function StatusDot({ status }: { status: NodeStatus }) {
  const level = nodeLevels[status.level] ?? nodeLevels[StatusOff]!;
  const reasons = status.reasons.join("; ");
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            aria-label={
              reasons && reasons !== level.label
                ? `Status: ${level.label}. ${reasons}`
                : `Status: ${level.label}`
            }
            className={cn(
              pillClass,
              "h-5.5 flex-none cursor-help rounded-full px-2",
              level.badge,
              focusRing,
            )}
          >
            {level.label}
          </button>
        }
      />
      <TooltipContent side="bottom" align="start" className="whitespace-pre-line">
        {status.reasons.join("\n")}
      </TooltipContent>
    </Tooltip>
  );
}
