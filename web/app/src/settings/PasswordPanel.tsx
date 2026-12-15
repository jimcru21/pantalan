import { useRef, useState, type FormEvent } from "react";
import { useChangePassword } from "@/api/sessions";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Panel } from "@/components/panel";
import { Spinner } from "@/components/spinner";

const empty = { currentPassword: "", newPassword: "", repeat: "" };

/**
 * The Password change: the Admin's current password and a new one of
 * their own, typed twice. Every other session is signed out; this one
 * stays.
 */
export function PasswordPanel() {
  const change = useChangePassword();
  const [values, setValues] = useState(empty);
  const [mismatch, setMismatch] = useState(false);
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(change.error, ["currentPassword", "newPassword"]);

  function submit(event: FormEvent) {
    event.preventDefault();
    change.reset();
    if (values.newPassword !== values.repeat) {
      setMismatch(true);
      (form.current?.elements.namedItem("repeat") as HTMLElement | null)?.focus();
      return;
    }
    setMismatch(false);
    change.mutate(
      { currentPassword: values.currentPassword, newPassword: values.newPassword },
      { onSuccess: () => setValues(empty), onError: (err) => focusFieldOf(form.current, err) },
    );
  }

  const input = (name: keyof typeof empty, autoComplete: string) => (c: object) => (
    <input
      {...c}
      name={name}
      type="password"
      value={values[name]}
      onChange={(e) => setValues((v) => ({ ...v, [name]: e.target.value }))}
      autoComplete={autoComplete}
      className={inputClass}
    />
  );

  return (
    <Panel title="Password">
      <form ref={form} noValidate onSubmit={submit} className="grid gap-3 px-4 py-3">
        {other && <FormAlert>{other}</FormAlert>}
        {/* For password managers: the account the new password belongs to. */}
        <input type="text" name="username" autoComplete="username" hidden readOnly />
        <Field label="Current password" error={byField.currentPassword}>
          {input("currentPassword", "current-password")}
        </Field>
        <Field
          label="New password"
          error={byField.newPassword}
          hint="15 to 256 characters, any kind. Every other session is signed out."
        >
          {input("newPassword", "new-password")}
        </Field>
        <Field
          label="New password again"
          error={mismatch ? "The new passwords don't match." : undefined}
        >
          {input("repeat", "new-password")}
        </Field>
        <div className="flex flex-wrap items-center gap-3">
          <button type="submit" disabled={change.isPending} className={buttonClass.primary}>
            {change.isPending && <Spinner />}
            Change password
          </button>
          {change.isSuccess && (
            <p role="status" className="m-0 text-meta text-muted-foreground">
              Password changed. Every other session was signed out.
            </p>
          )}
        </div>
      </form>
    </Panel>
  );
}
