// What the line charts share (the Overview's sparklines, the Usage
// tabs'): Recharts, used directly, coloured by CSS classes.
import type { ReactNode } from "react";

/** A chart box's classes: its dots, and the line under the pointer. */
export const chartClass =
  "[&_.recharts-dot]:fill-primary [&_.recharts-dot]:stroke-card [&_.recharts-tooltip-cursor]:stroke-border";

/** A chart's tooltip, showing what is under the pointer. */
export function ChartTip({ children }: { children: ReactNode }) {
  return (
    <span className="inline-block rounded-sm bg-foreground px-2 py-1 text-xs whitespace-nowrap text-background tabular-nums">
      {children}
    </span>
  );
}
