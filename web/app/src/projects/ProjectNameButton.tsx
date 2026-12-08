import { useId, useRef, useState, type FormEvent } from "react";
import type { UseMutationResult } from "@tanstack/react-query";
import type { Project } from "@/api/generated/domain";
import { buttonClass, errorsFor, Field, FormAlert, inputClass } from "@/components/form";

/**
 * A button that opens a dialog asking for a Project's name: New Project
 * and Rename. `save` sends the name; a refusal shows beside the name (a
 * clash) or above it, and the dialog stays open with what was typed. A
 * native <dialog>, like DeleteAppButton's, so no <style> is injected.
 */
export function ProjectNameButton({
  label,
  title,
  submitLabel,
  initial = "",
  primary,
  save,
  onSaved,
}: {
  label: string;
  title: string;
  submitLabel: string;
  initial?: string;
  primary?: boolean;
  save: UseMutationResult<Project, Error, string>;
  onSaved?: (project: Project) => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const [name, setName] = useState(initial);
  const titleId = useId();
  const { byField, other } = errorsFor(save.error, ["name"] as const);

  const open = () => {
    setName(initial);
    save.reset();
    dialog.current?.showModal();
    input.current?.focus();
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (save.isPending) return;
    save.mutate(name, {
      onSuccess: (project) => {
        dialog.current?.close();
        onSaved?.(project);
      },
      onError: () => input.current?.focus(),
    });
  };

  return (
    <>
      <button
        ref={opener}
        type="button"
        onClick={open}
        className={primary ? buttonClass.primary : buttonClass.secondary}
      >
        {label}
      </button>
      <dialog
        ref={dialog}
        aria-labelledby={titleId}
        onClose={() => opener.current?.focus()}
        className="m-auto w-[min(28rem,calc(100vw-2rem))] rounded-lg border bg-card p-0 text-foreground shadow-lg backdrop:bg-black/40"
      >
        <form onSubmit={submit} noValidate className="grid gap-4 p-5">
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
                value={name}
                onChange={(e) => setName(e.target.value)}
                autoComplete="off"
                className={inputClass}
              />
            )}
          </Field>
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => dialog.current?.close()}
              className={buttonClass.secondary}
            >
              Cancel
            </button>
            <button type="submit" disabled={save.isPending} className={buttonClass.primary}>
              {submitLabel}
            </button>
          </div>
        </form>
      </dialog>
    </>
  );
}
