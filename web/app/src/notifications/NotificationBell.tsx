import { Bell } from "lucide-react";
import { useUnseenNotifications } from "@/api/notifications";

/** The top bar's bell, with the count of unseen Notifications on its corner. */
export function NotificationBell() {
  const unseen = useUnseenNotifications().data?.count ?? 0;
  return (
    <button
      type="button"
      aria-label={unseen ? `Notifications, ${unseen} unseen` : "Notifications"}
      className="relative grid size-9 cursor-pointer place-items-center rounded-sm text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:bg-accent focus-visible:text-foreground"
    >
      <Bell aria-hidden className="size-4.5" />
      {unseen > 0 && (
        <span className="absolute -top-0.5 -right-0.5 min-w-4.5 rounded-full bg-primary px-1 text-center text-xs leading-4.5 font-semibold text-primary-foreground">
          {unseen}
        </span>
      )}
    </button>
  );
}
