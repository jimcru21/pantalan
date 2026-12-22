import { useState, type ReactNode } from "react";
import { Link } from "react-router";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { useMoveApp } from "@/api/app-mutations";
import type { App } from "@/api/generated/httpapi";
import { useAppNodeChoice } from "@/api/nodes";
import { FormAlert } from "@/components/form";
import { SelectedNodeCapacity } from "@/components/selected-node-capacity";
import { Facts } from "@/components/panel";
import { Button } from "@/components/ui/button";
import { SettingsSection } from "@/settings/SettingsSection";

export function AppNodePanel({ app, offline }: { app: App; offline: boolean }) {
  const move = useMoveApp(app.id);
  const [chosen, choose] = useState<string | null>(null);
  const {
    nodes,
    options,
    nodeId: target,
    placeholder,
  } = useAppNodeChoice(chosen ?? undefined, app.node_id);
  const items = options.map((node) => ({ value: node.id, label: node.name }));
  const nodeLink = (id: string) => (
    <Link to={`/nodes/${encodeURIComponent(id)}`}>
      {nodes.data?.find((node) => node.id === id)?.name ?? <span className="font-mono">{id}</span>}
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
    <SettingsSection id="app-node" title="App Node" description={null}>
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
              ? app.state === "stopped"
                ? "Moves the live revision to the destination and leaves the App stopped."
                : "Deploys the live revision on the destination. Private traffic and Domains stay on the serving Node until cutover."
              : "Changes the assignment without starting a Deployment."}
          </p>
          {move.error && <FormAlert>{move.error.message}</FormAlert>}
          <div className="flex flex-wrap items-end gap-3">
            <Select
              items={items}
              value={target || null}
              onValueChange={choose}
              placeholder={placeholder}
              disabled={offline || move.isPending}
            >
              <div className="grid gap-1.5">
                <label htmlFor="move-app-node" className="text-meta font-medium">
                  Destination App Node
                </label>
                <SelectTrigger
                  id="move-app-node"
                  aria-label="Destination App Node"
                  className="min-w-40"
                >
                  <SelectValue />
                </SelectTrigger>
              </div>
              <SelectContent alignItemWithTrigger={false}>
                <SelectGroup>
                  {items.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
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
          <SelectedNodeCapacity nodeId={target} bytes={(app.memory_limit_mb ?? 0) * 2 ** 20} />
        </form>
      )}
    </SettingsSection>
  );
}
