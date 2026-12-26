import { expect, test } from "./fixtures";
import { RecoveryAppPrefix, RecoveryNodePrefix } from "../src/api/generated/domain";
import {
  RecoveryAcknowledged,
  RecoveryEmptyPrefix,
  type RecoveryDecision,
} from "../src/api/generated/service";
import type { RecoveryChecklistResponse } from "../src/api/generated/httpapi";

test("reopens persisted recovery from other pages and requires keyboard confirmation for empty storage", async ({
  page,
  admin,
}, info) => {
  const decisions: RecoveryDecision[] = [];
  const response: RecoveryChecklistResponse = {
    recovery_mode: true,
    checklist: {
      access_warning:
        "Credentials revoked after the Installation Backup was created may work again.",
      state: {
        access_reviewed: true,
        original_fenced: true,
        activated: true,
        partially_complete: true,
        complete: false,
        public_ip: "203.0.113.10",
        resolutions: { [RecoveryNodePrefix + "worker"]: RecoveryAcknowledged },
      },
      inventory: {
        nodes: [
          {
            node_id: "worker",
            role: "app",
            state: "ready",
            status: "unreachable",
            inventory: { containers: [], volumes: [] },
          },
        ],
        apps: [
          {
            app_id: "notes",
            node_id: "node",
            status: "missing",
            observed: [],
            expected_volume_names: ["notes-data", "notes-uploads"],
            missing_volume_ids: ["uploads", "data"],
            removed_volume_ids: [],
          },
        ],
        databases: [
          {
            database_id: "ledger",
            node_id: "node",
            status: "missing",
            observed: [],
            volume_name: "ledger-data",
            volume_present: false,
          },
        ],
        orphans: [],
        orphan_volumes: [],
      },
      domains: [],
    },
  };
  const state = response.checklist!.state;
  await page.route("**/api/v1/recovery", (route) => route.fulfill({ json: response }));
  await page.route("**/api/v1/recovery/actions", async (route) => {
    const decision: RecoveryDecision = route.request().postDataJSON();
    if (decision.action === "confirm-public-ip" && decision.public_ip === "bad-ip") {
      await route.fulfill({
        status: 400,
        json: { field: "public_ip", error: "Give the replacement Node's Public IPv4 address" },
      });
      return;
    }
    decisions.push(decision);
    if (decision.action === "accept-empty-volumes")
      state.resolutions[RecoveryAppPrefix + "notes"] = RecoveryEmptyPrefix + decision.token;
    await route.fulfill({ status: 204 });
  });
  await page.goto("/");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  const banner = page.getByRole("complementary", { name: "Recovery Mode" });
  await expect(banner).toContainText("Partial completion saved");
  const entry = banner.getByRole("link", { name: "Open recovery checklist" });
  await entry.press("Enter");
  await expect(page.getByRole("heading", { name: "Recovery checklist" })).toBeVisible();
  await expect(page.getByRole("main")).toBeFocused();
  await expect(page.getByRole("region", { name: "Node connectivity" })).toContainText(
    "Acknowledged · still blocked",
  );

  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  const ip = page.getByLabel("Replacement Public IPv4");
  await ip.fill("bad-ip");
  await ip.press("Enter");
  await expect(ip).toHaveAccessibleDescription("Give the replacement Node's Public IPv4 address");
  await expect(ip).toBeFocused();
  await expect(ip).toHaveAttribute("aria-invalid", "true");
  await page.screenshot({ path: info.outputPath("recovery-phone.png"), fullPage: true });
  const app = page.getByRole("button", { name: "Review empty Volumes for notes" });
  await app.press("Enter");
  let dialog = page.getByRole("dialog", { name: "Authorize empty Volumes?" });
  await expect(dialog.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await expect(app).toBeFocused();
  expect(decisions).toEqual([]);

  await app.press("Enter");
  await page.keyboard.press("Tab");
  await expect(dialog.getByRole("button", { name: "Authorize empty Volumes" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(dialog).toBeHidden();
  await expect(page.getByText("Manual Deployment authorized.")).toBeVisible();
  expect(decisions).toEqual([
    { action: "accept-empty-volumes", id: "notes", token: "data,uploads" },
  ]);

  const db = page.getByRole("button", { name: "Review starting Database ledger" });
  await db.press("Enter");
  dialog = page.getByRole("dialog", { name: "Start with empty storage?" });
  await expect(dialog.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(db).toBeFocused();
  expect(decisions).toHaveLength(1);

  await page.reload();
  await expect(page.getByText("Manual Deployment authorized.")).toBeVisible();
  await expect(banner).toContainText("Unresolved resources are still blocked");
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.screenshot({ path: info.outputPath("recovery-desktop.png"), fullPage: true });
});
