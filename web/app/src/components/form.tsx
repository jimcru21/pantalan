// Form building blocks, and the field-error pattern: the API names the
// body field an error is about (ApiError.field, from ErrorResponse), the
// form shows the message beside that field, marks it invalid and focuses
// it, and keeps every value typed. An error that names no field the form
// has goes in a FormAlert above it.
import { useId, type ReactNode } from "react";
import { ApiError } from "@/api/client";
import { cn } from "@/lib/utils";

const control =
  "w-full rounded-sm border border-input bg-card px-2.75 py-2.25 outline-none focus:border-primary focus:ring-3 focus:ring-ring/30 placeholder:text-muted-foreground aria-invalid:border-destructive aria-invalid:focus:ring-destructive-soft";

/** Classes for a text <input> (or <select>) inside a Field. */
export const inputClass = control;

// A button's keyboard focus: an outline clear of its edge, in the ring colour, so it shows on any fill.
export const focusRing =
  // outline-solid: outline-hidden sets --tw-outline-style to none, which outline-2 alone would reuse.
  "outline-hidden focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring";

export const buttonClass = {
  primary: `inline-flex cursor-pointer items-center justify-center gap-2 rounded-sm border border-transparent bg-primary px-3.5 py-2 font-semibold text-primary-foreground no-underline transition-[filter] duration-(--duration-hover) enabled:hover:brightness-110 disabled:cursor-default disabled:opacity-70 ${focusRing}`,
  secondary: `inline-flex cursor-pointer items-center justify-center gap-2 rounded-sm border bg-card px-3.5 py-2 font-medium text-foreground no-underline enabled:hover:bg-secondary disabled:cursor-default disabled:opacity-60 ${focusRing}`,
  /** For what takes something down or away (Stop, Delete): red, so it never reads as Restart or Rename. */
  danger: `inline-flex cursor-pointer items-center justify-center gap-2 rounded-sm border border-destructive/40 bg-card px-3.5 py-2 font-medium text-destructive no-underline enabled:hover:bg-destructive-soft disabled:cursor-default disabled:opacity-60 ${focusRing}`,
  dangerSmall: `inline-flex cursor-pointer items-center justify-center gap-1.5 rounded-sm border border-destructive/40 bg-card px-2.5 py-1 text-meta font-medium text-destructive no-underline enabled:hover:bg-destructive-soft disabled:cursor-default disabled:opacity-60 ${focusRing}`,
  /** The confirm button of a dialog that stops or deletes: solid red, its last step. The opener is `danger`. */
  dangerConfirm: `inline-flex cursor-pointer items-center justify-center gap-2 rounded-sm border border-transparent bg-destructive px-3.5 py-2 font-semibold text-primary-foreground no-underline transition-[filter] duration-(--duration-hover) enabled:hover:brightness-110 disabled:cursor-default disabled:opacity-70 ${focusRing}`,
  small: `inline-flex cursor-pointer items-center justify-center gap-1.5 rounded-sm border bg-card px-2.5 py-1 text-meta font-medium text-foreground no-underline enabled:hover:bg-secondary disabled:cursor-default disabled:opacity-60 ${focusRing}`,
  icon: `grid size-8 shrink-0 cursor-pointer place-items-center rounded-sm text-muted-foreground hover:bg-foreground/5 hover:text-foreground disabled:cursor-default disabled:opacity-60 ${focusRing}`,
};

/** What a Field hands its control: spread it onto the <input> or <select>. */
export type FieldControl = {
  id: string;
  "aria-invalid"?: true;
  "aria-describedby"?: string;
};

/**
 * A labelled control with an optional hint and error message beside it.
 * The control is a render prop so it gets the ids that tie the label, the
 * hint and the error to it:
 *
 *   <Field label="Domain" error={errors.domain}>
 *     {(c) => <input {...c} name="domain" className={inputClass} ... />}
 *   </Field>
 */
export function Field({
  label,
  hint,
  error,
  children,
}: {
  label: string;
  hint?: ReactNode;
  error?: string;
  children: (control: FieldControl) => ReactNode;
}) {
  const id = useId();
  const errorId = `${id}-error`;
  const hintId = `${id}-hint`;
  const describedBy = [error && errorId, hint && hintId].filter(Boolean).join(" ");
  return (
    <div className="grid content-start gap-1.5">
      <label htmlFor={id} className="text-meta font-medium">
        {label}
      </label>
      {children({
        id,
        "aria-invalid": error ? true : undefined,
        "aria-describedby": describedBy || undefined,
      })}
      {error && (
        <p id={errorId} className="m-0 text-meta text-destructive">
          {error}
        </p>
      )}
      {hint && (
        <p id={hintId} className="m-0 text-xs text-muted-foreground">
          {hint}
        </p>
      )}
    </div>
  );
}

/** A refusal that no one field explains, shown above the form. */
export function FormAlert({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div
      role="alert"
      className={cn(
        "rounded-sm bg-destructive-soft px-3 py-2.5 text-meta text-destructive",
        className,
      )}
    >
      {children}
    </div>
  );
}

/**
 * Splits a failed submit's error between the form's fields: `byField`
 * holds the message of an error about one of `fields`, `other` the message
 * of any other error.
 */
export function errorsFor<F extends string>(
  error: unknown,
  fields: readonly F[],
): { byField: Partial<Record<F, string>>; other?: string } {
  if (!error) return { byField: {} };
  const field = fieldOf(error, fields);
  if (field)
    return { byField: { [field]: (error as Error).message } as Partial<Record<F, string>> };
  return { byField: {}, other: error instanceof Error ? error.message : String(error) };
}

/** Focuses the control (by its `name`) that a failed submit's error is about. */
export function focusFieldOf(form: HTMLFormElement | null, error: unknown): void {
  if (!(error instanceof ApiError) || !error.field || !form) return;
  const control = form.elements.namedItem(error.field);
  if (control instanceof HTMLElement) control.focus();
}

function fieldOf<F extends string>(error: unknown, fields: readonly F[]): F | undefined {
  if (!(error instanceof ApiError) || !error.field) return undefined;
  return fields.find((f) => f === error.field);
}
