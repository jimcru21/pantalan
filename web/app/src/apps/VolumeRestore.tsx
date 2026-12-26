import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { Link } from "react-router";
import { useBackupDestination } from "@/api/backup-destination";
import { ApiError } from "@/api/client";
import { FirstNodeID, type VolumeBackup } from "@/api/generated/domain";
import type { App, VolumeRestorePreviewRequest } from "@/api/generated/httpapi";
import type { VolumeRestorePreview } from "@/api/generated/service";
import { useInstallationBackupKeys } from "@/api/installation-backup-keys";
import { useAppNodeChoice } from "@/api/nodes";
import {
  cancelVolumePreview,
  previewVolumeRestore,
  refreshVolumeRestore,
  restoreVolumes,
} from "@/api/volume-backups";
import { backupActions, BackupCheck, BackupField, BackupTime } from "@/apps/VolumeBackupControls";
import { Modal, type DialogParts } from "@/components/dialog";
import { FormAlert, focusFieldOf } from "@/components/form";
import { Facts } from "@/components/panel";
import { explain } from "@/components/read-error";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { formatBytes } from "@/lib/format";

export function RestoreVolumeButton({ disabled, ...props }: RestoreProps & { disabled: boolean }) {
  const { backup } = props;
  const [open, setOpen] = useState(false);
  const opener = useRef<HTMLButtonElement>(null);
  return (
    <>
      <Button
        ref={opener}
        variant="secondary"
        disabled={disabled}
        onClick={() => setOpen(true)}
        aria-label={backup ? `Restore backup ${backup.id}` : undefined}
      >
        {backup ? "Restore backup" : "Restore from exact S3 object"}
      </Button>
      <Modal
        open={open}
        lazy
        described
        width="lg"
        onClose={() => {
          setOpen(false);
          opener.current?.focus();
        }}
      >
        {(parts) => <RestoreForm {...parts} {...props} />}
      </Modal>
    </>
  );
}

type RestoreProps = {
  app: App;
  backup?: VolumeBackup;
  fenced: readonly string[];
  requiresReplacement: boolean;
  canApply: boolean;
  inRecovery: boolean;
  onNotice: (notice: string) => void;
};

function RestoreForm({
  titleId,
  descriptionId,
  close,
  app,
  backup,
  fenced,
  requiresReplacement,
  canApply,
  inRecovery,
  onNotice,
}: Omit<DialogParts, "isOpen"> & RestoreProps) {
  const client = useQueryClient();
  const keys = useInstallationBackupKeys();
  const destination = useBackupDestination();
  const source = app.node_id || FirstNodeID;
  const [chosen, choose] = useState("");
  const nodeChoice = useAppNodeChoice(chosen, source);
  const sourceName = nodeChoice.nodes.data?.find((node) => node.id === source)?.name ?? source;
  const items = [
    ...(requiresReplacement
      ? []
      : [{ value: "assigned", label: `Assigned App Node (${sourceName})` }]),
    ...nodeChoice.options
      .filter((node) => !fenced.includes(node.id))
      .map((node) => ({ value: node.id, label: node.name })),
  ];
  const [fenceConfirmed, setFenceConfirmed] = useState(false);
  const [override, setOverride] = useState(false);
  const [secrets, resetSecrets] = useState(0);
  const [preview, showPreview] = useState<VolumeRestorePreview>();
  const [typedName, setTypedName] = useState("");
  const [busy, setBusy] = useState<"preview" | "restore">();
  const [error, setError] = useState<unknown>();
  const pending = useRef<{ controller: AbortController; restoring: boolean } | null>(null);
  const stored = useRef<VolumeRestorePreview | null>(null);
  const form = useRef<HTMLFormElement>(null);
  const appName = useRef<HTMLInputElement>(null);
  const previewHeading = useRef<HTMLHeadingElement>(null);
  const errorAlert = useRef<HTMLDivElement>(null);
  const [coordinates, setCoordinates] = useState<
    Partial<
      Record<"endpoint" | "bucket" | "region" | "installation_id" | "signing_fingerprint", string>
    >
  >({});
  const targetReady = chosen
    ? fenceConfirmed && items.some(({ value }) => value === chosen)
    : !requiresReplacement;

  function cancelPreview() {
    const p = stored.current;
    if (!p) return;
    stored.current = null;
    void cancelVolumePreview(app.id, confirmationOf(p)).catch(() => {
      // Pantalan expires abandoned previews even when the browser can't send the cancellation.
    });
  }

  useEffect(() => {
    return () => {
      const work = pending.current;
      work?.controller.abort();
      if (work?.restoring)
        onNotice(
          "Stopped waiting for the restore. Check the Volume Restore status; an interrupted switch may need reconciliation.",
        );
      const p = stored.current;
      if (p) void cancelVolumePreview(app.id, confirmationOf(p)).catch(() => {});
    };
  }, [app.id, onNotice]);

  useEffect(() => {
    if (preview) (appName.current ?? previewHeading.current)?.focus();
  }, [preview]);

  useEffect(() => {
    if (
      !(error instanceof ApiError) ||
      !error.field ||
      !form.current?.elements.namedItem(error.field)
    ) {
      if (error != null) errorAlert.current?.focus();
    } else {
      focusFieldOf(form.current, error);
    }
  }, [error]);

  async function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending.current || !targetReady) return;
    const data = new FormData(event.currentTarget);
    const text = (name: string) => String(data.get(name) ?? "");
    const json: VolumeRestorePreviewRequest = {
      ...(backup
        ? { backup_id: backup.id }
        : {
            object: {
              endpoint: text("endpoint"),
              bucket: text("bucket"),
              region: text("region"),
              key: text("key"),
              version_id: text("version_id") || undefined,
            },
          }),
      installation_id: text("installation_id"),
      signing_fingerprint: text("signing_fingerprint"),
      recovery_key: text("recovery_key"),
      read_credentials: override
        ? {
            access_key: text("access_key"),
            secret_key: text("secret_key"),
            session_token: text("session_token") || undefined,
          }
        : undefined,
      replacement_node_id: chosen || undefined,
      fenced_source_node_id: chosen ? source : undefined,
    };
    resetSecrets((count) => count + 1);
    setError(undefined);
    setBusy("preview");
    const controller = new AbortController();
    pending.current = { controller, restoring: false };
    try {
      const result = await previewVolumeRestore(app.id, json, controller.signal);
      if (controller.signal.aborted) {
        void cancelVolumePreview(app.id, confirmationOf(result)).catch(() => {});
        return;
      }
      stored.current = result;
      showPreview(result);
    } catch (error) {
      if (!controller.signal.aborted) setError(error);
    } finally {
      pending.current = null;
      if (!controller.signal.aborted) setBusy(undefined);
    }
  }

  async function apply(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canApply || !preview || pending.current || typedName !== preview.target.app_name) return;
    const controller = new AbortController();
    pending.current = { controller, restoring: true };
    setError(undefined);
    setBusy("restore");
    try {
      await restoreVolumes(
        app.id,
        { confirmation: preview.confirmation, app_name: typedName },
        controller.signal,
      );
      stored.current = null;
      onNotice("");
      close();
    } catch (error) {
      cancelPreview();
      if (!controller.signal.aborted) {
        showPreview(undefined);
        setTypedName("");
        setError(error);
      }
    } finally {
      pending.current = null;
      if (!controller.signal.aborted) setBusy(undefined);
      void refreshVolumeRestore(client, app.id, inRecovery);
    }
  }

  const problem = error instanceof ApiError ? error : undefined;
  const settings = destination.data?.destination;
  const current = keys.data;
  return (
    <div className="grid gap-4 p-5">
      <h2 id={titleId} className="m-0 text-xl font-semibold">
        {preview ? "Confirm Volume Restore" : "Prepare Volume Restore"}
      </h2>
      <p id={descriptionId} className="m-0 text-muted-foreground">
        {preview
          ? "Review the verified backup and the effects on the App before changing data."
          : "Check a Volume Backup against the original installation, App ID, and exact Volume IDs and paths. Previewing does not stop the App or change its data."}
      </p>
      {error instanceof Error && (
        <div ref={errorAlert} tabIndex={-1}>
          <FormAlert>{explain(error)}</FormAlert>
        </div>
      )}
      {preview ? (
        <form className="grid gap-4" onSubmit={apply} autoComplete="off">
          <h3 ref={previewHeading} tabIndex={-1} className="m-0 font-semibold">
            Verified backup and target
          </h3>
          <Facts
            className="border-y px-0"
            facts={[
              ["Captured", <BackupTime at={preview.captured_at} />],
              [
                "Target",
                <>
                  {preview.target.app_name} on{" "}
                  <strong>{preview.target.node_name || preview.target.node_id}</strong>
                </>,
              ],
              [
                "Volumes",
                <code className="font-mono">
                  {preview.volumes.map((volume) => volume.path).join(", ")}
                </code>,
              ],
              [
                "Data",
                `${formatBytes(preview.data_bytes)} · needs ${formatBytes(preview.required_bytes)} of ${formatBytes(preview.target_free_bytes)} available`,
              ],
              [
                "Backup revision",
                <code className="font-mono">{preview.captured_revision || "Unknown"}</code>,
              ],
              [
                "Target revision",
                <code className="font-mono">
                  {preview.target.revision || "No known live revision"}
                </code>,
              ],
              ["Artifact", <code className="font-mono">{preview.artifact_fingerprint}</code>],
            ]}
          />
          {preview.revision_differs && (
            <p className="m-0 text-warn">
              The captured revision differs from the target revision. Only data is restored; check
              that the App code supports it.
            </p>
          )}
          {preview.source_node_id && (
            <p className="m-0 text-warn">
              This reassigns the App. Keep its original App Node fenced from traffic and writes;
              Pantalan does not erase it or change DNS.
            </p>
          )}
          <p className="m-0">
            {preview.downtime_required
              ? "The App will stop for the restore."
              : "No running App was detected on the target."}{" "}
            {preview.keeps_existing_data
              ? "Existing target data, if any, is kept separately for rollback."
              : "The target must be clean. No previous target data is available for rollback."}{" "}
            The App stays stopped until explicitly authorized to run.
          </p>
          {canApply ? (
            <BackupField
              ref={appName}
              label="Type the App name"
              hint={`Type ${preview.target.app_name} exactly to confirm.`}
              name="app_name"
              value={typedName}
              onValueChange={setTypedName}
              required
              readOnly={!!busy}
            />
          ) : (
            <p className="m-0 text-warn">
              Activate resolved resources in the <Link to="/recovery">Recovery checklist</Link>{" "}
              before restoring.
            </p>
          )}
          <div className={`${backupActions} justify-end`}>
            <Button variant="secondary" onClick={close}>
              {busy === "restore" ? "Close and check status" : "Cancel"}
            </Button>
            <Button
              type="submit"
              variant="dangerConfirm"
              disabled={!canApply || !!busy || typedName !== preview.target.app_name}
              data-agent-confirm={`Replace Volume data for ${preview.target.app_name} and leave the App stopped`}
            >
              {busy === "restore" ? "Restoring Volumes…" : "Restore Volumes"}
            </Button>
          </div>
        </form>
      ) : (
        <form ref={form} className="grid gap-4" onSubmit={prepare} autoComplete="off">
          <fieldset disabled={!!busy} className="m-0 grid min-w-0 gap-4 border-0 p-0">
            {backup ? (
              <p className="m-0 wrap-anywhere">
                History object:{" "}
                <code className="font-mono">
                  {backup.object.bucket}/{backup.object.key}
                  {backup.object.version_id && ` (version ${backup.object.version_id})`}
                </code>
              </p>
            ) : (
              <div className="grid gap-3 sm:grid-cols-2">
                <BackupField
                  label="S3 HTTPS endpoint"
                  name="endpoint"
                  value={coordinates.endpoint ?? settings?.endpoint ?? ""}
                  onValueChange={(endpoint) => setCoordinates({ ...coordinates, endpoint })}
                  type="url"
                  required
                />
                <BackupField
                  label="S3 bucket"
                  name="bucket"
                  value={coordinates.bucket ?? settings?.bucket ?? ""}
                  onValueChange={(bucket) => setCoordinates({ ...coordinates, bucket })}
                  required
                />
                <BackupField
                  label="S3 signing region"
                  name="region"
                  value={coordinates.region ?? settings?.region ?? ""}
                  onValueChange={(region) => setCoordinates({ ...coordinates, region })}
                  required
                />
                <BackupField label="Exact S3 object key" name="key" required />
                <BackupField label="S3 version ID (optional)" name="version_id" />
              </div>
            )}
            <p className="m-0 text-meta text-muted-foreground">
              Check the installation ID and signing fingerprint against your independent Recovery
              Kit.{" "}
              {backup?.recipient_fingerprint && (
                <>
                  This backup needs Recovery Key fingerprint{" "}
                  <code className="font-mono">{backup.recipient_fingerprint}</code>.{" "}
                </>
              )}
              Your Recovery Key is only used for this restore, never saved in Settings.
            </p>
            <div className="grid gap-3 sm:grid-cols-2">
              <BackupField
                label="Installation ID"
                name="installation_id"
                value={coordinates.installation_id ?? current?.installation_id ?? ""}
                onValueChange={(installation_id) =>
                  setCoordinates({ ...coordinates, installation_id })
                }
                required
              />
              <BackupField
                label="Signing fingerprint"
                name="signing_fingerprint"
                value={coordinates.signing_fingerprint ?? current?.signing_fingerprint ?? ""}
                onValueChange={(signing_fingerprint) =>
                  setCoordinates({ ...coordinates, signing_fingerprint })
                }
                required
              />
            </div>
            <div key={secrets} className="grid gap-3" data-sentry-mask>
              <BackupField
                label="Recovery Key"
                name="recovery_key"
                type="password"
                autoComplete="new-password"
                data-agent-secret
                required
              />
              <BackupCheck
                label="Use one-operation S3 read credentials"
                checked={override}
                onChange={setOverride}
              />
              {!override && (
                <p className="m-0 text-meta text-muted-foreground">
                  Saved credentials only work for the configured endpoint, bucket and region. Supply
                  read credentials for a different destination or if saved access no longer works.
                </p>
              )}
              {override && (
                <div className="grid gap-3 sm:grid-cols-2">
                  <BackupField
                    label="S3 access key"
                    name="access_key"
                    type="password"
                    autoComplete="new-password"
                    data-agent-secret
                    required
                  />
                  <BackupField
                    label="S3 secret key"
                    name="secret_key"
                    type="password"
                    autoComplete="new-password"
                    data-agent-secret
                    required
                  />
                  <BackupField
                    label="S3 session token (optional)"
                    name="session_token"
                    type="password"
                    autoComplete="new-password"
                    data-agent-secret
                  />
                </div>
              )}
            </div>
            <div className="grid gap-2">
              <Select
                items={items}
                value={chosen || (requiresReplacement ? null : "assigned")}
                placeholder={
                  items.length
                    ? "Choose a replacement App Node"
                    : "No replacement App Nodes available"
                }
                disabled={!!busy || !items.length}
                onValueChange={(value) => {
                  choose(value && value !== "assigned" ? value : "");
                  setFenceConfirmed(false);
                }}
              >
                <div className="grid gap-1">
                  <label htmlFor="restore-target" className="text-meta font-medium">
                    Target App Node
                  </label>
                  <SelectTrigger
                    id="restore-target"
                    aria-label="Target App Node"
                    className="w-full"
                  >
                    <SelectValue />
                  </SelectTrigger>
                </div>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    {items.map(({ value, label }) => (
                      <SelectItem key={value} value={value}>
                        {label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
              {nodeChoice.nodes.isError && (
                <p role="status" className="m-0 text-meta text-muted-foreground">
                  Couldn't read the replacement App Nodes.
                </p>
              )}
              {chosen && (
                <>
                  <p className="m-0 text-meta text-warn">
                    For reassignment, shut down or isolate the source from traffic, agents and
                    shared services. Disconnected does not mean fenced.
                  </p>
                  <BackupCheck
                    label={`I confirm ${sourceName} is fenced and cannot serve traffic or write data`}
                    checked={fenceConfirmed}
                    onChange={setFenceConfirmed}
                  />
                </>
              )}
            </div>
          </fieldset>
          <div className={`${backupActions} justify-end`}>
            <Button variant="secondary" onClick={close}>
              {busy === "preview" ? "Cancel verification" : "Cancel"}
            </Button>
            <Button type="submit" disabled={!!busy || !targetReady}>
              {busy === "preview" ? "Verifying artifact…" : "Verify and preview"}
            </Button>
          </div>
          {busy === "preview" && (
            <p role="status" className="m-0 text-meta">
              Downloading and verifying the complete artifact. No App data has changed.
            </p>
          )}
          {problem?.field === "read_credentials" && !override && (
            <p className="m-0 text-meta">
              Turn on one-operation S3 read credentials and re-enter the Recovery Key.
            </p>
          )}
        </form>
      )}
    </div>
  );
}

const confirmationOf = (preview: VolumeRestorePreview) => ({
  confirmation: preview.confirmation,
  app_name: preview.target.app_name,
});
