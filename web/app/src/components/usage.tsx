import type { ContainerStats } from "@/api/generated/httpapi";
import { formatBytes, formatBytesOf, formatPercentTenths } from "@/lib/format";
import { Pending } from "@/components/spinner";
import { cn } from "@/lib/utils";

/**
 * A running container's memory against its limit (the Node's memory when
 * it has none, `noLimit`, which then says so rather than read as a limit), with a meter, and its CPU now, as the Node's containers
 * show them: a few facts for a page header's meta line, not a panel. No
 * history. CPU is missing until a second sample.
 */
export function UsageFacts({
  stats,
  pending,
  noLimit,
}: {
  stats?: ContainerStats;
  /** The first reading is on its way: "…" rather than "–". */
  pending?: boolean;
  noLimit?: boolean;
}) {
  const none = pending ? <Pending /> : "–";
  const used = stats && stats.memory_limit > 0 ? stats.memory_used / stats.memory_limit : undefined;
  return (
    // On a phone, one fact a line: as many lines read or reading, so the page doesn't move.
    <section
      aria-label="Usage"
      className="flex flex-wrap items-center gap-x-5 gap-y-1 max-sm:flex-col max-sm:items-start"
    >
      <span className="flex items-center gap-1.5">
        Memory
        <span className="text-foreground">
          {!stats
            ? none
            : noLimit
              ? `${formatBytes(stats.memory_used)}, no limit`
              : formatBytesOf(stats.memory_used, stats.memory_limit)}
        </span>
        {used !== undefined && (
          <span
            role="meter"
            aria-label={noLimit ? "Memory used of the Node's" : "Memory used"}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={Math.round(used * 100)}
            className="ml-1 h-1.5 w-16 overflow-hidden rounded-full bg-secondary"
          >
            <span
              className={cn("block h-full rounded-full", used >= 0.9 ? "bg-warn" : "bg-ok")}
              style={{ width: `${Math.min(used, 1) * 100}%` }}
            />
          </span>
        )}
      </span>
      <span className="flex gap-1.5">
        CPU
        <span className="text-foreground">
          {stats?.cpu === undefined ? (stats ? "–" : none) : formatPercentTenths(stats.cpu)}
        </span>
      </span>
    </section>
  );
}
