import { useRef, useState, type FormEvent, type ReactNode } from "react";
import type { UseMutationResult } from "@tanstack/react-query";
import { Dialog } from "@/components/dialog";
import { Spinner } from "@/components/spinner";
import { buttonClass, errorsFor, Field, FormAlert, inputClass } from "@/components/form";

/**
 * A button that opens a dialog asking for a name: New Project, and
 * Rename for a Project or a Node. `save` sends the name; a refusal shows
 * beside the name (a clash) or above it, and the dialog stays open with
 * what was typed. `children` are more fields, after the name. */
export function NameButton<T>({
  label,
  title,
  submitLabel,
  initial = "",
  primary,
  save,
  onSaved,
  children,
}: {
  label: string;
  title: string;
  submitLabel: string;
  initial?: string;
  primary?: boolean;
  // Only what it uses, so a caller can send the name inside a larger body.
  save: Pick<UseMutationResult<T, Error, string>, "error" | "isPending" | "reset"> & {
    mutate: (name: string, opts: { onSuccess: (saved: T) => void; onError: () => void }) => void;
  };
  onSaved?: (saved: T) => void;
  children?: ReactNode;
}) {
  const input = useRef<HTMLInputElement>(null);
  const [name, setName] = useState(initial);
  const { byField, other } = errorsFor(save.error, ["name"] as const);

  const submit = (event: FormEvent, close: () => void) => {
    event.preventDefault();
    if (save.isPending || !name.trim()) return;
    save.mutate(name, {
      onSuccess: (saved) => {
        close();
        onSaved?.(saved);
      },
      onError: () => input.current?.focus(),
    });
  };

  return (
    <Dialog
      label={label}
      openerClass={primary ? buttonClass.primary : buttonClass.secondary}
      width="sm"
      initialFocus={input}
      onOpen={() => {
        setName(initial);
        save.reset();
      }}
    >
      {({ titleId, close }) => (
        <form onSubmit={(e) => submit(e, close)} noValidate className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            {title}
          </h2>
          {other && <FormAlert>{other}</FormAlert>}
          <Field label="Name" error={byField.name}>
            {(c) => (
              <input
                {...c}
                ref={input}
                name="name"
                required
                value={name}
                onChange={(e) => setName(e.target.value)}
                autoComplete="off"
                className={inputClass}
              />
            )}
          </Field>
          {children}
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="submit"
              disabled={save.isPending || !name.trim()}
              className={buttonClass.primary}
            >
              {save.isPending && <Spinner />}
              {submitLabel}
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}
