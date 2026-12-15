import type { ReactNode } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { isNotFound } from "@/api/apps";
import { NodeRoleApp, NodeRoleBuild } from "@/api/generated/domain";
import { type NodeDetail, StatusSettingUp } from "@/api/generated/httpapi";
import { useNodeDetail, useNodeUsageOf, useRemoveNode, useRenameNode } from "@/api/nodes";
import { Dialog } from "@/components/dialog";
import { buttonClass, FormAlert } from "@/components/form";
import { NameButton } from "@/components/name-button";
import { ReadError, staleSince } from "@/components/read-error";
import { Arrive, Loading, Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";
import { NodeCharts, UsageHistory, useUsageRange } from "@/components/usage-history";
import { Time } from "@/components/time";
import { StatusDot, UnknownSince } from "@/overview/NodeSummary";
import { nodeLevels } from "@/components/node-level";
import { MetaReserve, NotFoundPage, Page } from "@/shell/Page";

export const nodeRoles: Record<string, string> = {
  [NodeRoleApp]: "App Node",
  [NodeRoleBuild]: "Build Node",
};

const toList = { to: "/nodes", label: "Nodes" };

/**
 * An added Node's page: its Node name, which the Admin can rename, the
 * address the Admin typed beneath, its role, status and Docker version, then its Usage
 * over the Overview's ranges.
 */
export function NodePage() {
  const { nodeId = "" } = useParams();
  const node = useNodeDetail(nodeId);
  const rename = useRenameNode(nodeId);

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
      <Page loading="the Node" crumbs={[toList]} meta={<MetaReserve phone="node" />}>
        {node.error ? (
          <ReadError query={node} what="the Node" every="5 s" />
        ) : (
          <Loading what="the Node" />
        )}
      </Page>
    );
  }
  const title = node.data.name;
  return (
    <Page
      title={title}
      mono
      crumbs={[toList]}
      meta={<About node={node.data} title={title} since={staleSince(node)} />}
      actions={
        <>
          {node.data.status.level === StatusSettingUp ? (
            <Link to="setup" relative="path" className={buttonClass.secondary}>
              Setup log
            </Link>
          ) : (
            node.data.role !== NodeRoleApp && (
              <Link to="setup-again" relative="path" className={buttonClass.secondary}>
                Set up again
              </Link>
            )
          )}
          <NameButton
            key={title}
            label="Rename"
            title={`Rename ${title}`}
            submitLabel="Rename"
            initial={title}
            save={rename}
          />
        </>
      }
    >
      <ReadError query={node} what="the Node" every="5 s" />
      <Arrive>
        <NodeUsageHistory nodeId={node.data.id} />
        <section
          aria-label="Remove this Node"
          className="rounded-md border border-destructive/30 bg-card shadow-card"
        >
          <h2 className="m-0 border-b border-destructive/30 px-4 py-3 text-sm font-semibold text-destructive">
            Remove this Node
          </h2>
          <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
            <p className="m-0 max-w-[70ch] text-meta text-muted-foreground">
              Builds go back to the App Node, and Pantalan takes its Node agent off the server.
            </p>
            <RemoveNodeButton node={node.data} title={title} />
          </div>
        </section>
      </Arrive>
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

/**
 * The Node page's Remove: a modal dialog that says what removal does, and
 * for a Node that can't be reached that its Node agent stays on the server
 * until removed by hand. Success lands on the Nodes page; a refusal shows
 * in the dialog, which stays open.
 */
function RemoveNodeButton({ node, title }: { node: NodeDetail; title: string }) {
  const remove = useRemoveNode(node.id);
  const navigate = useNavigate();
  const unreachable = node.status.level === "unreachable";

  return (
    <Dialog
      label="Remove"
      openerClass={buttonClass.dangerSmall}
      width="md"
      described
      onOpen={() => remove.reset()}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Remove {title}?
          </h2>
          <div id={descriptionId} className="grid gap-2 text-meta">
            <p className="m-0">
              From the next Deployment, builds go back to the App Node; a build running on {title}{" "}
              ends on its own. Pantalan takes its Node agent off the server, and Docker stays. Its
              Usage is deleted.
            </p>
            {unreachable && (
              <p className="m-0 font-medium">
                {title} can't be reached, so its Node agent stays on the server: remove its Node
                agent by hand, as the administration docs say.
              </p>
            )}
          </div>
          {remove.error && (
            <FormAlert>
              Couldn't remove {title}: {remove.error.message}
            </FormAlert>
          )}
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              disabled={remove.isPending}
              onClick={() =>
                remove.mutate(undefined, {
                  onSuccess: () => {
                    close();
                    void navigate("/nodes", { replace: true });
                  },
                })
              }
              className={cn(buttonClass.primary, "bg-destructive")}
            >
              {remove.isPending && <Spinner />}
              {remove.isPending ? "Removing…" : "Remove Node"}
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}

// Under the title: the address the Admin typed, then its role, status,
// Docker version and when Pantalan last upgraded Docker, with why that
// failed if it did.
function About({ node, title, since }: { node: NodeDetail; title: string; since?: number }) {
  return (
    <section aria-label={`About ${title}`} className="grid gap-1 text-meta text-muted-foreground">
      {node.address && <span className="font-mono text-code">{node.address}</span>}
      <dl className="m-0 flex flex-wrap items-center gap-x-5 gap-y-1">
        {(
          [
            ["Role", nodeRoles[node.role] ?? node.role],
            [
              "Status",
              since ? (
                <UnknownSince
                  what={title}
                  was={nodeLevels[node.status.level]?.label ?? node.status.level}
                  since={since}
                />
              ) : (
                <StatusDot status={node.status} />
              ),
            ],
            ["Docker", node.docker_version ?? "Unknown"],
            [
              "Docker upgraded",
              node.docker_upgraded_at ? <Time at={node.docker_upgraded_at} /> : "Not yet",
            ],
          ] as [string, ReactNode][]
        ).map(([term, value]) => (
          <div key={term} className="flex items-center gap-1.5">
            <dt>{term}</dt>
            <dd className="m-0 text-foreground">{value}</dd>
          </div>
        ))}
      </dl>
      {node.docker_upgrade_error && (
        <p className="m-0 text-destructive">
          Docker's last upgrade failed: {node.docker_upgrade_error}
        </p>
      )}
    </section>
  );
}
