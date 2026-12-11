import { useState } from "react";
import { useNode } from "@/api/node";
import { AppList } from "@/overview/AppList";
import { Attention } from "@/overview/Attention";
import { NodeHealth } from "@/overview/NodeHealth";
import { NodeSummary } from "@/overview/NodeSummary";
import { type NodeTab, NodeTabs } from "@/overview/NodeTabs";
import { Page } from "@/shell/Page";

/**
 * The Node overview: the header naming the Node, what needs attention,
 * the Node health strip, the App list across the page, then the tabs. Each
 * part polls on its own, and only the open tab's data is fetched.
 */
export function OverviewPage() {
  const node = useNode();
  const [tab, setTab] = useState<NodeTab>("containers");
  return (
    <Page title="Overview" meta={<NodeSummary node={node.data} />}>
      <Attention node={node.data} onOpenDocker={() => setTab("docker")} />
      <NodeHealth node={node.data} />
      <AppList />
      <NodeTabs open={tab} onOpen={setTab} />
    </Page>
  );
}
