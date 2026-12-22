import { useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { Eye } from "lucide-react";
import { useNavigate } from "react-router";
import { useApps } from "@/api/apps";
import { useFetchDatabaseConnection, useProjectDatabases } from "@/api/databases";
import { useEnv, useSaveEnv } from "@/api/env";
import type { Database, DatabaseConnection } from "@/api/generated/httpapi";
import { DeployButton } from "@/apps/DeployButton";
import { urlOf } from "@/apps/Domains";
import { CopyButton } from "@/components/copy-button";
import { Dialog } from "@/components/dialog";
import { Loading, Spinner } from "@/components/spinner";
import { engines } from "@/databases/engines";
import { secretMask } from "@/lib/format";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";

/**
 * The env editor: a modal dialog holding an App's env vars as one block of
 * KEY=value lines. Saving starts no Deployment; it says so and
 * offers one right there.
 */
export function EditEnvButton({
  appId,
  appName,
  projectId,
}: {
  appId: string;
  appName: string;
  projectId: string;
}) {
  return (
    <Dialog label="Edit env vars" openerClass={buttonClass.small} width="lg" lazy>
      {({ titleId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Env vars of {appName}
          </h2>
          <EnvLoader appId={appId} projectId={projectId} close={close} />
        </div>
      )}
    </Dialog>
  );
}

function EnvLoader({
  appId,
  projectId,
  close,
}: {
  appId: string;
  projectId: string;
  close: () => void;
}) {
  const env = useEnv(appId);
  // Fetched on open, whether or not the env vars load; Add only once they have.
  const reachable = (edit?: Edit) => (
    <>
      <ReachableApps appId={appId} projectId={projectId} />
      <ProjectDatabases projectId={projectId} edit={edit} />
    </>
  );
  if (env.data)
    return <EnvEditor appId={appId} initial={env.data.env} reachable={reachable} close={close} />;
  return (
    <>
      {env.error ? <FormAlert>{env.error.message}</FormAlert> : <Loading what="env vars" />}
      {reachable()}
      <div className="flex gap-2.5">
        <button type="button" onClick={close} className={buttonClass.secondary}>
          Close
        </button>
      </div>
    </>
  );
}

function EnvEditor({
  appId,
  initial,
  reachable,
  close,
}: {
  appId: string;
  initial: string;
  reachable: (edit: Edit) => ReactNode;
  close: () => void;
}) {
  const [draft, setDraft] = useState({ text: initial, saved: false });
  const { text, saved } = draft;
  // Values stay hidden until asked for: someone may be watching the screen.
  const [shown, setShown] = useState(initial === "");
  const save = useSaveEnv(appId);
  const navigate = useNavigate();
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(save.error, ["env"] as const);

  function submit(event: FormEvent) {
    event.preventDefault();
    if (save.isPending) return;
    const submitted = { text, saved: false };
    setDraft(submitted);
    save
      .mutateAsync(submitted.text)
      .then((stored) => {
        // Only replace the submitted draft; typing or a database insertion may have changed it.
        setDraft((current) =>
          current === submitted ? { text: stored.env, saved: true } : current,
        );
      })
      .catch((err: unknown) => {
        // The error shows beside the values, so they show too.
        flushSync(() => setShown(true));
        focusFieldOf(form.current, err);
      });
  }

  return (
    <form ref={form} noValidate onSubmit={submit} className="grid gap-4.5">
      {other && <FormAlert>{other}</FormAlert>}
      {!shown && (
        <div className="grid gap-1.5">
          <p className="m-0 text-meta font-medium">Env vars</p>
          <pre
            aria-label="Env vars, values hidden"
            className={`${inputClass} m-0 max-h-80 overflow-auto font-mono text-meta`}
          >
            {masked(text)}
          </pre>
          <div>
            <button type="button" onClick={() => setShown(true)} className={buttonClass.small}>
              <Eye aria-hidden className="size-3.5" />
              Show values to edit
            </button>
          </div>
        </div>
      )}
      {shown && (
        <Field
          label="Env vars"
          error={byField.env}
          hint="One KEY=value per line, as in a .env file. Blank lines and # comments are ignored."
        >
          {(c) => (
            <textarea
              {...c}
              name="env"
              rows={14}
              className={`${inputClass} font-mono text-meta`}
              autoCapitalize="none"
              autoComplete="off"
              spellCheck={false}
              wrap="off"
              value={text}
              onChange={(e) => setDraft({ text: e.target.value, saved: false })}
            />
          )}
        </Field>
      )}
      {reachable((change) => setDraft((current) => ({ text: change(current.text), saved: false })))}
      {save.isSuccess && !saved && (
        <p role="status" className="m-0 text-meta">
          You have unsaved edits.
        </p>
      )}
      {saved && (
        <div
          role="status"
          className="flex flex-wrap items-center justify-between gap-3 rounded-sm bg-ok-soft px-3 py-2.5 text-meta"
        >
          <span>Saved. The env vars take effect on the next Deployment.</span>
          <DeployButton
            appId={appId}
            onDeployed={(dep) => {
              close();
              void navigate(
                `/apps/${encodeURIComponent(appId)}/deployments/${encodeURIComponent(dep.id)}`,
              );
            }}
          />
        </div>
      )}
      <div className="flex gap-2.5">
        <button type="submit" disabled={save.isPending} className={buttonClass.primary}>
          {save.isPending && <Spinner />}
          Save
        </button>
        <button type="button" onClick={close} className={buttonClass.secondary}>
          Close
        </button>
      </div>
    </form>
  );
}

/**
 * The other Apps of the edited App's Project, with the address each is
 * reached at on the Project's network (ADR 0004) and, when it has a
 * serving Domain that's on, its public URL, for the Admin to copy into a
 * value.
 */
function ReachableApps({ appId, projectId }: { appId: string; projectId: string }) {
  const apps = useApps({ poll: false });
  const headingId = useId();
  const others = (apps.data ?? [])
    .filter((a) => a.project_id === projectId && a.id !== appId)
    .sort((a, b) => a.name.localeCompare(b.name));
  return (
    <section aria-labelledby={headingId} className="grid gap-2">
      <h3 id={headingId} className="m-0 text-meta font-medium">
        Apps in this Project
      </h3>
      {apps.error ? (
        <FormAlert>{apps.error.message}</FormAlert>
      ) : !apps.data ? (
        <Loading what="Apps" />
      ) : others.length === 0 ? (
        <p className="m-0 text-meta text-muted-foreground">
          No other Apps in this Project to reach by name
        </p>
      ) : (
        <ul
          aria-labelledby={headingId}
          className="m-0 grid list-none gap-y-2 p-0 sm:grid-cols-[minmax(6rem,1fr)_auto_minmax(0,auto)_auto] sm:gap-x-3"
        >
          {others.map((a) => {
            const port = a.port || a.latest_deployment?.port;
            const address = port ? `${a.internal_name}:${port}` : a.internal_name;
            // The oldest serving Domain that's on, as the App's Domain link shows it.
            const domain = a.domains.find((d) => d.enabled && !d.redirect_to);
            // Phones: the name above its addresses; wider: one row, columns shared by every App.
            return (
              <li
                key={a.id}
                className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 text-meta sm:col-span-4 sm:grid-cols-subgrid"
              >
                <span className="col-span-3 truncate sm:col-span-1">{a.name}</span>
                <Address label="Internal" value={address} />
                {domain && <Address label="Public" value={urlOf(domain)} />}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

/** One labelled address of an App, to copy: three cells of its row's grid. */
function Address({ label, value }: { label: string; value: string }) {
  return (
    <>
      <span className="col-start-1 text-xs text-muted-foreground sm:col-start-2">{label}</span>
      <span className="font-mono text-code [overflow-wrap:anywhere]">{value}</span>
      <CopyButton text={value} />
    </>
  );
}

/**
 * The Databases of the edited App's Project, any status, each with its
 * Connection URL built here with the password masked: the password isn't
 * fetched for this list.
 */
function ProjectDatabases({ projectId, edit }: { projectId: string; edit?: Edit }) {
  const dbs = useProjectDatabases(projectId);
  // The password is fetched on Add only, not to list the Databases.
  const add = useFetchDatabaseConnection();
  const headingId = useId();
  const sorted = (dbs.data ?? []).toSorted((a, b) => a.name.localeCompare(b.name));
  return (
    <section aria-labelledby={headingId} className="grid gap-2">
      <h3 id={headingId} className="m-0 text-meta font-medium">
        Databases in this Project
      </h3>
      {dbs.error ? (
        <FormAlert>{dbs.error.message}</FormAlert>
      ) : !dbs.data ? (
        <Loading what="Databases" />
      ) : sorted.length === 0 ? (
        <p className="m-0 text-meta text-muted-foreground">No Databases in this Project</p>
      ) : (
        <>
          {add.error && <FormAlert>{add.error.message}</FormAlert>}
          <ul aria-labelledby={headingId} className="m-0 grid list-none gap-1 p-0">
            {sorted.map((db) => {
              const engine = engines[db.engine];
              // An engine this UI doesn't know has no port to show, nor to add.
              const address = engine ? `${db.internal_name}:${engine.port}` : db.internal_name;
              // A Redis Database has only its built-in user and no database name.
              const user = db.username || (engine?.builtInUser ?? "");
              const url = `${engine?.scheme ?? db.engine}://${user}:${secretMask}@${address}${db.database_name && `/${db.database_name}`}`;
              return (
                <li
                  key={db.id}
                  className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1 text-meta sm:grid-cols-[minmax(6rem,1fr)_minmax(0,auto)_auto]"
                >
                  <span className="col-span-2 truncate sm:col-span-1">{db.name}</span>
                  <span className="font-mono text-code [overflow-wrap:anywhere] sm:text-right">
                    {url}
                  </span>
                  {edit && engine && (
                    <button
                      type="button"
                      aria-label={`Add ${db.name}`}
                      disabled={add.isPending}
                      onClick={() =>
                        add.mutate(db, {
                          onSuccess: (connection) =>
                            edit((text) => withConnection(text, db, engine.port, connection)),
                        })
                      }
                      className={buttonClass.small}
                    >
                      {add.isPending && add.variables.id === db.id && <Spinner />}
                      Add
                    </button>
                  )}
                </li>
              );
            })}
          </ul>
        </>
      )}
    </section>
  );
}

/** env text with each value masked; blank lines and comments as they are. */
function masked(text: string): string {
  return text.replace(/^([ \t]*[^#\s=][^=\n]*=).+$/gm, `$1${secretMask}`);
}

/** A change to the env vars text, as React's setState takes it. */
type Edit = (change: (text: string) => string) => void;

/**
 * text with a Database's connection appended as six lines: its Connection
 * URL, then each part of it (a Redis Database has no user or name, so
 * four). Should text define any of those names already, all of them take
 * the Internal name as prefix instead (main-db: MAIN_DB_URL, ...).
 */
function withConnection(
  text: string,
  db: Database,
  port: number,
  connection: DatabaseConnection,
): string {
  // Each part's value, by what its name ends in.
  const parts = {
    URL: connection.url,
    HOST: db.internal_name,
    PORT: String(port),
    ...(db.username && { USER: db.username }),
    PASSWORD: connection.password,
    ...(db.database_name && { NAME: db.database_name }),
  };
  const plain = (part: string) => (part === "URL" ? "DATABASE_URL" : `DB_${part}`);
  // As the server's ParseEnv reads it: a non-comment line's name, before the first "=".
  const defined = new Set(
    text
      .split("\n")
      .filter((line) => line.includes("=") && !line.trim().startsWith("#"))
      .map((line) => line.replace(/^[ \t]+/, "").split("=")[0]),
  );
  const prefix = Object.keys(parts).some((part) => defined.has(plain(part)))
    ? db.internal_name.toUpperCase().replaceAll("-", "_") + "_"
    : undefined;
  const added = Object.entries(parts)
    .map(([part, value]) => `${prefix ? prefix + part : plain(part)}=${value}\n`)
    .join("");
  return (text === "" || text.endsWith("\n") ? text : text + "\n") + added;
}
