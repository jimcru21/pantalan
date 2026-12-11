import { useSearchParams } from "react-router";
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
  // The open tab is in the address (?tab=docker), so a reload or a shared link keeps it.
  const [params, setParams] = useSearchParams();
  const tab = (params.get("tab") ?? "containers") as NodeTab;
  const setTab = (next: NodeTab) =>
    setParams(next === "containers" ? {} : { tab: next }, { replace: true });
  return (
    <Page title="Overview" meta={<NodeSummary node={node.data} />}>
      <Attention node={node.data} onOpenDocker={() => setTab("docker")} />
      <NodeHealth node={node.data} />
      <AppList />
      <section aria-labelledby="node-details" className="grid min-w-0 gap-3">
        <h2 id="node-details" className="m-0 text-sm font-semibold">
          Containers, images and Docker
        </h2>
        <NodeTabs open={tab} onOpen={setTab} />
      </section>
    </Page>
  );
}
