import { NotificationWebhookPanel } from "@/notifications/NotificationWebhookPanel";
import { DashboardDomainPanel } from "@/settings/DashboardDomainPanel";
import { UpgradesPanel } from "@/settings/UpgradesPanel";
import { Page } from "@/shell/Page";

/** The Dashboard's settings: Upgrades, the Dashboard Domain and the Notification Webhook. */
export function SettingsPage() {
  return (
    <Page title="Settings">
      <UpgradesPanel />
      <DashboardDomainPanel />
      <NotificationWebhookPanel />
    </Page>
  );
}
