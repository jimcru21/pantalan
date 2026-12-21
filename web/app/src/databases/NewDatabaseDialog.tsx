import { useRef, useState, type FormEvent, type ReactNode } from "react";
import { RefreshCw } from "lucide-react";
import { useCreateDatabase, useDatabaseConnection } from "@/api/databases";
import { EngineRedis, type NodeCapacity } from "@/api/generated/domain";
import type { Database, DatabaseSettings } from "@/api/generated/httpapi";
import { useAppNodeCapacity, useNodes } from "@/api/nodes";
import { CopyButton } from "@/components/copy-button";
import { Modal, type DialogParts } from "@/components/dialog";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Overcommit } from "@/components/overcommit";
import { Loading } from "@/components/spinner";
import { generatePassword, generateUsername } from "@/databases/credentials";
import { engines, sizes } from "@/databases/engines";
import { formatBytes } from "@/lib/format";
import { cn } from "@/lib/utils";

/**
 * The Project's New Database: engine, version and Size on one side, the
 * name and credentials on the other, the credentials generated as it
 * opens; a Redis Database's is its password alone, and it has Persistence
 * to choose. Once created, it shows the connection URL to copy. Mounted
 * only while open, so each opening starts afresh.
 */
export function NewDatabaseDialog({
  projectId,
  open,
  onClose,
}: {
  projectId: string;
  open: boolean;
  onClose: () => void;
}) {
  return (
    <Modal open={open} onClose={onClose} width="xl" lazy>
      {(parts) => <NewDatabase projectId={projectId} {...parts} />}
    </Modal>
  );
}

const [firstEngine] = Object.keys(engines) as [string];

const fields = [
  "name",
  "node_id",
  "engine",
  "version",
  "persistence",
  "size",
  "username",
  "database_name",
  "password",
] as const;

const persistences = [
  {
    on: true,
    label: "On",
    explained: "Its data survives restarts. Once its memory is full, writes fail.",
  },
  {
    on: false,
    label: "Off",
    explained:
      "A cache: its data is lost when it stops, restarts or is resized. Once its memory is full, the least recently used data is dropped.",
  },
];

function NewDatabase({ projectId, ...parts }: { projectId: string } & DialogParts) {
  const create = useCreateDatabase();
  if (create.data) return <Created db={create.data} {...parts} />;
  return <Settings projectId={projectId} create={create} {...parts} />;
}

function Settings({
  projectId,
  create,
  titleId,
  close,
}: { projectId: string; create: ReturnType<typeof useCreateDatabase> } & DialogParts) {
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(create.error, fields);
  const nodes = useNodes();
  const options = nodes.data?.filter((node) => node.can_place_app) ?? [];
  const [values, setValues] = useState<DatabaseSettings>(() => ({
    project_id: projectId,
    name: "",
    engine: firstEngine,
    version: engines[firstEngine]!.versions[0]!,
    size: sizes[0]!.size,
    username: generateUsername(),
    database_name: "app",
    password: generatePassword(),
    persistence: true,
  }));
  const selected = values.node_id ?? (options.length === 1 ? options[0]?.id : undefined);
  const nodeId = options.find((node) => node.id === selected)?.id ?? "";
  const node = useAppNodeCapacity(nodeId).data;
  const placeholder =
    nodes.error && !nodes.data
      ? "Couldn't read the App Nodes"
      : !nodes.data
        ? "Reading the App Nodes…"
        : options.length
          ? "Choose an App Node"
          : "No App Nodes can be reached";
  const set = (patch: Partial<DatabaseSettings>) => setValues((v) => ({ ...v, ...patch }));
  const text = (key: "name" | "username" | "password" | "database_name") =>
    function Input(c: object) {
      return (
        <input
          {...c}
          name={key}
          className={cn(inputClass, key !== "name" && "font-mono")}
          autoComplete="off"
          spellCheck={false}
          value={values[key]}
          onChange={(e) => set({ [key]: e.target.value })}
        />
      );
    };

  const redis = values.engine === EngineRedis;

  function submit(event: FormEvent) {
    event.preventDefault();
    if (!nodeId) return;
    const settings = redis
      ? { ...values, node_id: nodeId, username: undefined, database_name: undefined }
      : { ...values, node_id: nodeId, persistence: undefined };
    create.mutateAsync(settings).catch((err: unknown) => focusFieldOf(form.current, err));
  }

  return (
    <form ref={form} onSubmit={submit} noValidate className="grid gap-5 p-5">
      <h2 id={titleId} className="m-0 text-base font-semibold">
        New Database
      </h2>
      {other && <FormAlert>{other}</FormAlert>}
      <div className="grid gap-6 sm:grid-cols-2">
        <div className="grid content-start gap-4">
          <Choices legend="Engine" error={byField.engine}>
            <div className="grid grid-cols-3 gap-2">
              {Object.entries(engines).map(([engine, { label, Logo }]) => (
                <label key={engine} className={cn(choice, "grid gap-1 p-3")}>
                  <input
                    type="radio"
                    name="engine"
                    aria-label={label}
                    className="sr-only"
                    checked={values.engine === engine}
                    onChange={() => set({ engine, version: engines[engine]!.versions[0]! })}
                  />
                  <Logo className="size-6" />
                  <span className="font-semibold">{label}</span>
                </label>
              ))}
            </div>
          </Choices>
          <Choices legend="Version" error={byField.version}>
            <div className="flex flex-wrap gap-1.5">
              {engines[values.engine]!.versions.map((version) => (
                <label
                  key={version}
                  className={cn(choice, "rounded-full px-3 py-1 font-mono text-code")}
                >
                  <input
                    type="radio"
                    name="version"
                    className="sr-only"
                    checked={values.version === version}
                    onChange={() => set({ version })}
                  />
                  {version}
                </label>
              ))}
            </div>
          </Choices>
          {redis && (
            <Choices legend="Persistence" error={byField.persistence}>
              <div className="grid gap-1.5">
                {persistences.map(({ on, label, explained }) => (
                  <label key={label} className={cn(choice, "grid gap-0.5 px-3 py-2")}>
                    <input
                      type="radio"
                      name="persistence"
                      className="sr-only"
                      checked={values.persistence === on}
                      onChange={() => set({ persistence: on })}
                    />
                    <span className="font-semibold">{label}</span>{" "}
                    <span className="text-meta text-muted-foreground">{explained}</span>
                  </label>
                ))}
              </div>
            </Choices>
          )}
          <Field label="App Node" error={byField.node_id}>
            {(c) => (
              <select
                {...c}
                name="node_id"
                required
                className={`${inputClass} h-10`}
                value={nodeId}
                onChange={(e) => set({ node_id: e.target.value })}
                disabled={options.length === 0}
              >
                <option value="" disabled>
                  {placeholder}
                </option>
                {options.map((node) => (
                  <option key={node.id} value={node.id}>
                    {node.name}
                  </option>
                ))}
              </select>
            )}
          </Field>
          <Choices legend="Size" error={byField.size}>
            <SizeChoices node={node} value={values.size} onChange={(size) => set({ size })} />
            <Overcommit node={node} bytes={sizeBytes(values.size)} />
          </Choices>
        </div>
        <div className="grid content-start gap-4">
          <Field
            label="Name"
            error={byField.name}
            hint="Apps in this Project reach the Database by it."
          >
            {text("name")}
          </Field>
          <div className="flex items-center justify-between gap-2">
            <p className="m-0 text-meta font-medium">Credentials</p>
            {!redis && (
              <button
                type="button"
                className={buttonClass.small}
                onClick={() => set({ username: generateUsername(), password: generatePassword() })}
              >
                <RefreshCw aria-hidden className="size-3.5" /> Regenerate both
              </button>
            )}
          </div>
          {!redis && (
            <Field label="Username" error={byField.username}>
              {(c) => (
                <div className="flex gap-2">
                  {text("username")(c)}
                  <Generate what="username" onClick={() => set({ username: generateUsername() })} />
                </div>
              )}
            </Field>
          )}
          <Field label="Password" error={byField.password} hint="Letters and digits only.">
            {(c) => (
              <div className="flex gap-2">
                {text("password")(c)}
                <Generate what="password" onClick={() => set({ password: generatePassword() })} />
              </div>
            )}
          </Field>
          {!redis && (
            <Field label="Database name" error={byField.database_name}>
              {text("database_name")}
            </Field>
          )}
        </div>
      </div>
      <div className="flex gap-2.5">
        <button
          type="submit"
          className={buttonClass.primary}
          disabled={create.isPending || !nodeId}
        >
          {create.isPending ? "Creating…" : "Create Database"}
        </button>
        <button type="button" className={buttonClass.secondary} onClick={close}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/**
 * The Sizes as cards, each with its CPU, memory and connections; those
 * larger than the Node are unavailable. Until the Node's totals are
 * known, every Size is offered.
 */
export function SizeChoices({
  node,
  value,
  disabled,
  onChange,
}: {
  node?: NodeCapacity;
  value?: string;
  disabled?: boolean;
  onChange: (size: string) => void;
}) {
  const tooLarge = (s: (typeof sizes)[number]) =>
    !!node && (s.cpus > node.cpus || s.bytes > node.memory);
  return (
    <>
      <div className="grid gap-1.5">
        {sizes.map((s) => (
          <label
            key={s.size}
            className={cn(
              choice,
              "flex items-baseline gap-3 px-3 py-2 has-disabled:cursor-not-allowed has-disabled:opacity-50 has-disabled:hover:border-border",
            )}
          >
            <input
              type="radio"
              name="size"
              className="sr-only"
              disabled={disabled || tooLarge(s)}
              checked={value === s.size}
              onChange={() => onChange(s.size)}
            />
            <span className="font-semibold">{s.label}</span>{" "}
            <span className="ml-auto text-meta text-muted-foreground">
              {s.cpu} CPU · {s.memory} · {s.connections} connections
            </span>
          </label>
        ))}
      </div>
      {node && sizes.some(tooLarge) && (
        <p className="m-0 text-meta text-muted-foreground">
          Sizes larger than this Node are unavailable: it has {node.cpus} CPU and{" "}
          {formatBytes(node.memory)} of memory.
        </p>
      )}
    </>
  );
}

/** The memory, in bytes, Size `size` gives a Database; 0 for none. */
export const sizeBytes = (size?: string) => sizes.find((s) => s.size === size)?.bytes ?? 0;

// A radio as a card: the input is visually hidden, the label shows its state.
const choice =
  "cursor-pointer rounded-md border hover:border-primary has-checked:border-primary has-checked:bg-accent has-focus-visible:ring-3 has-focus-visible:ring-ring";

function Choices({
  legend,
  error,
  children,
}: {
  legend: string;
  error?: string;
  children: ReactNode;
}) {
  return (
    <fieldset className="m-0 grid gap-2 border-0 p-0">
      <legend className="mb-2 p-0 text-meta font-medium">{legend}</legend>
      {children}
      {error && <p className="m-0 text-meta text-destructive">{error}</p>}
    </fieldset>
  );
}

/** After Create: the Connection URL, and where to add it to an App's env vars. */
function Created({ db, titleId, close }: { db: Database } & DialogParts) {
  const connection = useDatabaseConnection(db.id);
  return (
    <div className="grid gap-4 p-5">
      <h2 id={titleId} className="m-0 text-base font-semibold">
        {db.name} is starting
      </h2>
      <p className="m-0 text-meta text-muted-foreground">
        Add the Connection URL in an App's env vars, under "Databases in this Project". Apps in this
        Project reach the Database at{" "}
        <code className="font-mono text-code">{db.internal_name}</code>.
      </p>
      {connection.data ? (
        <Field label="Connection URL">
          {(c) => (
            <div className="flex items-center gap-2">
              <input
                {...c}
                readOnly
                className={cn(inputClass, "font-mono")}
                value={connection.data.url}
                onFocus={(e) => e.target.select()}
              />
              <CopyButton text={connection.data.url} />
            </div>
          )}
        </Field>
      ) : connection.error ? (
        <FormAlert>{connection.error.message}</FormAlert>
      ) : (
        <Loading />
      )}
      <button
        type="button"
        className={cn(buttonClass.primary, "justify-self-start")}
        onClick={close}
      >
        Done
      </button>
    </div>
  );
}

/** A Generate button beside a credential's input. */
export function Generate({ what, onClick }: { what: string; onClick: () => void }) {
  return (
    <button
      type="button"
      aria-label={`Generate ${what}`}
      className={cn(buttonClass.secondary, "shrink-0 gap-1.5")}
      onClick={onClick}
    >
      <RefreshCw aria-hidden className="size-3.5" /> Generate
    </button>
  );
}
