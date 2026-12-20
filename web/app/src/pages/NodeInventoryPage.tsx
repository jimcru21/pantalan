import { useNode } from "@/api/node";
import { ReadError, staleSince } from "@/components/read-error";
import { NodeSummary } from "@/overview/NodeSummary";
import { NodeTabs } from "@/overview/NodeTabs";
import { Page } from "@/shell/Page";

export function NodeInventoryPage() {
  const node = useNode();
  return (
    <Page
      title="Node inventory"
      up={{ to: "/", label: "Back to Overview" }}
      meta={<NodeSummary node={node.data} since={staleSince(node)} />}
    >
      <ReadError query={node} what="the Node" every="5 s" />
      <NodeTabs />
    </Page>
  );
}
