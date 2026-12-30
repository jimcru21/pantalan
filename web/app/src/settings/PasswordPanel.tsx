import { useId, useRef, useState, type FormEvent } from "react";
import { Eye, EyeOff } from "lucide-react";
import { isRetryLater } from "@/api/client";
import type { CurrentSession } from "@/api/generated/httpapi";
import { changePassword } from "@/api/sessions";
import { useAuthAction } from "@/api/use-auth-action";
import { AuthCodeField, AuthWait } from "@/components/authenticator";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
  type FieldControl,
} from "@/components/form";
import { Spinner } from "@/components/spinner";
import { docs } from "@/lib/docs";
import { useSettingsDraft } from "@/settings/SettingsDraftGuard";
import { SettingsSection } from "@/settings/SettingsSection";

const empty = { currentPassword: "", newPassword: "", repeat: "" };
const minPasswordLength = 15;
const maxPasswordLength = 256;

function checkPasswordLength(password: string) {
  // Match Go's UTF-8 rune count, not the browser's UTF-16 code units.
  let length = 0;
  for (let cursor = 0; cursor < password.length; cursor++, length++) {
    if (password.codePointAt(cursor)! > 0xffff) cursor++;
    if (length === maxPasswordLength) return `Use at most ${maxPasswordLength} characters.`;
  }
  if (length < minPasswordLength) return `Use at least ${minPasswordLength} characters.`;
}

/**
 * The Password change: the Admin's current password and a new one of
 * their own, typed twice. Every other session is signed out; this one
 * stays.
 */
export function PasswordPanel({ session }: { session: CurrentSession | undefined }) {
  const change = useAuthAction();
  const [values, setValues] = useState(empty);
  const [showLengthError, setShowLengthError] = useState(false);
  const [visible, setVisible] = useState<keyof typeof empty | null>(null);
  const consequenceId = useId();
  const [mismatch, setMismatch] = useState(false);
  const [changed, setChanged] = useState(false);
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(change.error, [
    "currentPassword",
    "newPassword",
    "currentCode",
  ]);
  const refused = isRetryLater(change.error);
  useSettingsDraft("password", !!(values.currentPassword || values.newPassword || values.repeat));

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (change.pending || change.wait > 0) return;
    change.clearError();
    setChanged(false);
    if (checkPasswordLength(values.newPassword)) {
      setShowLengthError(true);
      form.current?.querySelector<HTMLInputElement>('[name="newPassword"]')?.focus();
      return;
    }
    if (values.newPassword !== values.repeat) {
      setMismatch(true);
      (form.current?.elements.namedItem("repeat") as HTMLElement | null)?.focus();
      return;
    }
    setMismatch(false);
    const currentCode = String(new FormData(event.currentTarget).get("currentCode") ?? "");
    change.run(
      (signal) =>
        changePassword(
          { currentPassword: values.currentPassword, newPassword: values.newPassword, currentCode },
          signal,
        ),
      () => {
        setValues(empty);
        setShowLengthError(false);
        setVisible(null);
        form.current?.reset();
        setChanged(true);
      },
      (err) => focusFieldOf(form.current, err),
    );
  }

  const passwordInput =
    (name: keyof typeof empty, autoComplete: string, label: string) => (field: FieldControl) => {
      const shown = visible === name;
      const Icon = shown ? EyeOff : Eye;
      return (
        <div className="relative">
          <input
            {...field}
            name={name}
            type={shown ? "text" : "password"}
            value={values[name]}
            onChange={(e) => {
              const next = { ...values, [name]: e.target.value };
              setValues(next);
              if (mismatch && next.newPassword === next.repeat) setMismatch(false);
            }}
            onBlur={() => {
              if (name === "newPassword" && values.newPassword) setShowLengthError(true);
              if (name === "repeat")
                setMismatch(!!values.repeat && values.repeat !== values.newPassword);
            }}
            autoComplete={autoComplete}
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            className={`${inputClass} pe-11`}
            data-agent-secret=""
            required
          />
          <button
            type="button"
            onClick={() => setVisible(shown ? null : name)}
            aria-label={`${shown ? "Hide" : "Show"} ${label}`}
            aria-controls={field.id}
            className={`${buttonClass.icon} absolute end-1 top-1/2 -translate-y-1/2`}
          >
            <Icon aria-hidden className="size-4" />
          </button>
        </div>
      );
    };

  return (
    <SettingsSection
      id="password"
      title="Password"
      description={<p>The Admin's password for signing in to the Dashboard.</p>}
      learn={{ href: docs.adminAccount, label: "Lost it? Reset it on the server" }}
    >
      <form
        ref={form}
        method="post"
        onSubmit={submit}
        className="grid gap-3 px-4 py-3"
        data-sentry-block=""
      >
        {refused ? (
          <AuthWait error={change.error} wait={change.wait} />
        ) : (
          other && <FormAlert>{other}</FormAlert>
        )}
        {/* For password managers: the account the new password belongs to. */}
        <input
          type="text"
          name="username"
          autoComplete="username"
          value={session?.username ?? ""}
          hidden
          readOnly
        />
        <Field label="Current password" error={byField.currentPassword}>
          {passwordInput("currentPassword", "current-password", "current password")}
        </Field>
        {session?.authenticator_enabled && (
          <AuthCodeField
            label="Current authenticator code"
            name="currentCode"
            error={byField.currentCode}
          />
        )}
        <Field
          label="New password"
          error={
            (showLengthError && values.newPassword && checkPasswordLength(values.newPassword)) ||
            byField.newPassword
          }
          hint={`${minPasswordLength} to ${maxPasswordLength} characters, any kind.`}
        >
          {passwordInput("newPassword", "new-password", "new password")}
        </Field>
        <Field
          label="New password again"
          error={mismatch ? "The new passwords don't match." : undefined}
        >
          {passwordInput("repeat", "new-password", "new password confirmation")}
        </Field>
        <p id={consequenceId} className="m-0 text-meta text-muted-foreground">
          This browser stays signed in. All other Dashboard sessions will be signed out.
        </p>
        <div className="flex flex-wrap items-center gap-3">
          <button
            type="submit"
            aria-describedby={consequenceId}
            disabled={!session || change.pending || change.wait > 0}
            className={buttonClass.primary}
          >
            {change.pending && <Spinner />}
            Change password
          </button>
          {changed && (
            <p role="status" className="m-0 text-meta text-muted-foreground">
              Password changed. Every other session was signed out.
            </p>
          )}
        </div>
      </form>
    </SettingsSection>
  );
}
