import { type ReactNode, useState } from "react";
import { Link } from "react-router";
import { ApiError } from "@/api/client";
import { NodeRoleApp, NodeRoleBuild, NotificationNodeSetupFailed } from "@/api/generated/domain";
import { type NodeListItem, StatusOK, StatusSettingUp } from "@/api/generated/httpapi";
import { useNodes } from "@/api/nodes";
import { useNotifications } from "@/api/notifications";
import { buttonClass } from "@/components/form";
import { nodeLevels } from "@/components/node-level";
import { Table, Td } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { docs } from "@/lib/docs";
import {
  formatAge,
  formatBytes,
  formatBytesOf,
  formatLocalTime,
  formatPercent,
} from "@/lib/format";
import { cn } from "@/lib/utils";
import { StatusDot } from "@/overview/NodeSummary";
import { AddBuildNodeButton, BuildNodeNeeds } from "@/pages/AddBuildNodePage";
import { nodeRoles } from "@/pages/NodePage";
import { Page } from "@/shell/Page";

/**
 * Every Node Pantalan manages, each with its role, status and current CPU,
 * memory and disks, read as the Overview reads them. Add Build Node opens
 * in a dialog while there is no Build Node; until then a note under the
 * table says what one is for, and how the last setup failed, if one did.
 */
export function NodesPage() {
  const nodes = useNodes();
  const { data, error } = nodes;
  const builds = data?.filter((n) => n.role === NodeRoleBuild).length ?? 0;
  // When the readings shown are from: set only while they can't be read again.
  const stale = error && data ? nodes.dataUpdatedAt : undefined;
  return (
    <Page
      title="Nodes"
      meta={data && <Health nodes={data} stale={stale} />}
      actions={
        <>
          {builds > 0 && (
            // max-sm: on a phone it would wrap between the title and the health line
            <span className="self-center text-meta text-muted-foreground max-sm:hidden">
              1 Build Node, the most this version supports
            </span>
          )}
          <Link to="/ssh-keys" className={buttonClass.secondary}>
            SSH keys
          </Link>
          {data && builds === 0 && <AddBuildNodeButton />}
        </>
      }
    >
      {!data && !error && <Loading />}
      {error && <ReadError error={error} since={stale} retry={() => void nodes.refetch()} />}
      {data && (
        <Table
          label="Nodes"
          stack
          head={[
            "Node",
            "Role",
            "Status",
            { label: "CPU", num: true },
            { label: "Memory", num: true },
            "Disks",
          ]}
        >
          {data.map((node) => (
            <NodeRow key={node.id} node={node} />
          ))}
        </Table>
      )}
      <LevelChanges nodes={data} />
      {data && builds === 0 && <NoBuildNode />}
    </Page>
  );
}

const nameOf = (n: NodeListItem) => n.hostname || n.address || n.id;
const clock = (ms: number) => formatLocalTime(new Date(ms).toISOString());

// The meta line: how the Nodes are, and from when while they can't be read again.
function Health({ nodes, stale }: { nodes: NodeListItem[]; stale?: number }) {
  const levels = new Map<string, number>();
  for (const { status } of nodes) {
    if (status.level !== StatusOK) levels.set(status.level, (levels.get(status.level) ?? 0) + 1);
  }
  const notOK = [...levels].map(([level, n]) => `${n} ${nodeLevels[level]?.label ?? level}`);
  const summary = notOK.length
    ? notOK.join(" · ")
    : nodes.length === 1
      ? "Healthy"
      : `All ${nodes.length} Nodes Healthy`;
  return (
    <p className="m-0 text-meta text-muted-foreground">
      {stale ? (
        `Last read ${clock(stale)} · ${summary}`
      ) : (
        <span className="font-medium text-foreground">{summary}</span>
      )}
    </p>
  );
}

// Why the Nodes can't be read: in place of the table before any reading
// (an alert), or above the last one, which it says is from `since`.
function ReadError({ error, since, retry }: { error: Error; since?: number; retry: () => void }) {
  return (
    <div
      role={since ? "status" : "alert"}
      className={cn(
        "flex flex-wrap items-center justify-between gap-3 rounded-md px-4 py-3 text-meta",
        since ? "bg-secondary text-foreground" : "bg-destructive-soft text-destructive",
      )}
    >
      <p className="m-0 max-w-[70ch]">
        {since
          ? `Couldn't read the Nodes since ${clock(since)}, so these readings are from then. `
          : "Couldn't read the Nodes. "}
        {explain(error)} This page tries again every 5 s.
      </p>
      <button type="button" onClick={retry} className={buttonClass.small}>
        Try again now
      </button>
    </div>
  );
}

// What went wrong, and where to look: a call that got no answer never
// reached Pantalan; a 5xx is in Pantalan's log.
function explain(error: Error): ReactNode {
  if (!(error instanceof ApiError)) {
    return `The Dashboard can't reach Pantalan (${error.message}): check that it is running.`;
  }
  if (error.status >= 500) {
    return (
      <>
        Pantalan answered “{error.message}”; its log says why:{" "}
        <code className="font-mono text-code">journalctl -u pantalan</code>.
      </>
    );
  }
  return `Pantalan answered “${error.message}”.`;
}

function NodeRow({ node }: { node: NodeListItem }) {
  const host = node.host;
  const level = node.status.level;
  const id = encodeURIComponent(node.id);
  const app = node.role === NodeRoleApp;
  // The Overview is the App Node's page; a Node being set up opens its log.
  const to = app ? "/" : level === StatusSettingUp ? `/nodes/${id}/setup` : `/nodes/${id}`;
  const memory = host?.memory.total ? host.memory.used / host.memory.total : 0;
  const setUpAgain = !app && level !== StatusOK && level !== StatusSettingUp;
  return (
    // The name's link covers the row; what else in it is `relative` sits above.
    <tr className="group relative hover:bg-secondary/60">
      <Td mono>
        <div className="min-w-[16ch] whitespace-normal [overflow-wrap:anywhere]">
          <Link
            to={to}
            className="font-semibold group-hover:underline after:absolute after:inset-0"
          >
            {nameOf(node)}
          </Link>
          {/* relative: an address stays selectable */}
          <span className="relative block text-muted-foreground">
            {app ? (
              <>
                {node.public_ip}
                <span className="font-sans text-meta">
                  {node.public_ip && " · "}its page is the Overview
                </span>
              </>
            ) : node.hostname ? (
              node.address
            ) : (
              level === StatusSettingUp && (
                <span className="font-sans text-meta">hostname once set up</span>
              )
            )}
          </span>
        </div>
      </Td>
      <Td>{nodeRoles[node.role] ?? node.role}</Td>
      <Td>
        <StatusDot status={node.status} plain />
        {host && level !== StatusOK && (
          <span className="block max-w-[32ch] text-xs whitespace-normal text-muted-foreground">
            {node.status.reasons.join("; ")}
          </span>
        )}
        {setUpAgain && (
          <Link
            to={`/nodes/${id}/setup-again`}
            className={cn(buttonClass.small, "relative mt-1.5 flex w-fit")}
          >
            Set up again
          </Link>
        )}
      </Td>
      {host ? (
        <>
          <Td num>
            <span className="text-muted-foreground sm:hidden">CPU </span>
            {host.cpu.ratio === undefined ? (
              "–"
            ) : (
              <>
                {formatPercent(host.cpu.ratio)}
                <Meter ratio={host.cpu.ratio} />
              </>
            )}
          </Td>
          <Td num>
            <span className="text-muted-foreground sm:hidden">Memory </span>
            {formatPercent(memory)}
            <Meter ratio={memory} warn />
            <span className="block text-xs text-muted-foreground">
              {formatBytesOf(host.memory.used, host.memory.total)}
            </span>
          </Td>
          <Td>
            <span className="block text-muted-foreground sm:hidden">Disks</span>
            {host.disks.map((disk) => (
              <span key={disk.path} className="mb-1 block tabular-nums last:mb-0">
                {formatBytes(disk.free)} free of {formatBytes(disk.total)}
                <span className="text-muted-foreground">
                  {" on "}
                  <span className="font-mono text-code">{disk.path}</span>
                </span>
                <Meter
                  ratio={
                    disk.total ? (disk.total - Math.min(disk.free, disk.total)) / disk.total : 0
                  }
                  warn
                  start
                />
              </span>
            ))}
          </Td>
        </>
      ) : (
        <Td muted colSpan={3}>
          <NoReading node={node} />
        </Td>
      )}
    </tr>
  );
}

// In place of a Node's readings while it has none: why, in words, then the
// error Pantalan got, if any, as it got it.
function NoReading({ node }: { node: NodeListItem }) {
  if (node.status.level === StatusSettingUp)
    return <>Being set up. Open it to follow the setup log.</>;
  return (
    <span className="block whitespace-normal">
      Pantalan can't read this Node.
      <span
        className={cn("block", node.host_error && "font-mono text-code [overflow-wrap:anywhere]")}
      >
        {node.host_error || node.status.reasons.join("; ")}
      </span>
    </span>
  );
}

// While there is no Build Node: the last setup's failure, if one failed,
// then what a Build Node is for and what its server needs.
function NoBuildNode() {
  const failed = useNotifications().data?.find((n) => n.kind === NotificationNodeSetupFailed);
  return (
    <section
      aria-label="No Build Node"
      className="grid gap-2 rounded-md border border-dashed px-4 py-3 text-meta text-muted-foreground"
    >
      {failed && (
        <p className="m-0 max-w-[70ch] text-destructive">
          {failed.message.replace(/\.$/, "")} ({formatAge(failed.created_at)}).{" "}
          <Link
            to={`/nodes/${encodeURIComponent(failed.subject.id)}/setup`}
            className="text-primary hover:underline"
          >
            Setup log
          </Link>
        </p>
      )}
      <p className="m-0 max-w-[60ch]">
        Builds run on the App Node, beside your Apps, and take its CPU and memory while they run. A
        Build Node takes them off it. Its server needs:
      </p>
      <BuildNodeNeeds />
      <a
        href={docs.buildNode}
        target="_blank"
        rel="noopener"
        className="w-fit text-primary hover:underline"
      >
        How to add a Build Node
      </a>
    </section>
  );
}

// Says, to a screen reader, which Nodes changed level since the last reading.
function LevelChanges({ nodes }: { nodes?: NodeListItem[] }) {
  const [last, setLast] = useState(nodes);
  const [said, setSaid] = useState("");
  if (nodes !== last) {
    setLast(nodes);
    const before = new Map(last?.map((n) => [n.id, n.status.level]));
    const changed = (nodes ?? [])
      .filter((n) => before.has(n.id) && before.get(n.id) !== n.status.level)
      .map((n) => `${nameOf(n)} is now ${nodeLevels[n.status.level]?.label ?? n.status.level}.`);
    if (changed.length) setSaid(changed.join(" "));
  }
  return (
    <p role="status" className="sr-only">
      {said}
    </p>
  );
}

// An inline meter under a figure, hidden from screen readers, which read
// the figure. `warn`: amber at 90% or more, as memory or a disk that full
// makes the Node's status Warning; CPU never does, so it stays green.
function Meter({ ratio, warn, start }: { ratio: number; warn?: boolean; start?: boolean }) {
  const percent = Math.round(Math.min(ratio, 1) * 100);
  return (
    <span
      aria-hidden
      className={cn(
        "mt-1 block h-1.5 w-16 overflow-hidden rounded-full bg-secondary",
        start ? "ml-0" : "ml-auto max-sm:ml-0",
      )}
    >
      <span
        className={cn("block h-full rounded-full", warn && ratio >= 0.9 ? "bg-warn" : "bg-ok")}
        style={{ width: `${percent}%` }}
      />
    </span>
  );
}
