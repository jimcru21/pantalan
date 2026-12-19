import { useOutletContext } from "react-router";
import { useDatabaseUsage } from "@/api/databases";
import type { Database } from "@/api/generated/httpapi";
import { DatabaseCharts, UsageHistory, useUsageRange } from "@/components/usage-history";

/** The Database's CPU, memory, connections and data size over a range. */
export function DatabaseUsageTab() {
  const db = useOutletContext<Database>();
  const [range, setRange] = useUsageRange();
  return (
    <UsageHistory
      query={useDatabaseUsage(db.id, range)}
      range={range}
      onRange={setRange}
      more={(usage) => (
        <DatabaseCharts
          buckets={usage.buckets}
          step={usage.step_seconds}
          maxConnections={usage.max_connections}
          crashes={usage.crashes}
        />
      )}
    />
  );
}
