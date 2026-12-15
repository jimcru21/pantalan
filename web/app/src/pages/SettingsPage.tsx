import { NotificationWebhookPanel } from "@/notifications/NotificationWebhookPanel";
import { DashboardDomainPanel } from "@/settings/DashboardDomainPanel";
import { PasswordPanel } from "@/settings/PasswordPanel";
import { UpgradesPanel } from "@/settings/UpgradesPanel";
import { Page } from "@/shell/Page";

/**
 * The Dashboard's settings: the Admin's Password first, then Upgrades, the
 * Dashboard Domain and the Notification Webhook.
 */
export function SettingsPage() {
  return (
    <Page title="Settings">
      <PasswordPanel />
      <UpgradesPanel />
      <DashboardDomainPanel />
      <NotificationWebhookPanel />
    </Page>
  );
}
