import { useRef, useState, type ReactNode } from "react";
import { Link } from "react-router";
import {
  InstallationBackupLocal,
  InstallationBackupS3,
  type InstallationBackup,
} from "@/api/generated/domain";
import {
  installationBackupDownload,
  useChangeInstallationBackups,
  useInstallationBackups,
} from "@/api/installation-backups";
import { installationBackupsPath } from "@/api/paths";
import { Modal } from "@/components/dialog";
import { FormAlert } from "@/components/form";
import { Facts } from "@/components/panel";
import { explain, ReadError } from "@/components/read-error";
import { Release } from "@/components/release";
import { Spinner } from "@/components/spinner";
import { idle, pillClass, spinning } from "@/components/status-pill";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { formatAge, formatUTCDateTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import { Reading, SettingsSection } from "@/settings/SettingsSection";

const changeMessages = {
  [InstallationBackupLocal]: [
    "Creating an encrypted Installation Backup…",
    "Encrypted local copy created.",
  ],
  [InstallationBackupS3]: [
    "Uploading an encrypted Installation Backup…",
    "Encrypted copy uploaded to S3.",
  ],
  schedule: ["Saving the schedule…", "Schedule saved."],
  delete: ["Deleting the local copy…", "Local copy deleted."],
};

export function InstallationBackupsPanel() {
  const query = useInstallationBackups();
  const change = useChangeInstallationBackups();
  const status = query.data;
  const [selected, setSelected] = useState<InstallationBackup>();
  const opener = useRef<HTMLElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const historyHeading = useRef<HTMLHeadingElement>(null);
  const unavailable = change.isPending || query.isError;
  const latest = status?.last_scheduled_attempt;
  const offNode = status?.last_off_node_copy;
  const deleting = change.isPending && change.variables.kind === "delete";
  const action = change.variables;
  // A copy just made and still here: its next steps belong beside the message.
  const created =
    change.isSuccess &&
    status?.backups.find(
      (b) => b.id === change.data?.id && b.destination === InstallationBackupLocal && b.available,
    );
  const messages =
    action && changeMessages[action.kind === "create" ? action.destination : action.kind];

  function closeDelete() {
    setSelected(undefined);
    if (opener.current?.isConnected) opener.current.focus();
    else historyHeading.current?.focus();
  }

  return (
    <SettingsSection
      id="installation-backups"
      title="Installation Backups"
      description={
        <p>
          Keep encrypted copies of this installation for recovery on a replacement Node.
          Installation Backups do not include Volume files or Database contents.
        </p>
      }
      api={installationBackupsPath}
    >
      {!status ? (
        <Reading query={query} what="the Installation Backups" />
      ) : (
        <>
          <ReadError query={query} what="the Installation Backups" every="15 seconds" inline />
          <div className="grid gap-2 px-4 py-3 text-meta">
            <div className="flex items-center justify-between gap-4">
              <div className="grid gap-1">
                <label htmlFor="daily-installation-backup" className="font-semibold">
                  Daily Installation Backup to S3
                </label>
                <p id="installation-backup-schedule" className="m-0 text-muted-foreground">
                  Runs daily at <time dateTime="02:00">02:00 UTC</time>, separately from Database
                  Backups.
                </p>
              </div>
              <Switch
                id="daily-installation-backup"
                aria-describedby="installation-backup-schedule installation-backup-schedule-status"
                checked={status.daily}
                disabled={query.isError || (!status.daily && !!status.schedule_blocked)}
                readOnly={change.isPending}
                data-agent-confirm="Changes whether Pantalan automatically uploads daily Installation Backups to S3"
                onCheckedChange={(daily) => change.mutate({ kind: "schedule", daily })}
              />
            </div>
            <p id="installation-backup-schedule-status" className="m-0" role="status">
              {status.daily ? (status.schedule_blocked ? "On, but blocked." : "On.") : "Off."}
              {status.schedule_blocked && ` ${status.schedule_blocked}`}
            </p>
            {status.overdue && (
              <FormAlert>
                Scheduled copy overdue: no successful scheduled S3 upload in the last 24 hours.
              </FormAlert>
            )}
            <p className="m-0">
              <strong>Latest scheduled attempt:</strong>{" "}
              {latest ? (
                <>
                  <BackupTime at={latest.started_at} /> · <BackupState backup={latest} />
                </>
              ) : (
                "None yet."
              )}
            </p>
            {latest?.error && <FormAlert>{latest.error}</FormAlert>}
          </div>
          <div className="grid gap-2 border-t px-4 py-3 text-meta">
            <h3 className="m-0 font-semibold">Last successful off-Node copy</h3>
            {offNode?.completed_at ? (
              <>
                <p className="m-0">
                  <BackupTime at={offNode.completed_at} /> (
                  {formatAge(offNode.completed_at, query.dataUpdatedAt)})
                </p>
                <BackupDetails backup={offNode} />
              </>
            ) : (
              <p className="m-0 text-muted-foreground">No successful off-Node copy recorded.</p>
            )}
            <p className="m-0 text-muted-foreground">
              A recorded upload does not verify that the object still exists. Retrieve it with your
              S3 client or provider console. Your bucket’s lifecycle rules manage expiration;
              Pantalan does not delete remote copies.
            </p>
          </div>
          <div className="grid gap-2 border-t px-4 py-3 text-meta">
            <h3 className="m-0 font-semibold">Create an Installation Backup</h3>
            <p className="m-0 text-muted-foreground">
              Local copies stay on this Node until you delete them. Download a copy and keep it off
              the Node if you are not uploading to S3.
            </p>
            {!status.has_recipient && (
              <p className="m-0">
                Set up <Link to="#installation-backup-keys">Installation Backup keys</Link> first.
              </p>
            )}
            {!status.destination_configured && (
              <p className="m-0">
                To upload to S3, set up a <Link to="#backup-destination">Backup destination</Link>.
              </p>
            )}
            <div className="flex flex-wrap gap-2">
              <Button
                disabled={unavailable || !status.has_recipient}
                onClick={() =>
                  change.mutate({ kind: "create", destination: InstallationBackupLocal })
                }
              >
                Create local copy
              </Button>
              <Button
                variant="secondary"
                disabled={unavailable || !status.has_recipient || !status.destination_configured}
                data-agent-confirm="Uploads an encrypted Installation Backup to the configured S3 destination"
                onClick={() => change.mutate({ kind: "create", destination: InstallationBackupS3 })}
              >
                Upload to S3
              </Button>
            </div>
            {messages && (change.isPending || change.isSuccess) && (
              <p className="m-0" role="status">
                {messages[change.isPending ? 0 : 1]}
              </p>
            )}
            {created && (
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  variant="secondary"
                  render={<a href={installationBackupDownload(created.id)} download />}
                >
                  1. Download this backup
                </Button>
                <Button
                  variant="secondary"
                  render={<Link to="#installation-backup-verification" />}
                >
                  2. Verify this backup
                </Button>
              </div>
            )}
            {change.error && !selected && <FormAlert>{explain(change.error)}</FormAlert>}
          </div>
          <div className="border-t text-meta">
            <h3 ref={historyHeading} tabIndex={-1} className="m-0 px-4 pt-3 font-semibold">
              Installation Backup history
            </h3>
            {!status.backups.length ? (
              <p className="m-0 px-4 py-3 text-muted-foreground">No Installation Backups yet.</p>
            ) : (
              <ul aria-label="Installation Backup history" className="m-0 list-none divide-y p-0">
                {status.backups.map((backup) => (
                  <li key={backup.id} className="grid min-w-0 gap-2 px-4 py-3">
                    <p className="m-0">
                      <strong>
                        {backup.destination === InstallationBackupLocal ? "Local" : "S3"}
                      </strong>{" "}
                      · {backup.scheduled ? "Scheduled" : "Manual"} ·{" "}
                      <BackupState backup={backup} /> · <BackupTime at={backup.started_at} />
                    </p>
                    {backup.error && (
                      <p className="m-0 wrap-anywhere text-destructive">{backup.error}</p>
                    )}
                    <BackupDetails backup={backup} />
                    {backup.destination === InstallationBackupLocal && backup.completed_at && (
                      <div className="flex flex-wrap gap-2">
                        {backup.available && !backup.error && (
                          <Button
                            variant="small"
                            aria-label={`Download encrypted copy ${backup.id}`}
                            render={<a href={installationBackupDownload(backup.id)} download />}
                          >
                            Download encrypted copy
                          </Button>
                        )}
                        <Button
                          variant="dangerSmall"
                          aria-label={`Delete local copy ${backup.id}`}
                          disabled={unavailable}
                          onClick={(event) => {
                            opener.current = event.currentTarget;
                            change.reset();
                            setSelected(backup);
                          }}
                        >
                          Delete local copy
                        </Button>
                      </div>
                    )}
                  </li>
                ))}
              </ul>
            )}
          </div>
        </>
      )}
      <Modal
        open={!!selected}
        onClose={closeDelete}
        initialFocus={cancel}
        width="sm"
        described
        lazy
      >
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              Delete this local Installation Backup?
            </h2>
            <p id={descriptionId} className="m-0 text-meta">
              This permanently removes the local copy from{" "}
              {selected && <BackupTime at={selected.started_at} />} and its history record. No
              remote copies will be deleted.
            </p>
            {change.error && <FormAlert>{explain(change.error)}</FormAlert>}
            <div className="flex flex-wrap justify-end gap-2">
              <Button variant="secondary" ref={cancel} onClick={close}>
                Cancel
              </Button>
              <Button
                variant="dangerConfirm"
                data-agent-confirm="Permanently deletes this local Installation Backup and its history record"
                disabled={deleting}
                onClick={async () => {
                  if (!selected) return;
                  try {
                    await change.mutateAsync({ kind: "delete", id: selected.id });
                    opener.current = null;
                    close();
                  } catch {
                    // The mutation's error is shown above the buttons.
                  }
                }}
              >
                Permanently delete
              </Button>
            </div>
          </div>
        )}
      </Modal>
    </SettingsSection>
  );
}

function BackupTime({ at }: { at: string }) {
  return <time dateTime={at}>{formatUTCDateTime(at)} UTC</time>;
}

function BackupState({ backup }: { backup: InstallationBackup }) {
  if (backup.error) return <span className={cn(pillClass, "text-destructive")}>Failed</span>;
  if (!backup.completed_at) {
    return (
      <span className={cn(pillClass, "text-progress", spinning)}>
        <Spinner className="size-3" /> Running
      </span>
    );
  }
  if (backup.destination === InstallationBackupS3) {
    return <span className={cn(pillClass, "text-ok")}>Upload recorded</span>;
  }
  return backup.available ? (
    <span className={cn(pillClass, "text-ok")}>Available on this Node</span>
  ) : (
    <span className={cn(pillClass, idle)}>Local file unavailable</span>
  );
}

function BackupDetails({ backup }: { backup: InstallationBackup }) {
  const facts: [string, ReactNode][] = [];
  if (backup.release) facts.push(["Release", <Release name={backup.release} />]);
  if (backup.recipient_fingerprint) {
    facts.push(["Recipient fingerprint", <code>{backup.recipient_fingerprint}</code>]);
  }
  if (backup.endpoint) facts.push(["Endpoint", <code>{backup.endpoint}</code>]);
  if (backup.bucket) facts.push(["Bucket", <code>{backup.bucket}</code>]);
  if (backup.region) facts.push(["Signing region", <code>{backup.region}</code>]);
  if (backup.object_key) facts.push(["Object key", <code>{backup.object_key}</code>]);
  return facts.length > 0 && <Facts facts={facts} className="gap-x-3 p-0" />;
}
