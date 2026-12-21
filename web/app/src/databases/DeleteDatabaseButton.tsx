import { useRef, useState, type FormEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router";
import { forgetDatabase, useDatabaseBackups, useDeleteDatabase } from "@/api/databases";
import type { Database } from "@/api/generated/httpapi";
import { Dialog } from "@/components/dialog";
import { buttonClass, Field, FormAlert, inputClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { engines } from "@/databases/engines";

/**
 * The Database page's Delete, disabled while a Backup runs: a modal
 * dialog that says the data and its Backups (Redis has none) go and makes
 * the Admin type the Database's name, exactly, before its button works.
 * Success lands on the Database's Project. A refusal shows in the dialog,
 * which stays open.
 */
export function DeleteDatabaseButton({ db }: { db: Database }) {
  const del = useDeleteDatabase(db.id);
  const hasBackups = !engines[db.engine]?.noBackups;
  const backups = useDatabaseBackups(db.id, hasBackups).data?.length;
  const client = useQueryClient();
  const navigate = useNavigate();
  const confirm = useRef<HTMLInputElement>(null);
  const [typed, setTyped] = useState("");
  const matches = typed === db.name;

  const submit = (event: FormEvent, close: () => void) => {
    event.preventDefault();
    if (!matches || del.isPending) return;
    del.mutate(undefined, {
      onSuccess: () => {
        close();
        void navigate(`/projects/${encodeURIComponent(db.project_id)}`, { replace: true });
        forgetDatabase(client, db.id);
      },
    });
  };

  return (
    <Dialog
      label="Delete"
      openerClass={buttonClass.dangerSmall}
      openerDisabled={!!db.activity}
      width="md"
      described
      initialFocus={confirm}
      onOpen={() => {
        setTyped("");
        del.reset();
      }}
    >
      {({ titleId, descriptionId, close }) => (
        <form onSubmit={(e) => submit(e, close)} className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Delete {db.name}?
          </h2>
          <div id={descriptionId} className="grid gap-2 text-meta">
            <p className="m-0">Deleting the Database removes, from this Node:</p>
            <ul className="m-0 grid list-disc gap-1 pl-5">
              <li>its container, so Apps can no longer reach it,</li>
              <li>
                {db.persistence === false
                  ? "its data and its settings"
                  : "its volume, and with it all its data, and its settings"}
                {hasBackups ? "," : "."}
              </li>
              {hasBackups && (
                <li>
                  {backups === undefined
                    ? "its Backup records and local Backup files."
                    : `its ${backups} ${backups === 1 ? "Backup" : "Backups"} (records and local files only).`}
                </li>
              )}
            </ul>
            {hasBackups && <p className="m-0">No S3 objects will be deleted.</p>}
            <p className="m-0 font-medium">This can't be undone.</p>
          </div>
          {del.error && (
            <FormAlert>
              Couldn't delete {db.name}: {del.error.message}
            </FormAlert>
          )}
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
              disabled={!matches || del.isPending}
              className={buttonClass.dangerConfirm}
            >
              {del.isPending && <Spinner />}
              {del.isPending ? "Deleting…" : "Delete Database"}
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}
