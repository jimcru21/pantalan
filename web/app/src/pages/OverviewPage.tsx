import { useState } from "react";
import { useNode } from "@/api/node";
import { AppList } from "@/overview/AppList";
import { Attention } from "@/overview/Attention";
import { NodeHealth } from "@/overview/NodeHealth";
import { type NodeTab, NodeTabs } from "@/overview/NodeTabs";
import { TopBar } from "@/overview/TopBar";

/**
 * The Node overview: the top bar naming the Node, what needs attention,
 * the App list beside the Node health panel, then the tabs. Each part polls on its own, and only the
 * open tab's data is fetched.
 */
export function OverviewPage() {
  const node = useNode();
  const [tab, setTab] = useState<NodeTab>("containers");
  return (
    <>
      <TopBar node={node.data} />
      <main className="grid min-w-0 content-start gap-5 p-6 max-sm:p-4">
        <h1 className="sr-only">Overview</h1>
        <Attention node={node.data} onOpenDocker={() => setTab("docker")} />
        {/* Below sm the panel stacks under the list. */}
        <div className="grid items-start gap-5 sm:grid-cols-[minmax(0,3fr)_minmax(16rem,1fr)]">
          <AppList />
          <NodeHealth node={node.data} />
        </div>
        <NodeTabs open={tab} onOpen={setTab} />
      </main>
    </>
  );
}
