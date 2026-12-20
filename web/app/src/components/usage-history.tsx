// The Usage tabs' charts (see GLOSSARY.md): Recharts, used directly, as
// the Overview's sparklines are (the CSP blocks shadcn/ui's chart
// wrapper's <style>). Colours come from CSS classes.
import type { UseQueryResult } from "@tanstack/react-query";
import { useCallback, type ReactNode } from "react";
import { useLocation, useSearchParams } from "react-router";
import {
  Line,
  LineChart,
  ReferenceLine,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import { UsageDay, UsageHour, UsageWeek } from "@/api/generated/domain";
import type {
  AppUsageBucket,
  NodeUsageBucket,
  DatabaseUsageBucket,
  UsageBucket,
  UsageCrash,
  UsageDeployment,
  UsageOf,
} from "@/api/generated/httpapi";
import { ChartTip, chartClass } from "@/components/chart";
import { buttonClass } from "@/components/form";
import { Panel } from "@/components/panel";
import { ReadError } from "@/components/read-error";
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
  [UsageHour, "1 h"],
  [UsageDay, "24 h"],
  [UsageWeek, "7 d"],
] as const;

/** The range a Usage tab shows: ?range= in its address (beside the rest of it), so a reload keeps it; 1 h by default. */
export function useUsageRange(): [string, (range: string) => void] {
  const [params, setParams] = useSearchParams();
  const range = ranges.find(([name]) => name === params.get("range"))?.[0] ?? UsageHour;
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
 * went live marked by their revision and the Crashes marked, then the
 * Crashes counted and listed, unless the Usage has none (the Node's).
 * `noLimit` says the memory limit is the Node's memory, not a Limit;
 * `memoryLine` names the dashed line instead. `more` adds charts after
 * them.
 */
export function UsageHistory<U extends UsageOf<UsageBucket> & { crashes?: UsageCrash[] }>({
  query,
  range,
  onRange,
  noLimit,
  memoryLine,
  memoryAnchor,
  deployments,
  more,
}: {
  query: UseQueryResult<U>;
  range: string;
  onRange: (range: string) => void;
  noLimit?: boolean;
  memoryLine?: string;
  memoryAnchor?: string;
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
      <ReadError query={query} what="the Usage" every="minute" part />
      {!usage ? (
        !query.error && (
          // The CPU and memory charts to come, at their height, so what's below stays put.
          <div className="grid gap-4 lg:grid-cols-2">
            {["CPU", "Memory"].map((title, i) => (
              <div key={title} className="rounded-md border bg-card shadow-card">
                <p aria-hidden className="m-0 border-b px-4 py-3 text-sm font-semibold">
                  {title}
                </p>
                <div className="grid h-60 place-items-center">
                  {i === 0 && <Loading what="Usage" />}
                </div>
              </div>
            ))}
          </div>
        )
      ) : (
        <>
          {usage.buckets.every((b) =>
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
                crashes={usage.crashes}
                summary={cpuSummary(usage.buckets)}
              />
              <UsageChart
                title="Memory"
                anchor={memoryAnchor}
                buckets={usage.buckets}
                step={usage.step_seconds}
                value={(b) => b.memory_used}
                limit={(b) => b.memory_limit}
                format={formatBytes}
                deployments={deployments}
                crashes={usage.crashes}
                summary={memorySummary(usage.buckets, noLimit, memoryLine)}
              />
              {more?.(usage)}
            </div>
          )}
          {usage.crashes && (
            <CrashList
              crashes={usage.crashes}
              range={ranges.find(([name]) => name === range)?.[1] ?? range}
            />
          )}
        </>
      )}
    </>
  );
}

// What a Crash was: out of memory, or its exit code.
function crashText(c: UsageCrash) {
  if (c.out_of_memory) return "out of memory";
  return c.exit_code === null ? "no exit code" : `exit code ${c.exit_code}`;
}

/** The Crashes in the range, counted, then each with its time and why. */
function CrashList({ crashes, range }: { crashes: UsageCrash[]; range: string }) {
  const n = crashes.length;
  return (
    <Panel title="Crashes">
      <p className="m-0 px-4 py-2.5 text-meta text-muted-foreground">
        {n === 0 ? `No Crashes in ${range}.` : `${n} ${n === 1 ? "Crash" : "Crashes"} in ${range}:`}
      </p>
      {n > 0 && (
        <ul className="m-0 list-none border-t px-4 py-2.5 text-meta tabular-nums">
          {crashes.map((c) => (
            <li key={c.at}>
              {formatLocalDateTime(c.at)}: {crashText(c)}
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}

// The average and the highest of a measure over the groups that have it; null when none does.
function spread<B>(buckets: B[], value: (b: B) => number | null) {
  const values = buckets.flatMap((b) => value(b) ?? []);
  if (values.length === 0) return null;
  return {
    average: values.reduce((a, b) => a + b, 0) / values.length,
    highest: Math.max(...values),
  };
}

// CPU as a share of one CPU, as the header shows it: the average and the highest group.
function cpuSummary(buckets: UsageBucket[]) {
  const cpu = spread(buckets, (b) => b.cpu);
  if (!cpu) return "No CPU reading yet.";
  return `Average ${formatPercentTenths(cpu.average)}, highest ${formatPercentTenths(cpu.highest)}.`;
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
  crashes,
}: {
  buckets: AppUsageBucket[];
  step: number;
  deployments: UsageDeployment[];
  crashes: UsageCrash[];
}) {
  const total = (value: (b: AppUsageBucket) => number | null) =>
    buckets.reduce((n, b) => n + (value(b) ?? 0), 0);
  const p95 = spread(buckets, (b) => b.p95_ms);
  return (
    <>
      <UsageChart
        title="Requests"
        buckets={buckets}
        step={step}
        value={(b) => b.requests}
        format={formatCount}
        deployments={deployments}
        crashes={crashes}
        summary={`${formatCount(total((b) => b.requests))} requests in this range, across all its Domains.`}
      />
      <UsageChart
        title="5xx"
        buckets={buckets}
        step={step}
        value={(b) => b.errors}
        format={formatCount}
        deployments={deployments}
        crashes={crashes}
        summary={`${formatCount(total((b) => b.errors))} answered with a server error (5xx), the proxy's own when the App couldn't be reached too.`}
      />
      <UsageChart
        title="p95 response time"
        buckets={buckets}
        step={step}
        value={(b) => b.p95_ms}
        format={formatMs}
        deployments={deployments}
        crashes={crashes}
        summary={
          p95
            ? `Highest ${formatMs(p95.highest)}, until the App started answering.`
            : "No request yet."
        }
      />
    </>
  );
}

/** The Node's load and each of its disks, as more charts of its Usage tab. */
export function NodeCharts({ buckets, step }: { buckets: NodeUsageBucket[]; step: number }) {
  const load = spread(buckets, (b) => b.load1);
  const paths = [...new Set(buckets.flatMap((b) => b.disks.map((d) => d.path)))];
  return (
    <>
      <UsageChart
        title="Load"
        buckets={buckets}
        step={step}
        value={(b) => b.load1}
        format={formatLoad}
        summary={
          load
            ? `Average ${formatLoad(load.average)}, highest ${formatLoad(load.highest)}, over 1 minute.`
            : "No load reading yet."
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
            anchor={`disk-${path}`}
            buckets={buckets}
            step={step}
            value={(b) => disk(b)?.used ?? null}
            limit={(b) => disk(b)?.total ?? null}
            format={formatBytes}
            summary={`Highest ${formatBytes(top!.used)} of ${formatBytes(top!.total)}. Dashed: its size.`}
          />
        );
      })}
    </>
  );
}

/**
 * A Database's open connections, against the most its Size accepts, and
 * the size of its data, as more charts of a Usage tab.
 */
export function DatabaseCharts({
  buckets,
  step,
  maxConnections,
  crashes,
}: {
  buckets: DatabaseUsageBucket[];
  step: number;
  maxConnections: number;
  crashes: UsageCrash[];
}) {
  const connections = spread(buckets, (b) => b.connections);
  const latest = buckets.findLast((b) => b.data_bytes !== null)?.data_bytes;
  return (
    <>
      <UsageChart
        title="Connections"
        buckets={buckets}
        step={step}
        value={(b) => b.connections}
        limit={() => maxConnections}
        format={formatCount}
        crashes={crashes}
        summary={`${
          connections
            ? `Highest ${formatCount(connections.highest)} of ${formatCount(maxConnections)}.`
            : "No reading yet."
        } Dashed: the most its Size accepts.`}
      />
      <UsageChart
        title="Data size"
        buckets={buckets}
        step={step}
        value={(b) => b.data_bytes}
        format={formatBytes}
        crashes={crashes}
        summary={latest == null ? "No reading yet." : `Latest ${formatBytes(latest)}.`}
      />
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
 * group has no point, the limit is dashed, Deployments and Crashes are
 * marked, and the value under the pointer (or the keyboard's, through
 * Recharts' accessibility layer) shows with its time and any Crash in
 * that group. The summary under it says the figures without
 * hovering.
 */
function UsageChart<B extends { at: string }>({
  title,
  anchor,
  buckets,
  step,
  value,
  limit,
  format,
  deployments = [],
  crashes = [],
  summary,
}: {
  title: string;
  anchor?: string;
  buckets: B[];
  step: number;
  value: (b: B) => number | null;
  limit?: (b: B) => number | null;
  format: (v: number) => string;
  deployments?: UsageDeployment[];
  crashes?: UsageCrash[];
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
  // The start of the group holding iso, where the group's point is drawn.
  const groupOf = (iso: string) =>
    first + Math.floor((Date.parse(iso) - first) / (step * 1000)) * step * 1000;
  const chart = (
    <Panel title={title}>
      <div
        className={cn(
          chartClass,
          "h-48 px-2 pt-3",
          "[&_.recharts-cartesian-axis-line]:stroke-border [&_.recharts-cartesian-axis-tick-line]:stroke-border [&_.recharts-cartesian-axis-tick-value]:fill-muted-foreground [&_.recharts-cartesian-axis-tick-value]:text-2xs",
          "[&_.usage-value_.recharts-line-curve]:stroke-primary",
          "[&_.usage-limit_.recharts-line-curve]:stroke-muted-foreground",
          "[&_.usage-crash_.recharts-reference-line-line]:stroke-destructive",
          "[&_.recharts-reference-line-line]:stroke-border [&_.recharts-reference-line_text]:fill-muted-foreground [&_.recharts-reference-line_text]:text-2xs",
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
                x={groupOf(d.live_at)}
                ifOverflow="hidden"
                label={{ value: formatRevision(d.revision), position: "insideTopLeft" }}
              />
            ))}
            {crashes.map((c) => (
              <ReferenceLine
                key={c.at}
                className="usage-crash"
                x={groupOf(c.at)}
                strokeDasharray="2 2"
                ifOverflow="hidden"
              />
            ))}
            <Tooltip
              isAnimationActive={false}
              filterNull={false}
              content={({ active, payload, label }) => {
                if (!active || typeof label !== "number") return null;
                const v = payload?.find((p) => p.dataKey === "value")?.value;
                const crashed = crashes.filter((c) => groupOf(c.at) === label).map(crashText);
                return (
                  <ChartTip>
                    {formatLocalDateTime(new Date(label).toISOString())}:{" "}
                    {typeof v === "number" ? format(v) : "No reading"}
                    {crashed.length > 0 && ` · Crashed: ${crashed.join(", ")}`}
                  </ChartTip>
                );
              }}
            />
          </LineChart>
        </ResponsiveContainer>
      </div>
      <p className="m-0 border-t px-4 py-2.5 text-meta text-muted-foreground">{summary}</p>
    </Panel>
  );
  return anchor ? <UsageChartAnchor id={anchor}>{chart}</UsageChartAnchor> : chart;
}

function UsageChartAnchor({ id, children }: { id: string; children: ReactNode }) {
  const { hash } = useLocation();
  const focusAnchor = useCallback(
    (target: HTMLDivElement | null) => {
      if (target && hash === `#${encodeURIComponent(target.id)}`) {
        target.focus({ preventScroll: true });
        target.scrollIntoView?.({ block: "start" });
      }
    },
    [hash],
  );
  return (
    <div id={id} ref={focusAnchor} tabIndex={-1} className="min-w-0">
      {children}
    </div>
  );
}
