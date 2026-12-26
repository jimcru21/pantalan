import type { ReactNode } from "react";
import { Link } from "react-router";
import { FirstNodeID, NodeRoleApp, type RecoveryState } from "@/api/generated/domain";
import type {
  RecoveryAppInspection,
  RecoveryDatabaseInspection,
  RecoveryInspection,
  RecoveryObservedContainer,
} from "@/api/generated/service";
import { RecoveryActions } from "@/recovery/RecoveryActions";
import { cn } from "@/lib/utils";

export function RecoveryStatus({ state }: { state: "verified" | "acknowledged" | "required" }) {
  return (
    <span
      className={cn(
        "text-meta font-semibold",
        state === "verified"
          ? "text-ok"
          : state === "required"
            ? "text-warn"
            : "text-muted-foreground",
      )}
    >
      {state === "verified"
        ? "Verified"
        : state === "required"
          ? "Action required"
          : "Acknowledged · still blocked"}
    </span>
  );
}

export function Rows({ children }: { children: ReactNode }) {
  return <ul className="m-0 list-none divide-y border-t p-0">{children}</ul>;
}

export function Row({
  title,
  status,
  children,
}: {
  title: ReactNode;
  status: Parameters<typeof RecoveryStatus>[0]["state"];
  children: ReactNode;
}) {
  return (
    <li className="grid min-w-0 gap-2 px-4 py-3 wrap-anywhere">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h3 className="m-0 font-semibold">{title}</h3>
        <RecoveryStatus state={status} />
      </div>
      {children}
    </li>
  );
}

const inventoryMessage: Record<string, string> = {
  missing:
    "Missing on the assigned Node. Pantalan inspected the Node and did not find the workload.",
  exact:
    "The observed container matches the saved Deployment identity. Check its current state and storage before adopting it.",
  unverified:
    "A matching Database container was observed. Verify its contents and credentials before adopting it.",
  unreachable:
    "Node unavailable. Pantalan cannot tell whether the workload or its data still exists.",
  node_missing: "Node registration unavailable. Pantalan cannot verify the workload or its data.",
  conflict:
    "The observed workload differs from the restored definition or Deployment. Inspect it on its Node; Pantalan will not take it over or replace it.",
};

export function NodeName({ id }: { id: string }) {
  return id === FirstNodeID ? <>Replacement Node</> : <code className="font-mono">{id}</code>;
}

export function RecoveryNodes({
  inventory,
  state,
  disabled,
}: {
  inventory: RecoveryInspection;
  state: RecoveryState;
  disabled: boolean;
}) {
  return (
    <Rows>
      {inventory.nodes.map((node) => {
        const id = node.node_id;
        const connected = node.status === "available" && node.state === "ready";
        const orphans = inventory.orphans.filter((o) => o.node_id === id);
        const volumes = inventory.orphan_volumes.filter((v) => v.node_id === id);
        const unresolved = !connected || !!(orphans.length || volumes.length);
        const acknowledged = state.resolutions[`node/${id}`] === "acknowledged";
        const canPublish =
          id !== FirstNodeID &&
          node.role === NodeRoleApp &&
          !unresolved &&
          state.activated &&
          state.resolutions[`routes/${id}`] !== "reviewed";
        return (
          <Row
            key={id}
            title={
              <Link to={`/nodes/${encodeURIComponent(id)}`}>
                <NodeName id={id} />
              </Link>
            }
            status={!unresolved ? "verified" : acknowledged ? "acknowledged" : "required"}
          >
            <p className="m-0 text-muted-foreground">
              {node.role === NodeRoleApp ? "App Node" : "Build Node"} ·{" "}
              {connected ? "Connected" : `Unavailable (${node.state.replaceAll("_", " ")})`}
            </p>
            {!!orphans.length && <Evidence heading="Unrecognized containers" observed={orphans} />}
            {!!volumes.length && (
              <p className="m-0">
                Unrecognized storage:{" "}
                <code className="font-mono">{volumes.map((v) => v.name).join(", ")}</code>
              </p>
            )}
            {(!!orphans.length || !!volumes.length) && (
              <p className="m-0 text-muted-foreground">
                Inspect these on the Node before continuing. Pantalan does not take them over or
                remove them.
              </p>
            )}
            <RecoveryActions
              disabled={disabled}
              actions={[
                ...(unresolved && !acknowledged
                  ? [
                      {
                        action: "acknowledge-node",
                        id,
                        label: "Acknowledge and leave blocked",
                        accessibleName: `Acknowledge Node ${id}`,
                      },
                    ]
                  : []),
                ...(canPublish
                  ? [
                      {
                        action: "publish-node-routes",
                        id,
                        label: "Review route publication",
                        accessibleName: `Review route publication for ${id}`,
                        confirmation: {
                          title: "Publish verified routes?",
                          detail: `This replaces the entire route table on ${id} with verified App routes. Resolve its workloads before publishing. Until then Pantalan leaves the Node's existing routes alone.`,
                          label: "Publish verified routes",
                        },
                      },
                    ]
                  : []),
              ]}
            />
          </Row>
        );
      })}
    </Rows>
  );
}

export function appVerified(a: RecoveryAppInspection, state: RecoveryState) {
  return appCanAdopt(a) && state.resolutions[`app/${a.app_id}`] === `adopt:${a.saved_container_id}`;
}

function appCanAdopt(a: RecoveryAppInspection) {
  return (
    a.status === "exact" &&
    !!a.saved_container_id &&
    !a.missing_volume_ids.length &&
    a.observed.length === 1 &&
    a.observed[0]?.container.state === "running"
  );
}

export function AppRecovery({
  app,
  state,
  disabled,
}: {
  app: RecoveryAppInspection;
  state: RecoveryState;
  disabled: boolean;
}) {
  const id = app.app_id;
  const resolution = state.resolutions[`app/${id}`];
  const verified = appVerified(app, state);
  const acknowledged =
    resolution === "acknowledged" ||
    state.resolutions[`node/${app.node_id}`] === "acknowledged" ||
    (!!app.saved_node_id && state.resolutions[`node/${app.saved_node_id}`] === "acknowledged");
  const absent =
    app.status === "missing" && (!app.saved_node_id || app.saved_node_id === app.node_id);
  const missing = app.missing_volume_ids;
  const token = [...missing].sort().join(",");
  const approval = missing.length
    ? `empty:${token}`
    : app.expected_volume_names.length
      ? "restore-app-data"
      : "deploy-stateless";
  const approved = absent && resolution === approval;
  const appPath = `/apps/${encodeURIComponent(id)}`;
  return (
    <Row
      title={
        <>
          App{" "}
          <Link className="font-mono" to={appPath}>
            {id}
          </Link>
        </>
      }
      status={verified ? "verified" : acknowledged ? "acknowledged" : "required"}
    >
      <p className="m-0">
        <NodeName id={app.node_id} /> · {inventoryMessage[app.status]}
      </p>
      {app.saved_deployment_id && (
        <p className="m-0 text-meta text-muted-foreground">
          Backup recorded Deployment <code className="font-mono">{app.saved_deployment_id}</code> on{" "}
          <NodeName id={app.saved_node_id ?? app.node_id} />
          {app.saved_container_id && (
            <>
              {" "}
              (container <code className="font-mono">{app.saved_container_id}</code>)
            </>
          )}
          .
        </p>
      )}
      <Evidence heading="Observed containers" observed={app.observed} />
      {!!missing.length && (
        <p className="m-0">
          Missing Volume IDs: <code className="font-mono">{missing.join(", ")}</code>. Restore their
          files on the assigned Node and refresh, or explicitly authorize empty Volumes.
        </p>
      )}
      {!!app.expected_volume_names.length && (
        <p className="m-0 text-meta text-muted-foreground">
          Expected Volume names:{" "}
          <code className="font-mono">{app.expected_volume_names.join(", ")}</code>. Volume presence
          does not verify its contents.
        </p>
      )}
      {!!app.removed_volume_ids.length && (
        <p className="m-0 text-meta text-muted-foreground">
          History lists removed Volume IDs:{" "}
          <code className="font-mono">{app.removed_volume_ids.join(", ")}</code>.
        </p>
      )}
      {absent && !missing.length && !!app.expected_volume_names.length && !approved && (
        <p className="m-0">
          Verify the restored files independently before authorizing a Deployment.
        </p>
      )}
      {app.status === "missing" && !absent && (
        <p className="m-0">
          Saved and assigned Nodes differ. Review both Nodes; Recovery Mode does not move Apps.
        </p>
      )}
      {approved && (
        <p className="m-0">
          Manual Deployment authorized.{" "}
          {state.activated ? (
            <Link to={`${appPath}/deployments`}>Open Deployments</Link>
          ) : (
            "Activate resolved resources first."
          )}
        </p>
      )}
      <RecoveryActions
        disabled={disabled}
        actions={[
          ...(!verified && !acknowledged
            ? [
                {
                  action: "acknowledge-app",
                  id,
                  label: "Acknowledge and leave blocked",
                  accessibleName: `Acknowledge App ${id}`,
                },
              ]
            : []),
          ...(!verified && appCanAdopt(app)
            ? [
                {
                  action: "adopt-app",
                  id,
                  token: app.saved_container_id,
                  label: "Adopt observed App",
                },
              ]
            : []),
          ...(absent && !approved && !missing.length
            ? [
                {
                  action: approval,
                  id,
                  label: app.expected_volume_names.length
                    ? "Authorize Deployment with restored Volumes"
                    : "Authorize stateless Deployment",
                },
              ]
            : []),
          ...(absent && !approved && missing.length
            ? [
                {
                  action: "accept-empty-volumes",
                  id,
                  token,
                  label: "Review empty Volumes",
                  accessibleName: `Review empty Volumes for ${id}`,
                  danger: true,
                  confirmation: {
                    title: "Authorize empty Volumes?",
                    detail: `The next Deployment of ${id} may start with empty Volumes for ${missing.join(", ")}. This does not restore any files. Cancel if you still intend to recover those files.`,
                    label: "Authorize empty Volumes",
                  },
                },
              ]
            : []),
        ]}
      />
    </Row>
  );
}

export function DatabaseRecovery({
  database: db,
  state,
  disabled,
}: {
  database: RecoveryDatabaseInspection;
  state: RecoveryState;
  disabled: boolean;
}) {
  const id = db.database_id;
  const container = db.observed.length === 1 ? db.observed[0]?.container : undefined;
  const canAdopt =
    db.status === "unverified" &&
    container?.state === "running" &&
    (!db.volume_name || db.volume_present);
  const verified = canAdopt && state.resolutions[`database/${id}`] === `adopt:${container.id}`;
  const acknowledged =
    state.resolutions[`database/${id}`] === "acknowledged" ||
    state.resolutions[`node/${db.node_id}`] === "acknowledged";
  const canStart = db.status === "missing" && !db.observed.length;
  const empty = !!db.volume_name && !db.volume_present;
  const label = empty
    ? "Start with empty storage"
    : db.volume_name
      ? "Start with restored data"
      : "Recreate ephemeral Database";
  return (
    <Row
      title={
        <>
          Database{" "}
          <Link className="font-mono" to={`/databases/${encodeURIComponent(id)}`}>
            {id}
          </Link>
        </>
      }
      status={verified ? "verified" : acknowledged ? "acknowledged" : "required"}
    >
      <p className="m-0">
        <NodeName id={db.node_id} /> · {inventoryMessage[db.status]}
      </p>
      <Evidence heading="Observed containers" observed={db.observed} />
      {db.volume_name && (
        <p className="m-0">
          Storage <code className="font-mono">{db.volume_name}</code> ·{" "}
          {db.volume_present
            ? "Present; verify contents independently."
            : db.status === "missing" || db.status === "unverified"
              ? "Not found. Restore the data on this Node and refresh before starting with restored data."
              : "Presence not verified."}
        </p>
      )}
      {!state.activated && (canStart || canAdopt) && (
        <p className="m-0 text-muted-foreground">
          Activate resolved resources before starting or adopting this Database.
        </p>
      )}
      <RecoveryActions
        disabled={disabled}
        actions={[
          ...(!verified && !acknowledged
            ? [
                {
                  action: "acknowledge-database",
                  id,
                  label: "Acknowledge and leave blocked",
                  accessibleName: `Acknowledge Database ${id}`,
                },
              ]
            : []),
          ...(state.activated && canAdopt && !verified
            ? [
                {
                  action: "adopt-database",
                  id,
                  token: container.id,
                  label: "Adopt observed Database",
                },
              ]
            : []),
          ...(state.activated && canStart
            ? [
                {
                  action: empty
                    ? "accept-empty-database"
                    : db.volume_name
                      ? "restore-database-data"
                      : "recreate-ephemeral",
                  id,
                  label: `Review: ${label.toLowerCase()}`,
                  accessibleName: `Review starting Database ${id}`,
                  danger: empty,
                  confirmation: {
                    title: `${label}?`,
                    detail: empty
                      ? `This starts ${id} with new, empty storage on its assigned Node. It does not restore Database contents. Cancel to recover the data first.`
                      : db.volume_name
                        ? `This starts ${id} using the existing volume. Verify that it contains the intended data. Refresh and adopt the resulting container after it is running.`
                        : `This starts ${id} on its assigned Node with no saved data. Refresh and adopt the resulting container after it is running.`,
                    label,
                  },
                },
              ]
            : []),
        ]}
      />
    </Row>
  );
}

function Evidence({
  heading,
  observed,
}: {
  heading: string;
  observed: RecoveryObservedContainer[];
}) {
  if (!observed.length) return null;
  return (
    <div className="text-meta">
      <p className="m-0 font-semibold">{heading}</p>
      <ul className="my-1 list-disc ps-5">
        {observed.map(({ node_id, container }) => (
          <li key={`${node_id}/${container.id}`}>
            <code className="font-mono">
              {container.name} ({container.id})
            </code>{" "}
            · {container.state} · <NodeName id={node_id} />
          </li>
        ))}
      </ul>
    </div>
  );
}
