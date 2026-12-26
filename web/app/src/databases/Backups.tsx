import { useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  restoreDatabaseFromS3,
  useBackUpNow,
  useDatabaseBackups,
  useDeleteBackup,
  useDismissRestoreError,
  useRestoreBackup,
  useSetBackupSchedule,
} from "@/api/databases";
import {
  BackupDone,
  BackupFailed,
  BackupRunning,
  DatabaseRestoring,
  DatabaseRunning,
  EngineMariaDB,
  EnginePostgreSQL,
  MaxKeepBackups,
  type Backup,
} from "@/api/generated/domain";
import type { Database } from "@/api/generated/httpapi";
import { largePill, pillClass, spinning } from "@/components/status-pill";
import { Dialog } from "@/components/dialog";
import { CopyButton } from "@/components/copy-button";
import { buttonClass, Field, FormAlert, inputClass } from "@/components/form";
import { Alert, Panel, Table, Td } from "@/components/panel";
import { explain } from "@/components/read-error";
import { isUnreachable } from "@/api/client";
import { Loading, Spinner } from "@/components/spinner";
import { databasePaths } from "@/api/paths";
import { formatBytes, formatUTCDateTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import { useRecovery } from "@/api/recovery";
import { Link } from "react-router";

const kinds: Record<string, string> = {
  scheduled: "Scheduled",
  manual: "Manual",
  before_restore: "Before restore",
};

/**
 * The Backups tab's panel: the daily Backup switch and keep-last number,
 * Back up now, why the last restore failed, the
 * total size, and each Backup's location and available actions.
 */
export function BackupsPanel({ db }: { db: Database }) {
  const backups = useDatabaseBackups(db.id);
  const backUp = useBackUpNow(db.id);
  const recovery = useRecovery();
  const total = backups.data?.reduce((sum, b) => sum + b.size, 0) ?? 0;
  return (
    <Panel
      title="Backups"
      action={
        <span className="flex flex-wrap gap-2">
          <S3RestoreButton db={db} />
          <button
            type="button"
            className={buttonClass.small}
            disabled={!!db.activity || backUp.isPending}
            onClick={() => backUp.mutate()}
          >
            Back up now
          </button>
        </span>
      }
    >
      <DailyBackups db={db} />
      {recovery.data?.recovery_mode && (
        <p className="m-0 border-t px-4 py-2.5 text-meta text-muted-foreground">
          Recovery Mode is active. Restore Database data here, then follow the{" "}
          <Link to="/recovery">Recovery checklist</Link>.
        </p>
      )}
      {backUp.error && <Alert>{backUp.error.message}</Alert>}
      <BackupsError error={backups.error} />
      {db.restore_error && <RestoreFailed db={db} />}
      <BackupTable db={db} backups={backups.data} failed={!!backups.error} />
      <p className="m-0 flex flex-wrap justify-between gap-3 border-t px-4 py-2.5 text-meta text-muted-foreground">
        <span>
          A Backup holds only the database {db.database_name}, named when the Database was created.
          Databases and users made by hand aren't in it.
        </span>
        <span className="text-foreground">Total {formatBytes(total)}</span>
      </p>
    </Panel>
  );
}

function S3RestoreButton({ db }: { db: Database }) {
  const client = useQueryClient();
  const endpoint = useRef<HTMLInputElement>(null);
  const [typed, setTyped] = useState("");
  const [sourceDatabase, setSourceDatabase] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const matches =
    typed === db.name && (db.engine !== EngineMariaDB || sourceDatabase === db.database_name);

  const submit = async (event: FormEvent<HTMLFormElement>, close: () => void) => {
    event.preventDefault();
    if (!matches || pending) return;
    const formElement = event.currentTarget;
    const form = new FormData(formElement);
    setPending(true);
    setError("");
    try {
      await restoreDatabaseFromS3(client, db.id, {
        object: {
          endpoint: String(form.get("endpoint")),
          region: String(form.get("region")),
          bucket: String(form.get("bucket")),
          key: String(form.get("key")),
          version_id: String(form.get("version_id") || "") || undefined,
        },
        read_credentials: {
          access_key: String(form.get("access_key")),
          secret_key: String(form.get("secret_key")),
          session_token: String(form.get("session_token") || "") || undefined,
        },
      });
      close();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "The restore request failed.");
    } finally {
      formElement
        .querySelectorAll<HTMLInputElement>(
          'input[name="access_key"], input[name="secret_key"], input[name="session_token"]',
        )
        .forEach((input) => (input.value = ""));
      setPending(false);
    }
  };

  return db.engine !== EnginePostgreSQL && db.engine !== EngineMariaDB ? null : (
    <Dialog
      label="Restore from S3"
      openerClass={buttonClass.small}
      openerDisabled={db.state !== DatabaseRunning || !!db.activity || pending}
      width="lg"
      described
      initialFocus={endpoint}
      onOpen={() => {
        setTyped("");
        setSourceDatabase("");
        setError("");
      }}
    >
      {({ titleId, descriptionId, close }) => (
        <form onSubmit={(event) => void submit(event, close)} className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Restore {db.name} from S3?
          </h2>
          <div id={descriptionId} className="grid gap-2 text-meta">
            <p className="m-0">
              This restores a trusted Pantalan-produced PostgreSQL or MariaDB Backup into{" "}
              {db.database_name}, replacing its data. Use a compatible Database version and the
              exact object location.
            </p>
            {db.engine === EngineMariaDB && (
              <p className="m-0">
                The Backup must have the same database name as this target:{" "}
                <span className="font-mono text-code">{db.database_name}</span>.
              </p>
            )}
            <p className="m-0">
              A "Before restore" Backup is taken first; if it fails, nothing is restored. Linked
              Apps may see errors while the restore runs.
            </p>
            {db.engine === EngineMariaDB && (
              <p className="m-0 font-medium">
                A MariaDB restore can't be rolled back if it fails partway; restore the "Before
                restore" Backup to get back.
              </p>
            )}
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            {(
              [
                ["endpoint", "S3 endpoint"],
                ["region", "Signing region"],
                ["bucket", "Bucket"],
                ["key", "Object key"],
                ["version_id", "Version ID (optional)"],
                ["access_key", "Read access key"],
                ["secret_key", "Read secret key"],
                ["session_token", "Session token (optional)"],
              ] as const
            ).map(([name, label]) => (
              <Field key={name} label={label}>
                {(c) => (
                  <input
                    {...c}
                    ref={name === "endpoint" ? endpoint : undefined}
                    name={name}
                    required={!["version_id", "session_token"].includes(name)}
                    type={
                      name.includes("access") || name.includes("secret") || name.includes("token")
                        ? "password"
                        : "text"
                    }
                    autoComplete="off"
                    className={inputClass}
                  />
                )}
              </Field>
            ))}
          </div>
          {db.engine === EngineMariaDB && (
            <Field label={`Backup database name (must be ${db.database_name})`}>
              {(c) => (
                <input
                  {...c}
                  name="source_database"
                  value={sourceDatabase}
                  onChange={(event) => setSourceDatabase(event.target.value)}
                  autoComplete="off"
                  className={`${inputClass} font-mono`}
                />
              )}
            </Field>
          )}
          {error && <FormAlert>Couldn't restore from S3: {error}</FormAlert>}
          <Field label={`Type ${db.name} to confirm`}>
            {(c) => (
              <input
                {...c}
                name="confirm"
                value={typed}
                onChange={(event) => setTyped(event.target.value)}
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                className={`${inputClass} font-mono`}
              />
            )}
          </Field>
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="submit"
              disabled={!matches || pending}
              className={buttonClass.dangerConfirm}
            >
              {pending && <Spinner />}
              Restore from S3
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

/**
 * Why the last restore failed, pointing at its "Before restore" Backup,
 * until dismissed. On the Overview and the Backups tab.
 */
export function RestoreFailed({ db }: { db: Database }) {
  const dismiss = useDismissRestoreError(db.id);
  return (
    <Alert>
      <span className="flex flex-wrap items-start justify-between gap-3">
        <span className="whitespace-pre-wrap">{db.restore_error}</span>
        <button
          type="button"
          className={buttonClass.small}
          disabled={dismiss.isPending}
          onClick={() => dismiss.mutate()}
        >
          Dismiss
        </button>
        {dismiss.error && <span className="basis-full">{dismiss.error.message}</span>}
      </span>
    </Alert>
  );
}

/**
 * The daily Backup's switch, saved as it flips, and how many scheduled
 * Backups are kept, saved on Enter or on leaving the field.
 */
function DailyBackups({ db }: { db: Database }) {
  const save = useSetBackupSchedule(db.id);
  const [keep, setKeep] = useState(String(db.keep_backups));
  const keepId = useId();
  const saveKeep = () => {
    const n = Number(keep);
    if (keep === "" || n === db.keep_backups || save.isPending) return;
    save.mutate({ daily_backups: db.daily_backups, keep_backups: n });
  };
  return (
    <>
      <div className="flex flex-wrap items-center gap-x-6 gap-y-2 border-b px-4 py-2.5 text-meta">
        <label className="flex cursor-pointer items-center gap-2">
          <input
            type="checkbox"
            role="switch"
            checked={db.daily_backups}
            disabled={save.isPending}
            onChange={(e) =>
              save.mutate({ daily_backups: e.target.checked, keep_backups: db.keep_backups })
            }
            className="relative h-4.5 w-8 shrink-0 cursor-pointer appearance-none rounded-full bg-muted-foreground/40 outline-none before:absolute before:top-0.5 before:left-0.5 before:size-3.5 before:rounded-full before:bg-card before:transition-transform checked:bg-ok checked:before:translate-x-3.5 focus-visible:ring-3 focus-visible:ring-ring disabled:cursor-default disabled:opacity-60 motion-reduce:before:transition-none"
          />
          Daily Backup at 02:00
        </label>
        <form
          className="flex items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            saveKeep();
          }}
        >
          <label htmlFor={keepId}>Keep the last</label>
          <input
            id={keepId}
            type="number"
            min={1}
            max={MaxKeepBackups}
            value={keep}
            disabled={!db.daily_backups || save.isPending}
            onChange={(e) => setKeep(e.target.value)}
            onBlur={saveKeep}
            className={cn(inputClass, "h-8 w-16 px-2 py-0 text-meta")}
          />
          <span className="text-muted-foreground">local scheduled Backups</span>
        </form>
        <p className="m-0 basis-full text-muted-foreground">
          The schedule uses the server's clock. For S3 Backups, set retention with bucket lifecycle
          rules.
        </p>
      </div>
      {save.error && <Alert>{save.error.message}</Alert>}
    </>
  );
}

/** The Overview's three newest Backups. */
export function RecentBackups({ db, action }: { db: Database; action: ReactNode }) {
  const backups = useDatabaseBackups(db.id);
  return (
    <Panel title="Recent Backups" action={action}>
      <BackupsError error={backups.error} />
      <BackupTable db={db} backups={backups.data?.slice(0, 3)} failed={!!backups.error} />
    </Panel>
  );
}

// Why the Backups can't be read, but not that Pantalan can't be reached:
// the page's notice says that.
function BackupsError({ error }: { error: Error | null }) {
  return error && !isUnreachable(error) && <Alert>{explain(error)}</Alert>;
}

function BackupTable({
  db,
  backups,
  failed,
}: {
  db: Database;
  backups: Backup[] | undefined;
  failed: boolean;
}) {
  return (
    <div className="@container @max-[46rem]:[&>table]:stack-table">
      <Table
        bare
        label="Backups"
        head={["Status", "Taken (UTC)", "Kind", { label: "Size", num: true }, "Destination", ""]}
        empty={
          backups?.length === 0 ? (
            "No Backups yet."
          ) : !backups ? (
            failed ? (
              "Couldn't read the Backups."
            ) : (
              // As tall as a Backup's row, with its buttons.
              <div className="flex min-h-7.5 items-center">
                <Loading what="Backups" />
              </div>
            )
          ) : undefined
        }
      >
        {backups?.map((b) => (
          <tr key={b.id}>
            <Td className="@min-[46rem]:w-px">
              <BackupStatus backup={b} />
            </Td>
            <Td className="@max-[19rem]:basis-full @max-[46rem]:pr-1">
              {formatUTCDateTime(b.created_at)}
            </Td>
            <Td className="@max-[46rem]:px-2 @max-[19rem]:pl-4">{kinds[b.kind] ?? b.kind}</Td>
            <Td num className="@max-[46rem]:pl-1">
              {b.state === BackupFailed || b.state === BackupRunning ? "–" : formatBytes(b.size)}
            </Td>
            <Td className="whitespace-normal [overflow-wrap:anywhere] @max-[46rem]:basis-full @min-[46rem]:min-w-36">
              <div className="grid gap-1">
                {b.state === BackupFailed && b.error && (
                  <code className="whitespace-pre-wrap text-destructive">{b.error}</code>
                )}
                <BackupLocation backup={b} />
              </div>
            </Td>
            <Td className="@max-[46rem]:basis-full @max-[46rem]:empty:hidden">
              {b.state !== BackupRunning && (
                <span className="flex flex-wrap gap-2 @min-[46rem]:justify-end @min-[56rem]:flex-nowrap [&>a,&>button]:pointer-coarse:min-h-11">
                  {b.state === BackupDone && !b.bucket && (
                    <>
                      <a
                        className={buttonClass.small}
                        href={databasePaths.backupDownload(db.id, b.id)}
                        download
                      >
                        Download
                      </a>
                      <RestoreBackupButton db={db} backup={b} />
                    </>
                  )}
                  <DeleteBackupButton db={db} backup={b} />
                </span>
              )}
            </Td>
          </tr>
        ))}
      </Table>
    </div>
  );
}

function BackupStatus({ backup }: { backup: Backup }) {
  if (backup.state === BackupRunning) {
    return (
      <span className={cn(pillClass, "text-progress", spinning)}>
        <Spinner className="size-3" />
        Running
      </span>
    );
  }
  if (backup.state === BackupFailed) {
    return <span className={cn(pillClass, "text-destructive")}>Failed</span>;
  }
  return <span className={cn(pillClass, "text-ok")}>Done</span>;
}

function BackupLocation({ backup }: { backup: Backup }) {
  if (!backup.bucket) return "Local";
  const uploaded = backup.state === BackupDone;
  return (
    <>
      <span>{uploaded ? "S3" : "S3 destination"}</span>
      <span>
        Bucket: <code>{backup.bucket}</code>
      </span>
      {uploaded && backup.object_key && (
        <>
          {backup.endpoint && backup.region ? (
            <>
              <span>
                Endpoint: <code>{backup.endpoint}</code>
              </span>
              <span>
                Signing region: <code>{backup.region}</code>
              </span>
            </>
          ) : (
            <span className="text-muted-foreground">
              Original endpoint and signing region were not recorded for this Backup.
            </span>
          )}
          <CopyableBackupValue label="Object key" value={backup.object_key} />
          <span className="text-muted-foreground">
            Retrieve with the provider console or an S3 client.
          </span>
        </>
      )}
      {backup.cleanup_error && (
        <span className="text-warn">Local cleanup failed: {backup.cleanup_error}</span>
      )}
      {backup.state !== BackupRunning && backup.staging_path && (
        <>
          <CopyableBackupValue
            label="Staged file on the Node where Pantalan is installed"
            copyLabel="staged file path"
            value={backup.staging_path}
          />
          <span className="text-muted-foreground">
            {uploaded
              ? "Use Discard file to remove the leftover file and its Backup record."
              : "Copy this file from the Node for recovery, or use Discard file to remove it and its Backup record."}
          </span>
        </>
      )}
    </>
  );
}

function CopyableBackupValue({
  label,
  copyLabel = label.toLowerCase(),
  value,
}: {
  label: string;
  copyLabel?: string;
  value: string;
}) {
  return (
    <div>
      <span className="flex items-center gap-1 [&>button]:pointer-coarse:size-11">
        <span className="text-muted-foreground">{label}:</span>{" "}
        <CopyButton text={value} label={copyLabel} />
      </span>
      <code className="block">{value}</code>
    </div>
  );
}

function DeleteBackupButton({ db, backup }: { db: Database; backup: Backup }) {
  const del = useDeleteBackup(db.id);
  const staged = !!backup.staging_path;
  return (
    <Dialog
      label={staged ? "Discard file" : "Delete"}
      openerClass={buttonClass.dangerSmall}
      width="sm"
      described
      onOpen={() => del.reset()}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            {staged ? "Discard the staged Backup file?" : "Delete this Backup?"}
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            {backup.bucket ? (
              <>
                {staged
                  ? "The staged file and its Backup record will be deleted from this Node."
                  : "Only the Backup record will be deleted."}{" "}
                This does not delete anything from S3.
              </>
            ) : (
              <>
                The Backup taken {formatUTCDateTime(backup.created_at)} UTC is removed from this
                Node.
              </>
            )}{" "}
            This can't be undone.
          </p>
          {del.error && <FormAlert>Couldn't delete it: {del.error.message}</FormAlert>}
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              disabled={del.isPending}
              onClick={() => del.mutate(backup.id, { onSuccess: close })}
              className={buttonClass.dangerConfirm}
            >
              {del.isPending && <Spinner />}
              {staged ? "Discard staged file" : "Delete Backup"}
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}

/**
 * Restore, on a done Backup of a running Database: a modal dialog that
 * says everything in the database is replaced and makes the Admin type
 * the Database's name, exactly, before its button works.
 */
function RestoreBackupButton({ db, backup }: { db: Database; backup: Backup }) {
  const restore = useRestoreBackup(db.id);
  const confirm = useRef<HTMLInputElement>(null);
  const [typed, setTyped] = useState("");
  const matches = typed === db.name;

  const submit = (event: FormEvent, close: () => void) => {
    event.preventDefault();
    if (!matches || restore.isPending) return;
    restore.mutate(backup.id, { onSuccess: close });
  };

  return (
    <Dialog
      label="Restore"
      openerClass={buttonClass.small}
      openerDisabled={db.state !== DatabaseRunning || !!db.activity}
      width="md"
      described
      initialFocus={confirm}
      onOpen={() => {
        setTyped("");
        restore.reset();
      }}
    >
      {({ titleId, descriptionId, close }) => (
        <form onSubmit={(e) => submit(e, close)} className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Restore {db.name}?
          </h2>
          <div id={descriptionId} className="grid gap-2 text-meta">
            <p className="m-0">
              Restoring the Backup taken {formatUTCDateTime(backup.created_at)} UTC replaces
              everything in the database {db.database_name} with what it held then.
            </p>
            <p className="m-0">
              A "Before restore" Backup is taken first; if it fails, nothing is restored. Linked
              Apps keep running, and may see errors while it runs.
            </p>
            {db.engine === EngineMariaDB && (
              <p className="m-0 font-medium">
                A MariaDB restore can't be rolled back: if it fails partway, restore the "Before
                restore" Backup to get back.
              </p>
            )}
          </div>
          {restore.error && <FormAlert>Couldn't restore it: {restore.error.message}</FormAlert>}
          <Field label={`Type ${db.name} to confirm`}>
            {(c) => (
              <input
                {...c}
                ref={confirm}
                name="confirm"
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                className={`${inputClass} font-mono`}
              />
            )}
          </Field>
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="submit"
              disabled={!matches || restore.isPending}
              className={buttonClass.dangerConfirm}
            >
              {restore.isPending && <Spinner />}
              Restore Backup
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

/** "Backing up" or "Restoring" beside a Database's state while one runs. */
export function DatabaseActivity({ db }: { db: Database }) {
  if (!db.activity) return null;
  return (
    <span className={cn(pillClass, largePill, "bg-progress-soft text-progress", spinning)}>
      <Spinner className="size-3" />
      {db.activity === DatabaseRestoring ? "Restoring" : "Backing up"}
    </span>
  );
}
