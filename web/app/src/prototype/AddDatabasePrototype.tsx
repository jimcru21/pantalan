// PROTOTYPE (throwaway, never merge): three variants of the Add chooser, the Database
// create form and how Databases show on the Project page, on the existing
// /projects/:projectId route, switched with ?variant=A|B|C. Nothing is saved:
// Databases live in memory and vanish on reload, and the App entries create nothing.
import { useEffect, useState, type ReactNode } from "react";
import { useSearchParams } from "react-router";
import {
  ArrowLeft,
  Check,
  ChevronLeft,
  ChevronRight,
  Container,
  Database,
  GitBranch,
  Plus,
  RefreshCw,
} from "lucide-react";
import type { AppListItem } from "@/api/generated/httpapi";
import { BuildImage } from "@/api/generated/domain";
import { AppCards } from "@/apps/AppCards";
import { AppForm, newApp } from "@/apps/AppForm";
import { buttonClass, Field, inputClass } from "@/components/form";
import { cn } from "@/lib/utils";

const variants = {
  A: "List chooser, one-column form",
  B: "Dropdown menu, two-pane form",
  C: "Tile chooser, three-step wizard",
} as const;
type Variant = keyof typeof variants;

const engines = {
  postgresql: { label: "PostgreSQL", versions: ["18", "17", "16", "15"], port: 5432, admin: "pgAdmin" },
  mariadb: { label: "MariaDB", versions: ["12.3", "11.8", "11.4", "10.11"], port: 3306, admin: "phpMyAdmin" },
} as const;
type Engine = keyof typeof engines;

// Example values from the Sizes research; the final list is its own ticket.
const sizes = [
  { name: "Small", cpu: "0.5", mem: "256 MB" },
  { name: "Medium", cpu: "1", mem: "512 MB" },
  { name: "Large", cpu: "1", mem: "1 GB" },
  { name: "XLarge", cpu: "2", mem: "2 GB" },
  { name: "2XLarge", cpu: "2", mem: "4 GB" },
];

type Draft = {
  name: string;
  engine: Engine;
  version: string;
  size: string;
  username: string;
  password: string;
  dbname: string;
};
type Db = Draft;

const pick = (chars: string, n: number) =>
  Array.from(crypto.getRandomValues(new Uint32Array(n)), (x) => chars[x % chars.length]).join("");
const lower = "abcdefghijklmnopqrstuvwxyz";
const genPassword = () => pick(lower + lower.toUpperCase() + "0123456789", 32);
const genUsername = () => "u_" + pick(lower + "0123456789", 10);
const internal = (name: string) => name.toLowerCase().replace(/[^a-z0-9]+/g, "-") || "database";
const urlOf = (d: Db) =>
  (d.engine === "postgresql" ? "postgresql" : "mariadb") +
  "://" + d.username + ":" + d.password + "@" + internal(d.name) + ":" + engines[d.engine].port + "/" + d.dbname;

const blank = (filled: boolean): Draft => ({
  name: "",
  engine: "postgresql",
  version: "18",
  size: "Small",
  username: filled ? genUsername() : "",
  password: filled ? genPassword() : "",
  dbname: filled ? "app" : "",
});

const seed: Db[] = [
  { ...blank(true), name: "main-db" },
  { ...blank(true), name: "legacy-sql", engine: "mariadb", version: "11.8", size: "Medium" },
];

type Flow = null | "choose" | "github" | "image" | "database" | { created: Db };

const sources = [
  { key: "github", Icon: GitBranch, title: "GitHub repository", text: "Build and deploy an App from a repository." },
  { key: "image", Icon: Container, title: "Docker image", text: "Run an App from an Image, with no build." },
  { key: "database", Icon: Database, title: "Database", text: "PostgreSQL or MariaDB with its own storage." },
] as const;

/** The prototype's two halves for the Project page: the Add button and the page body. */
export function useAddDatabasePrototype(projectId: string) {
  const [params] = useSearchParams();
  const v = params.get("variant") ?? "A";
  const variant: Variant = v in variants ? (v as Variant) : "A";
  const [dbs, setDbs] = useState<Db[]>(seed);
  const [flow, setFlow] = useState<Flow>(null);
  const [menu, setMenu] = useState(false);
  const close = () => setFlow(null);
  const create = (d: Draft) => {
    setDbs((all) => [...all, d]);
    setFlow({ created: d });
  };

  const addButton = (
    <span className="relative">
      <button
        type="button"
        className={buttonClass.primary}
        onClick={() => (variant === "B" ? setMenu((m) => !m) : setFlow("choose"))}
      >
        <Plus className="size-4" /> Add
      </button>
      {variant === "B" && menu && (
        <ul className="absolute right-0 z-20 m-0 mt-1 grid w-56 list-none rounded-md border bg-card p-1 shadow-card">
          {sources.map(({ key, Icon, title }) => (
            <li key={key}>
              <button
                type="button"
                className="flex w-full cursor-pointer items-center gap-2.5 rounded-sm px-2.5 py-2 text-left hover:bg-secondary"
                onClick={() => {
                  setMenu(false);
                  setFlow(key);
                }}
              >
                <Icon className="size-4 text-muted-foreground" /> {title}
              </button>
            </li>
          ))}
        </ul>
      )}
    </span>
  );

  const appForm = (image: boolean) => (
    <Modal title={image ? "New App from a Docker image" : "New App from GitHub"} onClose={close}>
      <p className="m-0 text-meta text-muted-foreground">
        Prototype: today's App form, opened on this Source. Create App does nothing here.
      </p>
      <AppForm
        bare
        initial={{ ...newApp, project_id: projectId, ...(image && { build_type: BuildImage }) }}
        submitLabel="Create App"
        onCancel={close}
        onSubmit={() => Promise.resolve(close())}
        error={null}
        pending={false}
      />
    </Modal>
  );

  const dialogs = (
    <>
      {flow === "choose" && variant === "A" && (
        <Modal title="Add to this Project" onClose={close} narrow>
          <ul className="m-0 grid list-none gap-1 p-0">
            {sources.map(({ key, Icon, title }) => (
              <li key={key}>
                <button
                  type="button"
                  onClick={() => setFlow(key)}
                  className="flex w-full cursor-pointer items-center gap-3 rounded-md px-3 py-3 text-left hover:bg-secondary"
                >
                  <Icon className="size-5 text-muted-foreground" />
                  <span className="font-medium">{title}</span>
                  <ChevronRight className="ml-auto size-4 text-muted-foreground" />
                </button>
              </li>
            ))}
          </ul>
        </Modal>
      )}
      {flow === "choose" && variant === "C" && (
        <Modal title="What do you want to add?" onClose={close} wide>
          <div className="grid gap-3 sm:grid-cols-3">
            {sources.map(({ key, Icon, title, text }) => (
              <button
                key={key}
                type="button"
                onClick={() => setFlow(key)}
                className="grid cursor-pointer justify-items-start gap-2 rounded-md border bg-card p-4 text-left hover:border-primary"
              >
                <span className="grid size-10 place-items-center rounded-full bg-secondary">
                  <Icon className="size-5" />
                </span>
                <span className="font-semibold">{title}</span>
                <span className="text-meta text-muted-foreground">{text}</span>
              </button>
            ))}
          </div>
        </Modal>
      )}
      {flow === "github" && appForm(false)}
      {flow === "image" && appForm(true)}
      {flow === "database" && variant === "A" && (
        <FormA onBack={() => setFlow("choose")} onClose={close} onCreate={create} />
      )}
      {flow === "database" && variant === "B" && <FormB onClose={close} onCreate={create} />}
      {flow === "database" && variant === "C" && (
        <FormC onBack={() => setFlow("choose")} onClose={close} onCreate={create} />
      )}
      {flow && typeof flow === "object" && <Created db={flow.created} onClose={close} />}
      <Switcher current={variant} />
    </>
  );

  const body = (apps: AppListItem[]) => {
    // Databases join the canvas as fake list items. The first App is given a made-up
    // Link to the first Database, so an arrow shows what a real one would look like.
    const fakes = dbs.map(
      (d) =>
        ({
          id: "db:" + d.name,
          name: d.name,
          project_id: projectId,
          internal_name: internal(d.name),
          domains: [],
          links: [],
          build_type: "",
          branch: "",
          image: "",
        }) as unknown as AppListItem,
    );
    const items = [
      ...apps.map((app, i) => (i === 0 && fakes[0] ? { ...app, links: [...app.links, fakes[0].id] } : app)),
      ...fakes,
    ];
    const meta = new Map(
      dbs.map((d) => ["db:" + d.name, { engine: engines[d.engine].label, version: d.version, size: d.size }]),
    );
    return (
      <>
        <AppCards apps={items} projectId={projectId} databases={meta} />
        {dialogs}
      </>
    );
  };

  return { addButton, body };
}

function Modal({
  title,
  onClose,
  narrow,
  wide,
  children,
}: {
  title: ReactNode;
  onClose: () => void;
  narrow?: boolean;
  wide?: boolean;
  children: ReactNode;
}) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  });
  return (
    <div className="fixed inset-0 z-40 grid place-items-center bg-black/40 p-4" onMouseDown={onClose}>
      <div
        role="dialog"
        aria-modal
        onMouseDown={(e) => e.stopPropagation()}
        className={cn(
          "grid max-h-[calc(100dvh-2rem)] w-full gap-4 overflow-y-auto rounded-md border bg-card p-5 shadow-card",
          narrow ? "max-w-md" : wide ? "max-w-4xl" : "max-w-2xl",
        )}
      >
        <h2 className="m-0 text-base font-semibold">{title}</h2>
        {children}
      </div>
    </div>
  );
}

type Set = (patch: Partial<Draft>) => void;
function useDraft(filled: boolean): [Draft, Set] {
  const [d, setD] = useState(() => blank(filled));
  return [d, (patch) => setD((old) => ({ ...old, ...patch }))];
}

const textInput = (d: Draft, set: Set, key: "name" | "username" | "password" | "dbname") =>
  function Control(c: object) {
    return (
      <input
        {...c}
        className={cn(inputClass, key !== "name" && "font-mono")}
        autoComplete="off"
        spellCheck={false}
        value={d[key]}
        onChange={(e) => set({ [key]: e.target.value })}
      />
    );
  };

function Generate({ onClick }: { onClick: () => void }) {
  return (
    <button type="button" className={cn(buttonClass.secondary, "shrink-0 gap-1.5")} onClick={onClick}>
      <RefreshCw className="size-3.5" /> Generate
    </button>
  );
}

/** Username, password and database name, each Generate beside its own field. */
function Credentials({ d, set }: { d: Draft; set: Set }) {
  return (
    <>
      <Field label="Username">
        {(c) => (
          <div className="flex gap-2">
            {textInput(d, set, "username")(c)}
            <Generate onClick={() => set({ username: genUsername() })} />
          </div>
        )}
      </Field>
      <Field label="Password" hint={d.password.length + " characters. Generate makes 32 letters and digits."}>
        {(c) => (
          <div className="flex gap-2">
            {textInput(d, set, "password")(c)}
            <Generate onClick={() => set({ password: genPassword() })} />
          </div>
        )}
      </Field>
      <Field label="Database name" hint="The first database created inside the server.">
        {textInput(d, set, "dbname")}
      </Field>
    </>
  );
}

function Footer({ d, onClose, onCreate, back }: { d: Draft; onClose: () => void; onCreate: (d: Draft) => void; back?: ReactNode }) {
  const ready = d.name && d.username && d.password && d.dbname;
  return (
    <div className="flex gap-2.5">
      {back}
      <button type="button" disabled={!ready} className={buttonClass.primary} onClick={() => onCreate(d)}>
        Create Database
      </button>
      <button type="button" className={buttonClass.secondary} onClick={onClose}>
        Cancel
      </button>
    </div>
  );
}

type FormProps = { onClose: () => void; onCreate: (d: Draft) => void; onBack?: () => void };

/** A: everything in one column, selects for engine, version and Size, empty credentials. */
function FormA({ onBack, onClose, onCreate }: FormProps) {
  const [d, set] = useDraft(false);
  return (
    <Modal
      onClose={onClose}
      title={
        <span className="flex items-center gap-2">
          <button type="button" aria-label="Back" className={buttonClass.icon} onClick={onBack}>
            <ArrowLeft className="size-4" />
          </button>
          New Database
        </span>
      }
    >
      <Field label="Name">{textInput(d, set, "name")}</Field>
      <div className="grid gap-4 sm:grid-cols-3">
        <Field label="Engine">
          {(c) => (
            <select
              {...c}
              className={inputClass + " h-10"}
              value={d.engine}
              onChange={(e) => {
                const engine = e.target.value as Engine;
                set({ engine, version: engines[engine].versions[0] });
              }}
            >
              {Object.entries(engines).map(([k, e]) => (
                <option key={k} value={k}>{e.label}</option>
              ))}
            </select>
          )}
        </Field>
        <Field label="Version">
          {(c) => (
            <select {...c} className={inputClass + " h-10"} value={d.version} onChange={(e) => set({ version: e.target.value })}>
              {engines[d.engine].versions.map((ver) => (
                <option key={ver}>{ver}</option>
              ))}
            </select>
          )}
        </Field>
        <Field label="Size">
          {(c) => (
            <select {...c} className={inputClass + " h-10"} value={d.size} onChange={(e) => set({ size: e.target.value })}>
              {sizes.map((s) => (
                <option key={s.name} value={s.name}>
                  {s.name}: {s.cpu} CPU, {s.mem}
                </option>
              ))}
            </select>
          )}
        </Field>
      </div>
      <Credentials d={d} set={set} />
      <Footer d={d} onClose={onClose} onCreate={onCreate} />
    </Modal>
  );
}

function EngineTiles({ d, set }: { d: Draft; set: Set }) {
  return (
    <div className="grid grid-cols-2 gap-2">
      {(Object.keys(engines) as Engine[]).map((k) => (
        <button
          key={k}
          type="button"
          aria-pressed={d.engine === k}
          onClick={() => set({ engine: k, version: engines[k].versions[0] })}
          className="grid cursor-pointer gap-1 rounded-md border p-3 text-left hover:border-primary aria-pressed:border-primary aria-pressed:bg-accent"
        >
          <Database className="size-5" />
          <span className="font-semibold">{engines[k].label}</span>
          <span className="text-xs text-muted-foreground">with {engines[k].admin}</span>
        </button>
      ))}
    </div>
  );
}

function VersionPills({ d, set }: { d: Draft; set: Set }) {
  return (
    <div className="flex flex-wrap gap-1.5">
      {engines[d.engine].versions.map((ver) => (
        <button
          key={ver}
          type="button"
          aria-pressed={d.version === ver}
          onClick={() => set({ version: ver })}
          className="cursor-pointer rounded-full border px-3 py-1 font-mono text-code hover:border-primary aria-pressed:border-primary aria-pressed:bg-accent"
        >
          {ver}
        </button>
      ))}
    </div>
  );
}

function SizeCards({ d, set, cols }: { d: Draft; set: Set; cols?: boolean }) {
  return (
    <div className={cn("grid gap-1.5", cols && "sm:grid-cols-5")}>
      {sizes.map((s) => (
        <button
          key={s.name}
          type="button"
          aria-pressed={d.size === s.name}
          onClick={() => set({ size: s.name })}
          className={cn(
            "cursor-pointer gap-x-3 rounded-md border px-3 py-2 text-left hover:border-primary aria-pressed:border-primary aria-pressed:bg-accent",
            cols ? "grid" : "flex items-baseline",
          )}
        >
          <span className="font-semibold">{s.name}</span>
          <span className={cn("text-meta text-muted-foreground", !cols && "ml-auto")}>
            {s.cpu} CPU · {s.mem}
          </span>
        </button>
      ))}
    </div>
  );
}

const legend = "m-0 text-meta font-medium";

/** B: two panes on one screen, tiles and cards to pick from, credentials generated already. */
function FormB({ onClose, onCreate }: FormProps) {
  const [d, set] = useDraft(true);
  return (
    <Modal title="New Database" onClose={onClose} wide>
      <div className="grid gap-6 sm:grid-cols-2">
        <div className="grid content-start gap-3">
          <p className={legend}>Engine</p>
          <EngineTiles d={d} set={set} />
          <p className={legend}>Version</p>
          <VersionPills d={d} set={set} />
          <p className={legend}>Size</p>
          <SizeCards d={d} set={set} />
        </div>
        <div className="grid content-start gap-4">
          <Field label="Name">{textInput(d, set, "name")}</Field>
          <div className="flex items-center justify-between">
            <p className={legend}>Credentials, generated for you</p>
            <button
              type="button"
              className={buttonClass.small}
              onClick={() => set({ username: genUsername(), password: genPassword() })}
            >
              <RefreshCw className="size-3.5" /> Regenerate both
            </button>
          </div>
          <Credentials d={d} set={set} />
        </div>
      </div>
      <Footer d={d} onClose={onClose} onCreate={onCreate} />
    </Modal>
  );
}

const steps = ["Engine", "Size", "Credentials"];

/** C: one decision per step, with a summary of the picks so far. */
function FormC({ onBack, onClose, onCreate }: FormProps) {
  const [d, set] = useDraft(false);
  const [step, setStep] = useState(0);
  return (
    <Modal title="New Database" onClose={onClose}>
      <ol className="m-0 flex list-none gap-2 p-0 text-meta">
        {steps.map((s, i) => (
          <li
            key={s}
            aria-current={i === step ? "step" : undefined}
            className="flex flex-1 items-center gap-2 border-t-2 pt-2 text-muted-foreground aria-[current]:border-primary aria-[current]:font-semibold aria-[current]:text-foreground"
          >
            {i < step ? <Check className="size-4" /> : i + 1 + "."} {s}
          </li>
        ))}
      </ol>
      {step === 0 && (
        <>
          <Field label="Name">{textInput(d, set, "name")}</Field>
          <EngineTiles d={d} set={set} />
          <VersionPills d={d} set={set} />
        </>
      )}
      {step === 1 && <SizeCards d={d} set={set} cols />}
      {step === 2 && (
        <>
          <p className="m-0 rounded-sm bg-secondary px-3 py-2 text-meta">
            {d.name || "Unnamed"}: {engines[d.engine].label} {d.version}, {d.size}
          </p>
          <button
            type="button"
            className={cn(buttonClass.secondary, "gap-1.5 justify-self-start")}
            onClick={() => set({ username: genUsername(), password: genPassword(), dbname: d.dbname || "app" })}
          >
            <RefreshCw className="size-3.5" /> Generate everything
          </button>
          <Credentials d={d} set={set} />
        </>
      )}
      {step < 2 ? (
        <div className="flex gap-2.5">
          <button type="button" className={buttonClass.secondary} onClick={step === 0 ? onBack : () => setStep(step - 1)}>
            Back
          </button>
          <button type="button" disabled={step === 0 && !d.name} className={buttonClass.primary} onClick={() => setStep(step + 1)}>
            Next
          </button>
        </div>
      ) : (
        <Footer
          d={d}
          onClose={onClose}
          onCreate={onCreate}
          back={
            <button type="button" className={buttonClass.secondary} onClick={() => setStep(1)}>
              Back
            </button>
          }
        />
      )}
    </Modal>
  );
}

/** After Create, in every variant: the connection URL to copy into an App's env vars. */
function Created({ db, onClose }: { db: Db; onClose: () => void }) {
  return (
    <Modal title={db.name + " is starting"} onClose={onClose}>
      <p className="m-0 text-meta text-muted-foreground">
        Copy this connection URL into an App's env vars. Apps in this Project reach the Database
        at <code className="font-mono text-code">{internal(db.name)}</code>.
      </p>
      <input readOnly className={cn(inputClass, "font-mono")} value={urlOf(db)} onFocus={(e) => e.target.select()} />
      <button type="button" className={cn(buttonClass.primary, "justify-self-start")} onClick={onClose}>
        Done
      </button>
    </Modal>
  );
}

/** The floating variant switcher: not part of any design, and absent from production builds. */
function Switcher({ current }: { current: Variant }) {
  const [, setParams] = useSearchParams();
  const keys = Object.keys(variants) as Variant[];
  const go = (by: number) => {
    const next = keys[(keys.indexOf(current) + by + keys.length) % keys.length]!;
    setParams({ variant: next }, { replace: true });
  };
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.target as HTMLElement).closest("input, textarea, select, [contenteditable]")) return;
      if (e.key === "ArrowLeft") go(-1);
      if (e.key === "ArrowRight") go(1);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  });
  if (!import.meta.env.DEV) return null;
  return (
    <div className="fixed bottom-4 left-1/2 z-50 flex -translate-x-1/2 items-center gap-2 rounded-full bg-black px-2 py-1.5 text-sm text-white shadow-lg">
      <button type="button" aria-label="Previous variant" className="cursor-pointer rounded-full p-1 hover:bg-white/20" onClick={() => go(-1)}>
        <ChevronLeft className="size-4" />
      </button>
      <span>
        {current} ({variants[current]})
      </span>
      <button type="button" aria-label="Next variant" className="cursor-pointer rounded-full p-1 hover:bg-white/20" onClick={() => go(1)}>
        <ChevronRight className="size-4" />
      </button>
    </div>
  );
}
