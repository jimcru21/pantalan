import { useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import type { GeneratedRecoveryKit } from "@/api/generated/httpapi";
import {
  confirmRecoveryKit,
  generateRecoveryKit,
  installationBackupKeysQuery,
  useInstallationBackupKeys,
} from "@/api/installation-backup-keys";
import { refreshInstallationBackups } from "@/api/installation-backups";
import { refreshInstallationBackupVerification } from "@/api/installation-backup-verification";
import { installationBackupKeysPath } from "@/api/paths";
import { Modal } from "@/components/dialog";
import { FormAlert } from "@/components/form";
import { Facts } from "@/components/panel";
import { explain } from "@/components/read-error";
import { Button } from "@/components/ui/button";
import { useSettingsDraft } from "@/settings/SettingsDraftGuard";
import { Reading, SettingsSection } from "@/settings/SettingsSection";

const section = "installation-backup-keys";

function downloadKit(kit: GeneratedRecoveryKit) {
  const { keys, instructions, recovery_key } = kit;
  const notes = [
    "Pantalan Recovery Kit",
    `Installation ID: ${keys.installation_id}`,
    `Trusted signing fingerprint: ${keys.signing_fingerprint}`,
    `Recipient fingerprint: ${keys.recipient_fingerprint}`,
    `Public recipient: ${keys.recipient}`,
    "",
    ...instructions.split("\n"),
  ];
  const url = URL.createObjectURL(
    new Blob([notes.map((line) => `# ${line}\n`).join(""), recovery_key, "\n"], {
      type: "text/plain",
    }),
  );
  const link = document.createElement("a");
  link.href = url;
  link.download = `pantalan-recovery-${keys.revision}.txt`;
  link.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 0);
}

export function InstallationBackupKeysPanel() {
  const query = useInstallationBackupKeys();
  const client = useQueryClient();
  const keys = query.data;
  const [kit, setKit] = useState<GeneratedRecoveryKit>();
  const [downloadStarted, setDownloadStarted] = useState(false);
  const [replaceRevision, setReplaceRevision] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error>();
  const cancel = useRef<HTMLButtonElement>(null);
  useSettingsDraft(section, kit !== undefined);

  async function change(action: () => Promise<void>) {
    setBusy(true);
    setError(undefined);
    try {
      await action();
    } catch (err) {
      setError(err instanceof Error ? err : new Error("Could not change the Recovery Kit."));
    } finally {
      await Promise.all([
        client.invalidateQueries({ queryKey: installationBackupKeysQuery }),
        refreshInstallationBackups(client),
        refreshInstallationBackupVerification(client),
      ]);
      setBusy(false);
    }
  }

  async function generate(previous_revision: string) {
    await change(async () => {
      const created = await generateRecoveryKit({ previous_revision });
      await client.cancelQueries({ queryKey: installationBackupKeysQuery });
      client.setQueryData(installationBackupKeysQuery, created.keys);
      setDownloadStarted(false);
      setKit(created);
    });
  }

  const currentKit = kit?.keys.revision === keys?.revision ? kit : undefined;
  return (
    <SettingsSection
      id={section}
      title="Installation Backup keys"
      description={
        <p>
          Keep your Recovery Key offline, separate from Pantalan and the backup destination.
          Pantalan cannot recover a lost key.
        </p>
      }
      api={installationBackupKeysPath}
    >
      {!keys ? (
        <Reading query={query} what="the Installation Backup keys" />
      ) : (
        <>
          {keys.revision && (
            <Facts
              facts={[
                ["Installation ID", <code>{keys.installation_id}</code>],
                ["Recipient fingerprint", <code>{keys.recipient_fingerprint}</code>],
                ["Signing fingerprint", <code>{keys.signing_fingerprint}</code>],
              ]}
            />
          )}
          <div className="grid gap-3 px-4 py-3 text-meta">
            <p className="m-0" role="status">
              {!keys.revision
                ? "No Recovery Kit has been set up."
                : keys.confirmed
                  ? "Safekeeping confirmed."
                  : "Confirm safekeeping before scheduling Installation Backups."}
            </p>
            {kit && (
              <>
                <p className="m-0">
                  {currentKit
                    ? "Download and store this kit before leaving. The Recovery Key won’t be available again."
                    : "This kit was superseded. Keep it for older copies, then dismiss it before confirming the current kit."}
                </p>
                <div className="flex flex-wrap gap-2">
                  <Button
                    variant="secondary"
                    data-agent-confirm="Downloads the private Recovery Key"
                    onClick={() => {
                      downloadKit(kit);
                      setDownloadStarted(true);
                    }}
                  >
                    Download Recovery Kit
                  </Button>
                  {(!currentKit || keys.confirmed) && (
                    <Button variant="secondary" onClick={() => setKit(undefined)}>
                      Dismiss kit
                    </Button>
                  )}
                </div>
              </>
            )}
            {error && <FormAlert>{explain(error)}</FormAlert>}
            <div className="flex flex-wrap gap-2">
              {!keys.revision ? (
                <Button
                  disabled={busy}
                  data-agent-confirm="Creates an Installation Backup recipient and Recovery Key"
                  onClick={() => generate("")}
                >
                  Generate Recovery Kit
                </Button>
              ) : (
                <>
                  {!keys.confirmed && (
                    <Button
                      disabled={busy || (!!kit && (!currentKit || !downloadStarted))}
                      data-agent-confirm="Confirms the Recovery Kit and matching private key were stored offline"
                      onClick={() =>
                        change(async () => {
                          await confirmRecoveryKit({ revision: keys.revision });
                          if (currentKit) setKit(undefined);
                        })
                      }
                    >
                      I’ve stored the kit and key offline
                    </Button>
                  )}
                  {!kit && (
                    <Button
                      variant="secondary"
                      disabled={busy}
                      onClick={() => setReplaceRevision(keys.revision)}
                    >
                      Replace Recovery Kit
                    </Button>
                  )}
                </>
              )}
            </div>
            {!keys.revision && (
              <p className="m-0 text-muted-foreground">
                Already have a key? Supply its public recipient with{" "}
                <code>pantalan installation-backup-keys set-recipient</code>.
              </p>
            )}
            {keys.revision && !keys.confirmed && !currentKit && (
              <p className="m-0 text-muted-foreground">
                Confirm only if your kit and private key match the current recipient fingerprint
                above. If you lost the kit, replace it.
              </p>
            )}
          </div>
        </>
      )}
      <Modal
        open={replaceRevision !== undefined}
        onClose={() => setReplaceRevision(undefined)}
        initialFocus={cancel}
        width="sm"
        described
        lazy
      >
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              Replace the Recovery Kit?
            </h2>
            <p id={descriptionId} className="m-0 text-meta">
              Only future Installation Backups will use the new key. Keep your old keys for older
              copies. Take a fresh Installation Backup after replacing the kit.
            </p>
            <div className="flex flex-wrap justify-end gap-2">
              <Button variant="secondary" ref={cancel} onClick={close}>
                Cancel
              </Button>
              <Button
                data-agent-confirm="Replaces the encryption recipient for future Installation Backups"
                onClick={() => {
                  if (replaceRevision === undefined) return;
                  close();
                  void generate(replaceRevision);
                }}
              >
                Generate replacement kit
              </Button>
            </div>
          </div>
        )}
      </Modal>
    </SettingsSection>
  );
}
