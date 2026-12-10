import { useRef, useState, type FormEvent } from "react";
import { useChangePassword, useLinkedApps } from "@/api/databases";
import { DatabaseRunning } from "@/api/generated/domain";
import type { Database } from "@/api/generated/httpapi";
import { Dialog } from "@/components/dialog";
import { buttonClass, errorsFor, Field, FormAlert, inputClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { generatePassword } from "@/databases/credentials";
import { Generate } from "@/databases/NewDatabaseDialog";

/**
 * The Connection panel's Change password, available only while the
 * Database runs and no Backup does: a dialog warning that Apps using the
 * old password stop connecting, naming the Linked Apps, with a generated
 * password the Admin may regenerate or replace.
 */
export function ChangePasswordButton({ db }: { db: Database }) {
  const change = useChangePassword(db.id);
  const linked = useLinkedApps(db);
  const input = useRef<HTMLInputElement>(null);
  const [value, setValue] = useState("");
  const { byField, other } = errorsFor(change.error, ["password"] as const);

  const submit = (event: FormEvent, close: () => void) => {
    event.preventDefault();
    if (change.isPending) return;
    change.mutate({ password: value }, { onSuccess: close });
  };

  return (
    <Dialog
      label="Change password"
      openerClass={buttonClass.small}
      openerDisabled={db.state !== DatabaseRunning || !!db.activity}
      width="md"
      described
      initialFocus={input}
      onOpen={() => {
        setValue(generatePassword());
        change.reset();
      }}
    >
      {({ titleId, descriptionId, close }) => (
        <form onSubmit={(e) => submit(e, close)} className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Change the password of {db.name}?
          </h2>
          <div id={descriptionId} className="grid gap-2 text-meta">
            <p className="m-0">
              Apps using the old password stop connecting. Pantalan doesn't change their env vars:
              update them and redeploy each App.
            </p>
            <p className="m-0">
              Linked Apps:{" "}
              {linked === undefined
                ? "–"
                : linked.length === 0
                  ? "none"
                  : linked.map((a) => a.name).join(", ")}
            </p>
          </div>
          {other && <FormAlert>Couldn't change the password: {other}</FormAlert>}
          <Field label="New password" error={byField.password} hint="Letters and digits only.">
            {(c) => (
              <div className="flex gap-2">
                <input
                  {...c}
                  ref={input}
                  name="password"
                  value={value}
                  onChange={(e) => setValue(e.target.value)}
                  autoComplete="off"
                  spellCheck={false}
                  className={`${inputClass} font-mono`}
                />
                <Generate what="password" onClick={() => setValue(generatePassword())} />
              </div>
            )}
          </Field>
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button type="submit" disabled={change.isPending} className={buttonClass.primary}>
              {change.isPending && <Spinner />}
              {change.isPending ? "Changing…" : "Change password"}
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}
