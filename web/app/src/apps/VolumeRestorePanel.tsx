import { useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useRef, type ReactNode } from "react";
import { Link } from "react-router";
import { useAppAction } from "@/api/app-mutations";
import { AppStateRunning, AppStateStopped, BuildImage, FirstNodeID } from "@/api/generated/domain";
import type { App, VolumeRestoreStatus } from "@/api/generated/httpapi";
import {
  RecoveryMissing,
  RecoveryRestoreAppData,
  type RecoveryChecklist,
  VolumeSetRetained,
} from "@/api/generated/service";
import { refreshVolumeRestore, useChangeVolumeSet } from "@/api/volume-backups";
import { DeployButton } from "@/apps/DeployButton";
import { backupActions, backupBody, ConfirmVolumeAction } from "@/apps/VolumeBackupControls";
import { FormAlert } from "@/components/form";
import { Panel } from "@/components/panel";
import { explain, ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { formatBytes } from "@/lib/format";
import { RecoveryActions } from "@/recovery/RecoveryActions";
import { appResolution } from "@/recovery/resolutions";

const phaseText: Record<string, string> = {
  staging: "Staging data",
  switching: "Switching Volume sets",
  discarding: "Discarding data",
};

export function VolumeRestorePanel({
  app,
  restore,
  recovery,
  disabled,
  exactRestore,
}: {
  app: App;
  restore: UseQueryResult<VolumeRestoreStatus>;
  recovery?: RecoveryChecklist;
  disabled: boolean;
  exactRestore: ReactNode;
}) {
  const client = useQueryClient();
  const change = useChangeVolumeSet(app.id, !!recovery);
  const start = useAppAction(app.id);
  const focus = useRef<HTMLParagraphElement>(null);
  const set = restore.data?.set;
  const inFlight = !!set?.id && set.phase !== VolumeSetRetained;
  const canChange =
    !disabled &&
    !restore.isError &&
    !change.isPending &&
    (!recovery || (recovery.state.activated && !recovery.state.complete));
  const assignedFenced = set?.fenced_source_node_ids?.includes(app.node_id || FirstNodeID);
  const details = set?.id
    ? inFlight
      ? "Resolve the interrupted Volume operation before changing storage or deleting this App."
      : "Resolve the retained Volume set before changing Volumes or deleting this App."
    : null;

  const deploy = (
    <DeployButton
      appId={app.id}
      offline={!canChange}
      cacheBypass={app.build_type !== BuildImage}
      what={app.build_type === BuildImage ? app.image : `the newest commit on ${app.branch}`}
      onDeployed={() => {
        void refreshVolumeRestore(client, app.id, !!recovery);
      }}
    />
  );
  const inspected = recovery?.inventory.apps.find((item) => item.app_id === app.id);
  const approved = recovery && appResolution(recovery.state, app.id) === RecoveryRestoreAppData;
  const canApprove =
    !!inspected &&
    (inspected.restored_stopped ||
      (inspected.status === RecoveryMissing &&
        (!inspected.saved_node_id || inspected.saved_node_id === inspected.node_id) &&
        !!inspected.expected_volume_names.length &&
        !inspected.missing_volume_ids.length));

  return (
    <Panel title="Volume Restore">
      <div className={backupBody}>
        <p ref={focus} tabIndex={-1} className="m-0 max-w-[72ch] text-muted-foreground">
          Recover all Volumes from Backup history or an exact S3 object, including one created after
          the Installation Backup. Volume Restore does not restore code, Env vars, or Database
          contents.
        </p>
        <ReadError query={restore} what="Volume Restore status" inline />
        {restore.isPending && <Loading what="Volume Restore status" />}
        {!!set?.id &&
          (inFlight ? (
            <>
              <p role="status" className="m-0 font-semibold text-warn">
                {phaseText[set.phase] ?? set.phase} · Reconciliation required if interrupted
              </p>
              <p className="m-0">
                If the operation is still running, wait. After interruption, reconcile on the target
                App Node before trying again. Pantalan checks which complete set was selected or
                undoes a partial switch; the App is not started.
              </p>
              <div className={backupActions}>
                <ConfirmVolumeAction
                  label="Reconcile interrupted restore"
                  title="Resolve the interrupted Volume operation?"
                  detail="Pantalan checks the target App Node and resolves the recorded operation. This does not retry the download or authorize a Deployment."
                  confirm="Reconcile Volume data"
                  disabled={!canChange}
                  act={() => change.mutateAsync({ id: set.id, action: "reconcile" })}
                  after={() => focus.current?.focus()}
                />
                {set.node_id && set.node_id !== FirstNodeID && (
                  <ConfirmVolumeAction
                    label="Abandon restore on lost Node"
                    title="Abandon the interrupted restore on this App Node?"
                    detail={
                      <>
                        Only continue if <code className="font-mono">{set.node_id}</code> is
                        permanently lost and you have isolated it from traffic and writes. Pantalan
                        will forget the interrupted operation without deleting its files. The App
                        remains blocked until you recover it explicitly.
                      </>
                    }
                    confirm="Confirm fence and abandon"
                    danger
                    disabled={!canChange}
                    act={() =>
                      change.mutateAsync({
                        id: set.id,
                        action: "abandon",
                        fencedNodeID: set.node_id,
                      })
                    }
                    after={() => focus.current?.focus()}
                  />
                )}
              </div>
            </>
          ) : (
            <>
              <p role="status" className="m-0 font-semibold">
                {set.restored
                  ? "Restored Volume data selected"
                  : "Pre-restore Volume data selected"}{" "}
                ·{" "}
                {set.activation_required
                  ? "Activation required"
                  : app.state === AppStateRunning
                    ? "App running"
                    : "App not running"}
              </p>
              <p className="m-0">
                {set.source_node_id ? (
                  "This was a replacement restore. No earlier data was retained on the clean target."
                ) : restore.data?.retained_usage_unavailable ? (
                  "Retained-set disk usage is unavailable. Reconnect the App Node to measure it."
                ) : (
                  <>Retained set uses {formatBytes(set.retained_bytes)} on the App Node.</>
                )}
              </p>
              <div className={backupActions}>
                {!set.source_node_id && (
                  <ConfirmVolumeAction
                    label={set.restored ? "Roll back Volumes" : "Select restored data again"}
                    title="Replace the active Volume set?"
                    detail="The App stops. New writes in the active set will no longer be visible to the App. Pantalan keeps the displaced set separately until you discard it."
                    confirm="Switch Volume data"
                    danger
                    disabled={!canChange}
                    act={() => change.mutateAsync({ id: set.id, action: "rollback" })}
                    after={() => focus.current?.focus()}
                  />
                )}
                <ConfirmVolumeAction
                  label={
                    set.source_node_id ? "Clear completed restore record" : "Discard retained data"
                  }
                  title={
                    set.source_node_id
                      ? "Clear the completed Volume Restore record?"
                      : "Permanently discard retained Volume data?"
                  }
                  detail={
                    set.source_node_id
                      ? "This clears the restore checkpoint on the target. It does not unfence or delete anything on the original App Node."
                      : "This frees disk space and permanently removes the unselected set, including any newer writes it contains. The selected data and S3 backup are not deleted."
                  }
                  confirm={set.source_node_id ? "Clear restore record" : "Discard inactive set"}
                  danger
                  disabled={!canChange}
                  act={() => change.mutateAsync({ id: set.id, action: "discard" })}
                  after={() => focus.current?.focus()}
                />
              </div>
            </>
          ))}
        {details && <p className="m-0 text-meta text-muted-foreground">{details}</p>}
        {!!set?.fenced_source_node_ids?.length && (
          <div className="grid gap-1 text-meta text-warn">
            <p className="m-0">
              Keep fenced source Nodes isolated. Pantalan will not adopt their stale data or remove
              their containers or Volumes. Reconcile any stale services and DNS separately.
            </p>
            <ul className="m-0 pl-5">
              {set.fenced_source_node_ids.map((id) => (
                <li key={id}>
                  <Link className="font-mono" to={`/nodes/${encodeURIComponent(id)}`}>
                    {id}
                  </Link>
                </li>
              ))}
            </ul>
          </div>
        )}
        {assignedFenced && (
          <p className="m-0 text-warn">
            The assigned App Node is fenced. Recover on a different App Node before starting or
            deleting the App.
          </p>
        )}
        {set?.activation_required && !assignedFenced && !inFlight && (
          <div className="grid gap-3 border-t pt-4">
            <h3 className="m-0 font-semibold">Return the App to service</h3>
            <p className="m-0">
              Selected data does not mean the App is running. Check the data and revision
              compatibility before authorizing service.
            </p>
            {recovery ? (
              !recovery.state.activated || recovery.state.complete ? (
                <p className="m-0">
                  Review activation in the <Link to="/recovery">Recovery checklist</Link>.
                </p>
              ) : approved && canApprove ? (
                <>
                  <p className="m-0">Manual Deployment authorized in Recovery Mode.</p>
                  {deploy}
                  {inspected.node_id !== FirstNodeID && (
                    <p className="m-0">
                      After deployment, review the added App Node’s routes in the{" "}
                      <Link to="/recovery">Recovery checklist</Link> before restoring public
                      traffic.
                    </p>
                  )}
                </>
              ) : canApprove ? (
                <RecoveryActions
                  disabled={!canChange}
                  actions={[
                    {
                      action: RecoveryRestoreAppData,
                      id: app.id,
                      label: "Review manual Deployment authorization",
                      confirmation: {
                        title: "Authorize manual Deployment?",
                        label: "Authorize restored App data",
                        detail:
                          "Confirm the restored Volume data is ready. This records approval only; deploy separately to start the App.",
                      },
                    },
                  ]}
                />
              ) : (
                <p className="m-0">
                  The live inventory does not yet meet the manual Deployment gate. Refresh and
                  resolve this App in the <Link to="/recovery">Recovery checklist</Link>.
                </p>
              )
            ) : app.state === AppStateStopped && app.deployment_summary?.live ? (
              <div className={backupActions}>
                <ConfirmVolumeAction
                  label="Review starting App"
                  title="Start the App with the selected Volume data?"
                  detail="The existing revision starts with the selected Volumes and can serve traffic and write data again."
                  confirm="Start with selected data"
                  disabled={!canChange || start.isPending}
                  act={async () => {
                    await start.mutateAsync("start");
                    await refreshVolumeRestore(client, app.id, false);
                  }}
                  after={() => focus.current?.focus()}
                />
                {deploy}
              </div>
            ) : (
              deploy
            )}
            {start.error && <FormAlert>{explain(start.error)}</FormAlert>}
          </div>
        )}
        <div className={backupActions}>{exactRestore}</div>
      </div>
    </Panel>
  );
}
