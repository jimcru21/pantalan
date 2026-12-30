import { useMemo, useState, type FormEvent, type ReactNode } from "react";
import qrcode from "qrcode-generator";
import { ApiError, isRetryLater } from "@/api/client";
import type { AuthenticatorSetupResponse } from "@/api/generated/httpapi";
import { CopyButton } from "@/components/copy-button";
import { buttonClass, Field, FormAlert, inputClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { formatWait } from "@/use-countdown";

export function AuthCodeField({
  label = "Authenticator code",
  name = "code",
  sixDigits = true,
  autoFocus,
  disabled,
  error,
}: {
  label?: string;
  name?: string;
  sixDigits?: boolean;
  autoFocus?: boolean;
  disabled?: boolean;
  error?: string;
}) {
  return (
    <Field
      label={label}
      error={error}
      hint={sixDigits && "Enter the six digits from your authenticator app."}
    >
      {(control) => (
        <input
          {...control}
          className={`${inputClass} font-mono text-code`}
          name={name}
          type={sixDigits ? "text" : "password"}
          autoComplete={sixDigits ? "one-time-code" : "off"}
          inputMode={sixDigits ? "numeric" : undefined}
          pattern={sixDigits ? "[0-9]{6}" : undefined}
          maxLength={sixDigits ? 6 : undefined}
          spellCheck={false}
          autoFocus={autoFocus}
          disabled={disabled}
          data-agent-secret=""
          required
        />
      )}
    </Field>
  );
}

export function AuthWait({
  error,
  wait,
  children,
}: {
  error?: Error;
  wait: number;
  children?: ReactNode;
}) {
  if (!isRetryLater(error) || !wait) return null;
  return (
    <FormAlert>
      {error.status === 429 ? "Too many attempts." : "The Node is busy checking other passwords."}{" "}
      Try again in {formatWait(wait)}
      {children ?? "."}
    </FormAlert>
  );
}

export function authFieldError(error: Error | undefined, field: string) {
  return error instanceof ApiError && error.field === field ? error.message : undefined;
}

export function AuthenticatorKey({ setup }: { setup: AuthenticatorSetupResponse }) {
  const { size, path } = useMemo(() => {
    const qr = qrcode(0, "M");
    qr.addData(setup.otpauth_uri);
    qr.make();
    const size = qr.getModuleCount();
    let path = "";
    for (let y = 0; y < size; y++) {
      for (let x = 0; x < size; x++) {
        if (qr.isDark(y, x)) path += `M${x} ${y}h1v1h-1z`;
      }
    }
    return { size, path };
  }, [setup.otpauth_uri]);

  return (
    <div className="grid gap-3" data-agent-hidden="" data-sentry-block="">
      <p className="text-meta">
        Scan the QR code in your authenticator app, or enter the manual key.
      </p>
      <svg
        role="img"
        aria-label="Authenticator setup QR code"
        viewBox={`-4 -4 ${size + 8} ${size + 8}`}
        className="aspect-square w-44 max-w-full"
        shapeRendering="crispEdges"
      >
        <rect x="-4" y="-4" width={size + 8} height={size + 8} fill="white" />
        <path d={path} fill="black" />
      </svg>
      <div className="grid gap-1">
        <p className="text-meta font-medium">Manual setup key</p>
        <div className="flex min-w-0 items-center gap-1">
          <code className="font-mono text-code wrap-anywhere">{setup.secret}</code>
          <CopyButton text={setup.secret} label="manual setup key" />
        </div>
      </div>
    </div>
  );
}

export function RecoveryCodes({
  codes,
  disabled,
  pending,
  submitLabel = "Confirm safekeeping",
  onSaved,
}: {
  codes: string[];
  disabled: boolean;
  pending: boolean;
  submitLabel?: string;
  onSaved: () => void;
}) {
  const [saved, setSaved] = useState(false);
  const text = codes.join("\n") + "\n";

  function download() {
    const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
    const link = document.createElement("a");
    link.href = url;
    link.download = "pantalan-sign-in-recovery-codes.txt";
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 0);
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    if (saved && !disabled) onSaved();
  }

  return (
    <form method="post" className="grid gap-3" onSubmit={submit}>
      <h2 className="font-semibold" tabIndex={-1} ref={focusHeading}>
        Save your sign-in recovery codes
      </h2>
      <p className="text-meta">
        These codes won’t be shown again. Keep them somewhere safe, separate from your
        authenticator. Each code can be used once with your password to replace a lost
        authenticator.
      </p>
      <div className="grid gap-2" data-agent-hidden="" data-sentry-block="">
        <ul
          aria-label="Sign-in recovery codes"
          className="grid gap-1 rounded-sm border p-3 font-mono text-code wrap-anywhere"
        >
          {codes.map((code) => (
            <li key={code}>{code}</li>
          ))}
        </ul>
        <div className="flex flex-wrap items-center gap-2">
          <CopyButton text={text} label="sign-in recovery codes" />
          <button type="button" className={buttonClass.small} onClick={download}>
            Download codes
          </button>
        </div>
      </div>
      <label className="flex items-start gap-2 text-meta">
        <input
          type="checkbox"
          required
          checked={saved}
          onChange={(event) => setSaved(event.target.checked)}
        />
        I saved my sign-in recovery codes somewhere safe.
      </label>
      <button
        type="submit"
        disabled={disabled || !saved}
        className={buttonClass.primary}
        data-agent-confirm="Confirms you have saved the sign-in recovery codes."
      >
        {pending && <Spinner />}
        {submitLabel}
      </button>
    </form>
  );
}

function focusHeading(heading: HTMLHeadingElement | null) {
  heading?.focus();
}
