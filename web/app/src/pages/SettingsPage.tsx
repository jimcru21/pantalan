import { NotificationWebhookPanel } from "@/notifications/NotificationWebhookPanel";
import { UpgradesPanel } from "@/settings/UpgradesPanel";
import { Page } from "@/shell/Page";

/** The Dashboard's settings: Upgrades and the Notification Webhook. */
export function SettingsPage() {
  return (
    <Page title="Settings">
      <UpgradesPanel />
      <NotificationWebhookPanel />
    </Page>
  );
}
