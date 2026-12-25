import { useState } from "react";
import { useClearNotifications, useShownNotifications } from "@/api/notifications";
import type { Notification } from "@/api/generated/domain";
import { Dialog } from "@/components/dialog";
import { buttonClass, FormAlert } from "@/components/form";
import { ReadError } from "@/components/read-error";
import { Loading, Spinner } from "@/components/spinner";
import { formatAge } from "@/lib/format";
import { ClearNotificationButton } from "@/notifications/ClearNotificationButton";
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
  const clear = useClearNotifications();

  return (
    <Page
      title="Notifications"
      actions={data && <ClearAll notifications={data} disabled={clear.isPending} />}
    >
      {!data && !error && <Loading what="Notifications" layout="rows" />}
      <ReadError query={query} what="the Notifications" />
      {clear.error && <FormAlert>Couldn't clear the Notification: {clear.error.message}</FormAlert>}
      {data && data.length === 0 && <p className="m-0 text-muted-foreground">No Notifications.</p>}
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
              <p className="m-0 min-w-0 flex-1 wrap-anywhere max-sm:basis-full">{n.message}</p>
              <span className="text-meta text-muted-foreground">{formatAge(n.created_at)}</span>
              <NotificationLink notification={n} />
              <ClearNotificationButton
                notification={n}
                disabled={clear.isPending}
                onClear={clear.mutate}
              />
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

function ClearAll({
  notifications,
  disabled,
}: {
  notifications: Notification[];
  disabled: boolean;
}) {
  const clear = useClearNotifications();
  const [ids, setIds] = useState<string[]>([]);

  return (
    <Dialog
      label="Clear all"
      openerClass={buttonClass.danger}
      openerDisabled={disabled || notifications.length === 0 || clear.isPending}
      width="sm"
      described
      lazy
      onOpen={() => {
        setIds(notifications.map((n) => n.id));
        clear.reset();
      }}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Clear all shown Notifications?
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            This permanently removes the Notifications shown when you opened this dialog. New
            Notifications will stay.
          </p>
          {clear.error && (
            <FormAlert>Couldn't clear the Notifications: {clear.error.message}</FormAlert>
          )}
          <div className="flex justify-end gap-2">
            <button type="button" className={buttonClass.secondary} onClick={close}>
              Cancel
            </button>
            <button
              type="button"
              disabled={clear.isPending}
              className={buttonClass.dangerConfirm}
              onClick={() => clear.mutate(ids, { onSuccess: close })}
            >
              {clear.isPending && <Spinner />}
              Clear all shown
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}
