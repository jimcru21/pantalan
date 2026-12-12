import type { ReactNode } from "react";
import { Link, useParams } from "react-router";
import { isNotFound } from "@/api/apps";
import { NodeRoleApp, NodeRoleBuild } from "@/api/generated/domain";
import type { NodeDetail } from "@/api/generated/httpapi";
import { useNodeDetail, useNodeUsageOf } from "@/api/nodes";
import { buttonClass } from "@/components/form";
import { ErrorCard } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { NodeCharts, UsageHistory, useUsageRange } from "@/components/usage-history";
import { StatusDot } from "@/overview/NodeSummary";
import { NotFoundPage, Page } from "@/shell/Page";

export const nodeRoles: Record<string, string> = {
  [NodeRoleApp]: "App Node",
  [NodeRoleBuild]: "Build Node",
};

const toList = { to: "/nodes", label: "Nodes" };

/**
 * An added Node's page: the hostname it reports, the address the Admin
 * typed beneath, its role, status and Docker version, then its Usage
 * over the Overview's ranges.
 */
export function NodePage() {
  const { nodeId = "" } = useParams();
  const node = useNodeDetail(nodeId);

  if (isNotFound(node.error)) {
    return (
      <NotFoundPage title="Node not found" back={{ to: "/nodes", label: "Back to Nodes" }}>
        No Node has the ID <code className="font-mono text-code">{nodeId}</code>. It may have been
        removed.
      </NotFoundPage>
    );
  }
  if (!node.data) {
    return (
      <Page title="Node" crumbs={[toList]}>
        {node.error ? <ErrorCard error={node.error} /> : <Loading />}
      </Page>
    );
  }
  const title = node.data.hostname || node.data.address || "Node";
  return (
    <Page
      title={title}
      crumbs={[toList]}
      meta={<About node={node.data} title={title} />}
      actions={
        node.data.role !== NodeRoleApp && (
          <Link to="setup-again" relative="path" className={buttonClass.secondary}>
            Set up again
          </Link>
        )
      }
    >
      <NodeUsageHistory nodeId={node.data.id} />
    </Page>
  );
}

/** The Node's Usage over a range: CPU, memory, load and each disk. */
function NodeUsageHistory({ nodeId }: { nodeId: string }) {
  const [range, setRange] = useUsageRange();
  return (
    <section aria-label="Usage" className="grid gap-4">
      <UsageHistory
        query={useNodeUsageOf(nodeId, range)}
        range={range}
        onRange={setRange}
        memoryLine="the Node's memory"
        more={(u) => <NodeCharts buckets={u.buckets} step={u.step_seconds} />}
      />
    </section>
  );
}

// Under the title: the address the Admin typed, then its role, status
// and Docker version.
function About({ node, title }: { node: NodeDetail; title: string }) {
  return (
    <section aria-label={`About ${title}`} className="grid gap-1 text-meta text-muted-foreground">
      {node.address && <span className="font-mono text-code">{node.address}</span>}
      <dl className="m-0 flex flex-wrap items-center gap-x-5 gap-y-1">
        {(
          [
            ["Role", nodeRoles[node.role] ?? node.role],
            ["Status", <StatusDot status={node.status} />],
            ["Docker", node.docker_version ?? "Unknown"],
          ] as [string, ReactNode][]
        ).map(([term, value]) => (
          <div key={term} className="flex items-center gap-1.5">
            <dt>{term}</dt>
            <dd className="m-0 text-foreground">{value}</dd>
          </div>
        ))}
      </dl>
    </section>
  );
}
