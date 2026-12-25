import type { ReactNode } from "react";
import { Link } from "react-router";
import type { DiskTile, Node } from "@/api/generated/httpapi";
import { formatBytes, formatBytesOf, formatPercent, formatPercentTenths } from "@/lib/format";
import { arrive, Pending } from "@/components/spinner";
import { focusRing } from "@/components/form";
import { nodeInventoryPath } from "@/lib/node-inventory";
import { cn } from "@/lib/utils";
import { Sparkline } from "./Sparkline";

/** The strip above the App list: the host's figures, then Docker's, side by side. */
export function NodeHealth({ node }: { node: Node | undefined }) {
  const host = node?.host;
  return (
    <section
      aria-label="Node health"
      aria-busy={!node}
      className="@container min-w-0 overflow-hidden rounded-md border bg-card shadow-card"
    >
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 px-4 py-3">
        <div>
          <h2 className="m-0 text-sm font-semibold">Node health</h2>
          <p className="m-0 text-meta text-muted-foreground">
            <span>Node running Pantalan</span>
            {" · "}
            <span className="whitespace-nowrap">last 10 minutes</span>
          </p>
        </div>
        <div className="flex flex-wrap gap-x-3 gap-y-1 text-meta">
          <Link
            className={cn(
              focusRing,
              "inline-flex min-h-6 items-center rounded-sm text-primary underline",
            )}
            to="/nodes"
          >
            View all Nodes
          </Link>
          <Link
            className={cn(
              focusRing,
              "inline-flex min-h-6 items-center rounded-sm text-primary underline",
            )}
            to={`${nodeInventoryPath}?tab=usage`}
          >
            View Node Usage
          </Link>
        </div>
      </div>
      <div className="grid grid-cols-1 gap-px border-t @min-[26rem]:grid-cols-2 @min-[60rem]:grid-cols-[repeat(auto-fit,minmax(23%,1fr))]">
        {/* Before the first reading: the tiles to come, at their height, so nothing below moves. */}
        {!node &&
          (
            [
              // Each as tall as its tile on a phone, where they stack.
              ["CPU", "@max-[26rem]:min-h-[8.875rem]"],
              ["Memory", "@max-[26rem]:min-h-[10.125rem]"],
              ["Disks", "@max-[26rem]:min-h-[6.5rem]"],
              ["Containers", "@max-[26rem]:min-h-[5.375rem]"],
            ] as const
          ).map(([label, height]) => (
            <Tile key={label} label={label} reserve={height}>
              <Value>
                <Pending />
              </Value>
            </Tile>
          ))}
        {node && host && (
          <>
            <Tile label="CPU">
              <Value>{host.cpu.ratio === undefined ? "–" : formatPercent(host.cpu.ratio)}</Value>
              <Sub>
                Pantalan{" "}
                {host.pantalan?.cpu_ratio === undefined
                  ? "–"
                  : formatPercentTenths(host.pantalan.cpu_ratio)}
              </Sub>
              <Sparkline
                values={host.cpu.history}
                pantalan={
                  host.pantalan && {
                    values: host.pantalan.cpu_history,
                    // Pantalan is a small share: tenths, as the Containers tab gives a container's.
                    tips: keepGaps(host.pantalan.cpu_history, formatPercentTenths),
                  }
                }
              />
            </Tile>
            <Tile label="Memory">
              <Value>{formatPercent(share(host.memory.used, host.memory.total))}</Value>
              <Sub>{formatBytesOf(host.memory.used, host.memory.total)}</Sub>
              <Sub>Pantalan {host.pantalan ? formatBytes(host.pantalan.memory_used) : "–"}</Sub>
              {host.memory.swap_used > 0 && (
                <Sub>Swap {formatBytesOf(host.memory.swap_used, host.memory.swap_total)}</Sub>
              )}
              <Sparkline
                values={host.memory.history}
                pantalan={
                  host.pantalan && {
                    values: keepGaps(host.pantalan.memory_history, (b) =>
                      share(b, host.memory.total),
                    ),
                    tips: keepGaps(host.pantalan.memory_history, formatBytes),
                  }
                }
              />
            </Tile>
            {host.disks.map((disk) => (
              <Disk key={disk.path} disk={disk} />
            ))}
          </>
        )}
        {node && !host && (
          <Tile label="Node">
            <Sub>Unavailable{node.host_error && `: ${node.host_error}`}</Sub>
          </Tile>
        )}
        {node && (
          <>
            <Tile label="Containers">
              {node.docker.reachable && node.docker.containers ? (
                <>
                  <Value>
                    {node.docker.containers.running}/{node.docker.containers.total}{" "}
                    <small className="text-meta font-medium text-muted-foreground">running</small>
                  </Value>
                  {node.docker.containers.unhealthy > 0 && (
                    <Sub bad>{node.docker.containers.unhealthy} unhealthy</Sub>
                  )}
                  {/* A version is a fact, not a reading: it goes under the count. */}
                  <Sub>Docker {node.docker.version}</Sub>
                </>
              ) : (
                <Sub bad>Docker unreachable</Sub>
              )}
            </Tile>
          </>
        )}
      </div>
    </section>
  );
}

function Disk({ disk }: { disk: DiskTile }) {
  const used = share(disk.total - Math.min(disk.free, disk.total), disk.total);
  const percent = Math.round(used * 1000) / 10;
  const low = disk.free * 10 < disk.total;
  return (
    <Tile label={`Disk ${disk.path}`}>
      <Value>
        {formatPercentTenths(used)}{" "}
        <small className="text-meta font-medium text-muted-foreground">used</small>
      </Value>
      <Sub>
        {formatBytes(disk.free)} free of {formatBytes(disk.total)}
      </Sub>
      {low && <span className="text-meta text-warn">Under 10% free</span>}
      <div
        role="meter"
        aria-label={`Disk ${disk.path} used`}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent}
        aria-valuetext={`${formatPercentTenths(used)} used`}
        className="mt-1.5 h-2 overflow-hidden rounded-full bg-muted"
      >
        <div
          className={cn("h-full rounded-full", low ? "bg-warn" : "bg-ok")}
          style={{ width: `${percent}%` }}
        />
      </div>
    </Tile>
  );
}

// One figure, under a divider.
// `reserve`: its height on a phone, while the reading loads; beside the
// others, as tall as the Memory tile.
function Tile({
  label,
  reserve,
  children,
}: {
  label: string;
  reserve?: string;
  children: ReactNode;
}) {
  return (
    // A reserved tile is no figure yet: its label and "Reading" are read as text.
    <div
      role={reserve ? undefined : "group"}
      aria-label={reserve ? undefined : label}
      className={cn(
        "grid min-w-0 content-start gap-1 px-4 py-3 wrap-anywhere outline outline-hairline",
        reserve ? ["@min-[26rem]:min-h-[10.125rem]", reserve] : arrive,
      )}
    >
      <span className="text-xs text-muted-foreground" aria-hidden={!reserve}>
        {label}
      </span>
      {children}
    </div>
  );
}

function Value({ children }: { children: ReactNode }) {
  return <span className="text-lg/[1.2] font-bold tabular-nums">{children}</span>;
}

function Sub({ bad, children }: { bad?: boolean; children: ReactNode }) {
  return (
    <span
      className={cn("text-xs tabular-nums", bad ? "text-destructive" : "text-muted-foreground")}
    >
      {children}
    </span>
  );
}

// f of each entry of a history, its gaps (null) kept.
function keepGaps<T>(history: (number | null)[], f: (v: number) => T): (T | null)[] {
  return history.map((v) => (v === null ? null : f(v)));
}

// part as a share of whole, 0 when whole is.
function share(part: number, whole: number): number {
  return whole === 0 ? 0 : part / whole;
}
