import type { ContainerStats } from "@/api/generated/httpapi";
import { Facts, Panel } from "@/components/panel";
import { formatBytesOf, formatPercentTenths } from "@/lib/format";

/**
 * A running container's memory against its limit (the Node's memory when
 * it has none) and its CPU now, as the Node's containers show them. No
 * history. CPU is missing until a second sample.
 */
export function UsagePanel({ stats }: { stats?: ContainerStats }) {
  return (
    <Panel title="Usage">
      <Facts
        facts={[
          ["Memory", stats ? formatBytesOf(stats.memory_used, stats.memory_limit) : "–"],
          ["CPU", stats?.cpu === undefined ? "–" : formatPercentTenths(stats.cpu)],
        ]}
      />
    </Panel>
  );
}
