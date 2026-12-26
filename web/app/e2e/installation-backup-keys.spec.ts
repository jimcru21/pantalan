import { readFile } from "node:fs/promises";
import { expect, test } from "./fixtures";
import type { InstallationBackupStatus } from "../src/api/generated/domain";

test("manages Recovery Kits, encrypted local copies and scheduled S3 protection", async ({
  page,
  admin,
  api,
}) => {
  await page.goto("/settings");
  await page.getByLabel("Username").fill(admin.username);
  await page.getByLabel("Password").fill(admin.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await page.setViewportSize({ width: 390, height: 844 });
  const panel = page.getByRole("region", { name: "Installation Backup keys" });
  const backups = page.getByRole("region", { name: "Installation Backups", exact: true });
  const daily = backups.getByRole("switch", { name: /Daily Installation Backup to S3/ });
  const create = backups.getByRole("button", { name: "Create local copy" });
  await expect(create).toBeDisabled();
  await expect(daily).toBeDisabled();

  await panel.getByRole("button", { name: "Generate Recovery Kit" }).press("Enter");
  const confirm = panel.getByRole("button", { name: "I’ve stored the kit and key offline" });
  await expect(confirm).toBeDisabled();
  const pending = page.waitForEvent("download");
  await panel.getByRole("button", { name: "Download Recovery Kit" }).press("Enter");
  const download = await pending;
  const kit = await readFile(await download.path(), "utf8");
  expect(/^AGE-SECRET-KEY-1[0-9A-Z]+$/m.test(kit)).toBe(true);
  const signer = kit.match(/^# Trusted signing fingerprint: (.+)$/m)?.[1];
  const recipient = kit.match(/^# Recipient fingerprint: (.+)$/m)?.[1];
  expect(Boolean(signer && recipient)).toBe(true);
  await confirm.press("Enter");
  await expect(panel.getByRole("status")).toHaveText("Safekeeping confirmed.");
  await page.reload();
  await expect(panel.getByRole("status")).toHaveText("Safekeeping confirmed.");
  await expect(panel.getByRole("button", { name: "Download Recovery Kit" })).toHaveCount(0);
  const replace = panel.getByRole("button", { name: "Replace Recovery Kit" });
  await replace.press("Enter");
  const modal = page.getByRole("dialog", { name: "Replace the Recovery Kit?" });
  await expect(modal.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(replace).toBeFocused();
  await replace.press("Enter");
  await modal.getByRole("button", { name: "Generate replacement kit" }).press("Enter");
  await expect(panel.getByRole("button", { name: "Download Recovery Kit" })).toBeVisible();
  await expect(panel.getByText(signer!)).toBeVisible();
  await expect(panel.getByText(recipient!)).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);

  await expect(create).toBeEnabled();
  await expect(daily).toBeDisabled();
  await create.click();
  const link = backups.getByRole("link", { name: /Download encrypted copy/ });
  await expect(link).toBeVisible();
  const downloaded = page.waitForEvent("download");
  await link.click();
  const copy = await downloaded;
  expect(copy.suggestedFilename()).toMatch(/^pantalan-.*\.backup$/);
  const artifact = await readFile(await copy.path());
  expect(artifact.subarray(0, 8).toString()).toBe("PANTBK\r\n");
  expect(artifact.includes("SQLite format 3")).toBe(false);

  const remove = backups.getByRole("button", { name: /Delete local copy/ });
  await remove.click();
  const dialog = page.getByRole("dialog", { name: "Delete this local Installation Backup?" });
  await expect(dialog.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(remove).toBeFocused();
  await remove.click();
  await dialog.getByRole("button", { name: "Permanently delete" }).click();
  await expect(link).toHaveCount(0);

  const replacement = page.waitForEvent("download");
  await panel.getByRole("button", { name: "Download Recovery Kit" }).click();
  await replacement;
  await confirm.click();
  await expect(panel.getByRole("status")).toHaveText("Safekeeping confirmed.");
  await expect(daily).toBeDisabled();

  const path = "/api/v1/installation-backups";
  const destination = "/api/v1/backup-destination";
  // Exercise the real worker without any external service.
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
    await expect(backups.getByText(/^Scheduled copy overdue:/)).toBeVisible();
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
      backups.getByRole("alert").filter({ hasText: "S3 upload was not confirmed." }),
    ).toBeVisible();
    await expect(backups.getByText("fixture-secret", { exact: false })).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  } finally {
    await api.put(`${path}/schedule`, { data: { daily: false } });
    await api.delete(destination);
  }
});
