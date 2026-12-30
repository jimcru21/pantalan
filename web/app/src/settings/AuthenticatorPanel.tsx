import { useState, type FormEvent } from "react";
import { ApiError, isRetryLater } from "@/api/client";
import type {
  AuthenticatorProofRequest,
  AuthenticatorSetupResponse,
} from "@/api/generated/httpapi";
import {
  confirmAuthenticator,
  disableAuthenticator,
  regenerateRecoveryCodes,
  setupAuthenticator,
  useSetAuthenticatorEnabled,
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
import { docs } from "@/lib/docs";
import { useRecoveryCodesDraft, useSettingsDraft } from "@/settings/SettingsDraftGuard";
import { SettingsSection } from "@/settings/SettingsSection";

type AccountAction = "enable" | "replace" | "regenerate" | "disable";

type Step =
  | { kind: AccountAction }
  | { kind: "setup"; setup: AuthenticatorSetupResponse }
  | { kind: "codes"; challenge?: string; codes: string[] };

export function AuthenticatorPanel({ enabled }: { enabled: boolean | undefined }) {
  const [step, setStep] = useState<Step>();
  const [lastAction, setLastAction] = useState<AccountAction>();
  const [notice, setNotice] = useState("");
  const action = useAuthAction();
  const setEnabled = useSetAuthenticatorEnabled();
  const blocked = action.pending || action.wait > 0;
  const recoveryCodesDraft =
    step?.kind === "codes" && !step.challenge
      ? "unsaved"
      : step?.kind === "regenerate" && action.pending
        ? "rotating"
        : undefined;
  useSettingsDraft("authenticator", !!step && !recoveryCodesDraft);
  useRecoveryCodesDraft(recoveryCodesDraft);

  function start(kind: AccountAction) {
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
      currentCode: String(values.get("currentCode") ?? ""),
    };
    const onError = (error: Error) => focusFieldOf(form, error);
    if (step?.kind === "replace" || step?.kind === "enable") {
      action.run(
        (signal) => setupAuthenticator(proof, signal),
        (setup) => setStep({ kind: "setup", setup }),
        onError,
      );
    } else if (step?.kind === "regenerate") {
      action.run(
        (signal) => regenerateRecoveryCodes(proof, signal),
        ({ codes }) => setStep({ kind: "codes", codes }),
        onError,
      );
    } else if (step?.kind === "disable") {
      action.run(
        (signal) => disableAuthenticator(proof, signal),
        () => {
          setEnabled(false);
          finish(
            "Two-factor sign-in turned off. Other sessions were signed out and recovery codes were revoked.",
          );
        },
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
  const retryLater = isRetryLater(error);
  const field = error instanceof ApiError ? error.field : undefined;
  const staleSetup = !step && error instanceof ApiError && error.status === 409;
  const setupProgress =
    step?.kind === "enable" || step?.kind === "replace"
      ? "Step 1 of 3: Confirm your identity"
      : step?.kind === "setup"
        ? "Step 2 of 3: Verify your authenticator"
        : step?.kind === "codes" && step.challenge
          ? "Step 3 of 3: Save recovery codes"
          : undefined;
  return (
    <SettingsSection
      id="authenticator"
      title="Two-factor sign-in"
      focusHeading
      description={
        <>
          <p>Use an authenticator app as a second step when you sign in.</p>
          {enabled === true && (
            <p>
              Lost your authenticator? Use your password and an unused recovery code on the sign-in
              page. Without a code, recover access on the installation Node.
            </p>
          )}
          {enabled === false && (
            <p>
              When you turn it on, save your recovery codes in case you lose your authenticator.
            </p>
          )}
        </>
      }
      learn={{ href: docs.authenticatorRecovery, label: "Authenticator recovery instructions" }}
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
              {staleSetup ? (
                <>
                  This setup expired or was replaced by another attempt. The authenticator and any
                  recovery codes from this attempt weren’t activated.{" "}
                  {lastAction === "replace"
                    ? "This attempt didn’t change your existing authenticator or recovery codes. Choose Replace authenticator to start again."
                    : "Choose Turn on two-factor sign-in to start again."}
                </>
              ) : (
                "The Node could not complete this account change. Try again or check the Node."
              )}
            </FormAlert>
          )
        )}
        {notice && (
          <p role="status" className="text-meta">
            {notice}
          </p>
        )}
        {enabled !== undefined && (
          <p className="text-meta">Two-factor sign-in is {enabled ? "on" : "off"}.</p>
        )}
        {setupProgress && <p className="text-meta text-muted-foreground">{setupProgress}</p>}
        {!step ? (
          enabled === undefined ? (
            <p className="text-meta text-muted-foreground">Two-factor controls are unavailable.</p>
          ) : enabled ? (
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
              <Button
                variant="danger"
                autoFocus={lastAction === "disable" || lastAction === "enable"}
                onClick={() => start("disable")}
              >
                Turn off two-factor sign-in
              </Button>
            </div>
          ) : (
            <Button
              className="justify-self-start"
              autoFocus={lastAction !== undefined}
              onClick={() => start("enable")}
            >
              Turn on two-factor sign-in
            </Button>
          )
        ) : step.kind === "codes" ? (
          <>
            {!step.challenge && (
              <p className="text-meta">Previous recovery codes are no longer valid.</p>
            )}
            <RecoveryCodes
              codes={step.codes}
              disabled={blocked}
              pending={action.pending}
              submitLabel={
                !step.challenge
                  ? "Finish saving recovery codes"
                  : lastAction === "enable"
                    ? "Turn on two-factor sign-in"
                    : "Replace authenticator"
              }
              onSaved={() => {
                const challenge = step.challenge;
                if (!challenge) {
                  finish("New sign-in recovery codes saved.");
                  return;
                }
                action.run(
                  (signal) => confirmAuthenticator({ challenge, saved: true }, signal, true),
                  () => {
                    setEnabled(true);
                    finish(
                      lastAction === "enable"
                        ? "Two-factor sign-in turned on. All other sessions were signed out."
                        : "Authenticator replaced. All other sessions were signed out and old recovery codes were revoked.",
                    );
                  },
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
            <h3 ref={focusSetupHeading} tabIndex={-1} className="text-sm font-semibold">
              Add Pantalan to your authenticator app
            </h3>
            <AuthenticatorKey setup={step.setup} />
            <AuthCodeField label="New authenticator code" error={authFieldError(error, "code")} />
            <Button type="submit" disabled={blocked} className="justify-self-start">
              {action.pending && <Spinner />}
              Verify new authenticator
            </Button>
          </form>
        ) : (
          <form key={step.kind} method="post" className="grid gap-3" onSubmit={prove}>
            <p className="text-meta">
              {
                {
                  enable:
                    "Two-factor sign-in stays off until you verify your authenticator and save your recovery codes.",
                  replace:
                    "Your current authenticator will keep working until you finish setup. Finishing signs out every other session and replaces all recovery codes.",
                  regenerate:
                    "Regenerating immediately revokes every previous recovery code. Your authenticator and sessions stay active.",
                  disable:
                    "Your password alone will grant Dashboard access. Turning this off signs out every other session and revokes your recovery codes.",
                }[step.kind]
              }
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
            {step.kind !== "enable" && (
              <AuthCodeField
                label="Current authenticator code"
                name="currentCode"
                error={authFieldError(error, "currentCode")}
              />
            )}
            <Button
              type="submit"
              disabled={blocked}
              className="justify-self-start"
              variant={
                step.kind === "disable" || step.kind === "regenerate" ? "dangerConfirm" : "primary"
              }
              data-agent-confirm={
                step.kind === "disable"
                  ? "Turns off two-factor sign-in and revokes all recovery codes."
                  : step.kind === "regenerate"
                    ? "Revokes all existing sign-in recovery codes."
                    : undefined
              }
            >
              {action.pending && <Spinner />}
              {
                {
                  enable: "Set up authenticator",
                  replace: "Set up new authenticator",
                  regenerate: "Replace recovery codes",
                  disable: "Confirm turn off",
                }[step.kind]
              }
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

function focusSetupHeading(heading: HTMLHeadingElement | null) {
  heading?.focus();
}
