import { useSearchParams } from "react-router";
import { useApps } from "@/api/apps";
import { useNode } from "@/api/node";
import { useRenameNode } from "@/api/nodes";
import { NameButton } from "@/components/name-button";
import { ReadError, staleSince } from "@/components/read-error";
import { AppList } from "@/overview/AppList";
import { Attention } from "@/overview/Attention";
import { NodeHealth } from "@/overview/NodeHealth";
import { NodeSummary } from "@/overview/NodeSummary";
import { type NodeTab, NodeTabs } from "@/overview/NodeTabs";
import { Page } from "@/shell/Page";
import { cn } from "@/lib/utils";

/**
 * The Node overview: the header naming the Node, what needs attention,
 * the Node health strip, the App list across the page, then the tabs. Each
 * part polls on its own, and only the open tab's data is fetched.
 */
export function OverviewPage() {
  const node = useNode();
  const apps = useApps();
  const rename = useRenameNode("node"); // the Node Pantalan is installed on
  // The open tab is in the address (?tab=docker), so a reload or a shared link keeps it.
  const [params, setParams] = useSearchParams();
  const tab = (params.get("tab") ?? "containers") as NodeTab;
  const setTab = (next: NodeTab) =>
    setParams(next === "containers" ? {} : { tab: next }, { replace: true });
  return (
    <Page
      title="Overview"
      meta={<NodeSummary node={node.data} since={staleSince(node)} />}
      actions={
        node.data && (
          <NameButton
            key={node.data.name}
            label="Rename"
            title={`Rename ${node.data.name}`}
            submitLabel="Rename"
            initial={node.data.name}
            save={rename}
          />
        )
      }
    >
      {/* One notice: with Pantalan unreachable, both fail. */}
      {node.error ? (
        <ReadError query={node} what="the Node" every="5 s" />
      ) : (
        <ReadError query={apps} what="the Apps" every="5 s" />
      )}
      <Attention node={node.data} onOpenDocker={() => setTab("docker")} />
      {!(node.error && !node.data) && (
        // Old readings lose their colour: a signal colour means the state now.
        <div className={cn("grid", staleSince(node) && "grayscale")}>
          <NodeHealth node={node.data} />
        </div>
      )}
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
