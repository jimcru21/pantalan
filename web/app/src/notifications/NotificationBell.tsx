import { useEffect, useState } from "react";
import { Bell } from "lucide-react";
import { Link } from "react-router";
import {
  NotificationBackupFailed,
  NotificationCertificateFailed,
  NotificationDashboardCertificateFailed,
  NotificationDeploymentFailed,
  NotificationNodeStatusWorse,
  NotificationOutOfMemory,
  type NotificationKind,
} from "@/api/generated/domain";
import {
  useMarkNotificationsSeen,
  useNotifications,
  useUnseenNotifications,
} from "@/api/notifications";
import { ErrorCard } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from "@/components/ui/popover";
import { formatAge } from "@/lib/format";
import { NotificationLink } from "@/notifications/NotificationLink";

const titles: Record<NotificationKind, string> = {
  [NotificationDeploymentFailed]: "Deployment failed",
  [NotificationBackupFailed]: "Backup failed",
  [NotificationOutOfMemory]: "Database ran out of memory",
  [NotificationCertificateFailed]: "Certificate failed",
  [NotificationDashboardCertificateFailed]: "Dashboard certificate failed",
  [NotificationNodeStatusWorse]: "Node status worse",
};

/**
 * The top bar's bell, with the count of unseen Notifications on its
 * corner. It opens the panel of Notifications.
 */
export function NotificationBell() {
  const unseen = useUnseenNotifications().data?.count ?? 0;
  const [open, setOpen] = useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        aria-label={unseen ? `Notifications, ${unseen} unseen` : "Notifications"}
        className="relative grid size-9 cursor-pointer place-items-center rounded-sm text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:bg-accent focus-visible:text-foreground"
      >
        <Bell aria-hidden className="size-4.5" />
        {unseen > 0 && (
          <span className="absolute -top-0.5 -right-0.5 min-w-4.5 rounded-full bg-primary px-1 text-center text-xs leading-4.5 font-semibold text-primary-foreground">
            {unseen}
          </span>
        )}
      </PopoverTrigger>
      <PopoverContent
        align="end"
        className="w-96 gap-0 p-0 text-sm max-sm:w-[calc(100vw-1rem)]"
        // A link leaves for another page: the panel goes with it.
        onClick={(e) => {
          if ((e.target as Element).closest("a")) setOpen(false);
        }}
      >
        <PopoverTitle className="border-b px-4 py-3 text-base font-semibold">
          Notifications
        </PopoverTitle>
        <NotificationList />
        <Link to="/notifications" className="border-t px-4 py-3 text-center font-medium">
          All notifications &amp; webhook
        </Link>
      </PopoverContent>
    </Popover>
  );
}

// The Notifications, newest first. It is mounted only while the panel is
// open, so each load of the list, once on screen, marks them all seen.
function NotificationList() {
  const { data, error, dataUpdatedAt } = useNotifications();
  const { mutate: markSeen } = useMarkNotificationsSeen();
  // Only when one is unseen: marking them seen is itself a change the
  // stream announces, which would reload the list and mark them again.
  const unseen = data?.some((n) => !n.seen) ?? false;
  useEffect(() => {
    if (dataUpdatedAt && unseen) markSeen();
  }, [dataUpdatedAt, unseen, markSeen]);

  if (error && !data) return <ErrorCard error={error} />;
  if (!data) return <Loading />;
  if (data.length === 0)
    return (
      <p className="m-0 px-4 py-6 text-center text-muted-foreground">
        No Notifications yet. Pantalan tells you here when something fails while you aren&apos;t
        watching.
      </p>
    );
  return (
    <ul
      aria-label="Notifications"
      className="m-0 grid max-h-[min(28rem,calc(100dvh-8rem))] list-none gap-2 overflow-y-auto p-3"
    >
      {data.map((n) => (
        <li key={n.id} className="grid gap-1 rounded-md border bg-card px-3.5 py-3">
          <h3 className="text-sm font-semibold">{titles[n.kind]}</h3>
          <p className="m-0 text-muted-foreground [overflow-wrap:anywhere]">{n.message}</p>
          <div className="flex items-center justify-between gap-3 text-meta">
            <span className="text-muted-foreground">{formatAge(n.created_at)}</span>
            <NotificationLink notification={n} />
          </div>
        </li>
      ))}
    </ul>
  );
}
