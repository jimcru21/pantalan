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
 * Node's scale, and what the tooltip says for each point.
 */
export type SparklinePart = { label: string; values: number[]; tips: string[] };

/**
 * A ratio series (0..1, oldest first) that shows the value under the
 * pointer. Scaled to its peak, which it names, so a quiet line still
 * shows its shape instead of lying flat on a 0–100% scale. A `part` is
 * drawn under it on the same scale, and the tooltip then names both.
 */
export function Sparkline({
  label,
  values,
  part,
}: {
  label: string;
  values: number[];
  part?: SparklinePart;
}) {
  const offset = historyLen - values.length;
  const partOffset = historyLen - (part?.values.length ?? 0);
  const data = Array.from({ length: historyLen - Math.min(offset, partOffset) }, (_, i) => {
    const slot = Math.min(offset, partOffset) + i;
    return {
      slot,
      value: values[slot - offset],
      part: part?.values[slot - partOffset],
      tip: part?.tips[slot - partOffset],
    };
  });
  // The scale stays fitted to the Node's line.
  const peak = Math.max(0, ...values);
  // Some headroom, and never under 5%, so idle noise doesn't fill the box.
  const top = Math.min(1, Math.max(peak * 1.15, 0.05));
  return (
    <>
      {/* Decoration beside the tile's figure, which says the value: no tab stop, nothing read out. */}
      <div
        aria-hidden
        className={cn(
          chartClass,
          "mt-1 h-7 w-full [&_.recharts-line-curve]:stroke-primary [&_.part_.recharts-line-curve]:stroke-muted-foreground",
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
            title={label}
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
            {part && (
              // No signal colour: Pantalan is part of the Node, not a state.
              <Line
                className="part"
                dataKey="part"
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
                if (!part) return <ChartTip>{formatPercent(point.value)}</ChartTip>;
                return (
                  <ChartTip>
                    <span className="block">Node {formatPercent(point.value)}</span>
                    <span className="block">
                      {part.label} {point.tip ?? "–"}
                    </span>
                  </ChartTip>
                );
              }}
            />
          </LineChart>
        </ResponsiveContainer>
      </div>
      {values.length > 0 && (
        <span className="text-2xs text-muted-foreground tabular-nums">
          peak {formatPercent(peak)}
        </span>
      )}
    </>
  );
}
