import { useEffect, useRef, useState, type FormEvent } from "react";
import { useBackupDestination, useUpdateBackupDestination } from "@/api/backup-destination";
import type { BackupDestination } from "@/api/generated/domain";
import type { BackupDestinationRequest } from "@/api/generated/httpapi";
import { backupDestinationPath } from "@/api/paths";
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
import { explain } from "@/components/read-error";
import { Spinner } from "@/components/spinner";
import { Reading, SettingsSection } from "@/settings/SettingsSection";

const providers = {
  upcloud: {
    label: "UpCloud Object Storage",
    endpoint: "https://abcd1.upcloudobjects.com",
    region: "us-east-1",
    help: "Copy the S3 endpoint from your UpCloud Object Storage Overview. Use us-east-1 as the signing region if no region is specified.",
  },
  hetzner: {
    label: "Hetzner Object Storage",
    endpoint: "https://fsn1.your-objectstorage.com",
    region: "fsn1",
    help: "Use the bucket’s location code as the region (for example, fsn1) and the matching endpoint without the bucket name.",
  },
  custom: {
    label: "Custom S3-compatible storage",
    endpoint: "https://storage.example.com",
    region: "us-east-1",
    help: "Enter the HTTPS endpoint without the bucket name or a path, and the signing region your provider specifies.",
  },
};

function isProvider(value: string): value is keyof typeof providers {
  return Object.hasOwn(providers, value);
}

const fields = ["provider", "endpoint", "bucket", "region", "access_key", "secret_key"] as const;

export function BackupDestinationPanel() {
  const query = useBackupDestination();
  const destination = query.data?.destination;
  const [editing, setEditing] = useState(false);
  const [notice, setNotice] = useState("");

  return (
    <SettingsSection
      id="backup-destination"
      title="Backup destination"
      description={
        <>
          <p>Choose where new Database Backups are stored. Existing Backups stay where they are.</p>
          <p>
            S3 Backups need enough free disk space on the Node where Pantalan is installed to stage
            a full Backup before uploading. Pantalan removes that file after the upload is
            confirmed.
          </p>
          <p>
            Scheduled Backup retention in Pantalan applies to local Backups. Set bucket lifecycle
            rules to expire S3 objects. Changing the destination or deleting a Backup record does
            not delete its S3 object.
          </p>
        </>
      }
      api={backupDestinationPath}
    >
      {!query.data ? (
        <Reading query={query} what="the Backup destination" />
      ) : (
        <>
          {destination ? (
            <Facts
              facts={[
                [
                  "Provider",
                  isProvider(destination.provider)
                    ? providers[destination.provider].label
                    : destination.provider,
                ],
                ["Endpoint", <code>{destination.endpoint}</code>],
                ["Bucket", destination.bucket],
                ["Region", <code>{destination.region}</code>],
              ]}
            />
          ) : (
            <p className="m-0 px-4 py-3 text-meta">New Backups are stored on this Node.</p>
          )}
          {editing ? (
            <DestinationForm
              destination={destination}
              onCancel={() => setEditing(false)}
              onSaved={() => {
                setEditing(false);
                setNotice("Backup destination saved.");
              }}
            />
          ) : (
            <div className="flex flex-wrap items-center gap-2 border-t px-4 py-3">
              <button
                type="button"
                className={buttonClass.secondary}
                onClick={() => {
                  setNotice("");
                  setEditing(true);
                }}
              >
                {destination ? "Edit destination" : "Set up S3 destination"}
              </button>
              {destination && (
                <RemoveDestination
                  onRemoved={() => setNotice("Now storing new Backups locally.")}
                />
              )}
              {notice && (
                <span role="status" className="text-meta">
                  {notice}
                </span>
              )}
            </div>
          )}
        </>
      )}
    </SettingsSection>
  );
}

function DestinationForm({
  destination,
  onCancel,
  onSaved,
}: {
  destination?: BackupDestination | null;
  onCancel: () => void;
  onSaved: () => void;
}) {
  const update = useUpdateBackupDestination();
  const [provider, setProvider] = useState(
    destination && isProvider(destination.provider) ? destination.provider : "upcloud",
  );
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const form = useRef<HTMLFormElement>(null);
  const preset = providers[provider];
  const { byField, other } = errorsFor(error, fields);

  useEffect(() => {
    if (!pending) focusFieldOf(form.current, error);
  }, [error, pending]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const value = (name: (typeof fields)[number]) => String(data.get(name) ?? "");
    const json: BackupDestinationRequest = {
      provider,
      endpoint: value("endpoint").trim(),
      bucket: value("bucket").trim(),
      region: value("region").trim(),
      access_key: value("access_key"),
      secret_key: value("secret_key"),
    };
    setError(null);
    setPending(true);
    try {
      await update(json);
      onSaved();
    } catch (e) {
      setError(e);
      setPending(false);
    }
  }

  return (
    <form ref={form} onSubmit={submit} className="border-t px-4 py-3">
      <fieldset disabled={pending} className="m-0 grid min-w-0 gap-3 border-0 p-0">
        <legend className="sr-only">S3 Backup destination</legend>
        {other && <FormAlert>{other}</FormAlert>}
        <Field label="Provider" hint={preset.help} error={byField.provider}>
          {(control) => (
            <select
              {...control}
              name="provider"
              value={provider}
              onChange={(e) => {
                if (isProvider(e.target.value)) setProvider(e.target.value);
              }}
              className={inputClass}
            >
              {Object.entries(providers).map(([id, { label }]) => (
                <option key={id} value={id}>
                  {label}
                </option>
              ))}
            </select>
          )}
        </Field>
        <Field label="HTTPS endpoint" error={byField.endpoint}>
          {(control) => (
            <input
              {...control}
              name="endpoint"
              type="url"
              required
              defaultValue={destination?.endpoint}
              placeholder={preset.endpoint}
              spellCheck={false}
              className={inputClass}
            />
          )}
        </Field>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Bucket" error={byField.bucket}>
            {(control) => (
              <input
                {...control}
                name="bucket"
                required
                defaultValue={destination?.bucket}
                spellCheck={false}
                className={inputClass}
              />
            )}
          </Field>
          <Field label="Region" error={byField.region}>
            {(control) => (
              <input
                {...control}
                name="region"
                required
                defaultValue={destination?.region}
                placeholder={preset.region}
                spellCheck={false}
                className={inputClass}
              />
            )}
          </Field>
        </div>
        <p className="m-0 text-meta text-muted-foreground">
          Enter both keys every time you save. Saved credentials are never shown again.
        </p>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Access key" error={byField.access_key}>
            {(control) => (
              <input
                {...control}
                name="access_key"
                type="password"
                required
                autoComplete="off"
                className={inputClass}
              />
            )}
          </Field>
          <Field label="Secret key" error={byField.secret_key}>
            {(control) => (
              <input
                {...control}
                name="secret_key"
                type="password"
                required
                autoComplete="off"
                className={inputClass}
              />
            )}
          </Field>
        </div>
        <div className="flex flex-wrap gap-2">
          <button type="submit" className={buttonClass.primary}>
            {pending && <Spinner />}
            Save destination
          </button>
          <button type="button" className={buttonClass.secondary} onClick={onCancel}>
            Cancel
          </button>
        </div>
      </fieldset>
    </form>
  );
}

function RemoveDestination({ onRemoved }: { onRemoved: () => void }) {
  const update = useUpdateBackupDestination();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>(null);

  return (
    <Dialog
      label="Remove destination"
      openerClass={buttonClass.danger}
      openerDisabled={pending}
      width="sm"
      described
      onOpen={() => setError(null)}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Remove the S3 destination?
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            New Backups will be stored on this Node. Existing Backups stay where they are. No S3
            objects will be deleted.
          </p>
          {error instanceof Error && <FormAlert>{explain(error)}</FormAlert>}
          <div className="flex justify-end gap-2">
            <button
              type="button"
              className={buttonClass.secondary}
              disabled={pending}
              onClick={close}
            >
              Cancel
            </button>
            <button
              type="button"
              className={buttonClass.dangerConfirm}
              disabled={pending}
              onClick={async () => {
                setPending(true);
                try {
                  await update();
                  close();
                  onRemoved();
                } catch (e) {
                  setError(e);
                } finally {
                  setPending(false);
                }
              }}
            >
              {pending && <Spinner />}
              Remove S3 destination
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}
