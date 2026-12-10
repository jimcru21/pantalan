// PROTOTYPE (throwaway, never merge): three variants of the Database page on the
// throwaway route /databases/prototype, switched with ?variant=A|B|C. Nothing is
// real: one made-up Database lives in memory and every action is a stub.
import { useEffect, useState, type ReactNode } from "react";
import { useSearchParams } from "react-router";
import { ChevronDown, ChevronLeft, ChevronRight, ExternalLink } from "lucide-react";
import { pillClass } from "@/apps/DeploymentStatus";
import { CopyButton } from "@/components/copy-button";
import { buttonClass } from "@/components/form";
import { Facts, Panel, Table, Td } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";
import { Page } from "@/shell/Page";

const variants = {
  A: "Tabs like the App page",
  B: "One page with a side rail",
  C: "Three tabs, actions menu",
} as const;
type Variant = keyof typeof variants;

const name = "main-db";
const linked = "shop-web and worker";
const password = "q7Rk2mXv9LpT4wZc8NbH3sYd6FgJ1aQe";
const url = "postgresql://u_k3x9a7m2qd:" + password + "@main-db:5432/app";
const crumbs = [
  { to: "/projects", label: "Projects" },
  { to: "/projects", label: "Project" },
];
const sizes = [
  ["Small", "0.5 CPU", "256 MB", "30"],
  ["Medium", "1 CPU", "512 MB", "50"],
  ["Large", "1 CPU", "1 GB", "100"],
  ["XLarge", "2 CPU", "2 GB", "150"],
  ["2XLarge", "2 CPU", "4 GB", "200"],
] as const;

type State = "starting" | "running" | "stopped" | "failed";
type Backup = { id: number; at: string; kind: string; size: string; failed?: boolean };
const seed: Backup[] = [
  { id: 5, at: "2026-12-10 02:00", kind: "Scheduled", size: "", failed: true },
  { id: 4, at: "2026-12-09 14:12", kind: "Manual", size: "38 MB" },
  { id: 3, at: "2026-12-09 02:00", kind: "Scheduled", size: "38 MB" },
  { id: 2, at: "2026-12-08 02:00", kind: "Scheduled", size: "37 MB" },
  { id: 1, at: "2026-12-07 02:00", kind: "Scheduled", size: "37 MB" },
];

function useDb() {
  const [state, setState] = useState<State>("running");
  const [size, setSize] = useState<string>("Small");
  const [daily, setDaily] = useState(true);
  const [busy, setBusy] = useState<string | null>(null);
  const [backups, setBackups] = useState(seed);
  const [oom, setOom] = useState(true);
  const start = () => {
    setState("starting");
    setTimeout(() => setState("running"), 1200);
  };
  const add = (kind: string) =>
    setBackups((all) => [{ id: all.length + 1, at: "just now", kind, size: "38 MB" }, ...all]);
  const work = (label: string, kind: string) => {
    setBusy(label);
    setTimeout(() => {
      add(kind);
      setBusy(null);
    }, 1500);
  };
  return {
    state,
    size,
    daily,
    busy,
    backups,
    oom,
    setDaily,
    start,
    stop: () => setState("stopped"),
    dismissOom: () => setOom(false),
    resize: (next: string) => {
      if (next === size) return;
      if (!confirm("Change Size to " + next + "? " + name + " restarts, and " + linked + " lose their connections for a few seconds.")) return;
      setSize(next);
      setOom(false);
      if (state === "running") start();
    },
    backUp: () => work("Backing up", "Manual"),
    restore: (b: Backup) => {
      if (prompt("Restore replaces everything in " + name + " with the Backup of " + b.at + ". A safety Backup is taken first. Type the Database's name to confirm.") === name)
        work("Restoring", "Before restore");
    },
    remove: (b: Backup) => setBackups((all) => all.filter((x) => x.id !== b.id)),
    changePassword: () => alert("Prototype: a dialog to type or generate a new password. It warns that " + linked + " must be given the new one."),
    openAdmin: () => alert("Prototype: opens the Project's pgAdmin in a new tab, on a Starting page until it is up."),
    del: () => {
      if (prompt("Deletes " + name + ", its data and its 4 Backups. " + linked + " are Linked to it. Type the Database's name to confirm.") === name)
        alert("Prototype: deleted.");
    },
  };
}
type Db = ReturnType<typeof useDb>;
type P = { db: Db };

const looks: Record<State, [string, string]> = {
  starting: ["Starting", "bg-progress-soft text-progress"],
  running: ["Running", "bg-ok-soft text-ok"],
  stopped: ["Stopped", "bg-secondary text-muted-foreground"],
  failed: ["Failed", "bg-destructive-soft text-destructive"],
};

function StatePill({ db }: P) {
  const [label, look] = looks[db.state];
  return (
    <>
      <span className={cn(pillClass, look)}>
        {db.state === "starting" && <Spinner className="size-3" />}
        {label}
      </span>
      {db.busy && (
        <span className={cn(pillClass, "bg-progress-soft text-progress")}>
          <Spinner className="size-3" />
          {db.busy}
        </span>
      )}
    </>
  );
}

function StateButtons({ db, className = buttonClass.small }: P & { className?: string }) {
  const off = db.busy !== null || db.state === "starting";
  return db.state === "running" || db.state === "starting" ? (
    <>
      <button type="button" className={className} disabled={off} onClick={db.stop}>Stop</button>
      <button type="button" className={className} disabled={off} onClick={db.start}>Restart</button>
    </>
  ) : (
    <button type="button" className={className} onClick={db.start}>Start</button>
  );
}

function OpenAdmin({ db }: P) {
  return (
    <button type="button" className={buttonClass.primary} disabled={db.state !== "running"} onClick={db.openAdmin}>
      <ExternalLink className="size-4" /> Open pgAdmin
    </button>
  );
}

function Meta({ db, onSize }: P & { onSize?: () => void }) {
  const facts: [string, ReactNode][] = [
    ["Engine", "PostgreSQL 18"],
    ["Size", onSize ? <button type="button" className="cursor-pointer text-primary hover:underline" onClick={onSize}>{db.size} (change)</button> : db.size],
    ["Internal name", <Mono>{name}</Mono>],
    ["Storage", "412 MB"],
  ];
  return (
    <dl className="m-0 flex flex-wrap gap-x-5 gap-y-1 text-meta text-muted-foreground">
      {facts.map(([term, value]) => (
        <div key={term} className="flex gap-1.5">
          <dt>{term}</dt>
          <dd className="m-0 text-foreground">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

function Notices({ db }: P) {
  const note = "m-0 flex flex-wrap items-center justify-between gap-3 rounded-md border bg-card px-4 py-3 text-meta shadow-card";
  return (
    <>
      {db.oom && (
        <p className={note}>
          <span>{name} restarted after running out of memory. A larger Size gives it more.</span>
          <button type="button" className={buttonClass.small} onClick={db.dismissOom}>Dismiss</button>
        </p>
      )}
      {db.backups[0]?.failed && (
        <p className={cn(note, "text-destructive")}>The last daily Backup failed. The newest good one is from {db.backups.find((b) => !b.failed)?.at} UTC.</p>
      )}
    </>
  );
}

function Connection({ db }: P) {
  const [shown, setShown] = useState(false);
  const mask = (s: string) => (shown ? s : s.replace(password, "••••••••"));
  return (
    <Panel
      title="Connection"
      action={
        <span className="flex gap-2">
          <button type="button" className={buttonClass.small} onClick={() => setShown((s) => !s)}>{shown ? "Hide" : "Reveal"}</button>
          <button type="button" className={buttonClass.small} disabled={db.state !== "running"} onClick={db.changePassword}>Change password</button>
        </span>
      }
    >
      <Facts
        facts={[
          ["Connection URL", <span className="flex items-center gap-2"><Mono>{mask(url)}</Mono><CopyButton text={url} /></span>],
          ["Host", <Mono>{name}</Mono>],
          ["Port", <Mono>5432</Mono>],
          ["Database", <Mono>app</Mono>],
          ["Username", <Mono>u_k3x9a7m2qd</Mono>],
          ["Password", <Mono>{mask(password)}</Mono>],
          ["Linked Apps", linked],
        ]}
      />
      <p className="m-0 border-t px-4 py-2.5 text-meta text-muted-foreground">
        Only Apps in this Project reach it. Put the URL in an App's env vars to Link the App.
      </p>
    </Panel>
  );
}

function Backups({ db, limit }: P & { limit?: number }) {
  const off = db.busy !== null || db.state !== "running";
  return (
    <Panel title="Backups" action={<button type="button" className={buttonClass.small} disabled={off} onClick={db.backUp}>Back up now</button>}>
      <label className="flex items-center gap-2 border-b px-4 py-2.5 text-meta">
        <input type="checkbox" checked={db.daily} onChange={(e) => db.setDaily(e.target.checked)} />
        Daily at 02:00, keeping the last
        <select defaultValue="7" className="rounded-sm border bg-card px-1">
          {[1, 3, 7, 14, 30].map((n) => <option key={n}>{n}</option>)}
        </select>
        <span className="ml-auto text-muted-foreground">150 MB in all. Covers the database "app" only.</span>
      </label>
      <Table bare head={["Taken (UTC)", "Kind", "Size", "", ""]}>
        {db.backups.slice(0, limit).map((b) => (
          <tr key={b.id}>
            <Td>{b.at}</Td>
            <Td>{b.kind}</Td>
            <Td>{b.size}</Td>
            <Td bad>{b.failed && "Failed: pg_dump: error: connection to server failed"}</Td>
            <Td>
              <span className="flex justify-end gap-2">
                {!b.failed && (
                  <>
                    <button type="button" className={buttonClass.small}>Download</button>
                    <button type="button" className={buttonClass.small} disabled={off} onClick={() => db.restore(b)}>Restore</button>
                  </>
                )}
                <button type="button" className={buttonClass.small} onClick={() => db.remove(b)}>Delete</button>
              </span>
            </Td>
          </tr>
        ))}
      </Table>
    </Panel>
  );
}

function Log({ tall }: { tall?: boolean }) {
  return (
    <Panel title="Log">
      <pre className={cn("m-0 overflow-auto p-4 font-mono text-code", tall ? "h-[calc(100vh-22rem)] min-h-80" : "h-48")}>
        {[
          "2026-12-10 01:14:02 UTC [1] LOG:  starting PostgreSQL 18.1 on x86_64-pc-linux-musl",
          "2026-12-10 01:14:02 UTC [1] LOG:  listening on IPv4 address \"0.0.0.0\", port 5432",
          "2026-12-10 01:14:02 UTC [1] LOG:  database system is ready to accept connections",
          "2026-12-10 02:00:01 UTC [88] FATAL:  sorry, too many clients already",
          "2026-12-10 02:05:00 UTC [27] LOG:  checkpoint starting: time",
        ].join("\n")}
      </pre>
    </Panel>
  );
}

function SizePicker({ db }: P) {
  return (
    <div className="grid gap-2 p-4 sm:grid-cols-5">
      {sizes.map(([s, cpu, mem, conns]) => (
        <button
          key={s}
          type="button"
          disabled={db.busy !== null}
          onClick={() => db.resize(s)}
          className={cn("grid cursor-pointer gap-0.5 rounded-md border bg-card p-3 text-left text-meta hover:border-primary", s === db.size && "border-primary ring-2 ring-primary/30")}
        >
          <span className="text-sm font-semibold">{s}</span>
          <span className="text-muted-foreground">{cpu}, {mem}</span>
          <span className="text-muted-foreground">{conns} connections</span>
        </button>
      ))}
    </div>
  );
}

const details: [string, ReactNode][] = [
  ["Engine", "PostgreSQL"],
  ["Version", "18"],
  ["Internal name", <Mono>{name}</Mono>],
  ["Storage used", "412 MB"],
  ["Created", "2026-12-01 09:30 UTC"],
];

function Danger({ db }: P) {
  return (
    <section aria-label="Delete this Database" className="rounded-md border border-destructive/30 bg-card shadow-card">
      <h2 className="m-0 border-b border-destructive/30 px-4 py-3 text-sm font-semibold text-destructive">Delete this Database</h2>
      <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
        <p className="m-0 max-w-[70ch] text-meta text-muted-foreground">Removes its container, its data and its Backups. This can't be undone.</p>
        <button type="button" className={cn(buttonClass.small, "text-destructive")} disabled={db.busy !== null} onClick={db.del}>Delete Database</button>
      </div>
    </section>
  );
}

// The page's tabs kept in ?tab=, drawn like the App page's.
function useTab<T extends string>(tabs: readonly T[]): [T, ReactNode] {
  const [params, setParams] = useSearchParams();
  const current = tabs.find((t) => t === params.get("tab")) ?? tabs[0]!;
  const go = (t: T) =>
    setParams((p) => {
      p.set("tab", t);
      return p;
    }, { replace: true });
  return [
    current,
    <nav aria-label="Database" className="-mx-2 flex gap-1 overflow-x-auto">
      {tabs.map((t) => (
        <button
          key={t}
          type="button"
          onClick={() => go(t)}
          className={cn(
            "cursor-pointer border-b-2 px-3 pt-1.5 pb-2.5 font-medium whitespace-nowrap text-muted-foreground hover:text-foreground",
            t === current ? "border-primary text-foreground" : "border-transparent",
          )}
        >
          {t}
        </button>
      ))}
    </nav>,
  ];
}

/** A: the App page's shape. Header band with state, facts and Open admin; four tabs. */
function VariantA({ db }: P) {
  const [tab, bar] = useTab(["Overview", "Backups", "Logs", "Settings"] as const);
  return (
    <Page
      title={name}
      crumbs={crumbs}
      badge={<StatePill db={db} />}
      meta={<Meta db={db} />}
      actions={
        <>
          <StateButtons db={db} className={buttonClass.secondary} />
          <OpenAdmin db={db} />
        </>
      }
      tabs={bar}
    >
      {tab === "Overview" && (
        <>
          <Notices db={db} />
          <Connection db={db} />
          <Backups db={db} limit={3} />
          <Log />
        </>
      )}
      {tab === "Backups" && <Backups db={db} />}
      {tab === "Logs" && <Log tall />}
      {tab === "Settings" && (
        <>
          <Panel title="Size">
            <SizePicker db={db} />
          </Panel>
          <Panel title="Details">
            <Facts facts={details} />
          </Panel>
          <Danger db={db} />
        </>
      )}
    </Page>
  );
}

/** B: no tabs. Everything on one page; state, Size and delete in a rail on the right. */
function VariantB({ db }: P) {
  return (
    <Page title={name} crumbs={crumbs} badge={<StatePill db={db} />} actions={<OpenAdmin db={db} />}>
      <Notices db={db} />
      <div className="grid items-start gap-5 lg:grid-cols-[minmax(0,1fr)_20rem]">
        <div className="grid min-w-0 gap-5">
          <Connection db={db} />
          <Backups db={db} />
          <Log />
        </div>
        <div className="grid gap-5">
          <Panel title="State">
            <div className="flex flex-wrap items-center gap-2 p-4">
              <StateButtons db={db} />
            </div>
          </Panel>
          <Panel title="Size">
            <div className="grid gap-1 p-2">
              {sizes.map(([s, cpu, mem]) => (
                <button
                  key={s}
                  type="button"
                  onClick={() => db.resize(s)}
                  className={cn("flex cursor-pointer justify-between rounded-sm px-2.5 py-1.5 text-left text-meta hover:bg-secondary", s === db.size && "bg-secondary font-semibold")}
                >
                  {s}
                  <span className="text-muted-foreground">{cpu}, {mem}</span>
                </button>
              ))}
            </div>
          </Panel>
          <Panel title="Details">
            <Facts facts={details} />
          </Panel>
          <Danger db={db} />
        </div>
      </div>
    </Page>
  );
}

/** C: three tabs and no Settings. Size is a link in the header; the rest is in an Actions menu. */
function VariantC({ db }: P) {
  const [tab, bar] = useTab(["Connect", "Backups", "Logs"] as const);
  const [menu, setMenu] = useState(false);
  const [sizing, setSizing] = useState(false);
  const item = "w-full cursor-pointer rounded-sm px-2.5 py-2 text-left hover:bg-secondary disabled:opacity-60";
  return (
    <Page
      title={name}
      crumbs={crumbs}
      badge={<StatePill db={db} />}
      meta={<Meta db={db} onSize={() => setSizing((s) => !s)} />}
      actions={
        <>
          <span className="relative">
            <button type="button" className={buttonClass.secondary} onClick={() => setMenu((m) => !m)}>
              Actions <ChevronDown className="ml-1 size-4" />
            </button>
            {menu && (
              <div className="absolute right-0 z-20 mt-1 grid w-52 rounded-md border bg-card p-1 shadow-card" onClick={() => setMenu(false)}>
                <StateButtons db={db} className={item} />
                <button type="button" className={item} onClick={() => setSizing(true)}>Change Size</button>
                <button type="button" className={item} disabled={db.state !== "running"} onClick={db.changePassword}>Change password</button>
                <button type="button" className={cn(item, "text-destructive")} onClick={db.del}>Delete Database</button>
              </div>
            )}
          </span>
          <OpenAdmin db={db} />
        </>
      }
      tabs={bar}
    >
      {sizing && (
        <Panel title="Change Size" action={<button type="button" className={buttonClass.small} onClick={() => setSizing(false)}>Close</button>}>
          <SizePicker db={db} />
        </Panel>
      )}
      <Notices db={db} />
      {tab === "Connect" && (
        <>
          <Connection db={db} />
          <Panel title="Details">
            <Facts facts={details} />
          </Panel>
        </>
      )}
      {tab === "Backups" && <Backups db={db} />}
      {tab === "Logs" && <Log tall />}
    </Page>
  );
}

/** The throwaway Database page: one made-up Database, drawn by the chosen variant. */
export function DatabasePagePrototype() {
  const [params] = useSearchParams();
  const v = params.get("variant") ?? "A";
  const variant: Variant = v in variants ? (v as Variant) : "A";
  const db = useDb();
  const V = { A: VariantA, B: VariantB, C: VariantC }[variant];
  return (
    <>
      <V db={db} />
      <Switcher current={variant} />
    </>
  );
}

function Mono({ children }: { children: ReactNode }) {
  return <span className="font-mono text-code [overflow-wrap:anywhere]">{children}</span>;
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
