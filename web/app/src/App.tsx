import { useEffect, useLayoutEffect, useState, type ComponentType } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createBrowserRouter,
  matchRoutes,
  Navigate,
  replace,
  useLocation,
  type RouteObject,
} from "react-router";
import { RouterProvider } from "react-router/dom";
import { retryUnlessAnswered } from "@/api/apps";
import { onSignedOut } from "@/api/client";
import { StreamsProvider } from "@/api/streams";
import { buttonClass } from "@/components/form";
import { nodeInventoryPath } from "@/lib/node-inventory";
import { loginPath } from "@/lib/return-to";
import { SignInPage } from "@/pages/SignInPage";
import { ProjectPending } from "@/projects/ProjectPending";
import { NotFoundPage, Page, PagePending } from "@/shell/Page";
import { Shell } from "@/shell/Shell";
import { applyTheme, savedTheme } from "@/theme";

function loadPage<K extends string>(load: () => Promise<Record<K, ComponentType>>, name: K) {
  return async () => ({ Component: (await load())[name] });
}

const loadApp = () => import("@/pages/AppPage");
const loadDatabase = () => import("@/pages/DatabasePage");
const loadNodeSetup = () => import("@/pages/AddBuildNodePage");

type DashboardRoute = RouteObject & {
  handle: {
    title: string;
    tabbed?: true;
    Pending?: ComponentType<{ mainId?: string; title: string }>;
  };
};

const dashboardPages: DashboardRoute[] = [
  {
    index: true,
    handle: { title: "Overview" },
    loader: ({ request }) => {
      const { search, searchParams, hash } = new URL(request.url);
      return searchParams.has("tab") ? replace(`${nodeInventoryPath}${search}${hash}`) : null;
    },
    lazy: loadPage(() => import("@/pages/OverviewPage"), "OverviewPage"),
  },
  {
    path: "recovery",
    handle: { title: "Recovery checklist" },
    lazy: loadPage(() => import("@/pages/RecoveryPage"), "RecoveryPage"),
  },
  {
    path: "nodes",
    handle: { title: "Nodes" },
    lazy: loadPage(() => import("@/pages/NodesPage"), "NodesPage"),
  },
  {
    path: nodeInventoryPath.slice(1),
    handle: { title: "Node inventory" },
    lazy: loadPage(() => import("@/pages/NodeInventoryPage"), "NodeInventoryPage"),
  },
  {
    path: "nodes/:nodeId",
    handle: { title: "Node", tabbed: true },
    lazy: loadPage(() => import("@/pages/NodePage"), "NodePage"),
    children: [{ path: "bans", element: null }],
  },
  {
    path: "nodes/:nodeId/images",
    handle: { title: "Images" },
    lazy: loadPage(() => import("@/pages/NodeImagesPage"), "NodeImagesPage"),
  },
  {
    path: "nodes/:nodeId/setup",
    handle: { title: "Node setup" },
    lazy: loadPage(loadNodeSetup, "NodeSetupPage"),
  },
  {
    path: "nodes/:nodeId/setup-again",
    handle: { title: "Set up again" },
    lazy: loadPage(loadNodeSetup, "SetUpAgainPage"),
  },
  {
    path: "security",
    handle: { title: "Security", tabbed: true },
    lazy: loadPage(() => import("@/pages/SecurityPage"), "SecurityPage"),
    children: [
      { path: "ssh", element: null },
      { path: "bans", element: null },
    ],
  },
  {
    path: "ssh-keys",
    handle: { title: "SSH keys" },
    lazy: loadPage(() => import("@/pages/SSHKeysPage"), "SSHKeysPage"),
  },
  {
    path: "dns",
    handle: { title: "DNS" },
    lazy: loadPage(() => import("@/pages/DNSPage"), "DNSPage"),
  },
  {
    path: "projects",
    handle: { title: "Projects" },
    lazy: loadPage(() => import("@/pages/ProjectsPage"), "ProjectsPage"),
  },
  {
    path: "projects/:projectId",
    handle: { title: "Project", Pending: ProjectPending },
    lazy: loadPage(() => import("@/pages/ProjectPage"), "ProjectPage"),
  },
  {
    path: "projects/:projectId/template-setups/:setupId",
    handle: { title: "Template Setup" },
    lazy: loadPage(() => import("@/pages/TemplateSetupPage"), "TemplateSetupPage"),
  },
  {
    path: "apps/:appId",
    handle: { title: "App", tabbed: true },
    lazy: loadPage(loadApp, "AppPage"),
    children: [
      { index: true, lazy: loadPage(loadApp, "AppOverviewTab") },
      { path: "env", lazy: loadPage(loadApp, "AppEnvTab") },
      { path: "deployments", lazy: loadPage(loadApp, "AppDeploymentsTab") },
      {
        path: "logs",
        lazy: loadPage(() => import("@/pages/AppLogsLayout"), "AppLogsLayout"),
        children: [
          { index: true, lazy: loadPage(loadApp, "AppLogsTab") },
          {
            path: "http",
            lazy: loadPage(() => import("@/pages/AppHTTPAccessLogTab"), "AppHTTPAccessLogTab"),
          },
        ],
      },
      { path: "usage", lazy: loadPage(() => import("@/pages/AppUsageTab"), "AppUsageTab") },
      { path: "domains", lazy: loadPage(loadApp, "AppDomainsTab") },
      { path: "volumes", lazy: loadPage(loadApp, "AppVolumesTab") },
      {
        path: "backups",
        lazy: loadPage(() => import("@/pages/AppBackupsPage"), "AppBackupsTab"),
      },
      {
        path: "settings",
        lazy: loadPage(() => import("@/pages/AppSettingsTab"), "AppSettingsTab"),
      },
    ],
  },
  {
    path: "apps/:appId/deployments/:deploymentId",
    handle: { title: "Deployment" },
    lazy: loadPage(() => import("@/pages/DeploymentPage"), "DeploymentPage"),
  },
  {
    path: "databases/:databaseId",
    handle: { title: "Database", tabbed: true },
    lazy: loadPage(loadDatabase, "DatabasePage"),
    children: [
      { index: true, lazy: loadPage(loadDatabase, "DatabaseOverviewTab") },
      { path: "backups", lazy: loadPage(loadDatabase, "DatabaseBackupsTab") },
      { path: "logs", lazy: loadPage(loadDatabase, "DatabaseLogsTab") },
      {
        path: "usage",
        lazy: loadPage(() => import("@/pages/DatabaseUsageTab"), "DatabaseUsageTab"),
      },
      { path: "settings", lazy: loadPage(loadDatabase, "DatabaseSettingsTab") },
    ],
  },
  // Apps are listed, and new ones started, on their Project's page.
  { path: "apps", handle: { title: "Projects" }, element: <Navigate to="/projects" replace /> },
  { path: "apps/new", handle: { title: "Projects" }, element: <Navigate to="/projects" replace /> },
  {
    path: "github-connections",
    handle: { title: "GitHub" },
    lazy: loadPage(() => import("@/pages/GitHubConnectionsPage"), "GitHubConnectionsPage"),
  },
  {
    path: "github-connections/created",
    handle: { title: "Connect GitHub" },
    lazy: loadPage(() => import("@/pages/GitHubConnectedPage"), "GitHubConnectedPage"),
  },
  {
    path: "notifications",
    handle: { title: "Notifications" },
    lazy: loadPage(() => import("@/pages/NotificationsPage"), "NotificationsPage"),
  },
  {
    path: "settings",
    handle: { title: "Settings", tabbed: true },
    lazy: loadPage(() => import("@/pages/SettingsPage"), "SettingsPage"),
    children: [
      { path: "network", element: null },
      { path: "account", element: null },
    ],
  },
  {
    path: "*",
    handle: { title: "Page not found" },
    element: (
      <NotFoundPage title="Page not found" back={{ to: "/", label: "Back to the Overview" }}>
        No Dashboard page has this address.
      </NotFoundPage>
    ),
  },
];

function pageFor(pathname: string) {
  const matches = matchRoutes(dashboardPages, pathname);
  const page = matches?.find(({ route }) => route.handle?.tabbed) ?? matches?.at(-1);
  return {
    key: `${page?.route.path ?? ""}:${(page?.pathname ?? pathname).replace(/\/+$/, "")}`,
    title: page?.route.handle.title ?? "Dashboard",
    Pending: page?.route.handle.Pending ?? PagePending,
  };
}

function InitialPagePending() {
  const { pathname } = useLocation();
  const { Pending, title } = pageFor(pathname);
  return <Pending title={title} />;
}

const routes: RouteObject[] = [
  { path: "login", element: <SignInPage /> },
  {
    element: <Shell pageFor={pageFor} />,
    children: [
      {
        HydrateFallback: InitialPagePending,
        ErrorBoundary: PageLoadError,
        children: dashboardPages,
      },
    ],
  },
];

function PageLoadError() {
  // A failed tab load replaces the whole page, including its focused tab.
  useEffect(() => {
    document.getElementById("main")?.focus({ preventScroll: true });
  }, []);
  return (
    <Page
      title="Couldn't load this page"
      actions={
        <button
          type="button"
          className={buttonClass.primary}
          onClick={() => window.location.reload()}
        >
          Reload page
        </button>
      }
    >
      <p role="alert" className="text-muted-foreground">
        Pantalan may have been upgraded. Reload this page to try again.
      </p>
    </Page>
  );
}

/**
 * The whole Dashboard. Tests render it as it is, passing their own
 * QueryClient so no cache leaks between them.
 */
export function App({ queryClient }: { queryClient?: QueryClient }) {
  const [client] = useState(() => queryClient ?? newQueryClient());
  const [router] = useState(() => createBrowserRouter(routes));
  // The head script did this before the first paint; tests and the dev
  // server have no head script.
  useLayoutEffect(() => applyTheme(savedTheme()), []);

  // Any 401 behind sign-in means the session ended (expired, signed out
  // elsewhere, reset-password): go to sign in, remembering this address,
  // so a stale tab doesn't silently stop updating.
  useEffect(
    () =>
      onSignedOut(() => {
        const { pathname, search, hash } = router.state.location;
        if (pathname === "/login") return; // another request got there first
        void router.navigate(loginPath(pathname + search + hash), { replace: true });
      }),
    [router],
  );

  return (
    <QueryClientProvider client={client}>
      <StreamsProvider>
        <RouterProvider router={router} />
      </StreamsProvider>
    </QueryClientProvider>
  );
}

function newQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: retryUnlessAnswered,
      },
    },
  });
}
