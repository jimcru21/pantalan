import { useState, type ReactNode } from "react";
import { Link, Outlet, useOutletContext, useParams } from "react-router";
import { ChevronDown } from "lucide-react";
import {
  type AppDeployments,
  AppStateRunning,
  AppStateStopped,
  BuildImage,
  CertificateFailed,
  type Deployment,
  DeploymentFailed,
} from "@/api/generated/domain";
import type { App } from "@/api/generated/httpapi";
import { useAppAction, useDismissAppOutOfMemory } from "@/api/app-mutations";
import { ApiError } from "@/api/client";
import {
  appPollMs,
  hasLiveDeployment,
  isEarlier,
  isNotFound,
  useApp,
  useApps,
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
import { GeneralPanel } from "@/apps/GeneralPanel";
import { AppNodePanel } from "@/apps/AppNodePanel";
import { LimitsPanel } from "@/apps/LimitsPanel";
import { BuildPanel } from "@/apps/BuildPanel";
import { PortPanel } from "@/apps/PortPanel";
import { RateLimitPanel } from "@/apps/RateLimitPanel";
import { SourcePanel } from "@/apps/SourcePanel";
import { SettingsDraftGuard } from "@/settings/SettingsDraftGuard";
import { EnvVars } from "@/apps/EnvVars";
import { appLooks, AppStatus, DeploymentStatus } from "@/apps/DeploymentStatus";
import { DeploymentLink } from "@/apps/DeploymentLog";
import { RedeployButton } from "@/apps/RedeployButton";
import { Modal } from "@/components/dialog";
import { buttonClass, focusRing } from "@/components/form";
import { largePill, pillClass } from "@/components/status-pill";
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from "@/components/ui/popover";
import { Skeleton } from "@/components/ui/skeleton";
import { DeploymentsInProgress } from "@/apps/DeploymentsInProgress";
import { OutOfMemoryNotice } from "@/components/out-of-memory";
import { Panel, Table, Td } from "@/components/panel";
import { offline, ReadError, staleSince } from "@/components/read-error";
import { UnknownSince } from "@/overview/NodeSummary";
import { Arrive, Loading } from "@/components/spinner";
import { Time } from "@/components/time";
import { explainDeployError } from "@/lib/explain";
import { docs } from "@/lib/docs";
import { useFocusAnchor } from "@/lib/focus-anchor";
import { CopyButton } from "@/components/copy-button";
import { StateButtons, type StateAction } from "@/components/state-buttons";
import { UsageFacts } from "@/components/usage";
import { formatAge, formatRevision, formatTook, revisionLabel, startedAt } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { AppLogsTabContext } from "@/pages/AppLogsLayout";
import { SettingsSection } from "@/settings/SettingsSection";
import { Page } from "@/shell/Page";
import { type Tab, TabLink, Tabs } from "@/shell/Tabs";

const toList = { to: "/projects", label: "Projects" };
const liveMetaClass =
  "flex flex-wrap items-baseline gap-x-5 gap-y-1 text-meta text-muted-foreground";

function AppMetaPending() {
  return (
    <div aria-hidden className={cn(liveMetaClass, "max-sm:min-h-29")}>
      <div className="flex h-lh w-71 max-w-full items-center">
        <Skeleton className="h-3 w-full" />
      </div>
      <div className="flex min-w-0 flex-wrap gap-x-5 gap-y-1">
        <div className="flex h-lh w-43 max-w-full items-center">
          <Skeleton className="h-3 w-full" />
        </div>
        <div className="flex h-lh w-26 items-center">
          <Skeleton className="h-3 w-full" />
        </div>
      </div>
      <div className="flex min-w-0 flex-wrap gap-x-5 gap-y-1 max-sm:flex-col">
        <div className="flex h-lh w-50 max-w-full items-center">
          <Skeleton className="h-3 w-full" />
        </div>
        <div className="flex h-lh w-17 items-center">
          <Skeleton className="h-3 w-full" />
        </div>
      </div>
    </div>
  );
}

// offline: Pantalan can't be reached, so nothing it would act on can be asked for.
export type AppTab = { app: App; offline: boolean };

const useTab = () => useOutletContext<AppTab>();

/**
 * An App's page, addressed by its ID (names aren't unique): a header band
 * with its status, its Domain, what's live and Deploy, then its tabs, each
 * at its own address under the App's, ordered by use: Overview,
 * Env vars, Deployments, Logs, Usage, Domains, Volumes and Settings.
 */
export function AppPage() {
  const { appId = "" } = useParams();
  const app = useApp(appId);
  const project = useProject(app.data?.project_id ?? "");
  const every = `${appPollMs(app.data) / 1_000} s`;

  if (isNotFound(app.error)) {
    return <AppNotFound appId={appId} />;
  }
  if (!app.data) {
    return (
      <Page
        title="App"
        crumbs={[toList]}
        breadcrumbAction={!app.error && <Skeleton className="h-[2.4rem] w-32.5 max-w-full" />}
        actions={
          !app.error && (
            <>
              <Skeleton className="h-[2.4rem] w-30 max-w-full" />
              <Skeleton className="h-[2.4rem] w-46 max-w-full" />
            </>
          )
        }
        meta={!app.error && <AppMetaPending />}
        tabs={<Tabs label="App" tabs={appTabs(appId)} />}
      >
        {app.error ? (
          <ReadError query={app} what="the App" every={every} />
        ) : (
          <Loading what="the App" layout="panel" />
        )}
      </Page>
    );
  }

  const deployments = app.data.deployment_summary;
  const state = app.data.state;
  const since = staleSince(app);
  const off = offline(app);
  const deploy = (
    <DeployButton
      appId={appId}
      what={deployWhat(app.data)}
      offline={off}
      cacheBypass={app.data.build_type !== BuildImage}
    />
  );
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
      breadcrumbAction={<AppSwitcher key={appId} app={app.data} />}
      badge={
        // A status region, so a change of state is read out as it happens.
        <span role="status" className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
          {since ? (
            <UnknownSince what="the App" was={appLooks[state]?.label ?? state} since={since} />
          ) : (
            <AppStatus state={state} newest={deployments?.recent[0]} large />
          )}
          {!since &&
            app.data.domains.some(
              (d) => d.enabled && d.certificate.status === CertificateFailed,
            ) && (
              <Link
                to={`/apps/${encodeURIComponent(appId)}/domains`}
                className={cn(
                  pillClass,
                  largePill,
                  "bg-destructive-soft text-destructive no-underline",
                )}
              >
                Certificate failed
              </Link>
            )}
        </span>
      }
      meta={
        deployments ? (
          <LiveDeployment app={app.data} deployment={deployments.live} />
        ) : (
          !app.error && <AppMetaPending />
        )
      }
      actions={
        hasLiveDeployment(state) ? (
          <AppStateButtons app={app.data} offline={off}>
            {deploy}
          </AppStateButtons>
        ) : (
          deploy
        )
      }
      tabs={<Tabs label="App" tabs={appTabs(appId, app.data, deployments)} />}
    >
      <ReadError query={app} what="the App" every={every} />
      <Arrive>
        <Outlet context={{ app: app.data, offline: off } satisfies AppTab} />
      </Arrive>
    </Page>
  );
}

function AppSwitcher({ app }: { app: App }) {
  const [open, setOpen] = useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger className={buttonClass.secondary}>
        Switch App
        <ChevronDown aria-hidden className="size-4" />
      </PopoverTrigger>
      <PopoverContent align="start" className="max-w-[calc(100vw-2rem)] gap-1">
        <PopoverTitle className="px-2.5 py-1 text-muted-foreground">
          Apps in this Project
        </PopoverTitle>
        {open && <AppSwitchLinks app={app} close={() => setOpen(false)} />}
      </PopoverContent>
    </Popover>
  );
}

function AppSwitchLinks({ app, close }: { app: App; close: () => void }) {
  const apps = useApps({ poll: false });
  const siblings = apps.data?.filter(
    (item) => item.project_id === app.project_id && item.id !== app.id,
  );

  if (!siblings?.length) {
    return (
      <p role="status" className="m-0 px-2.5 pb-2 text-meta">
        {apps.isPending
          ? "Loading Apps…"
          : apps.error
            ? "Couldn't load Apps. Close and reopen to retry."
            : "No other Apps in this Project."}
      </p>
    );
  }

  return (
    <ul className="m-0 max-h-[min(16rem,40dvh)] list-none overflow-y-auto p-0">
      {siblings.map((item) => (
        <li key={item.id}>
          <Link
            to={`/apps/${encodeURIComponent(item.id)}`}
            onClick={close}
            className={cn(
              focusRing,
              "flex min-h-9 items-center rounded-sm px-2.5 py-2 text-sm wrap-anywhere no-underline hover:bg-secondary focus-visible:-outline-offset-2",
            )}
          >
            {item.name}
          </Link>
        </li>
      ))}
    </ul>
  );
}

// What Deploy runs: the Image, or the newest commit on the branch.
const deployWhat = (app: App) =>
  app.build_type === BuildImage ? app.image : `the newest commit on ${app.branch}`;

// Stop and Restart while the App runs, Start once stopped, then `children`; a
// refusal shows under them. Only for an App with a live Deployment. Stop
// asks first, naming what stops answering: it takes the App offline.
// Restart asks too when the App has a Domain: it stops, then starts.
function AppStateButtons({
  app,
  offline,
  children,
}: {
  app: App;
  offline: boolean;
  children: ReactNode;
}) {
  const action = useAppAction(app.id);
  const [confirming, setConfirming] = useState<StateAction>();
  // As the header's Domain link counts them: a redirect serves no content of its own.
  const served = app.domains.filter((d) => d.enabled && !d.redirect_to).map((d) => d.hostname);
  return (
    <>
      <StateButtons
        actions={app.state === AppStateStopped ? ["start"] : ["stop", "restart"]}
        disabled={action.isPending || offline}
        pending={action.isPending ? action.variables : undefined}
        error={action.error}
        onAction={(name) =>
          name === "stop" || (name === "restart" && served.length > 0)
            ? setConfirming(name)
            : action.mutate(name)
        }
      >
        {children}
      </StateButtons>
      <Modal
        open={confirming === "restart"}
        onClose={() => setConfirming(undefined)}
        width="md"
        described
        lazy
      >
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              Restart {app.name}?
            </h2>
            <p id={descriptionId} className="m-0 text-meta">
              Its container stops and starts again, so{" "}
              <span className="font-mono">{served.join(", ")}</span>{" "}
              {served.length > 1 ? "stop" : "stops"} answering for a few seconds.
            </p>
            <div className="flex justify-end gap-2">
              <button type="button" onClick={close} className={buttonClass.secondary}>
                Cancel
              </button>
              <button
                type="button"
                className={buttonClass.primary}
                onClick={() => {
                  close();
                  action.mutate("restart");
                }}
              >
                Restart App
              </button>
            </div>
          </div>
        )}
      </Modal>
      <Modal
        open={confirming === "stop"}
        onClose={() => setConfirming(undefined)}
        width="md"
        described
        lazy
      >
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
                className={buttonClass.dangerConfirm}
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

// The App's tabs, with their counts once the App and its Deployments are read.
function appTabs(appId: string, app?: App, deployments?: AppDeployments): Tab[] {
  const base = `/apps/${encodeURIComponent(appId)}`;
  return [
    [base, "Overview"],
    // null: the count is still loading, and its place is held.
    [`${base}/env`, "Env vars", app ? app.env_names.length : null],
    [`${base}/deployments`, "Deployments", deployments?.total ?? null],
    [`${base}/logs`, "Logs", undefined, true],
    [`${base}/usage`, "Usage"],
    [`${base}/domains`, "Domains", app ? app.domains.length : null],
    [`${base}/volumes`, "Volumes", app ? app.volumes.length : null],
    [`${base}/settings`, "Settings"],
  ];
}

// Under the title: the App's Domain, and the Deployment serving it now.
function LiveDeployment({ app, deployment }: { app: App; deployment?: Deployment }) {
  // Stopped, the live Deployment still holds the App's place but serves nothing.
  const stopped = app.state === AppStateStopped;
  return (
    <section aria-label="Live Deployment" className={liveMetaClass}>
      {deployment ? (
        <>
          <p className="m-0">
            <DomainLink
              app={app}
              icon
              className={cn(
                "font-medium no-underline hover:underline",
                stopped ? "text-muted-foreground" : "text-primary",
              )}
            />
          </p>
          {stopped && <p className="m-0">Stopped, so nothing is serving it.</p>}
          <dl className="m-0 flex flex-wrap gap-x-5 gap-y-1">
            {(
              [
                // One fact, as the Mono Means Machine Rule reads a Revision.
                [
                  "Revision",
                  <>
                    <Mono>{deployment.ref}</Mono>
                    {deployment.commit && (
                      <>
                        {" @ "}
                        <Commit sha={deployment.commit} />
                      </>
                    )}
                  </>,
                ],
                [
                  stopped ? "Deployed" : "Went live",
                  deployment.finished_at ? <Time at={deployment.finished_at} /> : "–",
                ],
              ] as [string, ReactNode][]
            ).map(([term, value]) => (
              <div key={term} className="flex gap-1.5">
                <dt>{term}</dt>
                <dd className="m-0 text-foreground">{value}</dd>
              </div>
            ))}
          </dl>
          {app.state === AppStateRunning && <Usage app={app} />}
        </>
      ) : (
        <>
          <p className="m-0 font-semibold text-foreground">
            <DomainLink app={app} />
          </p>
          <p className="m-0">No live Deployment, so nothing is serving it.</p>
        </>
      )}
    </section>
  );
}

/**
 * The Overview tab: why the newest Deployment failed, the out-of-memory
 * notice, what's on its way, the App Log, the newest Deployments. Memory
 * and CPU are in the header, on every tab.
 */
export function AppOverviewTab() {
  const { app } = useTab();
  const deployments = app.deployment_summary;
  if (!deployments) return <Loading what="Deployments" />;
  const base = `/apps/${encodeURIComponent(app.id)}`;
  const { live, recent, active, total } = deployments;
  const newest = recent[0];
  return (
    <>
      {newest?.status === DeploymentFailed && app.state !== AppStateStopped && (
        <NewestFailed app={app} deployment={newest} live={!!live} />
      )}
      {app.out_of_memory_at && <OutOfMemory app={app} at={app.out_of_memory_at} />}
      <DeploymentsInProgress deployments={active} />
      {total === 0 ? (
        <FirstDeploy app={app} base={base} />
      ) : (
        <>
          {/* With nothing live there is nothing to follow, and the header says so already. */}
          {live && (
            <AppLog
              app={app}
              liveID={live.id}
              // The last few lines; the Logs tab has the rest.
              logClass="max-h-40"
              action={<TabLink to={`${base}/logs`}>Open Logs</TabLink>}
            />
          )}
          <Recent deployments={recent} older={total - recent.length} all={`${base}/deployments`} />
        </>
      )}
    </>
  );
}

/**
 * Before an App's first Deployment, its Overview has no log and no
 * history to show: it shows what the first Deployment will run with
 * instead, each with the tab that changes it, then Deploy.
 */
function FirstDeploy({ app, base }: { app: App; base: string }) {
  const { offline } = useTab();
  const items: [string, ReactNode, string][] = [
    [
      "Source",
      app.build_type === BuildImage ? (
        <Mono>{app.image}</Mono>
      ) : (
        <>
          <Mono>{app.repo_url}</Mono> on <Mono>{app.branch}</Mono>
        </>
      ),
      `${base}/settings#source`,
    ],
    ["Port", app.port ? <Mono>{app.port}</Mono> : "Detected on deploy", `${base}/settings#port`],
    ["Env vars", app.env_names.length ? `${app.env_names.length} set` : "None yet", `${base}/env`],
    [
      "Domains",
      app.domains.length ? (
        <DomainLink app={app} />
      ) : (
        "None: only Apps in its Project will reach it"
      ),
      `${base}/domains`,
    ],
  ];
  return (
    <Panel title="Before the first Deployment">
      <dl className="m-0 grid gap-x-6 gap-y-2.5 px-4 py-3 text-meta sm:grid-cols-[8rem_minmax(0,1fr)_auto]">
        {items.map(([term, value, to]) => (
          <div key={term} className="contents">
            <dt className="text-muted-foreground">{term}</dt>
            <dd className="m-0 min-w-0 [overflow-wrap:anywhere]">{value}</dd>
            <dd className="m-0 max-sm:mb-2">
              <TabLink to={to}>Change</TabLink>
            </dd>
          </div>
        ))}
      </dl>
      <div className="flex flex-wrap items-center justify-between gap-3 border-t px-4 py-3">
        <p className="m-0 text-meta text-muted-foreground">
          Its log and Deployments show here once it's deployed.
        </p>
        <DeployButton appId={app.id} what={deployWhat(app)} offline={offline} />
      </div>
    </Panel>
  );
}

// Why the newest Deployment failed, first on the Overview, with its log and,
// once it resolved a revision, a retry of it. Not while stopped, as the
// Overview's needs-attention block leaves it out too.
function NewestFailed({
  app,
  deployment: d,
  live,
}: {
  app: App;
  deployment: Deployment;
  live: boolean;
}) {
  const explained = explainDeployError(d.error);
  return (
    <section
      aria-label="Newest Deployment failed"
      className="min-w-0 overflow-hidden rounded-md border border-destructive/40 bg-card shadow-card"
    >
      <h2 className="m-0 bg-destructive-soft px-4 py-3 text-sm font-semibold text-destructive">
        The newest Deployment failed {formatAge(d.finished_at ?? d.created_at)}
      </h2>
      <div className="grid gap-3 px-4 py-3 text-meta">
        {explained ? (
          <div className="grid gap-1">
            <p className="m-0 font-medium">{explained.says}</p>
            <p className="m-0 font-mono text-code break-words whitespace-pre-wrap text-muted-foreground">
              {d.error}
            </p>
          </div>
        ) : (
          <p className="m-0 font-medium break-words whitespace-pre-wrap text-destructive">
            {d.error || "It failed without a reason: its Deployment Log may say more."}
          </p>
        )}
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <p className="m-0 text-muted-foreground">
            {live && "The previous Deployment is still live, so the App keeps serving."}
          </p>
          <span className="flex flex-wrap items-center gap-3">
            {explained?.edit && (
              <EditAppButton app={app} fix={{ label: explained.edit, failure: explained.says }} />
            )}
            <DeploymentLink deployment={d} label="View Deployment Log" />
            {isEarlier(d) && (
              <RedeployButton
                appId={d.app_id}
                deploymentId={d.id}
                revision={revisionLabel(d)}
                stay
              />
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
      {app.name} was killed for running out of memory <Time at={at} />.{" "}
      <Link to={`/apps/${encodeURIComponent(app.id)}/settings#limits`}>Raise its memory Limit</Link>
    </OutOfMemoryNotice>
  );
}

// The live container's memory against its limit and its CPU now; none
// while it isn't running (a 409), as a stopped Database shows none.
function Usage({ app }: { app: App }) {
  const stats = useAppStats(app.id, true);
  if (stats.error instanceof ApiError && stats.error.status === 409) return null;
  return <UsageFacts stats={stats.data} pending={stats.isLoading} noLimit={!app.memory_limit_mb} />;
}

/** The Deployments tab: every Deployment, newest first. */
export function AppDeploymentsTab() {
  const { app } = useTab();
  const history = useDeployments(app.id);
  return (
    <>
      <ReadError query={history} what="the Deployments" />
      {history.data ? (
        <History deployments={history.data} />
      ) : (
        !history.error && <Loading what="Deployments" />
      )}
    </>
  );
}

/** The Logs tab: the App Log, as tall as the window allows. */
export function AppLogsTab() {
  const { app, messageFilter } = useOutletContext<AppLogsTabContext>();
  if (!app.deployment_summary) return <Loading what="Deployments" />;
  return (
    <AppLog
      key={app.id}
      app={app}
      liveID={app.deployment_summary.live?.id}
      logClass="h-[calc(100dvh-27rem)] min-h-80 max-h-none"
      messageFilter={messageFilter}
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
  const { app } = useTab();
  return <DomainsPanel app={app} port={app.deployment_summary?.live?.port || app.port} />;
}

/** The Volumes tab: the paths whose files the App keeps across Deployments. */
export function AppVolumesTab() {
  const { app } = useTab();
  return <VolumesPanel app={app} />;
}

/**
 * The Settings tab: the App's settings, then deleting it, set apart.
 * Opened at a panel's anchor (#source), it scrolls to that panel and
 * focuses its first field.
 */
export function AppSettingsTab() {
  const { app, offline } = useTab();
  useFocusAnchor();
  const live = app.deployment_summary?.live;
  return (
    <SettingsDraftGuard key={app.id} title="App Settings">
      <div className="grid max-w-[60.5rem] gap-6">
        <div className="grid divide-y">
          <GeneralPanel app={app} offline={offline} />
          <AppNodePanel app={app} offline={offline} />
          <SourcePanel app={app} offline={offline} />
          <BuildPanel app={app} offline={offline} />
          <PortPanel app={app} detected={live?.port} offline={offline} />
          <LimitsPanel app={app} offline={offline} />
          <RateLimitPanel app={app} offline={offline} />
          <ApiPanel app={app} />
        </div>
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
            <DeleteAppButton app={app} deployments={app.deployment_summary?.total} />
          </div>
        </section>
      </div>
    </SettingsDraftGuard>
  );
}

// How to deploy the App from a script or CI: the API, with the Admin Token.
function ApiPanel({ app }: { app: App }) {
  const curl = `curl -X POST ${window.location.origin}/api/v1/apps/${app.id}/deployments -H "Authorization: Bearer $PANTALAN_ADMIN_TOKEN"`;
  return (
    <SettingsSection
      id="api"
      title="API"
      description={
        <p className="[overflow-wrap:anywhere]">
          Deploy from a script or CI with the Admin Token, kept as PANTALAN_ADMIN_TOKEN in{" "}
          <Mono>/etc/pantalan/pantalan.env</Mono> on the Node.{" "}
          <a href={docs.adminAccount} target="_blank" rel="noreferrer">
            Learn more
          </a>
        </p>
      }
    >
      <div className="p-4 text-meta">
        <div className="flex items-start gap-2 rounded-sm border bg-background px-3 py-2">
          <code className="min-w-0 flex-1 font-mono text-code [overflow-wrap:anywhere]">
            {curl}
          </code>
          <CopyButton text={curl} />
        </div>
      </div>
    </SettingsSection>
  );
}

// One label when every Deployment resolved the same kind, as a Source change mixes them.
function revisionHeading(deployments: Deployment[]) {
  const [kind, ...others] = new Set(deployments.map(revisionLabel));
  return kind && others.length === 0 ? kind : "Revision";
}

// The newest Deployments, with a way to the rest.
function Recent({
  deployments,
  older,
  all,
}: {
  deployments: Deployment[];
  older: number;
  all: string;
}) {
  return (
    <Panel title="Recent Deployments">
      <Table bare head={["Status", "Deployment", revisionHeading(deployments), "Started", "Took"]}>
        {deployments.map((d) => (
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
            <Td>
              <Time at={startedAt(d)} />
            </Td>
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
          "Started",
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
            <Td>
              <Time at={startedAt(d)} />
            </Td>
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
