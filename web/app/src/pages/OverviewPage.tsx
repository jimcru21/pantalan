import { useState } from "react";
import { Link } from "react-router";
import { useApps } from "@/api/apps";
import { FirstNodeID } from "@/api/generated/domain";
import { useNode } from "@/api/node";
import { useRenameNode } from "@/api/nodes";
import { buttonClass } from "@/components/form";
import { NameButton } from "@/components/name-button";
import { ReadError, staleSince } from "@/components/read-error";
import { nodeInventoryPath } from "@/lib/node-inventory";
import { AppList } from "@/overview/AppList";
import { Attention } from "@/overview/Attention";
import { NodeHealth } from "@/overview/NodeHealth";
import { NodeSummary } from "@/overview/NodeSummary";
import { Page } from "@/shell/Page";
import { cn } from "@/lib/utils";

export function OverviewPage() {
  const node = useNode();
  const apps = useApps();
  const nodeSince = staleSince(node);
  const rename = useRenameNode(FirstNodeID);
  const [renamed, setRenamed] = useState("");
  return (
    <Page
      title="Overview"
      meta={<NodeSummary node={node.data} since={nodeSince} compact />}
      actions={
        <>
          <Link to={nodeInventoryPath} className={cn(buttonClass.secondary, "hover:bg-secondary")}>
            View Node inventory
          </Link>
          {node.data && (
            <NameButton
              label="Rename Node"
              title={`Rename ${node.data.name}`}
              submitLabel="Rename"
              initial={node.data.name}
              save={rename}
              onSaved={(saved) => setRenamed(`Node renamed to ${saved.name}.`)}
            />
          )}
          <span role="status" className="sr-only">
            {renamed}
          </span>
        </>
      }
    >
      <ReadError
        query={node.error ? node : apps}
        what={node.error ? "the Node" : "the Apps"}
        also={node.error ? { query: apps, what: "the Apps" } : undefined}
        every="5 s"
        inline
      />
      <Attention
        node={node.data}
        nodeSince={nodeSince}
        apps={apps.data}
        appsSince={staleSince(apps)}
        appsUpdatedAt={apps.dataUpdatedAt}
      />
      {!(node.error && !node.data) && (
        // Old readings lose their colour: a signal colour means the state now.
        <div className={cn("grid", nodeSince && "grayscale")}>
          <NodeHealth node={node.data} />
        </div>
      )}
      <AppList />
    </Page>
  );
}
