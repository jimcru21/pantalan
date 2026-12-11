import type { Node, NodeStatus } from "@/api/generated/httpapi";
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
      className="flex min-h-5 flex-wrap items-center gap-x-5 gap-y-1 text-meta text-muted-foreground"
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
                <span className="truncate font-mono text-code">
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

// Green, amber, red or grey; the reasons are its name and its tooltip, one
// per line. A button so a keyboard can reach the tooltip.
function StatusDot({ status }: { status: NodeStatus }) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            aria-label={`Status: ${status.reasons.join("; ")}`}
            className={cn(
              "size-2.5 flex-none cursor-help rounded-full ring-3",
              nodeLevels[status.level]?.dot ?? "bg-muted-foreground ring-transparent",
            )}
          />
        }
      />
      <TooltipContent side="bottom" align="start" className="whitespace-pre-line">
        {status.reasons.join("\n")}
      </TooltipContent>
    </Tooltip>
  );
}
