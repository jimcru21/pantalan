import { useState } from "react";
import { Outlet, useOutletContext } from "react-router";
import type { AppTab } from "@/pages/AppPage";
import { Tabs } from "@/shell/Tabs";

export type HTTPStatus = "All" | "4xx" | "5xx";
export type HTTPFilters = { text: string; status: HTTPStatus };
export const emptyHTTPFilters: HTTPFilters = { text: "", status: "All" };

export type AppLogsTabContext = AppTab & {
  messageFilter: { text: string; setText: (text: string) => void };
  httpFilters: HTTPFilters;
  setHTTPFilters: (filters: HTTPFilters) => void;
};

export function AppLogsLayout() {
  const context = useOutletContext<AppTab>();
  return <AppLogsSession key={context.app.id} context={context} />;
}

function AppLogsSession({ context }: { context: AppTab }) {
  const [text, setText] = useState("");
  const [httpFilters, setHTTPFilters] = useState(emptyHTTPFilters);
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
      <Outlet
        context={
          {
            ...context,
            messageFilter: { text, setText },
            httpFilters,
            setHTTPFilters,
          } satisfies AppLogsTabContext
        }
      />
    </>
  );
}
