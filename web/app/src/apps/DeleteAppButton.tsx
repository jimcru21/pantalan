import { useRef, useState, type FormEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router";
import { forgetApp, useDeleteApp } from "@/api/app-mutations";
import type { App } from "@/api/generated/httpapi";
import { Dialog } from "@/components/dialog";
import { Spinner } from "@/components/spinner";
import { buttonClass, Field, FormAlert, inputClass } from "@/components/form";
import { cn } from "@/lib/utils";

/**
 * The App page's Delete: a modal dialog that says what deleting removes
 * and makes the Admin type the App's name, exactly, before its button
 * works. Success lands on the Apps list. A refusal (a Deployment of the
 * App still running, say) shows in the dialog, which stays open.
 */
export function DeleteAppButton({ app, deployments }: { app: App; deployments?: number }) {
  const del = useDeleteApp(app.id);
  const client = useQueryClient();
  const navigate = useNavigate();
  const confirm = useRef<HTMLInputElement>(null);
  const [typed, setTyped] = useState("");
  const matches = typed === app.name;

  const submit = (event: FormEvent, close: () => void) => {
    event.preventDefault();
    if (!matches || del.isPending) return;
    del.mutate(undefined, {
      onSuccess: () => {
        close();
        void navigate(`/projects/${encodeURIComponent(app.project_id)}`, { replace: true });
        forgetApp(client, app.id);
      },
    });
  };

  return (
    <Dialog
      label="Delete"
      openerClass={buttonClass.dangerSmall}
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
            Delete {app.name}?
          </h2>
          <div id={descriptionId} className="grid gap-2 text-meta">
            <p className="m-0">Deleting the App removes, from this Node:</p>
            <ul className="m-0 grid list-disc gap-1 pl-5">
              <li>its container, so the App stops running,</li>
              <li>its images,</li>
              {app.domains.length > 0 && (
                <li>
                  its routes and Domains, so{" "}
                  <span className="font-mono">{app.domains.map((d) => d.hostname).join(", ")}</span>{" "}
                  {app.domains.length > 1 ? "are" : "is"} no longer served,
                </li>
              )}
              {app.volumes.length > 0 && (
                <li>
                  its {app.volumes.length > 1 ? "Volumes" : "Volume"}{" "}
                  <span className="font-mono">{app.volumes.map((v) => v.path).join(", ")}</span> and{" "}
                  {app.volumes.length > 1 ? "their" : "its"} files,
                </li>
              )}
              <li>its Deployment Logs,</li>
              <li>
                its Deployments
                {deployments !== undefined && ` (${deployments} in its history)`}, and its settings
                and env vars.
              </li>
            </ul>
            <p className="m-0 font-medium">This can't be undone.</p>
          </div>
          {del.error && (
            <FormAlert>
              Couldn't delete {app.name}: {del.error.message}
            </FormAlert>
          )}
          <Field label={`Type ${app.name} to confirm`}>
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
              className={cn(buttonClass.primary, "bg-destructive")}
            >
              {del.isPending && <Spinner />}
              {del.isPending ? "Deleting…" : "Delete App"}
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}
