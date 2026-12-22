// The Notifications (under /api/v1/notifications): the list, the count of
// unseen ones for the bell, the stream that says when either changed,
// marking the shown ones seen, clearing them, and the Notification Webhook.
import { useEffect } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { Notification } from "@/api/generated/domain";
import {
  NotificationsChanged,
  type ClearNotifications,
  type NotificationWebhook,
  type NotificationWebhookURL,
  type SeenNotifications,
  type UnseenNotifications,
} from "@/api/generated/httpapi";
import { notificationPaths } from "@/api/paths";
import { checkSession } from "@/api/sessions";
import { onRefused } from "@/api/streams";

const keys = {
  list: ["notifications"] as const,
  unseen: ["notifications", "unseen"] as const,
  webhook: ["notifications", "webhook"] as const,
};

/** The Notifications, newest first, without marking them seen. */
export function useNotifications() {
  return useQuery({
    queryKey: keys.list,
    queryFn: () => request<Notification[]>(notificationPaths.notifications),
  });
}

/**
 * The Notifications, for a view that shows them all (the bell's panel, the
 * Notifications page): each load with an unseen one, once on screen, marks
 * the ones it shows seen, so one recorded since stays unseen. Only then:
 * marking them seen is itself a change the stream announces, which
 * reloads the list.
 */
export function useShownNotifications() {
  const query = useNotifications();
  const { mutate: markSeen } = useMarkNotificationsSeen();
  const { data, dataUpdatedAt } = query;
  useEffect(() => {
    if (data?.some((n) => !n.seen)) markSeen(data.map((n) => n.id));
    // dataUpdatedAt: a reload that answers the same list keeps data's identity
  }, [data, dataUpdatedAt, markSeen]);
  return query;
}

/** How many Notifications are unseen, for the bell. */
export function useUnseenNotifications() {
  return useQuery({
    queryKey: keys.unseen,
    queryFn: () => request<UnseenNotifications>(notificationPaths.unseen),
  });
}

/**
 * Follows the Notification stream while mounted (the signed-in shell):
 * on every change it announces, and every (re)open, which may follow
 * missed ones, the list and the unseen count are read again. A refused
 * reconnect checks the session, as the log streams do, so a 401 ends at
 * sign-in.
 */
export function useLiveNotifications() {
  const client = useQueryClient();
  useEffect(() => {
    const source = new EventSource(notificationPaths.stream);
    const reload = () => {
      void client.invalidateQueries({ queryKey: keys.list, exact: true });
      void client.invalidateQueries({ queryKey: keys.unseen });
    };
    source.addEventListener("open", reload);
    source.addEventListener(NotificationsChanged, reload);
    onRefused(source, () => checkSession().catch(() => {}));
    return () => source.close();
  }, [client]);
}

/** Marks the Notifications with ids seen, then counts again. */
function useMarkNotificationsSeen() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (ids: string[]) =>
      request<void>(notificationPaths.seen, {
        method: "POST",
        json: { ids } satisfies SeenNotifications,
      }),
    onSuccess: () => client.invalidateQueries({ queryKey: keys.unseen }),
  });
}

export function useClearNotifications() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (ids: string[]) =>
      request<void>(notificationPaths.clear, {
        method: "POST",
        json: { ids } satisfies ClearNotifications,
      }),
    onSuccess: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: keys.list, exact: true }),
        client.invalidateQueries({ queryKey: keys.unseen }),
      ]);
    },
  });
}

/** The Notification Webhook's host, "" when none is set; never its URL. */
export function useNotificationWebhook() {
  return useQuery({
    queryKey: keys.webhook,
    queryFn: () => request<NotificationWebhook>(notificationPaths.webhook),
  });
}

/** Saves the Notification Webhook's URL ("" turns it off). */
export function useSetNotificationWebhook() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (req: NotificationWebhookURL) =>
      request<NotificationWebhook>(notificationPaths.webhook, { method: "PUT", json: req }),
    onSuccess: (webhook) => client.setQueryData(keys.webhook, webhook),
  });
}

/** Sends a test message to the Notification Webhook; its error says why it failed. */
export function useTestNotificationWebhook() {
  return useMutation({
    mutationFn: () => request<void>(notificationPaths.webhookTest, { method: "POST" }),
  });
}
