import { type Node, type NodeStatus, StatusOff } from "@/api/generated/httpapi";
import { clock } from "@/components/read-error";
import { pillClass, spinning } from "@/apps/DeploymentStatus";
import { focusRing } from "@/components/form";
import { nodeLevels } from "@/components/node-level";
import { Spinner } from "@/components/spinner";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { formatLoad, formatUptime } from "@/lib/format";
import { cn } from "@/lib/utils";

/**
 * The Overview header's line naming the Node, with its status dot. While
 * the Node can't be read again (`since`: when it last was), its status is
 * Unknown and the line says from when the rest is.
 */
export function NodeSummary({ node, since }: { node: Node | undefined; since?: number }) {
  const host = node?.host;
  return (
    <section
      aria-label="Node"
      // Two lines on a phone, held while the Node loads.
      className="flex min-h-5 min-w-0 flex-wrap items-center gap-x-5 gap-y-1 text-meta text-muted-foreground max-sm:min-h-[2.8125rem]"
    >
      {node && (
        <>
          <div className="flex min-w-0 items-center gap-2.5">
            {since ? (
              <UnknownSince
                what="the Node"
                was={nodeLevels[node.status.level]?.label ?? node.status.level}
                since={since}
              />
            ) : (
              <StatusDot status={node.status} />
            )}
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

/**
 * In place of a status badge while `what` can't be read again: Unknown,
 * its tooltip saying what it `was`, then when it was last read.
 */
export function UnknownSince({ what, was, since }: { what: string; was: string; since: number }) {
  return (
    <span className="inline-flex items-center gap-2.5 text-meta text-muted-foreground">
      <StatusDot
        status={{
          level: StatusOff,
          reasons: [`Couldn't read ${what} since ${clock(since)}; it was ${was} then.`],
        }}
      />
      <span className="whitespace-nowrap">Last read {clock(since)}</span>
    </span>
  );
}

// A status badge: its level in words, in its colour; the reasons are in
// its name and its tooltip, one per line. A button so a keyboard can
// reach the tooltip. `plain` is text alone, untinted, for a table row
// that prints the reasons beside it.
export function StatusDot({ status, plain }: { status: NodeStatus; plain?: boolean }) {
  const level = nodeLevels[status.level] ?? nodeLevels[StatusOff]!;
  const reasons = status.reasons.join("; ");
  const badge = cn(
    pillClass,
    "h-5.5 flex-none rounded-full",
    level.badge,
    plain ? "-mx-1 px-1" : ["px-2", level.tint],
    level.busy && spinning,
  );
  const content = (
    <>
      {level.busy && <Spinner className="size-3" />}
      {level.label}
    </>
  );
  if (plain) return <span className={badge}>{content}</span>;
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
            className={cn(badge, "cursor-help", focusRing)}
          >
            {content}
          </button>
        }
      />
      <TooltipContent side="bottom" align="start" className="whitespace-pre-line">
        {status.reasons.join("\n")}
      </TooltipContent>
    </Tooltip>
  );
}
