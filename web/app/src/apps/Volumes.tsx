import { useRef, useState, type FormEvent } from "react";
import { HardDrive, Pencil, Trash2 } from "lucide-react";
import type { Volume } from "@/api/generated/domain";
import type { App } from "@/api/generated/httpapi";
import { useAddVolume, useRemoveVolume, useUpdateVolume, useVolumes } from "@/api/volumes";
import { Dialog } from "@/components/dialog";
import { Alert, Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { formatBytes } from "@/lib/format";
import { cn } from "@/lib/utils";

const pathHint = "An absolute path in the App's container, such as /data.";

/**
 * An App's Volumes, oldest first: each path with the storage it uses,
 * Edit and Remove, or, once removed, Undo until the next Deployment
 * deletes its files; then a form to add one. Every change takes effect
 * on the next Deployment, which the panel says, along with what else an
 * Admin needs to know about Volumes.
 */
export function VolumesPanel({ app }: { app: App }) {
  const add = useAddVolume(app.id);
  const update = useUpdateVolume(app.id);
  const used = useVolumes(app.id).data;
  const [path, setPath] = useState("");
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(add.error, ["path"]);

  function submit(event: FormEvent) {
    event.preventDefault();
    add.mutate(
      { path },
      { onSuccess: () => setPath(""), onError: (err) => focusFieldOf(form.current, err) },
    );
  }

  return (
    <Panel title="Volumes">
      <div className="grid gap-1 border-b px-4 py-3 text-meta text-muted-foreground">
        <p className="m-0">
          A Volume keeps the files the App writes at its path across Deployments, restarts and
          rollbacks. Changes apply on the next Deployment.
        </p>
        <p className="m-0">
          While a Deployment swaps containers, the old and the new one share each Volume for a
          moment. An empty Volume starts with the image's files at its path; later Deployments don't
          refresh them. Volumes are not backed up.
        </p>
      </div>
      {app.volumes.length > 0 ? (
        <ul aria-label="Volumes" className="m-0 grid list-none gap-2 p-4">
          {app.volumes.map((v) => {
            const bytes = used?.find((u) => u.id === v.id)?.storage_used;
            const undoing = update.isPending && update.variables.id === v.id;
            return (
              <li
                key={v.id}
                className={cn(
                  "flex min-h-12 flex-wrap items-center gap-x-3 rounded-md border bg-card py-1 pr-1.5 pl-4",
                  v.removed && "text-muted-foreground",
                )}
              >
                <HardDrive aria-hidden className="size-4.5 shrink-0" />
                <span
                  className={cn("min-w-0 flex-1 truncate font-mono", v.removed && "line-through")}
                >
                  {v.path}
                </span>
                <span className="text-meta text-muted-foreground">
                  {bytes === undefined ? "–" : formatBytes(bytes)}
                </span>
                {v.removed ? (
                  <>
                    <span className="text-meta">Removed: deleted on the next Deployment</span>
                    <button
                      type="button"
                      aria-label={`Undo removing ${v.path}`}
                      disabled={update.isPending}
                      onClick={() => update.mutate({ id: v.id, removed: false })}
                      className={buttonClass.small}
                    >
                      {undoing && <Spinner />}
                      Undo
                    </button>
                  </>
                ) : (
                  <>
                    <EditVolumeButton appId={app.id} volume={v} />
                    <RemoveVolumeButton appId={app.id} volume={v} />
                  </>
                )}
              </li>
            );
          })}
        </ul>
      ) : (
        <p className="m-0 px-4 py-3 text-muted-foreground">
          No Volumes: files the App writes are lost on its next Deployment.
        </p>
      )}
      {update.error && <Alert>Couldn't undo the removal: {update.error.message}</Alert>}
      <form ref={form} noValidate onSubmit={submit} className="grid gap-3 border-t px-4 py-3">
        {other && <FormAlert>{other}</FormAlert>}
        <div className="flex flex-wrap items-start gap-3">
          <Field label="Path" error={byField.path} hint={pathHint}>
            {(c) => (
              <input
                {...c}
                name="path"
                value={path}
                onChange={(e) => setPath(e.target.value)}
                placeholder="/data"
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                className={cn(inputClass, "font-mono")}
              />
            )}
          </Field>
          <button
            type="submit"
            disabled={add.isPending}
            className={cn(buttonClass.primary, "mt-6")}
          >
            {add.isPending && <Spinner />}
            Add Volume
          </button>
        </div>
      </form>
    </Panel>
  );
}

// Moves a Volume to another path; its files go with it on the next Deployment.
function EditVolumeButton({ appId, volume }: { appId: string; volume: Volume }) {
  const update = useUpdateVolume(appId);
  const [path, setPath] = useState(volume.path);
  const input = useRef<HTMLInputElement>(null);
  const { byField, other } = errorsFor(update.error, ["path"]);
  const submit = (event: FormEvent, close: () => void) => {
    event.preventDefault();
    update.mutate({ id: volume.id, path }, { onSuccess: close });
  };
  return (
    <Dialog
      label={<Pencil aria-label={`Edit ${volume.path}`} className="size-4" />}
      openerClass={buttonClass.icon}
      openerTitle="Edit"
      width="sm"
      lazy
      initialFocus={input}
      onOpen={() => {
        setPath(volume.path);
        update.reset();
      }}
    >
      {({ titleId, close }) => (
        <form noValidate onSubmit={(e) => submit(e, close)} className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Edit {volume.path}
          </h2>
          {other && <FormAlert>{other}</FormAlert>}
          <Field
            label="Path"
            error={byField.path}
            hint={`${pathHint} Its files move with it on the next Deployment.`}
          >
            {(c) => (
              <input
                {...c}
                ref={input}
                name="path"
                value={path}
                onChange={(e) => setPath(e.target.value)}
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                className={cn(inputClass, "font-mono")}
              />
            )}
          </Field>
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button type="submit" disabled={update.isPending} className={buttonClass.primary}>
              {update.isPending && <Spinner />}
              {update.isPending ? "Saving…" : "Save"}
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

function RemoveVolumeButton({ appId, volume }: { appId: string; volume: Volume }) {
  const remove = useRemoveVolume(appId);
  const cancel = useRef<HTMLButtonElement>(null);
  return (
    <Dialog
      label={<Trash2 aria-label={`Remove ${volume.path}`} className="size-4" />}
      openerClass={cn(buttonClass.icon, "hover:text-destructive")}
      openerTitle="Remove"
      width="sm"
      described
      lazy
      onOpen={() => remove.reset()}
      initialFocus={cancel}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Remove {volume.path}?
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            The next Deployment doesn't mount it, and once that Deployment is live its files are
            deleted for good. Until then you can undo the removal.
          </p>
          {remove.error && (
            <FormAlert>
              Couldn't remove {volume.path}: {remove.error.message}
            </FormAlert>
          )}
          <div className="flex justify-end gap-2">
            <button ref={cancel} type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              disabled={remove.isPending}
              onClick={() => remove.mutate(volume.id, { onSuccess: close })}
              className={cn(buttonClass.primary, "bg-destructive")}
            >
              {remove.isPending && <Spinner />}
              {remove.isPending ? "Removing…" : "Remove Volume"}
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}
