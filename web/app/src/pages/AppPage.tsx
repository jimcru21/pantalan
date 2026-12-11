import { useState, type ReactNode } from "react";
import { Link, Outlet, useOutletContext, useParams } from "react-router";
import {
  AppStateRunning,
  AppStateStopped,
  BuildImage,
  type Deployment,
  DeploymentFailed,
} from "@/api/generated/domain";
import type { App } from "@/api/generated/httpapi";
import { useAppAction, useDismissAppOutOfMemory } from "@/api/app-mutations";
import { ApiError } from "@/api/client";
import {
  hasLiveDeployment,
  isEarlier,
  isNotFound,
  liveOf,
  useApp,
  useAppStats,
  useDeployments,
} from "@/api/apps";
import { useProject } from "@/api/projects";
import { AppLog } from "@/apps/AppLog";
import { AppNotFound } from "@/apps/AppNotFound";
import { DeleteAppButton } from "@/apps/DeleteAppButton";
import { DeployButton } from "@/apps/DeployButton";
import { DomainLink, DomainsPanel } from "@/apps/Domains";
import { VolumesPanel } from "@/apps/Volumes";
import { EditAppButton } from "@/apps/EditAppButton";
import { EditEnvButton } from "@/apps/EditEnvButton";
import { LimitsPanel } from "@/apps/LimitsPanel";
import { EnvVars } from "@/apps/EnvVars";
import { AppStatus, DeploymentStatus } from "@/apps/DeploymentStatus";
import { DeploymentLink } from "@/apps/DeploymentLog";
import { RedeployButton } from "@/apps/RedeployButton";
import { Modal } from "@/components/dialog";
import { buttonClass } from "@/components/form";
import { DeploymentsInProgress } from "@/apps/DeploymentsInProgress";
import { OutOfMemoryNotice } from "@/components/out-of-memory";
import { ErrorCard, Facts, Panel, Table, Td } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { StateButtons } from "@/components/state-buttons";
import { UsagePanel } from "@/components/usage";
import {
  formatAge,
  formatRevision,
  formatTook,
  formatUTCDateTime,
  revisionLabel,
  startedAt,
} from "@/lib/format";
import { cn } from "@/lib/utils";
import { Page } from "@/shell/Page";
import { TabLink, Tabs } from "@/shell/Tabs";

const toList = { to: "/projects", label: "Projects" };

// What the App page hands its tabs: the App, and its Deployments (newest
// first) once they've loaded.
type AppTab = { app: App; deployments?: Deployment[] };

const useTab = () => useOutletContext<AppTab>();

/**
 * An App's page, addressed by its ID (names aren't unique): a header band
 * with its status, its Domain, what's live and Deploy, then its tabs, each
 * at its own address under the App's, ordered by use: Overview,
 * Deployments, Logs, Env vars, Domains, Volumes and Settings.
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
      <Page title="App" crumbs={[toList]}>
        {app.error ? <ErrorCard error={app.error} /> : <Loading />}
      </Page>
    );
  }

  const state = app.data.state;
  return (
    <Page
      title={app.data.name}
      crumbs={[
        toList,
        {
          to: `/projects/${encodeURIComponent(app.data.project_id)}`,
          label: project.data?.name ?? "Project",
        },
      ]}
      badge={<AppStatus state={state} newest={deployments.data?.[0]} large />}
      meta={
        deployments.data && <LiveDeployment app={app.data} deployment={liveOf(deployments.data)} />
      }
      actions={
        hasLiveDeployment(state) ? (
          <AppStateButtons app={app.data}>
            <DeployButton appId={appId} />
          </AppStateButtons>
        ) : (
          <DeployButton appId={appId} />
        )
      }
      tabs={<AppTabs app={app.data} deployments={deployments.data} />}
    >
      {deployments.error && <ErrorCard error={deployments.error} />}
      <Outlet context={{ app: app.data, deployments: deployments.data } satisfies AppTab} />
    </Page>
  );
}

// Stop and Restart while the App runs, Start once stopped, then `children`; a
// refusal shows under them. Only for an App with a live Deployment. Stop
// asks first, naming what stops answering: it takes the App offline.
function AppStateButtons({ app, children }: { app: App; children: ReactNode }) {
  const action = useAppAction(app.id);
  const [confirming, setConfirming] = useState(false);
  // As the header's Domain link counts them: a redirect serves no content of its own.
  const served = app.domains.filter((d) => d.enabled && !d.redirect_to).map((d) => d.hostname);
  return (
    <>
      <StateButtons
        actions={app.state === AppStateStopped ? ["start"] : ["stop", "restart"]}
        disabled={action.isPending}
        pending={action.isPending ? action.variables : undefined}
        error={action.error}
        onAction={(name) => (name === "stop" ? setConfirming(true) : action.mutate(name))}
      >
        {children}
      </StateButtons>
      <Modal open={confirming} onClose={() => setConfirming(false)} width="md" described lazy>
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              Stop {app.name}?
            </h2>
            <p id={descriptionId} className="m-0 text-meta">
              Its container stops, so{" "}
              {served.length > 0 ? (
                <>
                  <span className="font-mono">{served.join(", ")}</span>{" "}
                  {served.length > 1 ? "stop" : "stops"} answering
                </>
              ) : (
                "nothing can reach it"
              )}{" "}
              until you start it again.
            </p>
            <div className="flex justify-end gap-2">
              <button type="button" onClick={close} className={buttonClass.secondary}>
                Cancel
              </button>
              <button
                type="button"
                className={cn(buttonClass.primary, "bg-destructive")}
                onClick={() => {
                  close();
                  action.mutate("stop");
                }}
              >
                Stop App
              </button>
            </div>
          </div>
        )}
      </Modal>
    </>
  );
}

function AppTabs({ app, deployments }: AppTab) {
  const base = `/apps/${encodeURIComponent(app.id)}`;
  return (
    <Tabs
      label="App"
      tabs={[
        [base, "Overview"],
        [`${base}/deployments`, "Deployments", deployments?.length],
        [`${base}/logs`, "Logs"],
        [`${base}/env`, "Env vars", app.env_names.length],
        [`${base}/domains`, "Domains", app.domains.length],
        [`${base}/volumes`, "Volumes", app.volumes.length],
        [`${base}/settings`, "Settings"],
      ]}
    />
  );
}

// Under the title: the App's Domain, and the Deployment serving it now.
function LiveDeployment({ app, deployment }: { app: App; deployment?: Deployment }) {
  // Stopped, the live Deployment still holds the App's place but serves nothing.
  const stopped = app.state === AppStateStopped;
  return (
    <section
      aria-label="Live Deployment"
      className="flex flex-wrap items-baseline gap-x-5 gap-y-1 text-meta text-muted-foreground"
    >
      {deployment ? (
        <>
          <p className="m-0">
            <DomainLink
              app={app}
              icon
              className={cn(
                "text-sm font-semibold no-underline hover:underline",
                stopped ? "text-muted-foreground" : "text-primary",
              )}
            />
            {stopped && ": stopped, so nothing is serving it."}
          </p>
          <dl className="m-0 flex flex-wrap gap-x-5 gap-y-1">
            {(
              [
                [revisionLabel(deployment), <Commit sha={deployment.commit} />],
                ["Ref", <Mono>{deployment.ref}</Mono>],
                [
                  stopped ? "Deployed" : "Live since",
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
          <span className="font-semibold text-foreground">
            <DomainLink app={app} />
          </span>
          : no live Deployment, so nothing is serving it.
        </p>
      )}
    </section>
  );
}

/**
 * The Overview tab: why the newest Deployment failed, the out-of-memory
 * notice, what's on its way, memory and CPU while live and not stopped,
 * the App Log, the newest Deployments.
 */
export function AppOverviewTab() {
  const { app, deployments } = useTab();
  if (!deployments) return null;
  const base = `/apps/${encodeURIComponent(app.id)}`;
  const live = liveOf(deployments);
  const newest = deployments[0];
  return (
    <>
      {newest?.status === DeploymentFailed && app.state !== AppStateStopped && (
        <NewestFailed deployment={newest} live={!!live} />
      )}
      {app.out_of_memory_at && <OutOfMemory app={app} at={app.out_of_memory_at} />}
      <DeploymentsInProgress deployments={deployments} />
      {app.state === AppStateRunning && <Usage appId={app.id} />}
      <AppLog
        app={app}
        liveID={live?.id}
        logClass="max-h-72"
        action={<TabLink to={`${base}/logs`}>Open Logs</TabLink>}
      />
      <Recent deployments={deployments} all={`${base}/deployments`} />
    </>
  );
}

// Why the newest Deployment failed, first on the Overview, with its log and,
// once it resolved a revision, a retry of it. Not while stopped, as the
// Overview's needs-attention block leaves it out too.
function NewestFailed({ deployment: d, live }: { deployment: Deployment; live: boolean }) {
  return (
    <section
      aria-label="Newest Deployment failed"
      className="min-w-0 overflow-hidden rounded-md border border-destructive/40 bg-card shadow-card"
    >
      <h2 className="m-0 bg-destructive-soft px-4 py-3 text-sm font-semibold text-destructive">
        The newest Deployment failed {formatAge(d.finished_at ?? d.created_at)}
      </h2>
      <div className="grid gap-3 px-4 py-3 text-meta">
        <p className="m-0 font-medium break-words whitespace-pre-wrap text-destructive">
          {d.error || "It failed without a reason: its Deployment Log may say more."}
        </p>
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <p className="m-0 text-muted-foreground">
            {live
              ? "The previous Deployment is still live, so the App keeps serving."
              : "No Deployment is live, so nothing is serving the App."}
          </p>
          <span className="flex flex-wrap items-center gap-3">
            <DeploymentLink deployment={d} label="View Deployment Log" />
            {isEarlier(d) && (
              <RedeployButton appId={d.app_id} deploymentId={d.id} revision={revisionLabel(d)} />
            )}
          </span>
        </div>
      </div>
    </section>
  );
}

// The kernel killed something in the App's container for running out of
// memory; Docker restarted it. Shown until dismissed or a new Deployment
// goes live: new Limits apply only from then.
function OutOfMemory({ app, at }: { app: App; at: string }) {
  return (
    <OutOfMemoryNotice dismiss={useDismissAppOutOfMemory(app.id)}>
      {app.name} was killed for running out of memory at {formatUTCDateTime(at)} UTC.{" "}
      <Link to={`/apps/${encodeURIComponent(app.id)}/settings`} className="font-medium">
        Raise its memory Limit
      </Link>
    </OutOfMemoryNotice>
  );
}

// The live container's memory against its limit and its CPU now; none
// while it isn't running (a 409), as a stopped Database shows none.
function Usage({ appId }: { appId: string }) {
  const stats = useAppStats(appId, true);
  if (stats.error instanceof ApiError && stats.error.status === 409) return null;
  return <UsagePanel stats={stats.data} />;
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
      app={app}
      liveID={liveOf(deployments)?.id}
      logClass="h-[calc(100vh-22rem)] min-h-80 max-h-none"
    />
  );
}

/** The Env vars tab: names and values, secrets masked, and the env editor. */
export function AppEnvTab() {
  const { app } = useTab();
  return (
    <Panel
      title="Env vars"
      action={<EditEnvButton appId={app.id} appName={app.name} projectId={app.project_id} />}
    >
      <EnvVars appId={app.id} names={app.env_names} />
    </Panel>
  );
}

/** The Domains tab: where the App is served, and adding and removing Domains. */
export function AppDomainsTab() {
  const { app, deployments } = useTab();
  const live = liveOf(deployments);
  return <DomainsPanel app={app} port={app.port || live?.port} />;
}

/** The Volumes tab: the paths whose files the App keeps across Deployments. */
export function AppVolumesTab() {
  const { app } = useTab();
  return <VolumesPanel app={app} />;
}

/** The Settings tab: the App's settings, then deleting it, set apart. */
export function AppSettingsTab() {
  const { app, deployments } = useTab();
  return (
    <>
      <Panel title="Settings" action={<EditAppButton app={app} />}>
        <Facts facts={settings(app, liveOf(deployments))} />
      </Panel>
      <LimitsPanel app={app} />
      <section
        aria-label="Delete this App"
        className="rounded-md border border-destructive/30 bg-card shadow-card"
      >
        <h2 className="m-0 border-b border-destructive/30 px-4 py-3 text-sm font-semibold text-destructive">
          Delete this App
        </h2>
        <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
          <p className="m-0 max-w-[70ch] text-meta text-muted-foreground">
            Removes its container, images, routes, Domains, Volumes and their files, Deployment
            Logs, history, settings and env vars from this Node. This can't be undone.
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
            <Td>{formatUTCDateTime(startedAt(d))}</Td>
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
            <Td>{formatUTCDateTime(startedAt(d))}</Td>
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

// How long a finished Deployment ran, from started to done.
function Took({ deployment: d }: { deployment: Deployment }) {
  return <>{formatTook(d) ?? <span className="text-muted-foreground">–</span>}</>;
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
