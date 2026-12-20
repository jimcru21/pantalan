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
  const rename = useRenameNode(FirstNodeID);
  return (
    <Page
      title="Overview"
      meta={<NodeSummary node={node.data} since={staleSince(node)} />}
      actions={
        <>
          <Link to={nodeInventoryPath} className={cn(buttonClass.secondary, "hover:bg-secondary")}>
            View Node inventory
          </Link>
          {node.data && (
            <NameButton
              key={node.data.name}
              label="Rename"
              title={`Rename ${node.data.name}`}
              submitLabel="Rename"
              initial={node.data.name}
              save={rename}
            />
          )}
        </>
      }
    >
      {/* One notice: with Pantalan unreachable, both fail. */}
      {node.error ? (
        <ReadError query={node} what="the Node" every="5 s" />
      ) : (
        <ReadError query={apps} what="the Apps" every="5 s" />
      )}
      <Attention node={node.data} />
      {!(node.error && !node.data) && (
        // Old readings lose their colour: a signal colour means the state now.
        <div className={cn("grid", staleSince(node) && "grayscale")}>
          <NodeHealth node={node.data} />
        </div>
      )}
      <AppList />
    </Page>
  );
}
