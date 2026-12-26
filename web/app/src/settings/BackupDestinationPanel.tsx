import { useEffect, useRef, useState, type FormEvent } from "react";
import { useBackupDestination, useUpdateBackupDestination } from "@/api/backup-destination";
import {
  BackupProviderCustom,
  BackupProviderHetzner,
  BackupProviderUpCloud,
  type BackupDestination,
} from "@/api/generated/domain";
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
import { docs } from "@/lib/docs";
import { useSettingsDraft } from "@/settings/SettingsDraftGuard";
import { Reading, SettingsSection } from "@/settings/SettingsSection";

const providers = [
  {
    id: BackupProviderUpCloud,
    label: "UpCloud Object Storage",
    endpoint: "https://abcd1.upcloudobjects.com",
    region: "us-east-1",
    help: "Copy the S3 endpoint from your UpCloud Object Storage Overview. Use us-east-1 as the signing region if no region is specified.",
  },
  {
    id: BackupProviderHetzner,
    label: "Hetzner Object Storage",
    endpoint: "https://fsn1.your-objectstorage.com",
    region: "fsn1",
    help: "Use the bucket’s location code as the region (for example, fsn1) and the matching endpoint without the bucket name.",
  },
  {
    id: BackupProviderCustom,
    label: "Custom S3-compatible storage",
    endpoint: "https://storage.example.com",
    region: "us-east-1",
    help: "Enter the HTTPS endpoint without the bucket name or a path, and the signing region your provider specifies.",
  },
] as const;

const fields = ["provider", "endpoint", "bucket", "region", "access_key", "secret_key"] as const;

export function BackupDestinationPanel() {
  const query = useBackupDestination();
  const destination = query.data?.destination;
  const [editing, setEditing] = useState(false);
  const [notice, setNotice] = useState("");
  const editButton = useRef<HTMLButtonElement>(null);
  const returnFocus = useRef(false);

  useEffect(() => {
    if (!editing && returnFocus.current) {
      returnFocus.current = false;
      editButton.current?.focus();
    }
  }, [editing, notice]);

  return (
    <SettingsSection
      id="backup-destination"
      title="Backup destination"
      description={
        <p>
          Choose where new Database Backups and off-Node Installation Backups go. Existing copies
          stay where they are.
        </p>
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
                  providers.find((preset) => preset.id === destination.provider)?.label ??
                    destination.provider,
                ],
                ["Endpoint", <code>{destination.endpoint}</code>],
                ["Bucket", <code>{destination.bucket}</code>],
                ["Region", <code>{destination.region}</code>],
              ]}
            />
          ) : (
            <p className="m-0 px-4 py-3 text-meta">New Backups are stored on this Node.</p>
          )}
          {destination && (
            <p className="m-0 px-4 pb-3 text-meta font-medium">Not verified by Pantalan</p>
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
            <div className="grid gap-2 border-t px-4 py-3">
              <div className="flex flex-wrap items-center gap-2">
                <button
                  ref={editButton}
                  type="button"
                  className={buttonClass.secondary}
                  onClick={() => {
                    returnFocus.current = true;
                    setNotice("");
                    setEditing(true);
                  }}
                >
                  {destination ? "Edit destination" : "Set up S3 destination"}
                </button>
                {destination && (
                  <RemoveDestination
                    onRemoved={() => {
                      returnFocus.current = true;
                      setNotice("Now storing new Backups locally.");
                    }}
                  />
                )}
              </div>
              {destination && (
                <div className="grid max-w-prose gap-1 text-meta">
                  <p className="m-0 text-muted-foreground">
                    To verify this destination, open a Database’s Backups tab and choose{" "}
                    <strong>Back up now</strong>. Then retrieve that exact object using your S3 read
                    credentials.
                  </p>
                  <a
                    href={docs.backupDestination}
                    target="_blank"
                    rel="noreferrer"
                    className="link"
                  >
                    How to verify and retrieve an S3 Backup
                  </a>
                </div>
              )}
            </div>
          )}
          <p role="status" className={notice ? "m-0 border-t px-4 py-3 text-meta" : "sr-only"}>
            {notice}
          </p>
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
  const initialProvider = destination?.provider ?? BackupProviderUpCloud;
  const [provider, setProvider] = useState(initialProvider);
  const [dirty, setDirty] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const form = useRef<HTMLFormElement>(null);
  const preset = providers.find((option) => option.id === provider) ?? providers[0];
  const { byField, other } = errorsFor(error, fields);
  useSettingsDraft("backup-destination", dirty);

  useEffect(() => {
    if (!pending) focusFieldOf(form.current, error);
  }, [error, pending]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const value = (name: (typeof fields)[number]) => String(data.get(name) ?? "");
    const json: BackupDestinationRequest = {
      provider: preset.id,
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
    <form
      ref={form}
      onSubmit={submit}
      onChange={(event) => {
        const data = new FormData(event.currentTarget);
        setDirty(
          data.get("provider") !== initialProvider ||
            data.get("endpoint") !== (destination?.endpoint ?? "") ||
            data.get("bucket") !== (destination?.bucket ?? "") ||
            data.get("region") !== (destination?.region ?? "") ||
            data.get("access_key") !== "" ||
            data.get("secret_key") !== "",
        );
      }}
      className="border-t px-4 py-3"
    >
      <fieldset disabled={pending} className="m-0 grid min-w-0 gap-3 border-0 p-0">
        <legend className="sr-only">S3 Backup destination</legend>
        {other && <FormAlert>{other}</FormAlert>}
        <details className="text-meta text-muted-foreground">
          <summary className="cursor-pointer">S3 disk space and retention</summary>
          <p className="my-2">
            The Node running Pantalan needs free disk space to stage a full Backup. Pantalan removes
            the staged file after confirming the upload.
          </p>
          <p className="m-0">
            Pantalan applies scheduled retention to local Backups only. Set bucket lifecycle rules
            to expire S3 objects. Changing the destination or deleting a Backup record does not
            delete its S3 object.
          </p>
        </details>
        <Field label="Provider" hint={preset.help} error={byField.provider}>
          {(control) => (
            <select
              {...control}
              name="provider"
              value={preset.id}
              onChange={(e) => setProvider(e.target.value)}
              className={inputClass}
            >
              {providers.map(({ id, label }) => (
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
        <div className="grid gap-3 @min-[28rem]:grid-cols-2">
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
        <div className="grid gap-3 @min-[28rem]:grid-cols-2">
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
        <p className="m-0 text-meta text-muted-foreground">
          Saving does not test the S3 connection or credentials.
        </p>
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
