import { useRef, useState, type FormEvent } from "react";
import { isRetryLater } from "@/api/client";
import { useChangePassword, useCurrentSession } from "@/api/sessions";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Spinner } from "@/components/spinner";
import { docs } from "@/lib/docs";
import { useSettingsDraft } from "@/settings/SettingsDraftGuard";
import { SettingsSection } from "@/settings/SettingsSection";
import { formatWait, useCountdown } from "@/use-countdown";

const empty = { currentPassword: "", newPassword: "", repeat: "" };

/**
 * The Password change: the Admin's current password and a new one of
 * their own, typed twice. Every other session is signed out; this one
 * stays.
 */
export function PasswordPanel() {
  const change = useChangePassword();
  const username = useCurrentSession().data?.username ?? "";
  const [values, setValues] = useState(empty);
  const [mismatch, setMismatch] = useState(false);
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(change.error, ["currentPassword", "newPassword"]);
  const [waitLeft, startWait] = useCountdown();
  // Throttled (429) or no hash slot (503): the wait, in place of the error.
  const refused = isRetryLater(change.error) ? change.error : undefined;
  useSettingsDraft("password", !!(values.currentPassword || values.newPassword || values.repeat));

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
      {
        onSuccess: () => setValues(empty),
        onError: (err) => {
          focusFieldOf(form.current, err);
          if (isRetryLater(err)) startWait(err.retryAfter ?? 5);
        },
      },
    );
  }

  const passwordInput =
    (name: keyof typeof empty, autoComplete: string) => (fieldProps: object) => (
      <input
        {...fieldProps}
        name={name}
        type="password"
        value={values[name]}
        onChange={(e) => {
          const next = { ...values, [name]: e.target.value };
          setValues(next);
          // Once flagged, the mismatch clears as soon as the two agree.
          if (mismatch && next.newPassword === next.repeat) setMismatch(false);
        }}
        // Says so on leaving the second field, not only on submit.
        onBlur={
          name === "repeat"
            ? () => setMismatch(!!values.repeat && values.repeat !== values.newPassword)
            : undefined
        }
        autoComplete={autoComplete}
        className={inputClass}
      />
    );

  return (
    <SettingsSection
      id="password"
      title="Password"
      description={<p>The Admin's password for signing in to the Dashboard.</p>}
      learn={{ href: docs.adminAccount, label: "Lost it? Reset it on the server" }}
    >
      <form ref={form} noValidate onSubmit={submit} className="grid gap-3 px-4 py-3">
        {refused
          ? waitLeft > 0 && (
              <FormAlert>
                {refused.status === 429
                  ? "Too many attempts."
                  : "The Node is busy checking other passwords."}{" "}
                Try again in {formatWait(waitLeft)}.
              </FormAlert>
            )
          : other && <FormAlert>{other}</FormAlert>}
        {/* For password managers: the account the new password belongs to. */}
        <input
          type="text"
          name="username"
          autoComplete="username"
          value={username}
          hidden
          readOnly
        />
        <Field label="Current password" error={byField.currentPassword}>
          {passwordInput("currentPassword", "current-password")}
        </Field>
        <Field
          label="New password"
          error={byField.newPassword}
          hint="15 to 256 characters, any kind. Every other session is signed out."
        >
          {passwordInput("newPassword", "new-password")}
        </Field>
        <Field
          label="New password again"
          error={mismatch ? "The new passwords don't match." : undefined}
        >
          {passwordInput("repeat", "new-password")}
        </Field>
        <div className="flex flex-wrap items-center gap-3">
          <button
            type="submit"
            disabled={change.isPending || waitLeft > 0}
            className={buttonClass.primary}
          >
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
    </SettingsSection>
  );
}
