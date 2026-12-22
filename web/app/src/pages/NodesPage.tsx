import { useState } from "react";
import { Link } from "react-router";
import type { UseQueryResult } from "@tanstack/react-query";
import { Switch, SwitchThumb } from "@ui-sdk/react/switch";
import {
  FirstNodeID,
  ImageCleanupCompleted,
  ImageCleanupSkipped,
  NodeRoleBuild,
  NotificationNodeSetupFailed,
  type ImageCleanup,
  type ImageCleanupOutcome,
} from "@/api/generated/domain";
import { type NodeListItem, StatusOK, StatusSettingUp } from "@/api/generated/httpapi";
import { useImageCleanup, useNodes, useSetImageCleanup } from "@/api/nodes";
import { useNotifications } from "@/api/notifications";
import { buttonClass } from "@/components/form";
import { nodeLevels } from "@/components/node-level";
import { Alert, Panel, Table, Td } from "@/components/panel";
import { clock, ReadError, staleSince } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { docs } from "@/lib/docs";
import {
  formatAge,
  formatBytes,
  formatBytesOf,
  formatLocalDateTime,
  formatPercent,
} from "@/lib/format";
import { nodeRoles } from "@/lib/node-role";
import { cn } from "@/lib/utils";
import { StatusDot } from "@/overview/NodeSummary";
import { AddNodeButton, NodeNeeds } from "@/pages/AddBuildNodePage";
import { MetaReserve, Page } from "@/shell/Page";

/**
 * Every Node Pantalan manages, each with its role, status and current CPU,
 * memory and disks, read as the Overview reads them. Add Node opens in a
 * dialog. While there is no Build Node, a note under the table says what
 * one is for, and how the last setup failed, if one did.
 */
export function NodesPage() {
  const nodes = useNodes();
  const cleanup = useImageCleanup();
  const { data, error } = nodes;
  const builds = data?.filter((n) => n.role === NodeRoleBuild).length ?? 0;
  // When the readings shown are from: set only while they can't be read again.
  const stale = staleSince(nodes);
  return (
    <Page
      title="Nodes"
      meta={data ? <Health nodes={data} stale={stale} /> : <MetaReserve />}
      actions={
        <>
          <Link to="/ssh-keys" className={buttonClass.secondary}>
            SSH keys
          </Link>
          {data && <AddNodeButton buildNode={builds > 0} />}
        </>
      }
    >
      <ImageCleanupPolicy cleanup={cleanup} />
      {!data && !error && <Loading what="Nodes" />}
      <ReadError query={nodes} what="the Nodes" every="5 s" />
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
            "Images",
            "Last image cleanup",
          ]}
        >
          {data.map((node) => (
            <NodeRow key={node.id} node={node} cleanup={cleanup.data?.outcomes[node.id]} />
          ))}
        </Table>
      )}
      <LevelChanges nodes={data} />
      {data && builds === 0 && <NoBuildNode />}
    </Page>
  );
}

const cleanupTitle = "Automatic Local image cleanup";

function ImageCleanupPolicy({ cleanup }: { cleanup: UseQueryResult<ImageCleanup> }) {
  const save = useSetImageCleanup();
  return (
    <Panel
      id="image-cleanup"
      title={cleanupTitle}
      action={
        cleanup.data && (
          <Switch
            aria-label={cleanupTitle}
            aria-describedby="image-cleanup-policy"
            data-agent-confirm="Changes automatic Local image cleanup for all Nodes"
            checked={cleanup.data.enabled}
            readOnly={save.isPending}
            onCheckedChange={(enabled) => save.mutate(enabled)}
            className="inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full bg-muted-foreground/60 p-0.5 focus-visible:ring-3 focus-visible:ring-ring data-checked:bg-primary"
          >
            <SwitchThumb className="size-4 rounded-full bg-card transition-transform data-checked:translate-x-4 motion-reduce:transition-none" />
          </Switch>
        )
      }
    >
      <p
        id="image-cleanup-policy"
        className="m-0 max-w-[74ch] px-4 py-3 text-meta text-muted-foreground"
      >
        All Nodes are checked daily when enabled. Only verified Pantalan-managed Local images
        observed unused for at least seven days and without any unmanaged tags can be removed.
        Turning cleanup back on restarts the seven-day wait.
      </p>
      {!cleanup.data && !cleanup.error && <Loading what="the cleanup setting" />}
      <ReadError query={cleanup} what="the cleanup setting" inline />
      {save.error && <Alert>Couldn't change automatic cleanup: {save.error.message}</Alert>}
    </Panel>
  );
}

function LastImageCleanup({ outcome }: { outcome?: ImageCleanupOutcome }) {
  if (!outcome) return <span className="text-muted-foreground">—</span>;
  const status =
    outcome.status === ImageCleanupCompleted
      ? `${outcome.removed} ${outcome.removed === 1 ? "image" : "images"} removed`
      : outcome.status === ImageCleanupSkipped
        ? "Skipped"
        : "Failed";
  return (
    <span className="block min-w-[15ch] max-w-[24ch] whitespace-normal [overflow-wrap:anywhere]">
      <span className="block">{status}</span>
      {outcome.reason && (
        <span className="block text-meta text-muted-foreground">{outcome.reason}</span>
      )}
      {outcome.status !== ImageCleanupCompleted && outcome.removed > 0 && (
        <span className="block text-meta text-muted-foreground">
          {outcome.removed} removed before this
        </span>
      )}
      <time dateTime={outcome.at} className="block text-meta text-muted-foreground">
        {formatLocalDateTime(outcome.at)}
      </time>
    </span>
  );
}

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

function NodeRow({ node, cleanup }: { node: NodeListItem; cleanup?: ImageCleanupOutcome }) {
  const host = node.host;
  const level = node.status.level;
  const id = encodeURIComponent(node.id);
  const app = node.id === FirstNodeID;
  // The Overview is the first Node's page; a Node being set up opens its log.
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
            {node.name}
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
            ) : node.name !== node.address ? (
              node.address
            ) : (
              level === StatusSettingUp && (
                <span className="font-sans text-meta">named by its hostname once set up</span>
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
      <Td>
        <Link
          to={`/nodes/${id}/images`}
          aria-label={`Images on ${node.name}`}
          className={cn(buttonClass.small, "relative")}
        >
          Images
        </Link>
      </Td>
      <Td>
        <span className="block text-muted-foreground sm:hidden">Last image cleanup</span>
        <LastImageCleanup outcome={cleanup} />
      </Td>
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
          <Link to={`/nodes/${encodeURIComponent(failed.subject.id)}/setup`}>Setup log</Link>
        </p>
      )}
      <p className="m-0 max-w-[60ch]">
        Builds run on the App Node, beside your Apps, and take its CPU and memory while they run. A
        Build Node takes them off it. Its server needs:
      </p>
      <NodeNeeds />
      <a href={docs.buildNode} target="_blank" rel="noopener" className="link w-fit">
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
      .map((n) => `${n.name} is now ${nodeLevels[n.status.level]?.label ?? n.status.level}.`);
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
