import { NotificationWebhookPanel } from "@/notifications/NotificationWebhookPanel";
import { Page } from "@/shell/Page";

/** The Dashboard's settings: for now, only the Notification Webhook. */
export function SettingsPage() {
  return (
    <Page title="Settings">
      <NotificationWebhookPanel />
    </Page>
  );
}
