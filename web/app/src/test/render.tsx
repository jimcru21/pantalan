import { render } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient } from "@tanstack/react-query";
import { App } from "@/App";
import type { InstallationBackupStatus, Notification, VolumeBackup } from "@/api/generated/domain";
import type {
  BackupDestinationSettings,
  CloudflareConnection,
  CurrentSession,
  DashboardDomain,
  Node,
  UnseenNotifications,
  Upgrade,
} from "@/api/generated/httpapi";
import { anUpgrade } from "./fixtures";
import { json, stubEventSource, stubFetch, type Api } from "./network";
import { aNode } from "./node-fixtures";

/**
 * Renders the whole app at a path, as a browser opening that address
 * would, with only fetch and EventSource stubbed (see network.ts).
 *
 *   const { user, calls } = renderApp("/projects", {
 *     api: { "GET /api/v1/projects": () => json<Project[]>([project]) },
 *   });
 */
export function renderApp(path: string, { api = {} }: { api?: Api } = {}) {
  window.history.replaceState(null, "", path);
  const emptyAppBackupHistory = Object.fromEntries(
    Object.keys(api)
      .filter((key) => /^GET \/api\/v1\/apps\/[^/]+$/.test(key))
      .map((key) => [`${key}/volume-backups`, () => json<VolumeBackup[]>([])]),
  );
  const calls = stubFetch(api, { ...liveSession, ...emptyAppBackupHistory });
  const eventSources = stubEventSource();
  const user = userEvent.setup();
  let view = render(<App queryClient={testQueryClient()} />);

  return {
    user,
    /** Every request the app made, in order. */
    calls,
    /** The EventSource stand-in: eventSources.latest(path) is a stream the app opened. */
    eventSources,
    /** Reloads the page: a fresh app at the current address; localStorage survives. */
    reload() {
      view.unmount();
      delete document.documentElement.dataset.theme; // a reload is a new document
      view = render(<App queryClient={testQueryClient()} />);
    },
  };
}

// The shell's session check finds the session live, its footer a
// healthy Node, its bell nothing unseen and its version a Release, and Settings no
// Dashboard Domain nor Cloudflare Connection, unless a test's api answers them otherwise.
const liveSession: Api = {
  "GET /api/v1/sessions/current": () =>
    json<CurrentSession>({ username: "alice", authenticator_enabled: true }),
  "GET /api/v1/node": () => json<Node>(aNode()),
  "GET /api/v1/notifications/unseen": () => json<UnseenNotifications>({ count: 0 }),
  "GET /api/v1/notifications": () => json<Notification[]>([]),
  "GET /api/v1/upgrade": () => json<Upgrade>(anUpgrade()),
  "GET /api/v1/recovery": () => json({ recovery_mode: false }),
  "GET /api/v1/dashboard-domain": () =>
    json<DashboardDomain>({
      hostname: "",
      certificate: { status: "none" },
      public_ip: "",
      dashboard_port: "8443",
      stranded_connections: [],
    }),
  "GET /api/v1/cloudflare-connection": () =>
    json<CloudflareConnection>({ connection: null, domains: [] }),
  "GET /api/v1/backup-destination": () => json<BackupDestinationSettings>({ destination: null }),
  "GET /api/v1/installation-backup-keys": () =>
    json({
      installation_id: "",
      recipient: "",
      recipient_fingerprint: "",
      signing_fingerprint: "",
      revision: "",
      confirmed: false,
    }),
  "GET /api/v1/installation-backup-verification": () =>
    json({
      verifier_revision: 0,
      valid: false,
      reason: "verifier_not_registered",
      message: "Register an independent verifier public key.",
    }),
  "GET /api/v1/installation-backups": () =>
    json<InstallationBackupStatus>({
      daily: false,
      has_recipient: false,
      destination_configured: false,
      schedule_blocked: "Set up Installation Backup keys first.",
      overdue: false,
      backups: [],
    }),
};

// No retries, so an error shows at once instead of after the backoff.
function testQueryClient() {
  return new QueryClient({ defaultOptions: { queries: { retry: false } } });
}
