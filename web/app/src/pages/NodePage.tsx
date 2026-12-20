import { useRef, useState, type FormEvent, type ReactNode } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { isNotFound } from "@/api/apps";
import { useProjects } from "@/api/projects";
import { FirstNodeID, NodeRoleApp, NodeRoleBuild } from "@/api/generated/domain";
import { type NodeDetail, StatusSettingUp } from "@/api/generated/httpapi";
import {
  useNodeDetail,
  useNodeUsageOf,
  useRefreshNode,
  useRemoveNode,
  useRenameNode,
  useSetNodePublicIP,
} from "@/api/nodes";
import { Dialog } from "@/components/dialog";
import { FirewallPanel } from "@/components/firewall";
import { SSHProtectionPanel } from "@/components/ssh-protection";
import { SSHStatusPanel } from "@/components/ssh-status";
import { buttonClass, errorsFor, Field, FormAlert, inputClass } from "@/components/form";
import { NameButton } from "@/components/name-button";
import { ReadError, staleSince } from "@/components/read-error";
import { Arrive, Loading, Spinner } from "@/components/spinner";
import { nodeRoles } from "@/lib/node-role";
import { cn } from "@/lib/utils";
import { NodeCharts, UsageHistory, useUsageRange } from "@/components/usage-history";
import { Time } from "@/components/time";
import { StatusDot, UnknownSince } from "@/overview/NodeSummary";
import { nodeLevels } from "@/components/node-level";
import { MetaReserve, NotFoundPage, Page } from "@/shell/Page";

const toList = { to: "/nodes", label: "Nodes" };

/**
 * An added Node's page: its Node name, which the Admin can rename, the
 * address the Admin typed beneath, its role, status, an App Node's Public
 * IP and its Docker version, then its Usage over the Overview's ranges
 * and its Firewall.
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
            node.data.id !== FirstNodeID && (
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
        {node.data.role === NodeRoleApp && <NodeProjects nodeId={node.data.id} />}
        {node.data.status.level !== StatusSettingUp && (
          <>
            <FirewallPanel nodeId={node.data.id} />
            <SSHProtectionPanel key={node.data.id} nodeId={node.data.id} />
            <SSHStatusPanel nodeId={node.data.id} />
          </>
        )}
        <section
          aria-label="Remove this Node"
          className="rounded-md border border-destructive/30 bg-card shadow-card"
        >
          <h2 className="m-0 border-b border-destructive/30 px-4 py-3 text-sm font-semibold text-destructive">
            Remove this Node
          </h2>
          <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
            <p className="m-0 max-w-[70ch] text-meta text-muted-foreground">
              {node.data.role === NodeRoleBuild
                ? "Builds go back to the App Node, and Pantalan takes"
                : "Pantalan takes"}{" "}
              its Node agent off the server.
            </p>
            <RemoveNodeButton node={node.data} title={title} />
          </div>
        </section>
      </Arrive>
    </Page>
  );
}

/** The Projects on an App Node, each linking to its page. */
function NodeProjects({ nodeId }: { nodeId: string }) {
  const projects = useProjects();
  const on = projects.data?.filter((p) => p.node_id === nodeId);
  return (
    <section aria-label="Projects" className="grid gap-2">
      <h2 className="m-0 text-sm font-semibold">Projects</h2>
      <ReadError query={projects} what="the Projects" />
      {on ? (
        on.length === 0 ? (
          <p className="m-0 text-meta text-muted-foreground">No Project runs on this Node.</p>
        ) : (
          <ul className="m-0 flex list-none flex-wrap gap-x-4 gap-y-1 p-0">
            {on.map((p) => (
              <li key={p.id}>
                <Link
                  to={`/projects/${encodeURIComponent(p.id)}`}
                  className="font-semibold hover:underline"
                >
                  {p.name}
                </Link>
              </li>
            ))}
          </ul>
        )
      ) : (
        !projects.error && <Loading what="the Projects" />
      )}
    </section>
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
              {node.role === NodeRoleBuild &&
                `From the next Deployment, builds go back to the App Node; a build running on ${title} ends on its own. `}
              Pantalan takes its Node agent off the server, and Docker stays. Its Usage is deleted.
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
              className={buttonClass.dangerConfirm}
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

/**
 * Change Public IP: a dialog setting the IPv4 address an App Node's
 * Domains point at, empty for the one its Node agent reports. A refusal
 * shows beside the address, and the dialog stays open.
 */
function PublicIPButton({ node, title }: { node: NodeDetail; title: string }) {
  const save = useSetNodePublicIP(node.id);
  const input = useRef<HTMLInputElement>(null);
  const [ip, setIP] = useState("");
  const { byField, other } = errorsFor(save.error, ["public_ip"] as const);

  const submit = (event: FormEvent, close: () => void) => {
    event.preventDefault();
    if (save.isPending) return;
    save.mutate(ip.trim(), { onSuccess: close, onError: () => input.current?.focus() });
  };

  return (
    <Dialog
      label={
        <>
          Change <span className="sr-only">Public IP</span>
        </>
      }
      openerClass={buttonClass.small}
      width="sm"
      initialFocus={input}
      onOpen={() => {
        setIP(node.public_ip_override ?? "");
        save.reset();
      }}
    >
      {({ titleId, close }) => (
        <form onSubmit={(e) => submit(e, close)} noValidate className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Public IP of {title}
          </h2>
          {other && <FormAlert>{other}</FormAlert>}
          <Field
            label="Public IP"
            error={byField.public_ip}
            hint="The IPv4 address its Domains' A records point at. Leave it empty to use the one its Node agent reports."
          >
            {(c) => (
              <input
                {...c}
                ref={input}
                name="public_ip"
                value={ip}
                placeholder={node.public_ip_override ? undefined : node.public_ip}
                onChange={(e) => setIP(e.target.value)}
                autoComplete="off"
                spellCheck={false}
                className={cn(inputClass, "font-mono text-code")}
              />
            )}
          </Field>
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button type="submit" disabled={save.isPending} className={buttonClass.primary}>
              {save.isPending && <Spinner />}
              Save
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

// Under the title: the address the Admin typed, then its role, status,
// Docker version and when its last Node refresh ran, with why that failed
// if it did; on the Build Node, Refresh now.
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
            ...(node.role === NodeRoleApp && node.id !== FirstNodeID
              ? [
                  [
                    "Public IP",
                    <>
                      <span className="font-mono text-code">{node.public_ip ?? "Unknown"}</span>
                      <PublicIPButton node={node} title={title} />
                    </>,
                  ],
                ]
              : []),
            ["Docker", node.docker_version ?? "Unknown"],
            [
              "Node refreshed",
              <>
                {node.refreshed_at ? <Time at={node.refreshed_at} /> : "Not yet"}
                {node.role === NodeRoleBuild && <RefreshNow node={node} title={title} />}
              </>,
            ],
          ] as [string, ReactNode][]
        ).map(([term, value]) => (
          <div key={term} className="flex items-center gap-1.5">
            <dt>{term}</dt>
            <dd className="m-0 text-foreground">{value}</dd>
          </div>
        ))}
      </dl>
      {node.refresh_error && (
        <p className="m-0 text-destructive">The last Node refresh failed: {node.refresh_error}</p>
      )}
    </section>
  );
}

// The Build Node's Refresh now: shown running while a Node refresh runs
// or waits to, whoever started it.
function RefreshNow({ node, title }: { node: NodeDetail; title: string }) {
  const refresh = useRefreshNode(node.id);
  if (node.refreshing) {
    return (
      <span className="flex items-center gap-1.5 text-foreground">
        <Spinner />
        Refreshing…
      </span>
    );
  }
  return (
    <>
      <button
        type="button"
        disabled={refresh.isPending}
        onClick={() => refresh.mutate()}
        className={buttonClass.small}
      >
        {refresh.isPending && <Spinner />}
        Refresh now
      </button>
      {refresh.error && (
        <span role="alert" className="text-destructive">
          Couldn't refresh {title}: {refresh.error.message}
        </span>
      )}
    </>
  );
}
