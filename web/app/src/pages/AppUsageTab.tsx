import { useOutletContext } from "react-router";
import { useAppUsage } from "@/api/apps";
import { TrafficCharts, UsageHistory, useUsageRange } from "@/components/usage-history";
import type { AppTab } from "@/pages/AppPage";

/** The App's CPU and memory, plus Traffic when it has a Domain. */
export function AppUsageTab() {
  const { app } = useOutletContext<AppTab>();
  const [range, setRange] = useUsageRange();
  const usage = useAppUsage(app.id, range);
  return (
    <UsageHistory
      query={usage}
      range={range}
      onRange={setRange}
      noLimit={usage.data?.no_limit}
      deployments={usage.data?.deployments}
      more={
        app.domains.length > 0
          ? (u) => (
              <TrafficCharts
                buckets={u.buckets}
                step={u.step_seconds}
                deployments={u.deployments}
                crashes={u.crashes}
              />
            )
          : undefined
      }
    />
  );
}
