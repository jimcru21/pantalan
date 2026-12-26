import { useRef, useState, type ReactNode } from "react";
import { Link, useOutletContext } from "react-router";
import { useBackupDestination } from "@/api/backup-destination";
import {
  FirstNodeID,
  type VolumeBackup,
  type VolumeBackupSchedule,
  VolumeBackupProtected,
  VolumeBackupScheduled,
  VolumeBackupUnprotected,
} from "@/api/generated/domain";
import { VolumeSetRetained } from "@/api/generated/service";
import { useInstallationBackupKeys } from "@/api/installation-backup-keys";
import { useRecovery } from "@/api/recovery";
import {
  backupBusy,
  useSaveVolumeBackupSchedule,
  useVolumeBackupAction,
  useVolumeBackups,
  useVolumeBackupSchedule,
  useVolumeRestoreStatus,
  type VolumeBackupAction,
} from "@/api/volume-backups";
import {
  backupActions,
  backupBody,
  BackupCheck,
  BackupField,
  BackupTime,
  ConfirmVolumeAction,
} from "@/apps/VolumeBackupControls";
import { RestoreVolumeButton } from "@/apps/VolumeRestore";
import { VolumeRestorePanel } from "@/apps/VolumeRestorePanel";
import { FormAlert } from "@/components/form";
import { Facts, Panel } from "@/components/panel";
import { explain, ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import { formatBytes } from "@/lib/format";
import type { AppTab } from "@/pages/AppPage";

export function AppBackupsTab() {
  const { app, offline } = useOutletContext<AppTab>();
  return <AppBackups key={app.id} app={app} offline={offline} />;
}

function AppBackups({ app, offline }: AppTab) {
  const history = useVolumeBackups(app.id);
  const schedule = useVolumeBackupSchedule(app.id);
  const restore = useVolumeRestoreStatus(app.id);
  const destination = useBackupDestination();
  const keys = useInstallationBackupKeys();
  const recovery = useRecovery();
  const change = useVolumeBackupAction(app.id);
  const [notice, setNotice] = useState("");
  const historyHeading = useRef<HTMLParagraphElement>(null);
  const hasVolumes = app.volumes.some((volume) => !volume.removed);
  const inRecovery = recovery.data?.recovery_mode === true;
  const restoreSet = restore.data?.set;
  const busyBackup = history.data?.some(backupBusy);
  const stagedBackup = history.data?.some((backup) => backup.staged_bytes > 0);
  const disabled = offline || !recovery.data || recovery.isError;
  const captureDisabled =
    disabled ||
    inRecovery ||
    !hasVolumes ||
    !destination.data?.destination ||
    !keys.data?.confirmed ||
    keys.isError ||
    destination.isError ||
    !history.data ||
    history.isError ||
    busyBackup ||
    stagedBackup ||
    change.isPending;
  const assignedNode = app.node_id || FirstNodeID;
  const retained = restoreSet?.phase === VolumeSetRetained;
  const requiresReplacement =
    (!!restoreSet?.id && retained) || !!restoreSet?.fenced_source_node_ids?.includes(assignedNode);
  const restoreDisabled =
    disabled ||
    !hasVolumes ||
    !restore.data ||
    restore.isError ||
    (!!restoreSet?.id && (!retained || restoreSet.node_id !== assignedNode)) ||
    busyBackup;
  const recoveryState = recovery.data?.checklist?.state;
  const canApply = !inRecovery || (!!recoveryState?.activated && !recoveryState.complete);
  const restoreButton = {
    app,
    inRecovery,
    canApply,
    requiresReplacement,
    fenced: restoreSet?.fenced_source_node_ids ?? [],
    disabled: restoreDisabled || !!recoveryState?.complete,
    onNotice: setNotice,
  };
  return (
    <>
      <ReadError query={recovery} what="Recovery Mode status" inline />
      <ReadError query={destination} what="the Backup destination" inline />
      <ReadError query={keys} what="the Recovery Kit status" inline />
      {inRecovery && (
        <p className="m-0 max-w-[72ch] text-muted-foreground">
          Recovery Mode suspends manual and scheduled Volume Backups. Restore data here, then follow
          the <Link to="/recovery">Recovery checklist</Link> before deploying.
        </p>
      )}
      {notice && (
        <p role="status" className="m-0">
          {notice}
        </p>
      )}
      <VolumeRestorePanel
        app={app}
        restore={restore}
        recovery={recovery.data?.checklist}
        disabled={disabled}
        exactRestore={<RestoreVolumeButton {...restoreButton} />}
      />
      <Panel title="Volume protection">
        <div className={backupBody}>
          <p className="m-0 max-w-[72ch]">
            A Volume Backup captures all Volumes together after a graceful stop. Pantalan tries to
            return the App to its prior running state after capture, before upload. Stop any writers
            Pantalan does not manage first.
          </p>
          <p className="m-0 max-w-[72ch] text-muted-foreground">
            {destination.data?.destination ? (
              <>
                New backups go to{" "}
                <code className="font-mono">{destination.data.destination.bucket}</code>.{" "}
              </>
            ) : (
              "No S3 destination is configured. "
            )}
            Manage the <Link to="/settings#backup-destination">Backup destination</Link> and{" "}
            <Link to="/settings#installation-backup-keys">Recovery Kit</Link> in Settings.
            {!keys.data?.confirmed && " Confirm the Recovery Kit before taking a backup."}
          </p>
          {!hasVolumes && (
            <p className="m-0 text-muted-foreground">This App has no active Volumes to back up.</p>
          )}
          {(busyBackup || stagedBackup) && (
            <p className="m-0 text-warn">
              Wait for the current capture or resolve encrypted staging in Backup history before
              taking another backup or deleting the App.
            </p>
          )}
          <div className={backupActions}>
            <ConfirmVolumeAction
              label="Back up now"
              title="Allow downtime for this Volume Backup?"
              confirm="Stop for backup"
              detail={`If ${app.name} is running, Pantalan will stop it to capture all Volumes. It tries to restart the App before uploading. The backup is not protected until S3 confirms the upload.`}
              disabled={!!captureDisabled}
              act={() => change.mutateAsync({ action: "capture" })}
              after={() => historyHeading.current?.focus()}
              danger
            />
          </div>
          <ReadError query={schedule} what="the daily Volume Backup schedule" inline />
          {schedule.isPending && <Loading what="the daily schedule" />}
          {schedule.data && (
            <ScheduleForm
              appId={app.id}
              schedule={schedule.data}
              hasVolumes={hasVolumes}
              disabled={disabled || inRecovery || schedule.isError}
            />
          )}
        </div>
      </Panel>
      <Panel title="Backup history">
        <ReadError query={history} what="Volume Backup history" every="10 seconds" inline />
        {history.isPending && <Loading what="Volume Backup history" />}
        <p
          ref={historyHeading}
          tabIndex={-1}
          className="m-0 px-4 py-3 text-meta text-muted-foreground"
        >
          Deleting history or the App does not delete remote S3 objects. Keep the exact object
          coordinates and original Recovery Kit to recover without history.
        </p>
        {history.data?.length === 0 && (
          <p className="m-0 px-4 pb-4">No Volume Backups recorded for this App.</p>
        )}
        {!!history.data?.length && (
          <ul className="m-0 list-none divide-y border-t p-0">
            {history.data.map((backup) => (
              <BackupRow
                key={backup.id}
                backup={backup}
                disabled={disabled || inRecovery || history.isError || change.isPending}
                change={change.mutateAsync}
                after={() => historyHeading.current?.focus()}
                restore={
                  backup.status === VolumeBackupProtected ? (
                    <RestoreVolumeButton backup={backup} {...restoreButton} />
                  ) : undefined
                }
              />
            ))}
          </ul>
        )}
      </Panel>
    </>
  );
}

const statusText: Record<string, string> = {
  running: "In progress",
  protected: "Protected",
  unprotected: "Not protected",
  failed: "Failed",
  missed: "Missed",
  skipped: "Skipped",
  discarded: "Staging discarded",
};
const phaseText: Record<string, string> = {
  capturing: "Capturing Volumes",
  recovering: "Recovering the App’s run state",
  transferring: "Transferring encrypted staging",
  uploading: "Uploading to S3",
  cleaning: "Removing encrypted staging",
  done: "Finished",
};

function BackupRow({
  backup,
  disabled,
  change,
  after,
  restore,
}: {
  backup: VolumeBackup;
  disabled: boolean;
  change: (action: VolumeBackupAction) => Promise<unknown>;
  after: () => void;
  restore?: ReactNode;
}) {
  const [error, setError] = useState<unknown>();
  const busy = backupBusy(backup);
  const staged = backup.staged_bytes > 0;
  const when = backup.captured_at ?? backup.started_at;
  const protectedBackup = backup.status === VolumeBackupProtected;
  return (
    <li className="grid min-w-0 gap-3 p-4">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <h3 className="m-0 font-semibold">
          <BackupTime at={when} />
        </h3>
        <span
          role="status"
          className={
            protectedBackup
              ? "text-ok"
              : busy
                ? "text-progress"
                : staged || backup.error
                  ? "text-warn"
                  : "text-muted-foreground"
          }
        >
          {statusText[backup.status] ?? backup.status}
          {busy && ` · ${phaseText[backup.phase] ?? backup.phase}`}
        </span>
        <span className="text-meta text-muted-foreground">
          {backup.origin === VolumeBackupScheduled ? "Scheduled" : "Manual"}
        </span>
      </div>
      <Facts
        className="px-0 py-0 text-meta"
        facts={[
          [
            "Captured",
            backup.captured_at ? <BackupTime at={backup.captured_at} /> : "Not captured",
          ],
          [
            "Completed",
            backup.completed_at ? <BackupTime at={backup.completed_at} /> : "Not completed",
          ],
          [
            "Volumes",
            <code className="font-mono">
              {backup.volumes?.map((volume) => volume.mount_path).join(", ") || "None recorded"}
            </code>,
          ],
          ["Artifact size", backup.size > 0 ? formatBytes(backup.size) : "Not available"],
          [
            "S3 destination",
            <code className="font-mono">
              {backup.object.endpoint} · {backup.object.bucket} · {backup.object.region}
            </code>,
          ],
          [
            "Object key",
            <code className="font-mono">
              {backup.object.key}
              {backup.object.version_id && ` (version ${backup.object.version_id})`}
            </code>,
          ],
          [
            "Recovery Key fingerprint",
            <code className="font-mono">{backup.recipient_fingerprint || "Not recorded"}</code>,
          ],
          [
            "Encrypted staging",
            staged ? (
              <>
                {formatBytes(backup.staged_bytes)} on App Node{" "}
                <code className="font-mono">{backup.node_id}</code>
              </>
            ) : (
              "None"
            ),
          ],
        ]}
      />
      {(backup.error || backup.recovery_error || backup.cleanup_error) && (
        <div role="status" className="grid gap-1 text-meta text-warn">
          {backup.error && <p className="m-0">{backup.error}</p>}
          {backup.recovery_error && <p className="m-0">{backup.recovery_error}</p>}
          {backup.cleanup_error && <p className="m-0">{backup.cleanup_error}</p>}
        </div>
      )}
      {error instanceof Error && <FormAlert>{explain(error)}</FormAlert>}
      <div className={backupActions}>
        {restore}
        {staged && !busy && (
          <Button
            variant="secondary"
            disabled={disabled}
            onClick={async () => {
              setError(undefined);
              try {
                await change({ action: "retry", id: backup.id });
                after();
              } catch (error) {
                setError(error);
              }
            }}
          >
            {protectedBackup ? "Retry staging cleanup" : "Retry upload without stopping the App"}
          </Button>
        )}
        {staged && !busy && backup.status === VolumeBackupUnprotected && (
          <ConfirmVolumeAction
            label="Discard staging"
            accessibleName={`Discard staging for ${backup.id}`}
            title="Discard unprotected staging?"
            detail="This permanently removes the encrypted copy on the original App Node. It does not remove history or any S3 object. Take a new backup if you still need protection."
            confirm="Discard staged backup"
            danger
            disabled={disabled}
            act={() => change({ action: "discard", id: backup.id })}
            after={after}
          />
        )}
        {!staged && !busy && (
          <ConfirmVolumeAction
            label="Remove history"
            accessibleName={`Remove history for ${backup.id}`}
            title="Remove this Backup history entry?"
            detail="The remote S3 object is not deleted. Save its exact coordinates first if you need to restore it later."
            confirm="Remove history entry"
            danger
            disabled={disabled}
            act={() => change({ action: "forget", id: backup.id })}
            after={after}
          />
        )}
      </div>
    </li>
  );
}

function ScheduleForm({
  appId,
  schedule,
  hasVolumes,
  disabled,
}: {
  appId: string;
  schedule: VolumeBackupSchedule;
  hasVolumes: boolean;
  disabled: boolean;
}) {
  const save = useSaveVolumeBackupSchedule(appId);
  const [draft, setDraft] = useState<{ enabled: boolean; at: string; timeout: string }>();
  const [consent, setConsent] = useState(false);
  const values = draft ?? {
    enabled: schedule.enabled,
    at: schedule.time_utc,
    timeout: String(schedule.capture_timeout_minutes),
  };
  const locked = disabled || save.isPending;
  return (
    <div className="grid gap-3 border-t pt-4">
      <h3 className="m-0 font-semibold">Daily schedule</h3>
      <p className="m-0 max-w-[72ch] text-meta text-muted-foreground">
        Pantalan can start a capture within 30 minutes of the UTC start time. The capture timeout
        bounds capture, not upload. Enabling this schedule gives ongoing permission to stop the App
        for every capture.
      </p>
      <div role="status" className="grid gap-1 text-meta">
        {schedule.blocked_reason && (
          <p className="m-0 text-warn">Schedule blocked: {schedule.blocked_reason}</p>
        )}
        {schedule.stale && (
          <p className="m-0 text-warn">
            Protection is stale. Check the last slot and resolve the blocker or run a manual backup.
          </p>
        )}
        <p className="m-0">
          Last protected:{" "}
          {schedule.last_protected_at ? <BackupTime at={schedule.last_protected_at} /> : "Never"}
          {" · "}Next slot:{" "}
          {schedule.next_slot_at ? <BackupTime at={schedule.next_slot_at} /> : "Off"}
        </p>
        {schedule.last_slot && (
          <p className="m-0">
            Last slot: <BackupTime at={schedule.last_slot.scheduled_at} /> ·{" "}
            {statusText[schedule.last_slot.status] ?? schedule.last_slot.status}
            {schedule.last_slot.reason && ` — ${schedule.last_slot.reason}`}
          </p>
        )}
      </div>
      <form
        className="grid gap-3"
        onSubmit={(event) => {
          event.preventDefault();
          if (locked || (values.enabled && (!consent || !hasVolumes))) return;
          save.mutate(
            {
              enabled: values.enabled,
              time_utc: values.at,
              capture_timeout_minutes: Number(values.timeout),
              allow_downtime: values.enabled && consent,
            },
            {
              onSuccess: () => {
                setDraft(undefined);
                setConsent(false);
              },
            },
          );
        }}
      >
        <BackupCheck
          label="Enable daily Volume Backups"
          checked={values.enabled}
          disabled={locked || (!hasVolumes && !schedule.enabled)}
          onChange={(enabled) => {
            setDraft({ ...values, enabled });
            setConsent(false);
          }}
        />
        {values.enabled && (
          <>
            <div className="grid gap-3 sm:grid-cols-2 sm:max-w-lg">
              <BackupField
                label="Start time (UTC)"
                type="time"
                required
                disabled={locked}
                value={values.at}
                onValueChange={(at) => setDraft({ ...values, at })}
              />
              <BackupField
                label="Capture timeout (minutes)"
                type="number"
                min="1"
                max="1440"
                required
                disabled={locked}
                value={values.timeout}
                onValueChange={(timeout) => setDraft({ ...values, timeout })}
              />
            </div>
            <BackupCheck
              label="Allow downtime at each daily capture"
              checked={consent}
              disabled={locked}
              onChange={setConsent}
            />
          </>
        )}
        {save.error && <FormAlert>{explain(save.error)}</FormAlert>}
        {save.isSuccess && !draft && (
          <p className="m-0 text-meta" role="status">
            Schedule saved.
          </p>
        )}
        <div className={backupActions}>
          <Button
            type="submit"
            variant="secondary"
            disabled={locked || (values.enabled ? !consent || !hasVolumes : !schedule.enabled)}
            data-agent-confirm={
              values.enabled ? "Allow Pantalan to stop the App at each daily capture" : undefined
            }
          >
            {save.isPending ? "Saving…" : "Save schedule"}
          </Button>
        </div>
      </form>
    </div>
  );
}
