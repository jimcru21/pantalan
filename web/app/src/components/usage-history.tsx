// The Usage tabs' charts (see GLOSSARY.md): Recharts, used directly, as
// the Overview's sparklines are (the CSP blocks shadcn/ui's chart
// wrapper's <style>). Colours come from CSS classes.
import type { UseQueryResult } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useSearchParams } from "react-router";
import {
  Line,
  LineChart,
  ReferenceLine,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import type {
  AppUsageBucket,
  NodeUsageBucket,
  Usage,
  UsageBucket,
  UsageDeployment,
} from "@/api/generated/httpapi";
import { buttonClass } from "@/components/form";
import { ErrorCard, Panel } from "@/components/panel";
import { Loading } from "@/components/spinner";
import {
  formatBytes,
  formatCount,
  formatLoad,
  formatLocalDateTime,
  formatPercentTenths,
  formatRevision,
} from "@/lib/format";
import { cn } from "@/lib/utils";

const ranges = [
  ["1h", "1 h"],
  ["24h", "24 h"],
  ["7d", "7 d"],
] as const;

/** The range a Usage tab shows: ?range= in its address (beside the rest of it), so a reload keeps it; 1 h by default. */
export function useUsageRange(): [string, (range: string) => void] {
  const [params, setParams] = useSearchParams();
  const range = ranges.find(([name]) => name === params.get("range"))?.[0] ?? "1h";
  return [
    range,
    (next) =>
      setParams(
        (p) => {
          p.set("range", next);
          return p;
        },
        { replace: true },
      ),
  ];
}

/**
 * A Usage tab: the range switch, then CPU and memory, each a chart of
 * every group, a gap where there is no point, with the Deployments that
 * went live marked by their revision. `noLimit` says the memory limit is
 * the Node's memory, not a Limit; `memoryLine` names the dashed line
 * instead. `more` adds charts after them.
 */
export function UsageHistory<U extends Usage>({
  query,
  range,
  onRange,
  noLimit,
  memoryLine,
  deployments = [],
  more,
}: {
  query: UseQueryResult<U>;
  range: string;
  onRange: (range: string) => void;
  noLimit?: boolean;
  memoryLine?: string;
  deployments?: UsageDeployment[];
  more?: (usage: U) => ReactNode;
}) {
  const usage = query.data;
  return (
    <>
      <div role="group" aria-label="Range" className="flex gap-1">
        {ranges.map(([name, label]) => (
          <button
            key={name}
            type="button"
            aria-pressed={name === range}
            onClick={() => onRange(name)}
            className={cn(buttonClass.small, name === range && "bg-secondary text-foreground")}
          >
            {label}
          </button>
        ))}
      </div>
      {query.error ? (
        <ErrorCard error={query.error} />
      ) : !usage ? (
        <Loading />
      ) : usage.buckets.every((b) =>
          Object.entries(b).every(
            ([k, v]) => k === "at" || v === null || (Array.isArray(v) && v.length === 0),
          ),
        ) ? (
        <p className="m-0 rounded-md border bg-card px-4 py-3 text-meta text-muted-foreground">
          Nothing recorded in this range yet: a point is recorded each minute while it runs.
        </p>
      ) : (
        <div className="grid gap-4 lg:grid-cols-2">
          <UsageChart
            title="CPU"
            buckets={usage.buckets}
            step={usage.step_seconds}
            value={(b) => b.cpu}
            format={formatPercentTenths}
            deployments={deployments}
            summary={cpuSummary(usage.buckets)}
          />
          <UsageChart
            title="Memory"
            buckets={usage.buckets}
            step={usage.step_seconds}
            value={(b) => b.memory_used}
            limit={(b) => b.memory_limit}
            format={formatBytes}
            deployments={deployments}
            summary={memorySummary(usage.buckets, noLimit, memoryLine)}
          />
          {more?.(usage)}
        </div>
      )}
    </>
  );
}

// CPU as a share of one CPU, as the header shows it: the average and the highest group.
function cpuSummary(buckets: UsageBucket[]) {
  const cpu = buckets.flatMap((b) => (b.cpu === null ? [] : [b.cpu]));
  if (cpu.length === 0) return "No CPU reading yet.";
  const average = cpu.reduce((a, b) => a + b, 0) / cpu.length;
  return `Average ${formatPercentTenths(average)}, highest ${formatPercentTenths(Math.max(...cpu))}.`;
}

// The highest memory against the limit then, and what the dashed line is.
function memorySummary(buckets: UsageBucket[], noLimit?: boolean, memoryLine?: string) {
  const top = buckets.reduce<UsageBucket | undefined>(
    (best, b) => (b.memory_used !== null && b.memory_used > (best?.memory_used ?? -1) ? b : best),
    undefined,
  );
  const highest =
    top?.memory_limit && !noLimit
      ? `${formatBytes(top.memory_used!)} of ${formatBytes(top.memory_limit)}`
      : formatBytes(top?.memory_used ?? 0);
  const dashed =
    memoryLine ?? (noLimit ? "the Node's memory, as it has no Limit" : "its memory Limit");
  return `Highest ${highest}. Dashed: ${dashed}.`;
}

const formatMs = (ms: number) => `${formatCount(ms)} ms`;

/**
 * An App's Traffic (see GLOSSARY.md), across all its Domains: requests,
 * 5xx and p95, as more charts of a Usage tab.
 */
export function TrafficCharts({
  buckets,
  step,
  deployments,
}: {
  buckets: AppUsageBucket[];
  step: number;
  deployments: UsageDeployment[];
}) {
  const total = (value: (b: AppUsageBucket) => number | null) =>
    buckets.reduce((n, b) => n + (value(b) ?? 0), 0);
  const p95 = buckets.flatMap((b) => (b.p95_ms === null ? [] : [b.p95_ms]));
  return (
    <>
      <UsageChart
        title="Requests"
        buckets={buckets}
        step={step}
        value={(b) => b.requests}
        format={formatCount}
        deployments={deployments}
        summary={`${formatCount(total((b) => b.requests))} requests in this range, across all its Domains.`}
      />
      <UsageChart
        title="5xx"
        buckets={buckets}
        step={step}
        value={(b) => b.errors}
        format={formatCount}
        deployments={deployments}
        summary={`${formatCount(total((b) => b.errors))} answered with a server error (5xx), the proxy's own when the App couldn't be reached too.`}
      />
      <UsageChart
        title="p95 response time"
        buckets={buckets}
        step={step}
        value={(b) => b.p95_ms}
        format={formatMs}
        deployments={deployments}
        summary={
          p95.length === 0
            ? "No request yet."
            : `Highest ${formatMs(Math.max(...p95))}, until the App started answering.`
        }
      />
    </>
  );
}

/** The Node's load and each of its disks, as more charts of its Usage tab. */
export function NodeCharts({ buckets, step }: { buckets: NodeUsageBucket[]; step: number }) {
  const load = buckets.flatMap((b) => (b.load1 === null ? [] : [b.load1]));
  const paths = [...new Set(buckets.flatMap((b) => b.disks.map((d) => d.path)))];
  return (
    <>
      <UsageChart
        title="Load"
        buckets={buckets}
        step={step}
        value={(b) => b.load1}
        format={formatLoad}
        deployments={[]}
        summary={
          load.length === 0
            ? "No load reading yet."
            : `Average ${formatLoad(load.reduce((a, b) => a + b, 0) / load.length)}, highest ${formatLoad(Math.max(...load))}, over 1 minute.`
        }
      />
      {paths.map((path) => {
        const disk = (b: NodeUsageBucket) => b.disks.find((d) => d.path === path);
        const top = buckets.reduce<{ used: number; total: number } | undefined>((best, b) => {
          const d = disk(b);
          return d && d.used > (best?.used ?? -1) ? d : best;
        }, undefined);
        return (
          <UsageChart
            key={path}
            title={`Disk ${path}`}
            buckets={buckets}
            step={step}
            value={(b) => disk(b)?.used ?? null}
            limit={(b) => disk(b)?.total ?? null}
            format={formatBytes}
            deployments={[]}
            summary={`Highest ${formatBytes(top!.used)} of ${formatBytes(top!.total)}. Dashed: its size.`}
          />
        );
      })}
    </>
  );
}

const tickTime = new Intl.DateTimeFormat(undefined, {
  hour: "2-digit",
  minute: "2-digit",
  hourCycle: "h23",
});
const tickDay = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" });

/**
 * One measure over the range, in its own panel: the line breaks where a
 * group has no point, the limit is dashed, and the value under the
 * pointer (or the keyboard's, through Recharts' accessibility layer)
 * shows with its time. The summary under it says the figures without
 * hovering.
 */
function UsageChart<B extends { at: string }>({
  title,
  buckets,
  step,
  value,
  limit,
  format,
  deployments,
  summary,
}: {
  title: string;
  buckets: B[];
  step: number;
  value: (b: B) => number | null;
  limit?: (b: B) => number | null;
  format: (v: number) => string;
  deployments: UsageDeployment[];
  summary: string;
}) {
  const data = buckets.map((b) => ({
    t: Date.parse(b.at),
    value: value(b),
    limit: limit?.(b) ?? null,
  }));
  const first = data[0]!.t;
  const last = data[data.length - 1]!.t;
  const tick = last - first > 2 * 86_400_000 ? tickDay : tickTime;
  return (
    <Panel title={title}>
      <div
        className={cn(
          "h-48 px-2 pt-3",
          "[&_.recharts-cartesian-axis-line]:stroke-border [&_.recharts-cartesian-axis-tick-line]:stroke-border [&_.recharts-cartesian-axis-tick-value]:fill-muted-foreground [&_.recharts-cartesian-axis-tick-value]:text-2xs",
          "[&_.usage-value_.recharts-line-curve]:stroke-primary [&_.recharts-dot]:fill-primary [&_.recharts-dot]:stroke-card",
          "[&_.usage-limit_.recharts-line-curve]:stroke-muted-foreground",
          "[&_.recharts-reference-line-line]:stroke-border [&_.recharts-reference-line_text]:fill-muted-foreground [&_.recharts-reference-line_text]:text-2xs [&_.recharts-tooltip-cursor]:stroke-border",
        )}
      >
        <ResponsiveContainer
          width="100%"
          height="100%"
          initialDimension={{ width: 480, height: 180 }}
        >
          <LineChart
            data={data}
            margin={{ top: 16, right: 16, bottom: 0, left: 0 }}
            title={`${title} over time`}
          >
            <XAxis
              dataKey="t"
              type="number"
              scale="time"
              domain={[first, last]}
              tickFormatter={(t: number) => tick.format(t)}
              minTickGap={24}
            />
            <YAxis width={64} tickFormatter={format} domain={[0, "auto"]} />
            {limit && (
              <Line
                dataKey="limit"
                className="usage-limit"
                type="stepAfter"
                strokeDasharray="4 4"
                strokeWidth={1}
                dot={false}
                activeDot={false}
                isAnimationActive={false}
              />
            )}
            <Line
              dataKey="value"
              className="usage-value"
              type="linear"
              strokeWidth={1.5}
              dot={false}
              activeDot={{ r: 3 }}
              isAnimationActive={false}
            />
            {deployments.map((d) => (
              <ReferenceLine
                key={d.id}
                // At the start of its group, where the group's point is drawn.
                x={
                  first + Math.floor((Date.parse(d.live_at) - first) / (step * 1000)) * step * 1000
                }
                ifOverflow="hidden"
                label={{ value: formatRevision(d.revision), position: "insideTopLeft" }}
              />
            ))}
            <Tooltip
              isAnimationActive={false}
              filterNull={false}
              content={({ active, payload, label }) => {
                if (!active || typeof label !== "number") return null;
                const v = payload?.find((p) => p.dataKey === "value")?.value;
                return (
                  <span className="rounded-sm bg-foreground px-2 py-1 text-xs whitespace-nowrap text-background tabular-nums">
                    {formatLocalDateTime(new Date(label).toISOString())}:{" "}
                    {typeof v === "number" ? format(v) : "No reading"}
                  </span>
                );
              }}
            />
          </LineChart>
        </ResponsiveContainer>
      </div>
      <p className="m-0 border-t px-4 py-2.5 text-meta text-muted-foreground">{summary}</p>
    </Panel>
  );
}
