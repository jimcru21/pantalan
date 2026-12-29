import { Link } from "react-router";
import {
  NotificationAdminSecurity,
  NotificationBackupFailed,
  NotificationCertificateFailed,
  NotificationCrashed,
  NotificationDashboardCertificateFailed,
  NotificationDeploymentFailed,
  NotificationDNSRecordFailed,
  NotificationImageCleanupFailed,
  NotificationInstallationBackupFailed,
  NotificationNodeSetupFailed,
  NotificationNodeStatusWorse,
  NotificationOutOfMemory,
  NotificationUpgradeDeferred,
  NotificationUpgradeFailed,
  NotificationVolumeBackupFailed,
  NotificationVolumeBackupStale,
  type Notification,
  type NotificationKind,
  type NotificationSubject,
} from "@/api/generated/domain";

type Kind = {
  /** A card's title in the bell's panel. */
  title: string | ((subject: NotificationSubject) => string);
  /** The related page and its name in the link. */
  page: (subject: NotificationSubject) => { to: string; name: string };
};

const app = (s: NotificationSubject) => ({ to: `/apps/${encodeURIComponent(s.id)}`, name: s.name });
const appBackups = (s: NotificationSubject) => ({
  to: `/apps/${encodeURIComponent(s.id)}/backups`,
  name: s.name,
});
const database = (s: NotificationSubject) => ({
  to: `/databases/${encodeURIComponent(s.id)}`,
  name: s.name,
});
const overview = () => ({ to: "/", name: "Overview" });

// Every kind's title and page in one table, so a new kind gets both.
const kinds: Record<NotificationKind, Kind> = {
  [NotificationAdminSecurity]: {
    title: "Admin security",
    page: () => ({ to: "/settings/account", name: "Account settings" }),
  },
  [NotificationDeploymentFailed]: { title: "Deployment failed", page: app },
  [NotificationBackupFailed]: { title: "Backup failed", page: database },
  [NotificationVolumeBackupFailed]: { title: "Scheduled Volume Backup failed", page: appBackups },
  [NotificationVolumeBackupStale]: { title: "Volume Backup is stale", page: appBackups },
  [NotificationInstallationBackupFailed]: {
    title: "Scheduled Installation Backup failed",
    page: () => ({ to: "/settings#installation-backups", name: "Installation Backups" }),
  },
  // An App's kill sets app_id; a Database's doesn't.
  [NotificationOutOfMemory]: {
    title: (s) => (s.app_id ? "App ran out of memory" : "Database ran out of memory"),
    page: (s) => (s.app_id ? app(s) : database(s)),
  },
  [NotificationCrashed]: {
    title: (s) => (s.app_id ? "App crashed" : "Database crashed"),
    page: (s) => (s.app_id ? app(s) : database(s)),
  },
  // The Dashboard Domain's has no app_id: Settings shows it.
  [NotificationCertificateFailed]: {
    title: "Certificate failed",
    page: (s) =>
      s.app_id
        ? { to: `/apps/${encodeURIComponent(s.app_id)}`, name: s.name }
        : { to: "/settings#dashboard-domain", name: "Dashboard Domain" },
  },
  // A removed Domain's has no app_id: Settings shows the Cloudflare Connection.
  [NotificationDNSRecordFailed]: {
    title: "DNS record failed",
    page: (s) =>
      s.app_id
        ? { to: `/apps/${encodeURIComponent(s.app_id)}`, name: s.name }
        : { to: "/settings#cloudflare", name: "Cloudflare Connection" },
  },
  [NotificationDashboardCertificateFailed]: {
    title: "Dashboard certificate failed",
    page: overview,
  },
  // The first Node, "node", is the Overview's; an added Node has a page.
  [NotificationNodeStatusWorse]: {
    title: "Node status worse",
    page: (s) =>
      s.id === "node" ? overview() : { to: `/nodes/${encodeURIComponent(s.id)}`, name: s.name },
  },
  // The Node is gone; its setup log is kept.
  [NotificationNodeSetupFailed]: {
    title: "Node setup failed",
    page: (s) => ({ to: `/nodes/${encodeURIComponent(s.id)}/setup`, name: "its setup log" }),
  },
  [NotificationImageCleanupFailed]: {
    title: "Automatic Local image cleanup failed",
    page: () => ({ to: "/nodes#image-cleanup", name: "Nodes" }),
  },
  [NotificationUpgradeDeferred]: {
    title: "Automatic Upgrade deferred",
    page: () => ({ to: "/settings#upgrades", name: "Upgrades" }),
  },
  // Settings' Upgrades panel shows how it failed.
  [NotificationUpgradeFailed]: {
    title: "Upgrades need attention",
    page: () => ({ to: "/settings#upgrades", name: "Upgrades" }),
  },
};

/** A kind's entry in the table. A kind missing from it is a bug: it throws, rather than guess. */
export function notificationKind(kind: NotificationKind): Kind {
  const k = kinds[kind];
  if (!k) throw new Error(`no title or page for the Notification kind ${kind}`);
  return k;
}

/** The card's title of Notification n in the bell's panel. */
export function notificationTitle(n: Notification): string {
  const { title } = notificationKind(n.kind);
  return typeof title === "string" ? title : title(n.subject);
}

/** The link to the Notification's related page. */
export function NotificationLink({ notification: n }: { notification: Notification }) {
  const { to, name } = notificationKind(n.kind).page(n.subject);
  return <Link to={to}>Open {name}</Link>;
}
