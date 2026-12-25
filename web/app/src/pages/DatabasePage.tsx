import { useState, type ReactNode } from "react";
import { Link, Navigate, Outlet, useOutletContext, useParams } from "react-router";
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
  DatabaseRunning,
  DatabaseStarting,
  EngineRedis,
  FirstNodeID,
} from "@/api/generated/domain";
import type { Database } from "@/api/generated/httpapi";
import { useNodes } from "@/api/nodes";
import { databasePaths } from "@/api/paths";
import { useProject } from "@/api/projects";
import { CopyButton } from "@/components/copy-button";
import { Modal } from "@/components/dialog";
import { buttonClass } from "@/components/form";
import { OutOfMemoryNotice } from "@/components/out-of-memory";
import { Alert, Facts, Panel } from "@/components/panel";
import { explain, offline, ReadError, staleSince } from "@/components/read-error";
import { UnknownSince } from "@/overview/NodeSummary";
import { Arrive, Loading, Pending } from "@/components/spinner";
import { StateButtons, type StateAction } from "@/components/state-buttons";
import { UsageFacts } from "@/components/usage";
import { ChangePasswordButton } from "@/databases/ChangePasswordButton";
import { databaseLooks, DatabaseState } from "@/databases/DatabaseCard";
import { BackupsPanel, DatabaseActivity, RecentBackups, RestoreFailed } from "@/databases/Backups";
import { DatabaseLog } from "@/databases/DatabaseLog";
import { DeleteDatabaseButton } from "@/databases/DeleteDatabaseButton";
import { SizePanel } from "@/databases/SizePanel";
import { engineLabel, engines, sizeLabel } from "@/databases/engines";
import { formatBytes, formatUTCDateTime, secretMask } from "@/lib/format";
import { ActionsReserve, MetaReserve, NotFoundPage, Page } from "@/shell/Page";
import { TabLink, Tabs, type Tab } from "@/shell/Tabs";

const toList = { to: "/projects", label: "Projects" };

const useDb = () => useOutletContext<Database>();

/**
 * A Database's page, shaped like an App's: a header band with its state,
 * what it runs, its Size, Internal name and storage used, Stop and Restart
 * (or Start), a standing line when its Persistence is off, then its tabs at
 * their own addresses: Overview, Backups (not for Redis), Logs, Usage and
 * Settings.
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
  const base = `/databases/${encodeURIComponent(databaseId)}`;
  const tabs = (
    <Tabs
      label="Database"
      tabs={[
        [base, "Overview"],
        ...(db.data && engines[db.data.engine]?.noBackups
          ? []
          : ([[`${base}/backups`, "Backups"]] satisfies Tab[])),
        [`${base}/logs`, "Logs"],
        [`${base}/usage`, "Usage"],
        [`${base}/settings`, "Settings"],
      ]}
    />
  );
  const since = staleSince(db);
  if (!db.data) {
    return (
      <Page
        title="Database"
        crumbs={[toList]}
        actions={<ActionsReserve />}
        meta={<MetaReserve phone="database" />}
        tabs={tabs}
      >
        {db.error ? (
          <ReadError query={db} what="the Database" every="5 s" />
        ) : (
          <Loading what="the Database" layout="panel" />
        )}
      </Page>
    );
  }

  return (
    <Page
      title={db.data.name}
      crumbs={[
        toList,
        {
          to: `/projects/${encodeURIComponent(db.data.project_id)}`,
          label: project.data?.name ?? "…",
        },
      ]}
      badge={
        since ? (
          <UnknownSince
            what="the Database"
            was={databaseLooks[db.data.state]?.label ?? db.data.state}
            since={since}
          />
        ) : (
          <>
            <DatabaseState state={db.data.state} large />
            <DatabaseActivity db={db.data} />
          </>
        )
      }
      meta={<About db={db.data} />}
      actions={<DatabaseStateButtons db={db.data} offline={offline(db)} />}
      tabs={tabs}
    >
      <ReadError query={db} what="the Database" every="5 s" />
      {db.data.persistence === false && (
        <p className="m-0 rounded-md border bg-card px-4 py-3 text-meta shadow-card">
          Persistence is off: its data is lost when it stops, restarts or is resized.
        </p>
      )}
      <Arrive>
        <Outlet context={db.data satisfies Database} />
      </Arrive>
    </Page>
  );
}

// Under the title: what the Database runs, its Size, Internal name and
// storage used, then memory and CPU while it runs.
function About({ db }: { db: Database }) {
  const name = useNodes().data?.find((n) => n.id === db.node_id)?.name;
  return (
    <section
      aria-label={`About ${db.name}`}
      className="flex flex-wrap items-center gap-x-5 gap-y-1 text-meta text-muted-foreground"
    >
      <dl className="m-0 flex flex-wrap gap-x-5 gap-y-1">
        {(
          [
            ["Engine", engineLabel(db)],
            ["Size", sizeLabel(db.size)],
            ["Internal name", <Mono>{db.internal_name}</Mono>],
            [
              "App Node",
              <Link
                to={db.node_id === FirstNodeID ? "/" : `/nodes/${encodeURIComponent(db.node_id)}`}
                className="hover:underline"
              >
                {name ?? <Mono>{db.node_id}</Mono>}
              </Link>,
            ],
            ["Storage", <StorageUsed id={db.id} />],
          ] as [string, ReactNode][]
        ).map(([term, value]) => (
          <div key={term} className="flex gap-1.5">
            <dt>{term}</dt>
            <dd className="m-0 text-foreground">{value}</dd>
          </div>
        ))}
      </dl>
      {db.state === DatabaseRunning && <Usage id={db.id} />}
    </section>
  );
}

function StorageUsed({ id }: { id: string }) {
  const storage = useDatabaseStorage(id);
  if (storage.data) return <>{formatBytes(storage.data.used)}</>;
  return storage.isLoading ? <Pending /> : <>–</>;
}

// Stop and Restart while it runs (or starts), Start otherwise, all
// disabled while a Backup runs, and Open pgAdmin (or phpMyAdmin; Redis has
// none) while it runs. A refusal shows under them.
function DatabaseStateButtons({ db, offline }: { db: Database; offline: boolean }) {
  const action = useDatabaseAction(db.id);
  const [confirming, setConfirming] = useState<Exclude<StateAction, "start">>();
  const runs = db.state === DatabaseStarting || db.state === DatabaseRunning;
  const disabled = action.isPending || !!db.activity || offline;
  const adminTool = engines[db.engine]?.adminTool;
  const label = confirming === "stop" ? "Stop" : "Restart";
  return (
    <>
      <StateButtons
        actions={runs ? ["stop", "restart"] : ["start"]}
        disabled={disabled}
        error={action.error}
        onAction={(name) => {
          if (db.persistence === false && name !== "start") setConfirming(name);
          else action.mutate(name);
        }}
      >
        {db.state === DatabaseRunning && adminTool && (
          // A new tab: the API sends it on to the tool's Starting page.
          <a
            href={databasePaths.adminTool(db.id)}
            target="_blank"
            rel="noopener"
            className={buttonClass.secondary}
          >
            Open {adminTool}
          </a>
        )}
      </StateButtons>
      <Modal open={!!confirming} onClose={() => setConfirming(undefined)} width="sm" described lazy>
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              {label} {db.name}?
            </h2>
            <p id={descriptionId} className="m-0 text-meta">
              Persistence is off. This permanently deletes all data in this Database.
            </p>
            <div className="flex justify-end gap-2">
              <button type="button" className={buttonClass.secondary} onClick={close}>
                Cancel
              </button>
              <button
                type="button"
                className={buttonClass.dangerConfirm}
                disabled={disabled || !runs}
                onClick={() => {
                  close();
                  if (confirming) action.mutate(confirming);
                }}
              >
                {label} Database
              </button>
            </div>
          </div>
        )}
      </Modal>
    </>
  );
}

/**
 * The Overview tab: why it failed, if it did, why its last restore
 * failed, and the out-of-memory notice; the Connection; the three newest
 * Backups, or that a Redis Database with Persistence on has none; a short
 * Database Log. Memory and CPU are in the header while it runs.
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
      {!engines[db.engine]?.noBackups ? (
        <RecentBackups
          db={db}
          action={
            <TabLink to={`/databases/${encodeURIComponent(db.id)}/backups`}>All Backups</TabLink>
          }
        />
      ) : (
        db.persistence && (
          <p className="m-0 text-meta text-muted-foreground">A Redis Database has no Backups.</p>
        )
      )}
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
  return (
    <OutOfMemoryNotice dismiss={useDismissOutOfMemory(db.id)}>
      {db.name} restarted after running out of memory. A larger Size gives it more.{" "}
      <Link to={`/databases/${encodeURIComponent(db.id)}/settings`}>Change the Size</Link>
    </OutOfMemoryNotice>
  );
}

// The running Database's memory against its Size's limit and its CPU now.
function Usage({ id }: { id: string }) {
  const stats = useDatabaseStats(id, true);
  return <UsageFacts stats={stats.data} pending={stats.isLoading} />;
}

// How the Project's Apps connect, the password and URL hidden (and not
// fetched) until Reveal, and the Apps Linked to it.
function Connection({ db }: { db: Database }) {
  const [shown, setShown] = useState(false);
  const connection = useDatabaseConnection(db.id, shown);
  const secret = (value: string | undefined) =>
    shown && value !== undefined ? <Mono>{value}</Mono> : secretMask;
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
      {connection.error && <Alert>{explain(connection.error)}</Alert>}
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
          ...(db.engine === EngineRedis
            ? []
            : ([
                ["Database", <Mono>{db.database_name}</Mono>],
                ["Username", <Mono>{db.username}</Mono>],
              ] as [string, ReactNode][])),
          ["Password", secret(connection.data?.password)],
          ["Linked Apps", <LinkedApps db={db} />],
        ]}
      />
      <p className="m-0 border-t px-4 py-2.5 text-meta text-muted-foreground">
        Only Apps in this Project reach it. To Link an App, add the Connection URL in its env vars,
        under "Databases in this Project".
      </p>
    </Panel>
  );
}

// The Apps whose env vars address the Database (ADR 0007).
function LinkedApps({ db }: { db: Database }) {
  const linked = useLinkedApps(db);
  if (!linked) return <Pending />;
  if (linked.length === 0) return <span className="text-muted-foreground">None</span>;
  return (
    <span className="flex flex-wrap gap-x-3">
      {linked.map((a) => (
        <Link key={a.id} to={`/apps/${encodeURIComponent(a.id)}`}>
          {a.name}
        </Link>
      ))}
    </span>
  );
}

/** The Backups tab; a Redis Database has none, so its address leads to the Overview. */
export function DatabaseBackupsTab() {
  const db = useDb();
  if (engines[db.engine]?.noBackups) {
    return <Navigate to={`/databases/${encodeURIComponent(db.id)}`} replace />;
  }
  return <BackupsPanel db={db} />;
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
