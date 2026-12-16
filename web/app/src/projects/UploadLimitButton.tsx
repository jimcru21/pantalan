import { useRef, useState, type FormEvent } from "react";
import { MaxUploadLimitMB, MinUploadLimitMB, type Project } from "@/api/generated/domain";
import { useSetUploadLimit } from "@/api/projects";
import { Dialog } from "@/components/dialog";
import { buttonClass, errorsFor, Field, FormAlert, inputClass } from "@/components/form";
import { Spinner } from "@/components/spinner";

/**
 * The Project's Upload limit on a button that opens a dialog to change
 * it. A refusal shows beside the limit, and the dialog stays open.
 */
export function UploadLimitButton({ project }: { project: Project }) {
  const save = useSetUploadLimit(project.id, project.name);
  const input = useRef<HTMLInputElement>(null);
  const [limit, setLimit] = useState(String(project.upload_limit_mb));
  const { byField, other } = errorsFor(save.error, ["upload_limit_mb"] as const);

  const submit = (event: FormEvent, close: () => void) => {
    event.preventDefault();
    if (save.isPending) return;
    save.mutate(Number(limit), { onSuccess: close, onError: () => input.current?.focus() });
  };

  return (
    <Dialog
      label={`Upload limit: ${project.upload_limit_mb} MB`}
      openerClass={buttonClass.secondary}
      width="sm"
      initialFocus={input}
      onOpen={() => {
        setLimit(String(project.upload_limit_mb));
        save.reset();
      }}
    >
      {({ titleId, close }) => (
        <form onSubmit={(e) => submit(e, close)} noValidate className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Upload limit of {project.name}
          </h2>
          {other && <FormAlert>{other}</FormAlert>}
          <Field
            label="Upload limit (MB)"
            hint={`The largest file phpMyAdmin takes. From ${MinUploadLimitMB} to ${MaxUploadLimitMB} MB.`}
            error={byField.upload_limit_mb}
          >
            {(c) => (
              <input
                {...c}
                ref={input}
                name="upload_limit_mb"
                type="number"
                min={MinUploadLimitMB}
                max={MaxUploadLimitMB}
                value={limit}
                onChange={(e) => setLimit(e.target.value)}
                className={inputClass}
              />
            )}
          </Field>
          <p className="m-0 text-meta text-muted-foreground">
            Saving closes this Project's phpMyAdmin if it is open.
          </p>
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button type="submit" disabled={save.isPending} className={buttonClass.primary}>
              {save.isPending && <Spinner />}
              Save
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}
