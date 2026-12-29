import { useQueryClient } from "@tanstack/react-query";
import { Input } from "@ui-sdk/react/input";
import { useRef, useState, type FormEvent } from "react";
import { ApiError } from "@/api/client";
import {
  importInstallationBackupReceipt,
  refreshInstallationBackupVerification,
  setInstallationBackupVerifier,
  useInstallationBackupVerification,
} from "@/api/installation-backup-verification";
import { installationBackupVerificationPath } from "@/api/paths";
import { Dialog } from "@/components/dialog";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Facts } from "@/components/panel";
import { ReadError } from "@/components/read-error";
import { Button } from "@/components/ui/button";
import { docs } from "@/lib/docs";
import { formatUTCDateTime } from "@/lib/format";
import { Reading, SettingsSection } from "@/settings/SettingsSection";

async function readFile(form: HTMLFormElement, name: string) {
  const input = form.elements.namedItem(name);
  const file = input instanceof HTMLInputElement ? input.files?.[0] : undefined;
  if (!file?.size || file.size > 64 * 1024) {
    throw new ApiError(400, "Choose a non-empty file no larger than 64 KiB.", undefined, name);
  }
  return file.text();
}

function readReceipt(text: string): unknown {
  try {
    const receipt: unknown = JSON.parse(text);
    if (
      receipt &&
      typeof receipt === "object" &&
      "payload" in receipt &&
      "signature" in receipt &&
      Object.keys(receipt).length === 2 &&
      !/AGE-SECRET-KEY|PRIVATE KEY/.test(text)
    ) {
      return receipt;
    }
  } catch {
    // Never echo a file that might contain a private key.
  }
  throw new ApiError(
    400,
    "Choose the Verification receipt JSON, not the Recovery Kit or a key file.",
    undefined,
    "receipt",
  );
}

export function InstallationBackupVerificationPanel() {
  const query = useInstallationBackupVerification();
  const client = useQueryClient();
  const status = query.data;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const cancel = useRef<HTMLButtonElement>(null);
  const revisionToRevoke = useRef(0);
  const publicInput = useRef<HTMLInputElement>(null);
  const { byField, other } = errorsFor(error, ["public_key", "receipt"]);
  const disabled = busy || query.isError;

  async function change(action: () => Promise<unknown>, form?: HTMLFormElement) {
    setBusy(true);
    setError(undefined);
    try {
      await action();
      form?.reset();
      return true;
    } catch (error) {
      setError(error);
      if (form && error instanceof ApiError) {
        focusFieldOf(form, error);
      }
      return false;
    } finally {
      await refreshInstallationBackupVerification(client);
      setBusy(false);
    }
  }

  async function savePublicKey(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!status || disabled) return;
    const form = event.currentTarget;
    await change(async () => {
      const public_key = (await readFile(form, "public_key")).trim();
      if (
        !/^-----BEGIN PUBLIC KEY-----\r?\n[A-Za-z0-9+/=\r\n]+\r?\n-----END PUBLIC KEY-----$/.test(
          public_key,
        )
      ) {
        throw new ApiError(
          400,
          "Choose only the verifier public key file (PUBLIC KEY PEM).",
          undefined,
          "public_key",
        );
      }
      return setInstallationBackupVerifier({
        previous_revision: status.verifier_revision,
        public_key,
      });
    }, form);
  }

  async function importReceipt(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (disabled) return;
    const form = event.currentTarget;
    await change(
      async () => importInstallationBackupReceipt(readReceipt(await readFile(form, "receipt"))),
      form,
    );
  }

  return (
    <SettingsSection
      id="installation-backup-verification"
      title="Installation Backup verification"
      description={
        <p>
          Verify a copy retrieved from independent storage on a trusted machine. Import only the
          signed receipt, never the Recovery Key or verifier private key.
        </p>
      }
      learn={{ href: docs.installationBackupVerification, label: "Set up an independent verifier" }}
      api={installationBackupVerificationPath}
    >
      {!status ? (
        <Reading query={query} what="the verification status" />
      ) : (
        <>
          <ReadError query={query} what="the verification status" every="15 seconds" inline />
          {!query.isError && (
            <p className="m-0 px-4 py-3 text-meta" role="status">
              {status.valid ? "Current Verification receipt accepted." : status.message}
            </p>
          )}
          {status.verifier_fingerprint && (
            <Facts facts={[["Verifier fingerprint", <code>{status.verifier_fingerprint}</code>]]} />
          )}
          {status.receipt && (
            <Facts
              facts={[
                ["Artifact digest", <code>{status.receipt.artifact_digest}</code>],
                ["Originating Release", <code>{status.receipt.release}</code>],
                ["Captured", <ReceiptTime at={status.receipt.captured_at} />],
                ["Verified", <ReceiptTime at={status.receipt.verified_at} />],
              ]}
            />
          )}
          {other && <FormAlert className="mx-4 my-3">{other}</FormAlert>}
          <form onSubmit={savePublicKey} className="grid gap-3 border-t px-4 py-3 text-meta">
            <Field
              label="Verifier public key file"
              hint={
                status.verifier_fingerprint
                  ? "Replacing the verifier clears the current receipt."
                  : "Choose the public PEM file from your trusted machine."
              }
              error={byField.public_key}
            >
              {(control) => (
                <Input
                  {...control}
                  ref={publicInput}
                  name="public_key"
                  type="file"
                  aria-required
                  className={inputClass}
                />
              )}
            </Field>
            <div className="flex flex-wrap gap-2">
              <Button
                type="submit"
                disabled={disabled}
                data-agent-confirm="Changes which independent verifier Pantalan trusts"
              >
                {status.verifier_fingerprint ? "Replace verifier" : "Register verifier"}
              </Button>
              {status.verifier_fingerprint && (
                <Dialog
                  label="Revoke verifier"
                  openerClass={buttonClass.danger}
                  openerDisabled={disabled}
                  onOpen={() => {
                    revisionToRevoke.current = status.verifier_revision;
                  }}
                  initialFocus={cancel}
                  width="sm"
                  described
                  lazy
                >
                  {({ titleId, descriptionId, close }) => (
                    <div className="grid gap-3 p-5 text-meta">
                      <h3 id={titleId} className="m-0 text-sm font-semibold">
                        Revoke the verifier?
                      </h3>
                      <p id={descriptionId} className="m-0">
                        The current receipt will no longer be valid. This does not change the
                        Recovery Kit or encrypted backups.
                      </p>
                      <div className="flex flex-wrap justify-end gap-2">
                        <Button variant="secondary" ref={cancel} onClick={close}>
                          Cancel
                        </Button>
                        <Button
                          variant="dangerConfirm"
                          data-agent-confirm="Revokes the verifier and clears current Verification evidence"
                          onClick={async () => {
                            close();
                            if (
                              await change(() =>
                                setInstallationBackupVerifier({
                                  previous_revision: revisionToRevoke.current,
                                  public_key: "",
                                }),
                              )
                            ) {
                              publicInput.current?.focus();
                            }
                          }}
                        >
                          Revoke trust
                        </Button>
                      </div>
                    </div>
                  )}
                </Dialog>
              )}
            </div>
          </form>
          {status.verifier_fingerprint && (
            <form onSubmit={importReceipt} className="grid gap-3 border-t px-4 py-3 text-meta">
              <Field
                label="Verification receipt file"
                hint="The capture and verification must both be within the last 24 hours."
                error={byField.receipt}
              >
                {(control) => (
                  <Input
                    {...control}
                    name="receipt"
                    type="file"
                    accept=".json,application/json"
                    aria-required
                    className={inputClass}
                  />
                )}
              </Field>
              <Button type="submit" disabled={disabled} className="justify-self-start">
                Import receipt
              </Button>
            </form>
          )}
        </>
      )}
    </SettingsSection>
  );
}

function ReceiptTime({ at }: { at: string }) {
  return <time dateTime={at}>{formatUTCDateTime(at)} UTC</time>;
}
