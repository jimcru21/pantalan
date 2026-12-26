import { readFile } from "node:fs/promises";
import { expect, test } from "./fixtures";
import type { InstallationBackupStatus } from "../src/api/generated/domain";

const path = "/api/v1/installation-backups";

test("manages encrypted local copies and reports scheduled S3 failure", async ({
  page,
  admin,
  api,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/settings#installation-backups");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  const panel = page.getByRole("region", { name: "Installation Backups", exact: true });
  const daily = panel.getByRole("switch", { name: /Daily S3 backup/ });
  const create = panel.getByRole("button", { name: "Create local copy" });
  await expect(create).toBeDisabled();
  await expect(daily).toBeDisabled();

  await page.getByRole("button", { name: "Generate Recovery Kit" }).click();
  await expect(create).toBeEnabled();
  await expect(daily).toBeDisabled();
  await create.click();
  const link = panel.getByRole("link", { name: /Download encrypted copy/ });
  await expect(link).toBeVisible();
  const downloaded = page.waitForEvent("download");
  await link.click();
  const copy = await downloaded;
  expect(copy.suggestedFilename()).toMatch(/^pantalan-.*\.backup$/);
  const artifact = await readFile(await copy.path());
  expect(artifact.subarray(0, 8).toString()).toBe("PANTBK\r\n");
  expect(artifact.includes("SQLite format 3")).toBe(false);

  const remove = panel.getByRole("button", { name: /Delete local copy/ });
  await remove.click();
  const dialog = page.getByRole("dialog", { name: "Delete this local Installation Backup?" });
  await expect(dialog.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(remove).toBeFocused();
  await remove.click();
  await dialog.getByRole("button", { name: "Permanently delete" }).click();
  await expect(link).toHaveCount(0);

  const kitDownloaded = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download Recovery Kit" }).click();
  await kitDownloaded;
  await page.getByRole("button", { name: /stored the kit and key offline/ }).click();
  await expect(daily).toBeDisabled();

  // Deliberately unreachable S3 endpoint: exercise the real worker without any external service.
  const destination = "/api/v1/backup-destination";
  const saved = await api.put(destination, {
    data: {
      provider: "custom",
      endpoint: "https://127.0.0.1:1",
      bucket: "test-backups",
      region: "test-1",
      access_key: "fixture-access",
      secret_key: "fixture-secret",
    },
  });
  expect(saved.ok()).toBe(true);
  try {
    await page.reload();
    await expect(daily).toBeEnabled();
    await daily.press("Space");
    await expect(daily).toBeChecked();
    await expect(panel.getByText(/^Scheduled copy overdue:/)).toBeVisible();
    // The Settings page refreshes scheduler state on its next poll or reload.
    await expect
      .poll(
        async () => {
          const status = (await (await api.get(path)).json()) as InstallationBackupStatus;
          return status.last_scheduled_attempt?.error;
        },
        { timeout: 15_000 },
      )
      .toContain("S3 upload was not confirmed");
    await page.reload();
    await expect(
      panel.getByRole("alert").filter({ hasText: "S3 upload was not confirmed." }),
    ).toBeVisible();
    await expect(panel.getByText("fixture-secret", { exact: false })).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  } finally {
    await api.put(`${path}/schedule`, { data: { daily: false } });
    await api.delete(destination);
  }
});

test("shows historical S3 retrieval coordinates without claiming availability", async ({
  page,
  admin,
}, info) => {
  const started = new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString();
  const copy = {
    id: "off-node-copy",
    destination: "s3",
    scheduled: true,
    started_at: started,
    completed_at: started,
    release: "v1.2.3",
    recipient_fingerprint: "sha256:" + "1234567890abcdef".repeat(4),
    endpoint: "https://objects.example.test",
    region: "test-1",
    bucket: "original-bucket",
    object_key:
      "installation-backups/abcdefghijklmnopqrstuvwxyz123456/pantalan-zyxwvutsrqponmlkjihgfedcba654321.backup",
  } as const;
  const status: InstallationBackupStatus = {
    daily: true,
    has_recipient: true,
    destination_configured: false,
    schedule_blocked: "Configure the S3 Backup destination before scheduling Installation Backups.",
    overdue: false,
    last_off_node_copy: copy,
    last_scheduled_attempt: copy,
    backups: [copy],
  };
  await page.route(`**${path}`, (route) => route.fulfill({ json: status }));
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/settings#installation-backups");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();

  const panel = page.getByRole("region", { name: "Installation Backups", exact: true });
  const receipt = panel.getByRole("heading", { name: "Last successful off-Node copy" });
  await expect(receipt).toBeVisible();
  for (const value of [
    copy.release,
    copy.endpoint,
    copy.region,
    copy.bucket,
    copy.object_key,
    copy.recipient_fingerprint,
  ]) {
    await expect(panel.getByRole("list", { name: "Installation Backup history" })).toContainText(
      value,
    );
  }
  await expect(panel.getByText(/A recorded upload does not verify/)).toBeVisible();
  await expect(panel.getByRole("button", { name: /Delete/ })).toHaveCount(0);
  await expect(panel.getByRole("link", { name: /Download/ })).toHaveCount(0);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  await receipt.scrollIntoViewIfNeeded();
  await page.screenshot({ path: info.outputPath("installation-backup-receipt.png") });
});
