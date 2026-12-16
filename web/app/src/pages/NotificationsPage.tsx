import { useShownNotifications } from "@/api/notifications";
import { ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { formatAge } from "@/lib/format";
import { NotificationLink } from "@/notifications/NotificationLink";
import { NotificationWebhookPanel } from "@/notifications/NotificationWebhookPanel";
import { Page } from "@/shell/Page";

/**
 * The Notifications, newest first, then the Notification Webhook that also
 * sends them. Opening the page marks the ones it shows seen.
 */
export function NotificationsPage() {
  const query = useShownNotifications();
  const { data, error } = query;

  return (
    <Page title="Notifications">
      {!data && !error && <Loading what="Notifications" />}
      <ReadError query={query} what="the Notifications" />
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
      <div className="max-w-2xl">
        <NotificationWebhookPanel />
      </div>
    </Page>
  );
}
