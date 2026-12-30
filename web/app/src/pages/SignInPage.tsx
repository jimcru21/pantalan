import { useState, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Lock } from "lucide-react";
import { useLocation, useNavigate, useNavigation } from "react-router";
import { ApiError, isRetryLater } from "@/api/client";
import type { AuthenticatorSetupResponse } from "@/api/generated/httpapi";
import { AdminAuthEnrollment, AdminAuthRecovery, AdminAuthTOTP } from "@/api/generated/service";
import {
  authorizeSetup,
  confirmAuthenticator,
  fetchLoginInfo,
  signIn,
  verifyAuthenticator,
} from "@/api/sessions";
import { useAuthAction } from "@/api/use-auth-action";
import {
  AuthCodeField,
  authFieldError,
  AuthenticatorKey,
  AuthWait,
  RecoveryCodes,
} from "@/components/authenticator";
import { buttonClass, focusFieldOf, focusRing, FormAlert, inputClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { returnPath } from "@/lib/return-to";
import { useTheme } from "@/use-theme";
import favicon from "@/favicon.svg";

/**
 * The sign-in screen: which Node this is, the username and password form
 * (or, with no Admin yet, the command that creates one), and the
 * certificate fingerprint hint.
 */
export function SignInPage() {
  // Without login-info the form still shows, only without the Node's name:
  // don't hold it back for retries.
  const info = useQuery({ queryKey: ["login-info"], queryFn: fetchLoginInfo, retry: false });
  // The Admin can also be deleted between loading the screen and signing in.
  const [adminGone, setAdminGone] = useState(false);
  const noAdmin = info.data?.admin_exists === false || adminGone;

  return (
    <main className="grid min-h-dvh place-items-center px-4 py-6">
      <div className="grid w-full max-w-sm gap-3">
        <div className="flex items-center justify-between gap-3 rounded-lg border bg-card py-1 ps-4 pe-1">
          <div className="flex items-center gap-2.5 font-extrabold">
            <img src={favicon} alt="" className="size-8 flex-none" />
            Pantalan
          </div>
          <ThemeToggle />
        </div>
        <div className="grid gap-5 rounded-lg border bg-card p-6 max-sm:p-4">
          <div className="grid gap-1">
            <h1 className="text-xl font-semibold">Sign in to the Dashboard</h1>
            {info.data && (
              <p className="text-meta wrap-anywhere text-muted-foreground">
                <span className="font-mono">{info.data.hostname}</span> ·{" "}
                <span className="font-mono">{info.data.address}</span>
              </p>
            )}
          </div>
          {info.isPending ? null : noAdmin ? (
            <FormAlert>
              No Admin has been created on this Node yet. On the server, run{" "}
              <Code>sudo pantalan admin create --username NAME</Code>, then sign in with the
              password it prints.
            </FormAlert>
          ) : (
            <SignInForm onNoAdmin={() => setAdminGone(true)} />
          )}
          <div className="grid gap-2 border-t pt-4 text-xs text-muted-foreground">
            <p>
              <Lock aria-hidden className="inline size-3.25 align-[-2px]" /> Before signing in,
              check that your browser shows the certificate fingerprint that{" "}
              <Code>sudo pantalan tls fingerprint</Code> prints on the server.
            </p>
            <p>
              Forgot the password? Run <Code>sudo pantalan admin reset-password</Code> on the Node
              Pantalan is installed on.
            </p>
            <details>
              <summary className="cursor-pointer">Lost access to your authenticator?</summary>
              <p className="mt-1">
                Use a sign-in recovery code with your password to set up a new authenticator. If you
                have no codes, run <Code>sudo pantalan admin reset-mfa</Code> on the Node to revoke
                the old authenticator, recovery codes and all sessions and get an Enrollment code.
                If you lost both, reset the password first.
              </p>
            </details>
          </div>
        </div>
      </div>
    </main>
  );
}

type Step =
  | { kind: "password" }
  | {
      kind: typeof AdminAuthTOTP | typeof AdminAuthEnrollment | typeof AdminAuthRecovery;
      challenge: string;
    }
  | { kind: "setup"; setup: AuthenticatorSetupResponse }
  | { kind: "codes"; challenge: string; codes: string[] };

function SignInForm({ onNoAdmin }: { onNoAdmin: () => void }) {
  const navigate = useNavigate();
  const location = useLocation();
  const opening = useNavigation().state === "loading";
  const queryClient = useQueryClient();
  const [username, setUsername] = useState("");
  const [step, setStep] = useState<Step>({ kind: "password" });
  const [setupComplete, setSetupComplete] = useState(false);
  const action = useAuthAction();
  const blocked = action.pending || opening || action.wait > 0;

  function beginAgain() {
    if (!action.wait) action.clearError();
    setSetupComplete(false);
    setStep({ kind: "password" });
  }

  function openDashboard() {
    // Forget what the pages cached before the session ended.
    queryClient.removeQueries({ predicate: (q) => q.getObserversCount() === 0 });
    void navigate(returnPath(location.search), { replace: true });
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (blocked) return;
    const form = event.currentTarget;
    const values = new FormData(form);
    const onCodeError = (error: Error) => {
      restartIfStale(error);
      focusFieldOf(form, error);
    };
    const code = String(values.get("code") ?? "");
    if (step.kind === "password") {
      const password = String(values.get("password") ?? "");
      const field = event.currentTarget.elements.namedItem("password");
      if (field instanceof HTMLInputElement) field.value = "";
      setSetupComplete(false);
      action.run(
        (signal) => signIn({ username, password }, signal),
        (pending) => {
          if (!pending) return openDashboard();
          if (pending.next !== AdminAuthTOTP && pending.next !== AdminAuthEnrollment)
            throw new Error("Unexpected sign-in step");
          setStep({ kind: pending.next, challenge: pending.challenge });
        },
        (error) => {
          if (error instanceof ApiError && error.status === 403) onNoAdmin();
        },
      );
      return;
    }

    if (step.kind === AdminAuthEnrollment || step.kind === AdminAuthRecovery) {
      const { challenge, kind: method } = step;
      action.run(
        (signal) => authorizeSetup({ challenge, method, code }, signal),
        (setup) => setStep({ kind: "setup", setup }),
        onCodeError,
      );
    } else if (step.kind === AdminAuthTOTP || step.kind === "setup") {
      const challenge = step.kind === "setup" ? step.setup.challenge : step.challenge;
      action.run(
        (signal) => verifyAuthenticator({ challenge, code }, signal),
        (result) => {
          if (step.kind === "setup") {
            if (!result?.challenge) throw new Error("Missing setup confirmation");
            setStep({ kind: "codes", challenge: result.challenge, codes: result.codes });
          } else if (!result) {
            openDashboard();
          } else {
            throw new Error("Unexpected sign-in response");
          }
        },
        onCodeError,
      );
    }
  }

  function restartIfStale(error: Error) {
    if (error instanceof ApiError && error.status === 409) setStep({ kind: "password" });
  }

  const error = action.error;
  const fieldError = authFieldError(error, "code");
  const waiting = isRetryLater(error) && action.wait > 0;
  const message = error && !fieldError && failureMessage(error, step.kind);
  const enrollment = step.kind === AdminAuthEnrollment;
  const recovery = step.kind === AdminAuthRecovery;
  return (
    <div className="grid gap-4" data-sentry-block="">
      {waiting ? (
        <AuthWait error={error} wait={action.wait}>
          {step.kind === "password" && error.status === 429 ? (
            <>
              , or run <Code>sudo pantalan admin reset-password</Code> on the Node.
            </>
          ) : (
            "."
          )}
        </AuthWait>
      ) : (
        message && <FormAlert>{message}</FormAlert>
      )}
      {setupComplete && (
        <p role="status" className="text-meta">
          Authenticator set up. Sign in with your password and a fresh authenticator code.
        </p>
      )}
      {step.kind === "codes" ? (
        <RecoveryCodes
          codes={step.codes}
          pending={action.pending}
          disabled={blocked}
          onSaved={() =>
            action.run(
              (signal) => confirmAuthenticator({ challenge: step.challenge, saved: true }, signal),
              () => {
                setStep({ kind: "password" });
                setSetupComplete(true);
              },
              restartIfStale,
            )
          }
        />
      ) : (
        <form key={step.kind} className="grid gap-4" method="post" onSubmit={submit}>
          {step.kind === "password" ? (
            <>
              <Field label="Username" htmlFor="username">
                <input
                  id="username"
                  name="username"
                  className={inputClass}
                  autoComplete="username"
                  autoCapitalize="none"
                  spellCheck={false}
                  required
                  autoFocus
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                />
              </Field>
              <Field label="Password" htmlFor="password">
                <input
                  id="password"
                  name="password"
                  type="password"
                  className={inputClass}
                  autoComplete="current-password"
                  required
                />
              </Field>
            </>
          ) : (
            <>
              {enrollment && (
                <p className="text-meta">
                  Set up two-factor sign-in. On the Node Pantalan is installed on, run{" "}
                  <Code>sudo pantalan admin enrollment-code</Code>. Use the code it prints within 15
                  minutes.
                </p>
              )}
              {recovery && (
                <p className="text-meta">
                  A sign-in recovery code can only set up a new authenticator, not sign you in.
                  Using it spends it. Finishing setup signs out all sessions and replaces all
                  existing recovery codes.
                </p>
              )}
              {step.kind === "setup" && <AuthenticatorKey setup={step.setup} />}
              <AuthCodeField
                label={
                  enrollment ? "Enrollment code" : recovery ? "Sign-in recovery code" : undefined
                }
                sixDigits={!enrollment && !recovery}
                autoFocus
                disabled={opening}
                error={fieldError}
              />
            </>
          )}
          <button type="submit" disabled={blocked} className={`${buttonClass.primary} min-h-11`}>
            {action.pending && <Spinner />}
            {step.kind === "password" ? "Sign in" : "Verify code"}
          </button>
          {opening && (
            <p role="status" className="text-meta">
              Opening the Dashboard…
            </p>
          )}
        </form>
      )}
      {step.kind === AdminAuthTOTP && (
        <button
          type="button"
          className={buttonClass.secondary}
          disabled={blocked}
          onClick={() => {
            action.clearError();
            setStep({ kind: AdminAuthRecovery, challenge: step.challenge });
          }}
        >
          Use a sign-in recovery code
        </button>
      )}
      {step.kind !== "password" && (
        <button
          type="button"
          className={buttonClass.secondary}
          disabled={action.pending || opening}
          onClick={beginAgain}
        >
          Start over
        </button>
      )}
    </div>
  );
}

function ThemeToggle() {
  const { switchTheme, name, Icon } = useTheme();
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            aria-label={name}
            onClick={switchTheme}
            className={`grid size-11 shrink-0 cursor-pointer place-items-center rounded-sm border text-muted-foreground hover:bg-secondary hover:text-foreground ${focusRing}`}
          />
        }
      >
        <Icon aria-hidden className="size-4.5" />
      </TooltipTrigger>
      <TooltipContent side="left">{name}</TooltipContent>
    </Tooltip>
  );
}

function failureMessage(err: Error, step: Step["kind"]): string | null {
  if (err instanceof ApiError) {
    if (err.status === 409) return "This sign-in or setup expired or was superseded. Start again.";
    if (err.status === 401 && step === "password") return "Incorrect username or password.";
    if (isRetryLater(err)) return null;
    if (err.status === 503)
      return "The Node could not complete sign-in or setup. Try again or check the Node.";
  }
  return "Sign-in or setup failed. Try again.";
}

function Field({
  label,
  htmlFor,
  children,
}: {
  label: string;
  htmlFor: string;
  children: ReactNode;
}) {
  return (
    <div className="grid gap-1.5">
      <label htmlFor={htmlFor} className="text-meta font-medium">
        {label}
      </label>
      {children}
    </div>
  );
}

function Code({ children }: { children: ReactNode }) {
  return <code className="font-mono text-code wrap-anywhere">{children}</code>;
}
