import type { ReactNode } from "react";
import { useBackUpNow, useDatabaseBackups, useDeleteBackup } from "@/api/databases";
import { BackupFailed, BackupRunning, type Backup } from "@/api/generated/domain";
import type { Database } from "@/api/generated/httpapi";
import { pillClass } from "@/apps/DeploymentStatus";
import { Dialog } from "@/components/dialog";
import { buttonClass, FormAlert } from "@/components/form";
import { Alert, Panel, Table, Td } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { databasePaths } from "@/api/paths";
import { formatBytes, formatUTCDateTime } from "@/lib/format";
import { cn } from "@/lib/utils";

const kinds: Record<string, string> = { manual: "Manual" };

/**
 * The Backups tab's panel: Back up now, the total size, every Backup with
 * Download and Delete, and what a Backup holds.
 */
export function BackupsPanel({ db }: { db: Database }) {
  const backups = useDatabaseBackups(db.id);
  const backUp = useBackUpNow(db.id);
  const total = backups.data?.reduce((sum, b) => sum + b.size, 0) ?? 0;
  return (
    <Panel
      title="Backups"
      action={
        <button
          type="button"
          className={buttonClass.small}
          disabled={!!db.activity || backUp.isPending}
          onClick={() => backUp.mutate()}
        >
          Back up now
        </button>
      }
    >
      {backUp.error && <Alert>{backUp.error.message}</Alert>}
      {backups.error && <Alert>{backups.error.message}</Alert>}
      <BackupTable db={db} backups={backups.data} />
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

/** The Overview's three newest Backups. */
export function RecentBackups({ db, action }: { db: Database; action: ReactNode }) {
  const backups = useDatabaseBackups(db.id);
  return (
    <Panel title="Recent Backups" action={action}>
      {backups.error && <Alert>{backups.error.message}</Alert>}
      <BackupTable db={db} backups={backups.data?.slice(0, 3)} />
    </Panel>
  );
}

function BackupTable({ db, backups }: { db: Database; backups: Backup[] | undefined }) {
  return (
    <Table
      bare
      label="Backups"
      head={["Taken (UTC)", "Kind", { label: "Size", num: true }, "Status", ""]}
      empty={backups?.length === 0 ? "No Backups yet." : !backups ? "Loading…" : undefined}
    >
      {backups?.map((b) => (
        <tr key={b.id}>
          <Td>{formatUTCDateTime(b.created_at)}</Td>
          <Td>{kinds[b.kind] ?? b.kind}</Td>
          <Td num>
            {b.state === BackupFailed || b.state === BackupRunning ? "–" : formatBytes(b.size)}
          </Td>
          <Td>
            <BackupStatus backup={b} />
          </Td>
          <Td>
            {b.state !== BackupRunning && (
              <span className="flex justify-end gap-2">
                {b.state !== BackupFailed && (
                  <a
                    className={buttonClass.small}
                    href={databasePaths.backupDownload(db.id, b.id)}
                    download
                  >
                    Download
                  </a>
                )}
                <DeleteBackupButton db={db} backup={b} />
              </span>
            )}
          </Td>
        </tr>
      ))}
    </Table>
  );
}

function BackupStatus({ backup }: { backup: Backup }) {
  if (backup.state === BackupRunning) {
    return (
      <span className={cn(pillClass, "bg-progress-soft text-progress")}>
        <Spinner className="size-3" />
        Running
      </span>
    );
  }
  if (backup.state === BackupFailed) {
    return (
      <span className="grid gap-1 whitespace-normal">
        <span className={cn(pillClass, "w-fit bg-destructive-soft text-destructive")}>Failed</span>
        <span className="font-mono text-code whitespace-pre-wrap text-destructive">
          {backup.error}
        </span>
      </span>
    );
  }
  return <span className={cn(pillClass, "bg-ok-soft text-ok")}>Done</span>;
}

function DeleteBackupButton({ db, backup }: { db: Database; backup: Backup }) {
  const del = useDeleteBackup(db.id);
  return (
    <Dialog label="Delete" openerClass={buttonClass.small} width="sm" onOpen={() => del.reset()}>
      {({ titleId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Delete this Backup?
          </h2>
          <p className="m-0 text-meta">
            The Backup taken {formatUTCDateTime(backup.created_at)} UTC is removed from this Node.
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
              className={cn(buttonClass.primary, "bg-destructive")}
            >
              {del.isPending && <Spinner />}
              Delete Backup
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}

/** "Backing up" beside a Database's state while a Backup of it runs. */
export function DatabaseActivity({ db }: { db: Database }) {
  if (!db.activity) return null;
  return (
    <span className={cn(pillClass, "bg-progress-soft text-progress")}>
      <Spinner className="size-3" />
      Backing up
    </span>
  );
}
