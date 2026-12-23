import { type Node, type NodeStatus, StatusOff } from "@/api/generated/httpapi";
import { clock } from "@/components/read-error";
import { pillClass, spinning } from "@/components/status-pill";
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
export function NodeSummary({
  node,
  since,
  compact,
}: {
  node: Node | undefined;
  since?: number;
  compact?: boolean;
}) {
  const host = node?.host;
  const address = node?.public_ip ?? node?.ip;
  const load = host && (
    <span className="flex flex-wrap gap-x-2">
      load{" "}
      {[1, 5, 15].map((minutes, index) => (
        <span key={minutes} className="whitespace-nowrap">
          {minutes} min: <span className="text-foreground">{formatLoad(host.load[index]!)}</span>
        </span>
      ))}
    </span>
  );
  return (
    <section
      aria-label="Node"
      className={cn(
        "flex min-h-5 min-w-0 flex-wrap items-center gap-x-5 gap-y-1 text-meta text-muted-foreground",
        !compact && "max-sm:min-h-[2.8125rem]",
      )}
    >
      {node && (
        <>
          <div
            className={cn(
              "flex min-w-0 items-center gap-x-2.5 gap-y-1",
              compact ? "flex-wrap" : "max-sm:w-full max-sm:flex-wrap",
            )}
          >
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
                <span
                  className={cn(
                    "min-w-0 font-semibold wrap-anywhere text-foreground",
                    !compact && "max-sm:flex-1",
                  )}
                >
                  {node.name}
                </span>
                {!compact && (
                  <span className="min-w-0 font-mono text-code max-sm:basis-full max-sm:wrap-anywhere sm:truncate">
                    {address} · {host.os} · {node.arch}
                  </span>
                )}
              </>
            ) : (
              <b className="text-foreground">Node information unavailable</b>
            )}
          </div>
          {host && (
            <div className="flex flex-wrap gap-x-5 gap-y-1">
              <span className="whitespace-nowrap">
                up <span className="text-foreground">{formatUptime(host.uptime_seconds)}</span>
              </span>
              {!compact && load}
            </div>
          )}
          {compact && host && (
            <details className="min-w-0 open:basis-full">
              <summary className={cn(focusRing, "w-fit cursor-pointer rounded-sm text-primary")}>
                Node details
              </summary>
              <div className="mt-1 grid gap-1 wrap-anywhere">
                <p className="m-0">
                  Address: <span className="font-mono text-code text-foreground">{address}</span>
                  {" · "}System:{" "}
                  <span className="font-mono text-code text-foreground">
                    {host.os} · {node.arch}
                  </span>
                </p>
                {load}
              </div>
            </details>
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
