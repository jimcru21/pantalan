import { useState, type ReactNode } from "react";
import { Link, Outlet, useOutletContext, useParams } from "react-router";
import { isNotFound } from "@/api/apps";
import {
  useDatabase,
  useDatabaseAction,
  useDatabaseConnection,
  useDatabaseStats,
  useDatabaseStorage,
  useDismissOutOfMemory,
  useLinkedApps,
} from "@/api/databases";
import {
  DatabaseFailed,
  DatabaseStarting,
  DatabaseRunning,
  EnginePostgreSQL,
} from "@/api/generated/domain";
import type { Database } from "@/api/generated/httpapi";
import { databasePaths } from "@/api/paths";
import { useProject } from "@/api/projects";
import { CopyButton } from "@/components/copy-button";
import { buttonClass } from "@/components/form";
import { Alert, ErrorCard, Facts, Panel } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { ChangePasswordButton } from "@/databases/ChangePasswordButton";
import { DatabaseState } from "@/databases/DatabaseCard";
import { BackupsPanel, DatabaseActivity, RecentBackups, RestoreFailed } from "@/databases/Backups";
import { DatabaseLog } from "@/databases/DatabaseLog";
import { DeleteDatabaseButton } from "@/databases/DeleteDatabaseButton";
import { SizePanel } from "@/databases/SizePanel";
import { engines, sizeLabel } from "@/databases/engines";
import { formatBytes, formatBytesOf, formatPercentTenths, formatUTCDateTime } from "@/lib/format";
import { NotFoundPage, Page } from "@/shell/Page";
import { TabLink, Tabs } from "@/shell/Tabs";

const toList = { to: "/projects", label: "Projects" };

const useDb = () => useOutletContext<Database>();

/**
 * A Database's page, shaped like an App's: a header band with its state,
 * what it runs, its Size, Internal name and storage used, Stop and Restart
 * (or Start), then its tabs at their own addresses: Overview, Backups,
 * Logs and Settings.
 */
export function DatabasePage() {
  const { databaseId = "" } = useParams();
  const db = useDatabase(databaseId);
  const project = useProject(db.data?.project_id ?? "");

  if (isNotFound(db.error)) {
    return (
      <NotFoundPage
        title="Database not found"
        back={{ to: "/projects", label: "Back to Projects" }}
      >
        No Database has the ID <code className="font-mono text-code">{databaseId}</code>. It may
        have been deleted.
      </NotFoundPage>
    );
  }
  if (!db.data) {
    return (
      <Page title="Database" crumbs={[toList]}>
        {db.error ? <ErrorCard error={db.error} /> : <Loading />}
      </Page>
    );
  }

  const base = `/databases/${encodeURIComponent(db.data.id)}`;
  return (
    <Page
      title={db.data.name}
      crumbs={[
        toList,
        {
          to: `/projects/${encodeURIComponent(db.data.project_id)}`,
          label: project.data?.name ?? "Project",
        },
      ]}
      badge={
        <>
          <DatabaseState state={db.data.state} />
          <DatabaseActivity db={db.data} />
        </>
      }
      meta={<About db={db.data} />}
      actions={<StateButtons db={db.data} />}
      tabs={
        <Tabs
          label="Database"
          tabs={[
            [base, "Overview"],
            [`${base}/backups`, "Backups"],
            [`${base}/logs`, "Logs"],
            [`${base}/settings`, "Settings"],
          ]}
        />
      }
    >
      <Outlet context={db.data satisfies Database} />
    </Page>
  );
}

// Under the title: what the Database runs, its Size, Internal name and
// storage used.
function About({ db }: { db: Database }) {
  return (
    <section aria-label={`About ${db.name}`}>
      <dl className="m-0 flex flex-wrap gap-x-5 gap-y-1 text-meta text-muted-foreground">
        {(
          [
            ["Engine", `${engines[db.engine]?.label ?? db.engine} ${db.version}`],
            ["Size", sizeLabel(db.size)],
            ["Internal name", <Mono>{db.internal_name}</Mono>],
            ["Storage", <StorageUsed id={db.id} />],
          ] as [string, ReactNode][]
        ).map(([term, value]) => (
          <div key={term} className="flex gap-1.5">
            <dt>{term}</dt>
            <dd className="m-0 text-foreground">{value}</dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

function StorageUsed({ id }: { id: string }) {
  const storage = useDatabaseStorage(id);
  return <>{storage.data ? formatBytes(storage.data.used) : "–"}</>;
}

// Stop and Restart while it runs (or starts), Start otherwise, all
// disabled while a Backup runs, and Open pgAdmin (or phpMyAdmin) while it
// runs. A refusal shows under them.
function StateButtons({ db }: { db: Database }) {
  const action = useDatabaseAction(db.id);
  const runs = db.state === DatabaseStarting || db.state === DatabaseRunning;
  const button = (name: "stop" | "start" | "restart", label: string) => (
    <button
      type="button"
      className={buttonClass.secondary}
      disabled={action.isPending || !!db.activity}
      onClick={() => action.mutate(name)}
    >
      {label}
    </button>
  );
  return (
    <>
      {runs ? (
        <>
          {button("stop", "Stop")}
          {button("restart", "Restart")}
        </>
      ) : (
        button("start", "Start")
      )}
      {db.state === DatabaseRunning && (
        // A new tab: the API sends it on to the tool's Starting page.
        <a
          href={databasePaths.adminTool(db.id)}
          target="_blank"
          rel="noopener"
          className={buttonClass.secondary}
        >
          Open {db.engine === EnginePostgreSQL ? "pgAdmin" : "phpMyAdmin"}
        </a>
      )}
      {action.error && (
        <p role="alert" className="m-0 basis-full text-meta text-destructive">
          {action.error.message}
        </p>
      )}
    </>
  );
}

/**
 * The Overview tab: why it failed, if it did, why its last restore
 * failed, and the out-of-memory notice; the Connection; memory and CPU while it runs; the three newest
 * Backups; a short Database Log.
 */
export function DatabaseOverviewTab() {
  const db = useDb();
  return (
    <>
      {db.state === DatabaseFailed && db.error && (
        <div className="rounded-md border bg-card shadow-card">
          <Alert>
            <span className="whitespace-pre-wrap">{db.error}</span>
          </Alert>
        </div>
      )}
      {db.restore_error && (
        <div className="rounded-md border bg-card shadow-card">
          <RestoreFailed db={db} />
        </div>
      )}
      {db.out_of_memory_at && <OutOfMemory db={db} />}
      <Connection db={db} />
      {db.state === DatabaseRunning && <Usage id={db.id} />}
      <RecentBackups
        db={db}
        action={
          <TabLink to={`/databases/${encodeURIComponent(db.id)}/backups`}>All Backups</TabLink>
        }
      />
      <DatabaseLog
        db={db}
        logClass="h-72"
        action={<TabLink to={`/databases/${encodeURIComponent(db.id)}/logs`}>Open Logs</TabLink>}
      />
    </>
  );
}

// The kernel killed something in the Database's container for running
// out of memory; Docker restarted it. Shown until dismissed or the Size
// changes.
function OutOfMemory({ db }: { db: Database }) {
  const dismiss = useDismissOutOfMemory(db.id);
  return (
    <div
      role="status"
      aria-label="Out of memory"
      className="flex flex-wrap items-center justify-between gap-3 rounded-md border bg-card px-4 py-3 text-meta shadow-card"
    >
      <span>
        {db.name} restarted after running out of memory. A larger Size gives it more.{" "}
        <Link to={`/databases/${encodeURIComponent(db.id)}/settings`} className="font-medium">
          Change the Size
        </Link>
      </span>
      <button
        type="button"
        className={buttonClass.small}
        disabled={dismiss.isPending}
        onClick={() => dismiss.mutate()}
      >
        Dismiss
      </button>
      {dismiss.error && (
        <p role="alert" className="m-0 basis-full text-destructive">
          {dismiss.error.message}
        </p>
      )}
    </div>
  );
}

// The running Database's memory against its Size's limit and its CPU
// now, as the Node's containers show them. No history.
function Usage({ id }: { id: string }) {
  const stats = useDatabaseStats(id, true);
  const s = stats.data;
  return (
    <Panel title="Usage">
      <Facts
        facts={[
          ["Memory", s ? formatBytesOf(s.memory_used, s.memory_limit) : "–"],
          ["CPU", s?.cpu === undefined ? "–" : formatPercentTenths(s.cpu)],
        ]}
      />
    </Panel>
  );
}

const hidden = "••••••••";

// How the Project's Apps connect, the password and URL hidden (and not
// fetched) until Reveal, and the Apps Linked to it.
function Connection({ db }: { db: Database }) {
  const [shown, setShown] = useState(false);
  const connection = useDatabaseConnection(db.id, shown);
  const secret = (value: string | undefined) =>
    shown && value !== undefined ? <Mono>{value}</Mono> : hidden;
  const url = connection.data?.url;
  return (
    <Panel
      title="Connection"
      action={
        <span className="flex gap-2">
          <button type="button" className={buttonClass.small} onClick={() => setShown((s) => !s)}>
            {shown ? "Hide" : "Reveal"}
          </button>
          <ChangePasswordButton db={db} />
        </span>
      }
    >
      {connection.error && <Alert>{connection.error.message}</Alert>}
      <Facts
        facts={[
          [
            "Connection URL",
            <span className="flex items-center gap-2">
              {secret(url)}
              {shown && url && <CopyButton text={url} />}
            </span>,
          ],
          ["Host", <Mono>{db.internal_name}</Mono>],
          ["Port", <Mono>{engines[db.engine]?.port ?? "–"}</Mono>],
          ["Database", <Mono>{db.database_name}</Mono>],
          ["Username", <Mono>{db.username}</Mono>],
          ["Password", secret(connection.data?.password)],
          ["Linked Apps", <LinkedApps db={db} />],
        ]}
      />
      <p className="m-0 border-t px-4 py-2.5 text-meta text-muted-foreground">
        Only Apps in this Project reach it. Put the URL in an App's env vars to Link the App.
      </p>
    </Panel>
  );
}

// The Apps whose env vars address the Database (ADR 0007).
function LinkedApps({ db }: { db: Database }) {
  const linked = useLinkedApps(db);
  if (!linked) return <>–</>;
  if (linked.length === 0) return <span className="text-muted-foreground">None</span>;
  return (
    <span className="flex flex-wrap gap-x-3">
      {linked.map((a) => (
        <Link key={a.id} to={`/apps/${encodeURIComponent(a.id)}`} className="font-medium">
          {a.name}
        </Link>
      ))}
    </span>
  );
}

/** The Backups tab. */
export function DatabaseBackupsTab() {
  return <BackupsPanel db={useDb()} />;
}

/** The Logs tab: the Database Log, as tall as the window allows. */
export function DatabaseLogsTab() {
  return <DatabaseLog db={useDb()} logClass="h-[calc(100vh-22rem)] min-h-80 max-h-none" />;
}

/** The Settings tab: its Size, its details, then deleting it, set apart. */
export function DatabaseSettingsTab() {
  const db = useDb();
  return (
    <>
      <SizePanel db={db} />
      <Panel title="Details">
        <Facts
          facts={[
            ["Engine", engines[db.engine]?.label ?? db.engine],
            ["Version", db.version],
            ["Internal name", <Mono>{db.internal_name}</Mono>],
            ["Storage used", <StorageUsed id={db.id} />],
            ["Created", `${formatUTCDateTime(db.created_at)} UTC`],
          ]}
        />
      </Panel>
      <section
        aria-label="Delete this Database"
        className="rounded-md border border-destructive/30 bg-card shadow-card"
      >
        <h2 className="m-0 border-b border-destructive/30 px-4 py-3 text-sm font-semibold text-destructive">
          Delete this Database
        </h2>
        <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
          <p className="m-0 max-w-[70ch] text-meta text-muted-foreground">
            Removes its container and its data from this Node. This can't be undone.
          </p>
          <DeleteDatabaseButton db={db} />
        </div>
      </section>
    </>
  );
}

function Mono({ children }: { children: ReactNode }) {
  return <span className="font-mono text-code">{children}</span>;
}
