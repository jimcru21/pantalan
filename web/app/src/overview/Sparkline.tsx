// A tile's sparkline: Recharts, used directly (shadcn/ui's chart wrapper
// renders a <style> element, which the CSP blocks). Colours come from
// CSS classes; Recharts' own positioning goes through the `style` prop,
// which writes through the CSSOM and so is allowed.
import { Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { ChartTip, chartClass } from "@/components/chart";
import { formatPercent } from "@/lib/format";
import { cn } from "@/lib/utils";

// The sampler keeps 10 minutes, one sample every 5 s. A ring that isn't
// full yet is drawn against the right edge, newest last, as before.
const historyLen = 120;

/**
 * Pantalan's share of a tile's figure: a quieter second line on the
 * Node's scale, and what the tooltip says at each point. Entry for entry
 * with the Node's values; null where Pantalan had no reading, which the
 * line skips.
 */
export type PantalanSeries = { values: (number | null)[]; tips: (string | null)[] };

/**
 * A ratio series (0..1, oldest first) that shows the value under the
 * pointer. Scaled to its peak, which it names, so a quiet line still
 * shows its shape instead of lying flat on a 0–100% scale. `pantalan`
 * is drawn under it on the same scale, and the tooltip then names both.
 */
export function Sparkline({ values, pantalan }: { values: number[]; pantalan?: PantalanSeries }) {
  const offset = historyLen - values.length;
  const data = values.map((value, i) => ({
    slot: offset + i,
    value,
    pantalan: pantalan?.values[i] ?? null,
    tip: pantalan?.tips[i] ?? null,
  }));
  // The scale stays fitted to the Node's line.
  const peak = Math.max(0, ...values);
  // Some headroom, and never under 5%, so idle noise doesn't fill the box.
  const top = Math.min(1, Math.max(peak * 1.15, 0.05));
  return (
    <>
      {/* The text below covers the trend without pointer interaction. */}
      <div
        aria-hidden
        className={cn(
          chartClass,
          "mt-1 h-7 w-full [&_.recharts-line-curve]:stroke-primary [&_.pantalan_.recharts-line-curve]:stroke-muted-foreground",
        )}
      >
        <ResponsiveContainer
          width="100%"
          height="100%"
          initialDimension={{ width: 160, height: 28 }}
        >
          <LineChart
            data={data}
            margin={{ top: 2, right: 0, bottom: 2, left: 0 }}
            accessibilityLayer={false}
          >
            <XAxis dataKey="slot" type="number" domain={[0, historyLen - 1]} hide />
            <YAxis type="number" domain={[0, top]} allowDataOverflow hide />
            <Line
              dataKey="value"
              type="linear"
              strokeWidth={1.5}
              dot={false}
              activeDot={{ r: 3 }}
              isAnimationActive={false}
            />
            {pantalan && (
              // No signal colour: Pantalan is part of the Node, not a state.
              <Line
                className="pantalan"
                dataKey="pantalan"
                type="linear"
                strokeWidth={1}
                dot={false}
                activeDot={false}
                isAnimationActive={false}
              />
            )}
            <Tooltip
              isAnimationActive={false}
              content={({ active, payload }) => {
                const point = payload?.[0]?.payload as (typeof data)[number] | undefined;
                if (!active || typeof point?.value !== "number") return null;
                if (!pantalan) return <ChartTip>{formatPercent(point.value)}</ChartTip>;
                return (
                  <ChartTip>
                    <span className="block">Node {formatPercent(point.value)}</span>
                    <span className="block">Pantalan {point.tip ?? "–"}</span>
                  </ChartTip>
                );
              }}
            />
          </LineChart>
        </ResponsiveContainer>
      </div>
      <div className="text-label text-muted-foreground tabular-nums">
        {values.length === 0 ? (
          <span>No history yet</span>
        ) : values.length === 1 ? (
          <span>One Node sample: {formatPercent(values[0]!)}</span>
        ) : (
          <>
            <span className="block">
              Node, oldest to latest: {formatPercent(values[0]!)} to{" "}
              {formatPercent(values[values.length - 1]!)} · peak {formatPercent(peak)}
            </span>
            {pantalan && pantalan.tips.some((tip) => tip !== null) && (
              <span className="block">
                Pantalan, same samples: {pantalan.tips[0] ?? "unavailable"} to{" "}
                {pantalan.tips[values.length - 1] ?? "unavailable"}
              </span>
            )}
          </>
        )}
      </div>
    </>
  );
}
