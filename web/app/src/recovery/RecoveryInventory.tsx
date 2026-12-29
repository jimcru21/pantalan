import type { ReactNode } from "react";
import { Link } from "react-router";
import { FirstNodeID, NodeReady, NodeRoleApp, type RecoveryState } from "@/api/generated/domain";
import {
  RecoveryAcceptEmptyDatabase,
  RecoveryAcceptEmptyVolumes,
  RecoveryAcknowledged,
  RecoveryAcknowledgeApp,
  RecoveryAcknowledgeDatabase,
  RecoveryAcknowledgeNode,
  RecoveryAdoptApp,
  RecoveryAdoptDatabase,
  RecoveryAdoptedPrefix,
  RecoveryAvailable,
  RecoveryConflict,
  RecoveryContainerExited,
  RecoveryContainerRunning,
  RecoveryDeployStateless,
  RecoveryEmptyPrefix,
  RecoveryExact,
  RecoveryMissing,
  RecoveryNodeMissing,
  RecoveryPublishNodeRoutes,
  RecoveryRecreateEphemeral,
  RecoveryReconcileNodeAgent,
  RecoveryRestoreAppData,
  RecoveryRestoreDatabaseData,
  RecoveryRoutesReviewed,
  RecoveryUnreachable,
  RecoveryUnverified,
  type RecoveryAppInspection,
  type RecoveryDatabaseInspection,
  type RecoveryInspection,
  type RecoveryObservedContainer,
} from "@/api/generated/service";
import { Spinner } from "@/components/spinner";
import { idle, pillClass, spinning } from "@/components/status-pill";
import { RecoveryActions } from "@/recovery/RecoveryActions";
import { ReenrollNode } from "@/recovery/ReenrollNode";
import {
  appResolution,
  databaseResolution,
  nodeResolution,
  routesResolution,
} from "@/recovery/resolutions";
import { cn } from "@/lib/utils";

const reviewStatus = {
  verified: ["Verified", "text-ok"],
  required: ["Action required", "text-warn"],
  acknowledged: ["Acknowledged · still blocked", idle],
  checking: ["Checking live status…", "text-progress"],
};

function RecoveryStatus({ state }: { state: keyof typeof reviewStatus }) {
  const [label, tone] = reviewStatus[state];
  const checking = state === "checking";
  return (
    <span className={cn(pillClass, "whitespace-normal", tone, checking && spinning)}>
      {checking && <Spinner className="size-3" />}
      {label}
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
  status: keyof typeof reviewStatus;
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
  [RecoveryMissing]:
    "Missing on the assigned Node. Pantalan inspected the Node and did not find the workload.",
  [RecoveryExact]:
    "The observed container matches the saved Deployment identity. Check its current state and storage before adopting it.",
  [RecoveryUnverified]:
    "A matching Database container was observed. Verify its contents and credentials before adopting it.",
  [RecoveryUnreachable]:
    "Node unavailable. Pantalan cannot tell whether the workload or its data still exists.",
  [RecoveryNodeMissing]:
    "Node registration unavailable. Pantalan cannot verify the workload or its data.",
  [RecoveryConflict]:
    "The observed workload differs from the restored definition or Deployment. Inspect it on its Node; Pantalan will not take it over or replace it.",
};

export function NodeName({ id }: { id: string }) {
  return id === FirstNodeID ? <>Replacement Node</> : <code className="font-mono">{id}</code>;
}

export function RecoveryNodes({
  inventory,
  state,
  disabled,
  restoredRelease,
}: {
  inventory: RecoveryInspection;
  state: RecoveryState;
  disabled: boolean;
  restoredRelease?: string;
}) {
  return (
    <Rows>
      {inventory.nodes.map((node) => {
        const id = node.node_id;
        const connected = node.status === RecoveryAvailable && node.state === NodeReady;
        const orphans = inventory.orphans.filter((o) => o.node_id === id);
        const volumes = inventory.orphan_volumes.filter((v) => v.node_id === id);
        const acknowledged = nodeResolution(state, id) === RecoveryAcknowledged;
        const mismatched =
          !!restoredRelease && id !== FirstNodeID && node.agent_release !== restoredRelease;
        const unresolved =
          !connected || mismatched || acknowledged || !!(orphans.length || volumes.length);
        const canReconcile =
          state.activated &&
          (mismatched || acknowledged) &&
          (id === FirstNodeID || !restoredRelease ? connected : !!node.agent_release);
        const canPublish =
          id !== FirstNodeID &&
          node.role === NodeRoleApp &&
          !unresolved &&
          state.activated &&
          routesResolution(state, id) !== RecoveryRoutesReviewed;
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
              {connected
                ? "Connected"
                : node.state === NodeReady
                  ? "Unavailable to inspection"
                  : `Unavailable (${node.state.replaceAll("_", " ")})`}
            </p>
            {restoredRelease && id !== FirstNodeID && node.agent_release && (
              <p className="m-0">
                Node agent: <code className="font-mono">{node.agent_release}</code>
                {mismatched && (
                  <>
                    {" "}
                    · restored Release: <code className="font-mono">{restoredRelease}</code>
                  </>
                )}
              </p>
            )}
            {node.agent_update && (
              <p className="m-0" role="status">
                {node.agent_update}
              </p>
            )}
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
            {id !== FirstNodeID && node.status === RecoveryUnreachable && (
              <ReenrollNode node={node} disabled={disabled || !state.activated} />
            )}
            <RecoveryActions
              disabled={disabled}
              actions={[
                ...(unresolved && !acknowledged
                  ? [
                      {
                        action: RecoveryAcknowledgeNode,
                        id,
                        label: "Acknowledge and leave blocked",
                        accessibleName: `Acknowledge Node ${id}`,
                      },
                    ]
                  : []),
                ...(canReconcile
                  ? [
                      {
                        action: RecoveryReconcileNodeAgent,
                        id,
                        token: node.agent_release,
                        label: mismatched ? "Reconcile Node agent" : "Review reconnected Node",
                        accessibleName: `Reconcile Node ${id}`,
                        attestation: mismatched
                          ? "Replaces only the Node agent with the restored Release; it does not replace Docker workloads"
                          : "Clears this Node's acknowledgement so its workloads can be reviewed individually",
                      },
                    ]
                  : []),
                ...(canPublish
                  ? [
                      {
                        action: RecoveryPublishNodeRoutes,
                        id,
                        label: "Review route publication",
                        accessibleName: `Review route publication for ${id}`,
                        confirmation: {
                          title: "Publish verified routes?",
                          detail: (
                            <>
                              This replaces the entire route table on <NodeName id={id} /> with
                              verified App routes. Resolve its workloads before publishing. Until
                              then Pantalan leaves the Node’s existing routes alone.
                            </>
                          ),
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
  return (
    appCanAdopt(a) &&
    nodeResolution(state, a.node_id) !== RecoveryAcknowledged &&
    (!a.saved_node_id || nodeResolution(state, a.saved_node_id) !== RecoveryAcknowledged) &&
    appResolution(state, a.app_id) === RecoveryAdoptedPrefix + (a.saved_container_id ?? "")
  );
}

export function appAcknowledged(app: RecoveryAppInspection, state: RecoveryState) {
  return (
    appResolution(state, app.app_id) === RecoveryAcknowledged ||
    nodeResolution(state, app.node_id) === RecoveryAcknowledged ||
    (!!app.saved_node_id && nodeResolution(state, app.saved_node_id) === RecoveryAcknowledged)
  );
}

function appCanAdopt(a: RecoveryAppInspection) {
  return (
    a.idle ||
    (!a.restored_stopped &&
      a.status === RecoveryExact &&
      !!a.saved_container_id &&
      !a.missing_volume_ids.length &&
      a.observed.length === 1 &&
      a.observed[0]?.container.state ===
        (a.saved_stopped ? RecoveryContainerExited : RecoveryContainerRunning))
  );
}

export function AppRecovery({
  app,
  state,
  disabled,
  local,
}: {
  app: RecoveryAppInspection;
  state: RecoveryState;
  disabled: boolean;
  local: boolean;
}) {
  const id = app.app_id;
  const resolution = appResolution(state, id);
  const nodeHeld = !!app.blocked_node_id;
  const verified = !nodeHeld && appVerified(app, state);
  const acknowledged = appAcknowledged(app, state);
  const absent =
    !nodeHeld &&
    !app.idle &&
    app.status === RecoveryMissing &&
    (!app.saved_node_id || app.saved_node_id === app.node_id);
  const missing = app.missing_volume_ids;
  const token = [...missing].sort().join(",");
  const approval = missing.length
    ? RecoveryEmptyPrefix + token
    : app.expected_volume_names.length
      ? RecoveryRestoreAppData
      : RecoveryDeployStateless;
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
        <NodeName id={app.node_id} /> ·{" "}
        {app.idle
          ? "No saved or observed Deployment. Review the App before leaving it undeployed."
          : inventoryMessage[app.status]}
      </p>
      {app.saved_deployment_id && (
        <p className="m-0 text-meta text-muted-foreground">
          Saved Deployment <code className="font-mono">{app.saved_deployment_id}</code> on{" "}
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
      {app.blocked_node_id && <BlockedWorkloadNode id={app.blocked_node_id} />}
      <Evidence heading="Observed containers" observed={app.observed} />
      {!!missing.length && (
        <p className="m-0">
          Missing Volume IDs: <code className="font-mono">{missing.join(", ")}</code>. Restore and
          refresh, or explicitly authorize empty Volumes.
        </p>
      )}
      {!!app.expected_volume_names.length && (
        <p className="m-0">
          <Link to={`${appPath}/backups`}>Open Volume Backups for this App</Link>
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
      {app.status === RecoveryMissing && !absent && !nodeHeld && (
        <p className="m-0">
          Saved and assigned Nodes differ. Review both Nodes before authorizing a Deployment.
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
                  action: RecoveryAcknowledgeApp,
                  id,
                  label: "Acknowledge and leave blocked",
                  accessibleName: `Acknowledge App ${id}`,
                },
              ]
            : []),
          ...(!nodeHeld && !verified && appCanAdopt(app)
            ? [
                {
                  action: RecoveryAdoptApp,
                  id,
                  token: app.saved_container_id,
                  label: app.idle
                    ? "Keep App undeployed"
                    : app.saved_stopped
                      ? "Adopt stopped App"
                      : "Adopt observed App",
                  ...(local && !app.idle
                    ? {
                        credentials_reviewed: true,
                        confirmation: {
                          title: "Adopt this App?",
                          detail:
                            "Compare its live credentials with the restored settings and review any differences. Pantalan cannot verify these credentials.",
                          label: "Credentials reviewed; adopt App",
                        },
                      }
                    : {}),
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
                  action: RecoveryAcceptEmptyVolumes,
                  id,
                  token,
                  label: "Review empty Volumes",
                  accessibleName: `Review empty Volumes for ${id}`,
                  danger: true,
                  confirmation: {
                    title: "Authorize empty Volumes?",
                    detail: (
                      <>
                        The next Deployment of <code className="font-mono">{id}</code> may start
                        with empty Volumes for{" "}
                        <code className="font-mono">{missing.join(", ")}</code>. This does not
                        restore any files. Cancel if you still intend to recover those files.
                      </>
                    ),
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
  const nodeHeld = !!db.blocked_node_id;
  const canAdopt =
    !nodeHeld &&
    db.status === RecoveryUnverified &&
    container?.state === (db.saved_stopped ? RecoveryContainerExited : RecoveryContainerRunning) &&
    (!db.volume_name || db.volume_present);
  const resolution = databaseResolution(state, id);
  const verified = canAdopt && resolution === RecoveryAdoptedPrefix + container.id;
  const acknowledged =
    resolution === RecoveryAcknowledged ||
    nodeResolution(state, db.node_id) === RecoveryAcknowledged;
  const canStart = !nodeHeld && db.status === RecoveryMissing && !db.observed.length;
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
      {db.blocked_node_id && <BlockedWorkloadNode id={db.blocked_node_id} />}
      {db.credential_status && (
        <p className="m-0">
          {db.credential_status === "accepted"
            ? "Redis accepted the restored password."
            : db.credential_status === "rejected"
              ? "Redis rejected the restored password. Reconcile the live and restored credentials before adoption."
              : "Pantalan could not verify the live credentials. Review them independently."}
        </p>
      )}
      <Evidence heading="Observed containers" observed={db.observed} />
      {db.volume_name && (
        <p className="m-0">
          Storage <code className="font-mono">{db.volume_name}</code> ·{" "}
          {db.volume_present
            ? "Present; verify contents independently."
            : db.status === RecoveryMissing || db.status === RecoveryUnverified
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
                  action: RecoveryAcknowledgeDatabase,
                  id,
                  label: "Acknowledge and leave blocked",
                  accessibleName: `Acknowledge Database ${id}`,
                },
              ]
            : []),
          ...(state.activated && canAdopt && !verified
            ? [
                {
                  action: RecoveryAdoptDatabase,
                  id,
                  token: container.id,
                  label: db.saved_stopped ? "Adopt stopped Database" : "Adopt observed Database",
                  ...(db.credential_status
                    ? {
                        credentials_reviewed: true,
                        confirmation: {
                          title: "Adopt this Database?",
                          detail:
                            "Compare its live credentials with the restored settings and review any differences before allowing Pantalan to use it.",
                          label: "Credentials reviewed; adopt Database",
                        },
                      }
                    : {}),
                },
              ]
            : []),
          ...(state.activated && canStart
            ? [
                {
                  action: empty
                    ? RecoveryAcceptEmptyDatabase
                    : db.volume_name
                      ? RecoveryRestoreDatabaseData
                      : RecoveryRecreateEphemeral,
                  id,
                  label: `Review: ${label.toLowerCase()}`,
                  accessibleName: `Review starting Database ${id}`,
                  danger: empty,
                  confirmation: {
                    title: `${label}?`,
                    detail: (
                      <>
                        This starts <code className="font-mono">{id}</code>{" "}
                        {empty
                          ? "with new, empty storage on its assigned Node. It does not restore Database contents. Cancel to recover the data first."
                          : db.volume_name
                            ? "using the existing volume. Verify that it contains the intended data. Refresh and adopt the resulting container after it is running."
                            : "on its assigned Node with no saved data. Refresh and adopt the resulting container after it is running."}
                      </>
                    ),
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

function BlockedWorkloadNode({ id }: { id: string }) {
  return (
    <p className="m-0">
      Reconcile <NodeName id={id} /> in <a href="#node-connectivity">Node connectivity</a> before
      changing this workload.
    </p>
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
