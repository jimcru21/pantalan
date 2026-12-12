import { Link } from "react-router";
import { NodeRoleApp } from "@/api/generated/domain";
import type { NodeListItem } from "@/api/generated/httpapi";
import { useNodes } from "@/api/nodes";
import { buttonClass } from "@/components/form";
import { ErrorCard, Table, Td } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { formatBytes, formatBytesOf, formatPercent } from "@/lib/format";
import { StatusDot } from "@/overview/NodeSummary";
import { nodeRoles } from "@/pages/NodePage";
import { Page } from "@/shell/Page";

/**
 * Every Node Pantalan manages, each with its role, status and current CPU,
 * memory and disks, read as the Overview reads them.
 */
export function NodesPage() {
  const { data, error } = useNodes();
  return (
    <Page
      title="Nodes"
      actions={
        <Link to="/nodes/new" className={buttonClass.primary}>
          Add Build Node
        </Link>
      }
    >
      {!data && !error && <Loading />}
      {error && !data && <ErrorCard error={error} />}
      {data && (
        <Table label="Nodes" head={["Node", "Role", "Status", "CPU", "Memory", "Disks"]}>
          {data.map((node) => (
            <NodeRow key={node.id} node={node} />
          ))}
        </Table>
      )}
    </Page>
  );
}

function NodeRow({ node }: { node: NodeListItem }) {
  const host = node.host;
  return (
    <tr>
      <Td mono>
        {node.role === NodeRoleApp ? (
          node.hostname
        ) : (
          <Link to={`/nodes/${encodeURIComponent(node.id)}`} className="hover:underline">
            {node.hostname || node.address || node.id}
          </Link>
        )}
      </Td>
      <Td>{nodeRoles[node.role] ?? node.role}</Td>
      <Td>
        <StatusDot status={node.status} />
      </Td>
      {host ? (
        <>
          <Td num>{host.cpu.ratio === undefined ? "–" : formatPercent(host.cpu.ratio)}</Td>
          <Td num>
            {formatPercent(host.memory.total ? host.memory.used / host.memory.total : 0)}
            <span className="block text-xs text-muted-foreground">
              {formatBytesOf(host.memory.used, host.memory.total)}
            </span>
          </Td>
          <Td>
            {host.disks.map((disk) => (
              <span key={disk.path} className="block">
                <span className="font-mono text-code">{disk.path}</span>
                <span className="ml-2 text-muted-foreground tabular-nums">
                  {formatBytes(disk.free)} free of {formatBytes(disk.total)}
                </span>
              </span>
            ))}
          </Td>
        </>
      ) : (
        <Td muted colSpan={3}>
          Unavailable{node.host_error && `: ${node.host_error}`}
        </Td>
      )}
    </tr>
  );
}
