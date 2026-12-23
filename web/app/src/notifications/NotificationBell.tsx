import { useState } from "react";
import { Bell } from "lucide-react";
import { Link } from "react-router";
import {
  useClearNotifications,
  useShownNotifications,
  useUnseenNotifications,
} from "@/api/notifications";
import { FormAlert, focusRing } from "@/components/form";
import { ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from "@/components/ui/popover";
import { formatAge } from "@/lib/format";
import { cn } from "@/lib/utils";
import { NotificationLink, notificationTitle } from "@/notifications/NotificationLink";
import { ClearNotificationButton } from "@/notifications/ClearNotificationButton";

export function NotificationBell() {
  const unseen = useUnseenNotifications().data?.count ?? 0;
  const [open, setOpen] = useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        aria-label={unseen ? `Notifications, ${unseen} unseen` : "Notifications"}
        className={cn(
          "relative inline-flex min-h-11 max-w-40 cursor-pointer items-center justify-center gap-2 rounded-sm px-2.5 font-medium text-muted-foreground hover:bg-secondary hover:text-foreground @max-[32rem]:w-11",
          focusRing,
        )}
      >
        <Bell aria-hidden className="size-4.5 flex-none" />
        <span className="@max-[32rem]:sr-only">Notifications</span>
        {unseen > 0 && (
          <span
            aria-hidden
            className="min-w-4.5 rounded-full bg-primary px-1 text-center text-xs leading-4.5 font-semibold text-primary-foreground @max-[32rem]:absolute @max-[32rem]:-top-0.5 @max-[32rem]:-end-1"
          >
            {unseen}
          </span>
        )}
      </PopoverTrigger>
      <PopoverContent
        align="end"
        className="w-[min(24rem,calc(100vw-1rem))] gap-0 p-0 text-sm"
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
  const clear = useClearNotifications();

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
        No Notifications. Pantalan tells you here when something fails while you aren&apos;t
        watching.
      </p>
    );
  return (
    <>
      {clear.error && (
        <div className="px-3 pt-3">
          <FormAlert>Couldn't clear the Notification: {clear.error.message}</FormAlert>
        </div>
      )}
      <ul
        aria-label="Notifications"
        className="m-0 grid min-h-0 max-h-[min(28rem,calc(100dvh-9rem))] list-none gap-2 overflow-y-auto p-3"
      >
        {data.map((n) => (
          <li key={n.id} className="grid gap-1 rounded-md border bg-card px-3.5 py-3">
            <h3 className="text-sm font-semibold">{notificationTitle(n)}</h3>
            <p className="m-0 text-muted-foreground [overflow-wrap:anywhere]">{n.message}</p>
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-meta">
              <span className="mr-auto text-muted-foreground">{formatAge(n.created_at)}</span>
              <NotificationLink notification={n} />
              <ClearNotificationButton
                notification={n}
                disabled={clear.isPending}
                onClear={clear.mutate}
              />
            </div>
          </li>
        ))}
      </ul>
    </>
  );
}
