import { useEffect, useLayoutEffect, useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createBrowserRouter, Navigate } from "react-router";
import { RouterProvider } from "react-router/dom";
import { retryUnlessAnswered } from "@/api/apps";
import { onSignedOut } from "@/api/client";
import { StreamsProvider } from "@/api/streams";
import { loginPath } from "@/lib/return-to";
import {
  AppDeploymentsTab,
  AppDomainsTab,
  AppVolumesTab,
  AppEnvTab,
  AppLogsTab,
  AppOverviewTab,
  AppPage,
  AppSettingsTab,
  AppUsageTab,
} from "@/pages/AppPage";
import {
  DatabaseBackupsTab,
  DatabaseLogsTab,
  DatabaseOverviewTab,
  DatabasePage,
  DatabaseSettingsTab,
  DatabaseUsageTab,
} from "@/pages/DatabasePage";
import { NodeSetupPage, SetUpAgainPage } from "@/pages/AddBuildNodePage";
import { DeploymentPage } from "@/pages/DeploymentPage";
import { DNSPage } from "@/pages/DNSPage";
import { GitHubConnectedPage } from "@/pages/GitHubConnectedPage";
import { GitHubConnectionsPage } from "@/pages/GitHubConnectionsPage";
import { NodePage } from "@/pages/NodePage";
import { NodesPage } from "@/pages/NodesPage";
import { NotificationsPage } from "@/pages/NotificationsPage";
import { OverviewPage } from "@/pages/OverviewPage";
import { ProjectPage } from "@/pages/ProjectPage";
import { ProjectsPage } from "@/pages/ProjectsPage";
import { SettingsPage } from "@/pages/SettingsPage";
import { SignInPage } from "@/pages/SignInPage";
import { SecurityPage } from "@/pages/SecurityPage";
import { SSHKeysPage } from "@/pages/SSHKeysPage";
import { NotFoundPage } from "@/shell/Page";
import { Shell } from "@/shell/Shell";
import { applyTheme, savedTheme } from "@/theme";

/** The Dashboard's pages, by address. */
const routes = [
  { path: "login", element: <SignInPage /> },
  {
    element: <Shell />,
    children: [
      { index: true, element: <OverviewPage /> },
      { path: "nodes", element: <NodesPage /> },
      { path: "nodes/:nodeId", element: <NodePage /> },
      { path: "nodes/:nodeId/setup", element: <NodeSetupPage /> },
      { path: "nodes/:nodeId/setup-again", element: <SetUpAgainPage /> },
      { path: "security", element: <SecurityPage /> },
      { path: "ssh-keys", element: <SSHKeysPage /> },
      { path: "dns", element: <DNSPage /> },
      { path: "projects", element: <ProjectsPage /> },
      { path: "projects/:projectId", element: <ProjectPage /> },
      {
        path: "apps/:appId",
        element: <AppPage />,
        children: [
          { index: true, element: <AppOverviewTab /> },
          { path: "env", element: <AppEnvTab /> },
          { path: "deployments", element: <AppDeploymentsTab /> },
          { path: "logs", element: <AppLogsTab /> },
          { path: "usage", element: <AppUsageTab /> },
          { path: "domains", element: <AppDomainsTab /> },
          { path: "volumes", element: <AppVolumesTab /> },
          { path: "settings", element: <AppSettingsTab /> },
        ],
      },
      { path: "apps/:appId/deployments/:deploymentId", element: <DeploymentPage /> },
      {
        path: "databases/:databaseId",
        element: <DatabasePage />,
        children: [
          { index: true, element: <DatabaseOverviewTab /> },
          { path: "backups", element: <DatabaseBackupsTab /> },
          { path: "logs", element: <DatabaseLogsTab /> },
          { path: "usage", element: <DatabaseUsageTab /> },
          { path: "settings", element: <DatabaseSettingsTab /> },
        ],
      },
      // Apps are listed, and new ones started, on their Project's page.
      { path: "apps", element: <Navigate to="/projects" replace /> },
      { path: "apps/new", element: <Navigate to="/projects" replace /> },
      { path: "github-connections", element: <GitHubConnectionsPage /> },
      { path: "github-connections/created", element: <GitHubConnectedPage /> },
      { path: "notifications", element: <NotificationsPage /> },
      { path: "settings", element: <SettingsPage /> },
      {
        path: "*",
        element: (
          <NotFoundPage title="Page not found" back={{ to: "/", label: "Back to the Overview" }}>
            No Dashboard page has this address.
          </NotFoundPage>
        ),
      },
    ],
  },
];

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
