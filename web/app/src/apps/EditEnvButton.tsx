import { useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useNavigate } from "react-router";
import { useApps } from "@/api/apps";
import { useProjectDatabases } from "@/api/databases";
import { useEnv, useSaveEnv } from "@/api/env";
import { DeployButton } from "@/apps/DeployButton";
import { CopyButton } from "@/components/copy-button";
import { Dialog } from "@/components/dialog";
import { Spinner } from "@/components/spinner";
import { engines } from "@/databases/engines";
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
  // Fetched on open, whether or not the env vars load.
  const apps = (
    <>
      <ReachableApps appId={appId} projectId={projectId} />
      <ProjectDatabases projectId={projectId} />
    </>
  );
  if (env.data) return <EnvEditor appId={appId} initial={env.data.env} apps={apps} close={close} />;
  return (
    <>
      {env.error ? (
        <FormAlert>{env.error.message}</FormAlert>
      ) : (
        <p className="m-0 text-muted-foreground">Loading…</p>
      )}
      {apps}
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
  apps,
  close,
}: {
  appId: string;
  initial: string;
  apps: ReactNode;
  close: () => void;
}) {
  const [text, setText] = useState(initial);
  const [saved, setSaved] = useState(false);
  const save = useSaveEnv(appId);
  const navigate = useNavigate();
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(save.error, ["env"] as const);

  function submit(event: FormEvent) {
    event.preventDefault();
    setSaved(false);
    save
      .mutateAsync(text)
      .then((stored) => {
        setText(stored.env); // what the App holds now: comments aren't kept
        setSaved(true);
      })
      .catch((err: unknown) => focusFieldOf(form.current, err));
  }

  return (
    <form ref={form} noValidate onSubmit={submit} className="grid gap-4.5">
      {other && <FormAlert>{other}</FormAlert>}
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
            onChange={(e) => {
              setText(e.target.value);
              setSaved(false);
            }}
          />
        )}
      </Field>
      {apps}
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
 * reached at on the Project's network (ADR 0004), for the Admin to copy
 * into a value.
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
        <p className="m-0 text-meta text-muted-foreground">Loading…</p>
      ) : others.length === 0 ? (
        <p className="m-0 text-meta text-muted-foreground">
          No other Apps in this Project to reach by name
        </p>
      ) : (
        <ul aria-labelledby={headingId} className="m-0 grid list-none gap-1 p-0">
          {others.map((a) => {
            const port = a.port || a.latest_deployment?.port;
            const address = port ? `${a.internal_name}:${port}` : a.internal_name;
            return (
              <li key={a.id} className="flex items-center gap-3 text-meta">
                <span className="min-w-0 truncate">{a.name}</span>
                <span className="ml-auto font-mono text-code [overflow-wrap:anywhere]">
                  {address}
                </span>
                <CopyButton text={address} />
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

/**
 * The Databases of the edited App's Project, any status, each with its
 * Connection URL built here with the password masked: the password isn't
 * fetched for this list.
 */
function ProjectDatabases({ projectId }: { projectId: string }) {
  const dbs = useProjectDatabases(projectId);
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
        <p className="m-0 text-meta text-muted-foreground">Loading…</p>
      ) : sorted.length === 0 ? (
        <p className="m-0 text-meta text-muted-foreground">No Databases in this Project</p>
      ) : (
        <ul aria-labelledby={headingId} className="m-0 grid list-none gap-1 p-0">
          {sorted.map((db) => {
            const engine = engines[db.engine];
            const url = `${engine?.scheme ?? db.engine}://${db.username}:••••••••@${db.internal_name}:${engine?.port ?? ""}/${db.database_name}`;
            return (
              <li key={db.id} className="flex items-center gap-3 text-meta">
                <span className="min-w-0 truncate">{db.name}</span>
                <span className="ml-auto font-mono text-code [overflow-wrap:anywhere]">{url}</span>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
