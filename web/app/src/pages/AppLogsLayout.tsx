import { Outlet, useOutletContext } from "react-router";
import type { AppTab } from "@/pages/AppPage";
import { Tabs } from "@/shell/Tabs";

export function AppLogsLayout() {
  const context = useOutletContext<AppTab>();
  const base = `/apps/${encodeURIComponent(context.app.id)}/logs`;
  return (
    <>
      <Tabs
        label="Logs"
        tabs={[
          [base, "App Log"],
          [`${base}/http`, "HTTP Access Log"],
        ]}
      />
      <Outlet context={context} />
    </>
  );
}
