// The Notifications (under /api/v1/notifications): the list, the count of
// unseen ones the sidebar polls, marking them all seen, and the
// Notification Webhook.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { request } from "@/api/client";
import type { Notification } from "@/api/generated/domain";
import type {
  NotificationWebhook,
  NotificationWebhookURL,
  UnseenNotifications,
} from "@/api/generated/httpapi";
import { notificationPaths } from "@/api/paths";

const keys = {
  list: ["notifications"] as const,
  unseen: ["notifications", "unseen"] as const,
  webhook: ["notifications", "webhook"] as const,
};

/** The Notifications, newest first. */
export function useNotifications() {
  return useQuery({
    queryKey: keys.list,
    queryFn: () => request<Notification[]>(notificationPaths.notifications),
  });
}

/** How many Notifications are unseen, every 30 s, for the sidebar. */
export function useUnseenNotifications() {
  return useQuery({
    queryKey: keys.unseen,
    queryFn: () => request<UnseenNotifications>(notificationPaths.unseen),
    // The next poll is the retry.
    retry: false,
    refetchInterval: 30_000,
  });
}

/** Marks every Notification seen, then counts again. */
export function useMarkNotificationsSeen() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => request<void>(notificationPaths.seen, { method: "POST" }),
    onSuccess: () => client.invalidateQueries({ queryKey: keys.unseen }),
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
