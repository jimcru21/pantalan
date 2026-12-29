import { useState, type FormEvent } from "react";
import { ApiError, isRetryLater } from "@/api/client";
import type {
  AuthenticatorProofRequest,
  AuthenticatorSetupResponse,
} from "@/api/generated/httpapi";
import {
  confirmAuthenticator,
  regenerateRecoveryCodes,
  replaceAuthenticator,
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
import { Field, focusFieldOf, FormAlert, inputClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import { useSettingsDraft } from "@/settings/SettingsDraftGuard";
import { SettingsSection } from "@/settings/SettingsSection";

type Step =
  | { kind: "replace" | "regenerate" }
  | { kind: "setup"; setup: AuthenticatorSetupResponse }
  | { kind: "codes"; challenge?: string; codes: string[] };

export function AuthenticatorPanel() {
  const [step, setStep] = useState<Step>();
  const [lastAction, setLastAction] = useState<"replace" | "regenerate">();
  const [notice, setNotice] = useState("");
  const action = useAuthAction();
  const blocked = action.pending || action.wait > 0;
  useSettingsDraft("authenticator", !!step);

  function start(kind: "replace" | "regenerate") {
    setNotice("");
    setLastAction(kind);
    if (!action.wait) action.clearError();
    setStep({ kind });
  }

  function finish(message: string) {
    setStep(undefined);
    setNotice(message);
  }

  function restartIfStale(error: Error) {
    if (error instanceof ApiError && error.status === 409) setStep(undefined);
  }

  function prove(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    const values = new FormData(form);
    const proof: AuthenticatorProofRequest = {
      currentPassword: String(values.get("currentPassword")),
      currentCode: String(values.get("currentCode")),
    };
    const onError = (error: Error) => focusFieldOf(form, error);
    if (step?.kind === "replace") {
      action.run(
        (signal) => replaceAuthenticator(proof, signal),
        (setup) => setStep({ kind: "setup", setup }),
        onError,
      );
    } else if (step?.kind === "regenerate") {
      action.run(
        (signal) => regenerateRecoveryCodes(proof, signal),
        ({ codes }) => setStep({ kind: "codes", codes }),
        onError,
      );
    }
  }

  function verify(event: FormEvent<HTMLFormElement>, setup: AuthenticatorSetupResponse) {
    event.preventDefault();
    const form = event.currentTarget;
    const code = String(new FormData(form).get("code"));
    action.run(
      (signal) => verifyAuthenticator({ challenge: setup.challenge, code }, signal, true),
      (result) => {
        if (!result?.challenge) throw new Error("Missing setup confirmation");
        setStep({ kind: "codes", challenge: result.challenge, codes: result.codes });
      },
      (error) => {
        restartIfStale(error);
        focusFieldOf(form, error);
      },
    );
  }

  const error = action.error;
  const retryLater =
    isRetryLater(error) && (error.status === 429 || error.retryAfter !== undefined);
  const field = error instanceof ApiError ? error.field : undefined;
  return (
    <SettingsSection
      id="authenticator"
      title="Authenticator and recovery codes"
      description={
        <p>Every new Dashboard session requires your password and an authenticator code.</p>
      }
    >
      <div className="grid gap-3 px-4 py-3" data-sentry-block="">
        {retryLater ? (
          <AuthWait error={error} wait={action.wait} />
        ) : (
          error &&
          field !== "currentPassword" &&
          field !== "currentCode" &&
          field !== "code" && (
            <FormAlert>
              {error instanceof ApiError && error.status === 409
                ? "This setup expired or was superseded. Start replacement again."
                : "The Node could not complete this account change. Try again or check the Node."}
            </FormAlert>
          )
        )}
        {notice && (
          <p role="status" className="text-meta">
            {notice}
          </p>
        )}
        {!step ? (
          <div className="flex flex-wrap gap-2">
            <Button
              variant="secondary"
              autoFocus={lastAction === "replace"}
              onClick={() => start("replace")}
            >
              Replace authenticator
            </Button>
            <Button
              variant="secondary"
              autoFocus={lastAction === "regenerate"}
              onClick={() => start("regenerate")}
            >
              Regenerate recovery codes
            </Button>
          </div>
        ) : step.kind === "codes" ? (
          <>
            {!step.challenge && (
              <p className="text-meta">Previous recovery codes are no longer valid.</p>
            )}
            <RecoveryCodes
              codes={step.codes}
              disabled={blocked}
              pending={action.pending}
              onSaved={() => {
                const challenge = step.challenge;
                if (!challenge) {
                  finish("New sign-in recovery codes saved.");
                  return;
                }
                action.run(
                  (signal) => confirmAuthenticator({ challenge, saved: true }, signal, true),
                  () =>
                    finish(
                      "Authenticator replaced. All other sessions were signed out and old recovery codes were revoked.",
                    ),
                  restartIfStale,
                );
              }}
            />
          </>
        ) : step.kind === "setup" ? (
          <form
            key="setup"
            method="post"
            className="grid gap-3"
            onSubmit={(event) => verify(event, step.setup)}
          >
            <AuthenticatorKey setup={step.setup} />
            <AuthCodeField
              label="New authenticator code"
              autoFocus
              error={authFieldError(error, "code")}
            />
            <Button type="submit" disabled={blocked} className="justify-self-start">
              {action.pending && <Spinner />}
              Verify new authenticator
            </Button>
          </form>
        ) : (
          <form key={step.kind} method="post" className="grid gap-3" onSubmit={prove}>
            <p className="text-meta">
              {step.kind === "replace"
                ? "Your current authenticator will keep working until you finish setup. Finishing signs out every other session and replaces all recovery codes."
                : "Regenerating immediately revokes every previous recovery code. Your authenticator and sessions stay active."}
            </p>
            <Field label="Current password" error={authFieldError(error, "currentPassword")}>
              {(control) => (
                <input
                  {...control}
                  name="currentPassword"
                  type="password"
                  autoComplete="current-password"
                  className={inputClass}
                  autoFocus
                  required
                />
              )}
            </Field>
            <AuthCodeField
              label="Current authenticator code"
              name="currentCode"
              error={authFieldError(error, "currentCode")}
            />
            <Button
              type="submit"
              disabled={blocked}
              className="justify-self-start"
              data-agent-confirm={
                step.kind === "regenerate"
                  ? "Revokes all existing sign-in recovery codes."
                  : undefined
              }
            >
              {action.pending && <Spinner />}
              {step.kind === "replace" ? "Set up new authenticator" : "Generate new codes"}
            </Button>
          </form>
        )}
        {step && (step.kind !== "codes" || step.challenge) && (
          <Button
            variant="secondary"
            disabled={action.pending}
            className="justify-self-start"
            onClick={() => {
              if (!action.wait) action.clearError();
              setStep(undefined);
            }}
          >
            Cancel
          </Button>
        )}
      </div>
    </SettingsSection>
  );
}
