import { useState, type ReactNode } from "react";
import { Link } from "react-router";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from "@ui-sdk/react/select";
import { ChevronDown } from "lucide-react";
import { useMoveApp } from "@/api/app-mutations";
import type { App } from "@/api/generated/httpapi";
import { useNodes } from "@/api/nodes";
import { FormAlert, inputClass } from "@/components/form";
import { Facts, Panel } from "@/components/panel";
import { Button } from "@/components/ui/button";

export function AppNodePanel({ app, offline }: { app: App; offline: boolean }) {
  const nodes = useNodes();
  const move = useMoveApp(app.id);
  const [chosen, choose] = useState<string | null>(null);
  const options = (nodes.data ?? [])
    .filter((node) => node.can_place_app && node.id !== app.node_id)
    .map((node) => ({ value: node.id, label: node.name }));
  const target = options.some((option) => option.value === chosen) ? chosen : null;
  const nodeLink = (id: string) => (
    <Link to={`/nodes/${encodeURIComponent(id)}`}>
      {nodes.data?.find((node) => node.id === id)?.name ?? id}
    </Link>
  );
  const serving = app.serving_node_id ?? app.node_id;
  const pending = app.pending_node_id;
  const live = app.deployment_summary?.live;
  const facts: [string, ReactNode][] = [["Assigned", nodeLink(app.node_id)]];
  if (serving !== app.node_id || pending) facts.push(["Serving", nodeLink(serving)]);
  if (pending) facts.push(["Pending", nodeLink(pending)]);
  const unavailable = pending
    ? "The App stays on its serving Node until the move goes live."
    : app.volumes.length
      ? "Apps with Volumes cannot move to another Node."
      : app.deployment_summary?.active.length
        ? "Wait for the Deployment to finish before moving this App."
        : nodes.error && !nodes.data
          ? "Couldn't read the App Nodes."
          : !nodes.data
            ? "Reading the App Nodes…"
            : !options.length
              ? "No other App Node can be reached."
              : "";
  return (
    <Panel title="App Node">
      <Facts className="text-meta" facts={facts} />
      {unavailable ? (
        <p
          className="m-0 px-4 pb-4 text-meta text-muted-foreground"
          role={pending ? "status" : undefined}
        >
          {unavailable}
        </p>
      ) : (
        <form
          aria-label="Move to another App Node"
          className="grid gap-3 border-t px-4 py-4"
          onSubmit={(event) => {
            event.preventDefault();
            if (target && !offline && !move.isPending) {
              move.mutate({ node_id: target }, { onSuccess: () => choose(null) });
            }
          }}
        >
          <p className="m-0 text-meta text-muted-foreground">
            {live
              ? "Deploys the live revision on the destination. Private traffic and Domains stay on the serving Node until cutover."
              : "Changes the assignment without starting a Deployment."}
          </p>
          {move.error && <FormAlert>{move.error.message}</FormAlert>}
          <div className="flex flex-wrap items-end gap-3">
            <Select
              items={options}
              value={target}
              onValueChange={choose}
              placeholder="Choose an App Node"
              disabled={offline || move.isPending}
            >
              <div className="grid gap-1.5">
                <SelectLabel className="text-meta font-medium">Destination App Node</SelectLabel>
                <SelectTrigger className={`${inputClass} flex items-center justify-between gap-3`}>
                  <SelectValue />
                  <ChevronDown aria-hidden="true" className="size-4 shrink-0" />
                </SelectTrigger>
              </div>
              <SelectContent className="max-h-64 overflow-auto rounded-sm border bg-card p-1 text-meta text-foreground">
                <SelectGroup>
                  {options.map((option) => (
                    <SelectItem
                      key={option.value}
                      value={option.value}
                      className="cursor-default rounded-sm px-3 py-2 data-[highlighted]:bg-secondary data-[selected]:font-semibold"
                    >
                      {option.label}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
            <Button
              type="submit"
              variant="secondary"
              disabled={!target || offline || move.isPending}
              data-agent-confirm={`Move ${app.name} to another App Node`}
            >
              {move.isPending ? "Moving…" : "Move App"}
            </Button>
          </div>
        </form>
      )}
    </Panel>
  );
}
