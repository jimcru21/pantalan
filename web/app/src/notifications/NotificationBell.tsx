import { type ReactNode, useState } from "react";
import { Bell } from "lucide-react";
import { Link } from "react-router";
import { useShownNotifications, useUnseenNotifications } from "@/api/notifications";
import { ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from "@/components/ui/popover";
import { formatAge } from "@/lib/format";
import { cn } from "@/lib/utils";
import { NotificationLink, notificationTitle } from "@/notifications/NotificationLink";

/**
 * The sidebar's Notifications entry, styled as its other entries
 * (`className`, `label`), with the count of unseen Notifications after
 * the label, or on the icon's corner on the rail. It opens the panel of
 * Notifications beside the sidebar.
 */
export function NotificationBell({
  className,
  label,
  collapsed,
}: {
  className: string;
  label: ReactNode;
  collapsed: boolean;
}) {
  const unseen = useUnseenNotifications().data?.count ?? 0;
  const [open, setOpen] = useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        aria-label={unseen ? `Notifications, ${unseen} unseen` : "Notifications"}
        className={cn(className, "relative w-full cursor-pointer text-left")}
      >
        <Bell aria-hidden className="size-4.5 flex-none" />
        {label}
        {unseen > 0 && (
          <span
            className={cn(
              "min-w-4.5 rounded-full bg-sidebar-primary px-1.5 text-center text-xs leading-4.5 font-semibold text-sidebar-primary-foreground",
              collapsed
                ? "absolute top-1 right-1"
                : "ml-auto max-sm:absolute max-sm:top-1 max-sm:right-1",
            )}
          >
            {unseen}
          </span>
        )}
      </PopoverTrigger>
      <PopoverContent
        side="right"
        align="start"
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
          All notifications
        </Link>
      </PopoverContent>
    </Popover>
  );
}

// The Notifications, newest first. It is mounted only while the panel is
// open, so it marks them seen only then.
function NotificationList() {
  const query = useShownNotifications();
  const { data, error } = query;

  if (error && !data) {
    return (
      <div className="p-3">
        <ReadError query={query} what="the Notifications" />
      </div>
    );
  }
  if (!data) return <Loading what="Notifications" />;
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
          <h3 className="text-sm font-semibold">{notificationTitle(n)}</h3>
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
