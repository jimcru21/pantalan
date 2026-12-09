import type { ReactNode } from "react";
import { NavLink, Outlet, useOutletContext, useParams } from "react-router";
import { ExternalLink } from "lucide-react";
import { BuildImage, type Deployment } from "@/api/generated/domain";
import type { App } from "@/api/generated/httpapi";
import { isNotFound, useApp, useDeployments } from "@/api/apps";
import { useProject } from "@/api/projects";
import { AppLog } from "@/apps/AppLog";
import { AppNotFound } from "@/apps/AppNotFound";
import { DeleteAppButton } from "@/apps/DeleteAppButton";
import { DeployButton } from "@/apps/DeployButton";
import { EditAppButton } from "@/apps/EditAppButton";
import { EditEnvButton } from "@/apps/EditEnvButton";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { DeploymentLink, Queue } from "@/apps/Queue";
import { Alert, Facts, Panel, Table, Td } from "@/components/panel";
import { formatDuration, formatRevision, formatUTCDateTime, revisionLabel } from "@/lib/format";
import { cn } from "@/lib/utils";
import { Page } from "@/shell/Page";

const toList = { to: "/projects", label: "All Projects" };

// What the App page hands its tabs: the App, and its Deployments (newest
// first) once they've loaded.
type AppTab = { app: App; deployments?: Deployment[] };

const useTab = () => useOutletContext<AppTab>();

/**
 * An App's page, addressed by its ID (names aren't unique): a header band
 * with its status, its domain, what's live and Deploy, then its tabs, each
 * at its own address under the App's: Overview, Deployments, Logs, Env
 * vars and Settings.
 */
export function AppPage() {
  const { appId = "" } = useParams();
  const app = useApp(appId);
  const deployments = useDeployments(appId);
  const project = useProject(app.data?.project_id ?? "");

  if (isNotFound(app.error)) {
    return <AppNotFound appId={appId} />;
  }
  if (!app.data) {
    return (
      <Page title="App" up={toList}>
        {app.error && <ErrorCard error={app.error} />}
      </Page>
    );
  }

  const live = deployments.data?.find((d) => d.status === "live");
  return (
    <Page
      title={app.data.name}
      up={{
        to: `/projects/${encodeURIComponent(app.data.project_id)}`,
        label: project.data?.name ?? "Project",
      }}
      // Live while one serves, else how the newest Deployment went.
      badge={
        deployments.data && <DeploymentStatus status={(live ?? deployments.data[0])?.status} />
      }
      meta={deployments.data && <LiveDeployment app={app.data} deployment={live} />}
      actions={<DeployButton appId={appId} />}
      tabs={<Tabs app={app.data} deployments={deployments.data} />}
    >
      {deployments.error && <ErrorCard error={deployments.error} />}
      <Outlet context={{ app: app.data, deployments: deployments.data } satisfies AppTab} />
    </Page>
  );
}

// The tabs, as links: each tab is an address, so reloading or sharing it
// lands on the same tab. Counts say what's inside before the click.
function Tabs({ app, deployments }: AppTab) {
  const base = `/apps/${encodeURIComponent(app.id)}`;
  const tabs: [string, string, number?][] = [
    [base, "Overview"],
    [`${base}/deployments`, "Deployments", deployments?.length],
    [`${base}/logs`, "Logs"],
    [`${base}/env`, "Env vars", app.env_names.length],
    [`${base}/settings`, "Settings"],
  ];
  return (
    <nav aria-label="App" className="-mx-2 flex gap-1 overflow-x-auto">
      {tabs.map(([to, label, count]) => (
        <NavLink
          key={to}
          to={to}
          end
          className={({ isActive }) =>
            cn(
              "mx-0 flex items-center gap-1.5 border-b-2 px-3 pt-1.5 pb-2.5 font-medium whitespace-nowrap text-muted-foreground no-underline outline-none hover:text-foreground focus-visible:text-foreground focus-visible:ring-3 focus-visible:ring-accent",
              isActive ? "border-primary text-foreground" : "border-transparent",
            )
          }
        >
          {label}{" "}
          {count !== undefined && (
            <span className="rounded-full bg-secondary px-1.5 text-2xs font-semibold text-muted-foreground tabular-nums">
              {count}
            </span>
          )}
        </NavLink>
      ))}
    </nav>
  );
}

// Under the title: the App's domain, and the Deployment serving it now.
function LiveDeployment({ app, deployment }: { app: App; deployment?: Deployment }) {
  return (
    <section
      aria-label="Live Deployment"
      className="flex flex-wrap items-baseline gap-x-5 gap-y-1 text-meta text-muted-foreground"
    >
      {deployment ? (
        <>
          <a
            href={`https://${app.domain}`}
            target="_blank"
            rel="noreferrer"
            className="inline-flex items-center gap-1 text-sm font-semibold text-primary no-underline hover:underline"
          >
            {app.domain}
            <ExternalLink aria-hidden className="size-3.5" />
          </a>
          <dl className="m-0 flex flex-wrap gap-x-5 gap-y-1">
            {(
              [
                [revisionLabel(deployment), <Commit sha={deployment.commit} />],
                ["Ref", <Mono>{deployment.ref}</Mono>],
                [
                  "Live since",
                  deployment.finished_at ? `${formatUTCDateTime(deployment.finished_at)} UTC` : "–",
                ],
              ] as [string, ReactNode][]
            ).map(([term, value]) => (
              <div key={term} className="flex gap-1.5">
                <dt>{term}</dt>
                <dd className="m-0 text-foreground">{value}</dd>
              </div>
            ))}
          </dl>
        </>
      ) : (
        <p className="m-0">
          <span className="font-semibold text-foreground">{app.domain}</span>: no live Deployment,
          so nothing is serving it.
        </p>
      )}
    </section>
  );
}

/** The Overview tab: what's on its way, the App Log, the newest Deployments. */
export function AppOverviewTab() {
  const { app, deployments } = useTab();
  if (!deployments) return null;
  const base = `/apps/${encodeURIComponent(app.id)}`;
  return (
    <>
      <Queue deployments={deployments} />
      <AppLog
        appId={app.id}
        liveID={deployments.find((d) => d.status === "live")?.id}
        logClass="h-72"
        action={<TabLink to={`${base}/logs`}>Open Logs</TabLink>}
      />
      <Recent deployments={deployments} all={`${base}/deployments`} />
    </>
  );
}

/** The Deployments tab: every Deployment, newest first. */
export function AppDeploymentsTab() {
  const { deployments } = useTab();
  return deployments ? <History deployments={deployments} /> : null;
}

/** The Logs tab: the App Log, as tall as the window allows. */
export function AppLogsTab() {
  const { app, deployments } = useTab();
  if (!deployments) return null;
  return (
    <AppLog
      appId={app.id}
      liveID={deployments.find((d) => d.status === "live")?.id}
      logClass="h-[calc(100vh-22rem)] min-h-80 max-h-none"
    />
  );
}

/**
 * The Env vars tab: their names only. Their values may be secrets, so they
 * show only in the env editor.
 */
export function AppEnvTab() {
  const { app } = useTab();
  const names = app.env_names;
  return (
    <Panel title="Env vars" action={<EditEnvButton appId={app.id} appName={app.name} />}>
      {names.length > 0 ? (
        <ul className="m-0 flex list-none flex-wrap gap-2 px-4 py-3">
          {names.map((name) => (
            <li key={name} className="rounded-md bg-secondary px-2 py-0.5 font-mono text-code">
              {name}
            </li>
          ))}
        </ul>
      ) : (
        <p className="m-0 px-4 py-3 text-muted-foreground">No env vars.</p>
      )}
    </Panel>
  );
}

/** The Settings tab: the App's settings, then deleting it, set apart. */
export function AppSettingsTab() {
  const { app, deployments } = useTab();
  return (
    <>
      <Panel title="Settings" action={<EditAppButton app={app} />}>
        <Facts
          facts={settings(
            app,
            deployments?.find((d) => d.status === "live"),
          )}
        />
      </Panel>
      <section
        aria-label="Delete this App"
        className="rounded-lg border border-destructive/30 bg-card shadow-xs"
      >
        <h2 className="m-0 border-b border-destructive/30 px-4 py-3 text-sm font-semibold text-destructive">
          Delete this App
        </h2>
        <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
          <p className="m-0 max-w-[70ch] text-meta text-muted-foreground">
            Removes its container, images, route, Deployment Logs, history, settings and env vars
            from this Node. This can't be undone.
          </p>
          <DeleteAppButton app={app} deployments={deployments?.length} />
        </div>
      </section>
    </>
  );
}

// live is the Deployment serving the App now, if any: with no port of
// its own, the App listens on the port that Deployment detected.
function settings(app: App, live?: Deployment): [string, ReactNode][] {
  return [
    // What other Apps in the Project reach this one by, on its network.
    ["Internal name", <Mono>{app.internal_name}</Mono>],
    ...(app.build_type === BuildImage
      ? [["Image", <Mono>{app.image}</Mono>] as [string, ReactNode]]
      : [
          ["Repository", <Mono>{app.repo_url}</Mono>] as [string, ReactNode],
          ["Branch", <Mono>{app.branch}</Mono>] as [string, ReactNode],
        ]),
    ["Build type", app.build_type],
    [
      "Domain",
      <a href={`https://${app.domain}`} target="_blank" rel="noreferrer">
        {app.domain}
      </a>,
    ],
    [
      "Port",
      app.port ? (
        <Mono>{app.port}</Mono>
      ) : live?.port ? (
        <>
          <Mono>{live.port}</Mono> (detected)
        </>
      ) : (
        "Detect automatically"
      ),
    ],
    ["Created", `${formatUTCDateTime(app.created_at)} UTC`],
  ];
}

// One label when every Deployment resolved the same kind, as a Source change mixes them.
function revisionHeading(deployments: Deployment[]) {
  const [kind, ...others] = new Set(deployments.map(revisionLabel));
  return kind && others.length === 0 ? kind : "Revision";
}

const recentCount = 3;

// The newest Deployments, with a way to the rest.
function Recent({ deployments, all }: { deployments: Deployment[]; all: string }) {
  const shown = deployments.slice(0, recentCount);
  const older = deployments.length - shown.length;
  return (
    <Panel title="Recent Deployments">
      <Table
        bare
        head={["Status", "Deployment", revisionHeading(shown), "Started (UTC)", "Took"]}
        empty={deployments.length === 0 && "Not deployed yet."}
      >
        {shown.map((d) => (
          <tr key={d.id}>
            <Td>
              <DeploymentStatus status={d.status} />
            </Td>
            <Td mono>
              <DeploymentLink deployment={d} />
            </Td>
            <Td>
              <Commit sha={d.commit} />
            </Td>
            <Td>{formatUTCDateTime(d.created_at)}</Td>
            <Td>
              <Took deployment={d} />
            </Td>
          </tr>
        ))}
      </Table>
      {older > 0 && (
        <p className="m-0 flex justify-between gap-3 border-t px-4 py-2.5 text-meta text-muted-foreground">
          {older} older
          <TabLink to={all}>All Deployments</TabLink>
        </p>
      )}
    </Panel>
  );
}

function History({ deployments }: { deployments: Deployment[] }) {
  return (
    <Panel title="Deployments">
      <Table
        bare
        head={[
          "Status",
          "Deployment",
          "Ref",
          revisionHeading(deployments),
          "Started (UTC)",
          "Took",
          "Error",
        ]}
        empty={deployments.length === 0 && "Not deployed yet."}
      >
        {deployments.map((d) => (
          <tr key={d.id}>
            <Td>
              <DeploymentStatus status={d.status} />
            </Td>
            <Td mono>
              <DeploymentLink deployment={d} />
            </Td>
            <Td mono>{d.ref}</Td>
            <Td>
              <Commit sha={d.commit} />
            </Td>
            <Td>{formatUTCDateTime(d.created_at)}</Td>
            <Td>
              <Took deployment={d} />
            </Td>
            <Td bad>
              <span className="whitespace-normal">{d.error}</span>
            </Td>
          </tr>
        ))}
      </Table>
    </Panel>
  );
}

// How long a finished Deployment ran, from queued to done.
function Took({ deployment: d }: { deployment: Deployment }) {
  if (!d.finished_at) return <span className="text-muted-foreground">–</span>;
  return <>{formatDuration((Date.parse(d.finished_at) - Date.parse(d.created_at)) / 1000)}</>;
}

function TabLink({ to, children }: { to: string; children: ReactNode }) {
  return (
    <NavLink to={to} className="text-meta font-medium text-primary no-underline hover:underline">
      {children}
    </NavLink>
  );
}

// A commit or digest as its first 7 characters, the full value on hover.
// Empty until the Deployment has resolved its ref.
function Commit({ sha }: { sha: string }) {
  if (!sha) return <span className="text-muted-foreground">–</span>;
  return (
    <span title={sha} className="font-mono text-code">
      {formatRevision(sha)}
    </span>
  );
}

function Mono({ children }: { children: ReactNode }) {
  return <span className="font-mono text-code">{children}</span>;
}

function ErrorCard({ error }: { error: Error }) {
  return (
    <div className="rounded-lg border bg-card shadow-xs">
      <Alert>{error.message}</Alert>
    </div>
  );
}
