import { useEffect } from "react";
import { Link } from "react-router";
import {
  NotificationBackupFailed,
  NotificationCertificateFailed,
  NotificationDashboardCertificateFailed,
  NotificationNodeStatusWorse,
  NotificationOutOfMemory,
  type Notification,
} from "@/api/generated/domain";
import { useMarkNotificationsSeen, useNotifications } from "@/api/notifications";
import { ErrorCard } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { formatAge } from "@/lib/format";
import { NotificationWebhookPanel } from "@/notifications/NotificationWebhookPanel";
import { Page } from "@/shell/Page";

/** The link to the page of what failed: its Database, its App, or the Overview. */
function NotificationLink({ notification: n }: { notification: Notification }) {
  let to = `/apps/${encodeURIComponent(n.subject.id)}`;
  let name = n.subject.name;
  switch (n.kind) {
    case NotificationBackupFailed:
    case NotificationOutOfMemory:
      to = `/databases/${encodeURIComponent(n.subject.id)}`;
      break;
    case NotificationCertificateFailed:
      to = `/apps/${encodeURIComponent(n.subject.app_id ?? "")}`;
      break;
    case NotificationDashboardCertificateFailed:
    case NotificationNodeStatusWorse:
      to = "/";
      name = "Overview";
  }
  return (
    <Link to={to} className="font-medium">
      Open {name}
    </Link>
  );
}

/**
 * The Notification Webhook, then the Notifications, newest first. Opening
 * the page marks them all seen.
 */
export function NotificationsPage() {
  const { data, error } = useNotifications();
  const { mutate: markSeen } = useMarkNotificationsSeen();
  const loaded = data !== undefined;
  // Once they are on screen, so none is marked seen unshown.
  useEffect(() => {
    if (loaded) markSeen();
  }, [loaded, markSeen]);

  return (
    <Page title="Notifications">
      <NotificationWebhookPanel />
      {!data && !error && <Loading />}
      {error && !data && <ErrorCard error={error} />}
      {data && data.length === 0 && (
        <p className="m-0 text-muted-foreground">No Notifications yet.</p>
      )}
      {data && data.length > 0 && (
        <ul
          aria-label="Notifications"
          className="m-0 list-none rounded-md border bg-card p-0 shadow-card"
        >
          {data.map((n) => (
            <li
              key={n.id}
              className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-hairline px-4 py-3 first:border-t-0"
            >
              <p className="m-0 min-w-0 flex-1 [overflow-wrap:anywhere]">{n.message}</p>
              <span className="text-meta text-muted-foreground">{formatAge(n.created_at)}</span>
              <NotificationLink notification={n} />
            </li>
          ))}
        </ul>
      )}
    </Page>
  );
}
