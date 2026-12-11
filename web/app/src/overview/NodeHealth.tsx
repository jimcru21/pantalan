import type { ReactNode } from "react";
import type { DiskTile, Node } from "@/api/generated/httpapi";
import { formatBytes, formatBytesOf, formatPercent } from "@/lib/format";
import { cn } from "@/lib/utils";
import { Sparkline } from "./Sparkline";

/** The strip above the App list: the host's figures, then Docker's, side by side. */
export function NodeHealth({ node }: { node: Node | undefined }) {
  const host = node?.host;
  return (
    <section
      aria-label="Node health"
      className="min-w-0 overflow-hidden rounded-md border bg-card shadow-card"
    >
      <div className="flex items-baseline justify-between gap-3 px-4 py-3">
        <h2 className="m-0 text-sm font-semibold">Node health</h2>
        <span className="text-xs text-muted-foreground">last 10 minutes</span>
      </div>
      <div className="grid grid-cols-[repeat(auto-fit,minmax(10.5rem,1fr))] border-t">
        {node && host && (
          <>
            <Tile label="CPU">
              <Value>{host.cpu.ratio === undefined ? "–" : formatPercent(host.cpu.ratio)}</Value>
              <Sparkline label="CPU, last 10 minutes" values={host.cpu.history} />
            </Tile>
            <Tile label="Memory">
              <Value>{formatPercent(share(host.memory.used, host.memory.total))}</Value>
              <Sub>{formatBytesOf(host.memory.used, host.memory.total)}</Sub>
              {host.memory.swap_used > 0 && (
                <Sub>Swap {formatBytesOf(host.memory.swap_used, host.memory.swap_total)}</Sub>
              )}
              <Sparkline label="Memory, last 10 minutes" values={host.memory.history} />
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
                </>
              ) : (
                <Sub bad>Docker unreachable</Sub>
              )}
            </Tile>
            <Tile label="Docker">
              {node.docker.reachable ? (
                <Value>{node.docker.version}</Value>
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
  return (
    <Tile label={`Disk ${disk.path}`}>
      <Value>
        {formatBytes(disk.free)}{" "}
        <small className="text-meta font-medium text-muted-foreground">free</small>
      </Value>
      <Sub>of {formatBytes(disk.total)}</Sub>
      <div
        role="meter"
        aria-label={`Disk ${disk.path} used`}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent}
        aria-valuetext={formatPercent(used)}
        className="mt-1.5 h-2 overflow-hidden rounded-full bg-muted"
      >
        <div
          className={cn("h-full rounded-full", used >= 0.9 ? "bg-destructive" : "bg-ok")}
          style={{ width: `${percent}%` }}
        />
      </div>
    </Tile>
  );
}

// One figure, under a divider.
function Tile({ label, children }: { label: string; children: ReactNode }) {
  return (
    // A rule on each side; the grid's overflow hides the outer ones.
    <div
      role="group"
      aria-label={label}
      className="-ml-px grid min-w-0 content-start gap-1 border-l border-hairline px-4 py-3"
    >
      <span className="text-xs text-muted-foreground" aria-hidden>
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

// part as a share of whole, 0 when whole is.
function share(part: number, whole: number): number {
  return whole === 0 ? 0 : part / whole;
}
