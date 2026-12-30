// Invoked by deploy/installtest, against the restored binary. No route mocks.
import { readFileSync } from "node:fs";
import { chromium, expect } from "@playwright/test";

const input = JSON.parse(readFileSync(0, "utf8"));
const browser = await chromium.launch();
try {
  // The Go driver pins and compares the original and restored certificates.
  const page = await browser.newPage({ ignoreHTTPSErrors: true });
  await page.context().addCookies([
    {
      name: input.sessionName,
      value: input.sessionValue,
      url: `${input.origin}/`,
      secure: true,
      httpOnly: true,
    },
  ]);
  page.setDefaultTimeout(10_000);
  await page.goto(input.origin);
  const button = (name, scope = page) => scope.getByRole("button", { name, exact: true });
  const upgrading = input.phase === "upgrade";
  const appVolumePhase = input.phase.startsWith("volume-");
  if (upgrading || appVolumePhase) {
    await page.waitForURL((url) => !url.pathname.startsWith("/login"));
  }
  if (
    !upgrading &&
    (!appVolumePhase || input.phase === "volume-activate" || input.phase.startsWith("volume-dns"))
  ) {
    await page.getByRole("link", { name: "Open recovery checklist" }).click();
    await expect(page.getByRole("heading", { name: "Recovery checklist" })).toBeVisible();
  }

  // Wait for the real server to accept each action, not merely for the click.
  async function decide(name, scope = page) {
    const action = button(name, scope);
    await expect(action).toBeEnabled();
    const [response] = await Promise.all([
      page.waitForResponse(
        (r) => r.url().endsWith("/api/v1/recovery/actions") && r.request().method() === "POST",
        { timeout: 30_000 },
      ),
      action.click(),
    ]);
    expect(response.status(), name).toBe(204);
  }
  const review = () => button(`Review ${input.domain}`).click();
  const restorePanel = page.getByRole("region", { name: "Volume Restore", exact: true });
  async function appBackups() {
    await page.goto(`${input.origin}/apps/${input.appID}`);
    await page
      .getByRole("navigation", { name: "App", exact: true })
      .getByRole("link", { name: /^Backups\b/ })
      .click();
    await expect(page.getByText("Volume Restore", { exact: true })).toBeVisible();
  }
  async function post(name, suffix, status, scope = page) {
    const action = button(name, scope);
    await expect(action).toBeEnabled();
    const [response] = await Promise.all([
      page.waitForResponse(
        (r) =>
          new URL(r.url()).pathname === `/api/v1/apps/${input.appID}${suffix}` &&
          r.request().method() === "POST",
        { timeout: 30_000 },
      ),
      action.click(),
    ]);
    expect(response.status(), name).toBe(status);
  }

  switch (input.phase) {
    case "upgrade": {
      await page.goto(`${input.origin}/settings`);
      const panel = page.getByRole("region", { name: "Upgrades", exact: true });
      await button("Check now", panel).click();
      await button(`Upgrade to ${input.target}`, panel).click();
      const dialog = page.getByRole("dialog", { name: `Upgrade to ${input.target}?` });
      const [response] = await Promise.all([
        page.waitForResponse(
          (r) => new URL(r.url()).pathname === "/api/v1/upgrade" && r.request().method() === "POST",
          { timeout: 30_000 },
        ),
        button("Upgrade", dialog).click(),
      ]);
      expect(response.status()).toBe(202);
      expect(response.request().postDataJSON()).toEqual({ release: input.target });
      break;
    }
    case "volume-activate":
      await expect(button("Activate resolved resources")).toBeDisabled();
      await decide("Mark access reviewed");
      await decide("Acknowledge original Node is fenced");
      await page.getByLabel("Replacement Public IPv4").fill(input.publicIP);
      await decide("Confirm Public IP");
      await decide("Activate resolved resources");
      break;
    case "volume-restore": {
      await appBackups();
      await button(
        input.backupID ? `Restore backup ${input.backupID}` : "Restore from exact S3 object",
      ).click();
      const dialog = page.getByRole("dialog");
      const fill = (name, value) => dialog.getByLabel(name, { exact: true }).fill(value);
      if (!input.backupID) {
        await fill("S3 HTTPS endpoint", input.endpoint);
        await fill("S3 bucket", input.bucket);
        await fill("S3 signing region", input.region);
        await fill("Exact S3 object key", input.object);
        if (input.version) await fill("S3 version ID (optional)", input.version);
        await dialog
          .getByRole("checkbox", { name: "Use one-operation S3 read credentials" })
          .check();
        await fill("S3 access key", input.readKey);
        await fill("S3 secret key", input.readSecret);
        await dialog.getByRole("combobox", { name: "Target App Node" }).click();
        await page.getByRole("option", { name: input.target, exact: true }).click();
        await expect(button("Verify and preview", dialog)).toBeDisabled();
        await dialog.getByRole("checkbox", { name: /is fenced and cannot serve traffic/ }).check();
      }
      await fill("Installation ID", input.installation);
      await fill("Signing fingerprint", input.signing);
      await fill("Recovery Key", input.key);
      await post("Verify and preview", "/volume-restore/preview", 200, dialog);
      await expect(dialog.getByRole("heading", { name: "Confirm Volume Restore" })).toBeVisible();
      await expect(dialog.getByText(/^(\/data, \/extra|\/extra, \/data)$/)).toBeVisible();
      if (!input.backupID) {
        await expect(dialog.getByText("The target must be clean.", { exact: false })).toBeVisible();
      }
      await fill("Type the App name", "not-the-app");
      await expect(button("Restore Volumes", dialog)).toBeDisabled();
      await fill("Type the App name", input.appName);
      await post("Restore Volumes", "/volume-restore", 204, dialog);
      await expect(
        page.getByText("Restored Volume data selected · Activation required"),
      ).toBeVisible();
      break;
    }
    case "volume-start":
      await appBackups();
      await button("Review starting App").click();
      await post("Start with selected data", "/start", 200, page.getByRole("dialog"));
      break;
    case "volume-reconcile": {
      await appBackups();
      await button("Reconcile interrupted restore").click();
      const set = await page.request.get(
        `${input.origin}/api/v1/apps/${input.appID}/volume-restore`,
      );
      expect(set.ok()).toBe(true);
      await post(
        "Reconcile Volume data",
        `/volume-restore/${(await set.json()).set.id}/reconcile`,
        204,
        page.getByRole("dialog"),
      );
      break;
    }
    case "volume-rollback":
    case "volume-reselect": {
      await appBackups();
      const rollBack = input.phase === "volume-rollback";
      await button(rollBack ? "Roll back Volumes" : "Select restored data again").click();
      const set = await page.request.get(
        `${input.origin}/api/v1/apps/${input.appID}/volume-restore`,
      );
      expect(set.ok()).toBe(true);
      await post(
        "Switch Volume data",
        `/volume-restore/${(await set.json()).set.id}/rollback`,
        204,
        page.getByRole("dialog"),
      );
      await expect(
        page.getByText(
          `${rollBack ? "Pre-restore" : "Restored"} Volume data selected · Activation required`,
        ),
      ).toBeVisible();
      break;
    }
    case "volume-deploy":
      await appBackups();
      await button("Review manual Deployment authorization").click();
      await decide("Authorize restored App data", page.getByRole("dialog"));
      await expect(page.getByText("Manual Deployment authorized in Recovery Mode.")).toBeVisible();
      await post("Deploy", "/deployments", 202, restorePanel);
      break;
    case "volume-dns":
      await review();
      await decide(`Approve matching DNS for ${input.domain}`);
      break;
    case "activate":
      await expect(button("Activate resolved resources")).toBeDisabled();
      await decide("Mark access reviewed");
      await decide("Acknowledge original Node is fenced");
      await page.getByLabel("Replacement Public IPv4").fill(input.publicIP);
      await decide("Confirm Public IP");
      await decide("Authorize stateless Deployment");
      await decide(`Acknowledge Database ${input.cache}`);
      await decide("Activate resolved resources");
      await decide("Adopt observed Database");
      break;
    case "volume-dns-mismatch":
    case "dns-mismatch":
      await review();
      await expect(page.getByText(/^DNS action required:/)).toBeVisible();
      await expect(button(`Approve matching DNS for ${input.domain}`)).toHaveCount(0);
      break;
    case "partial":
      await review();
      await decide(`Approve matching DNS for ${input.domain}`);
      await decide("Check completion");
      await expect(page.getByText("Partial completion saved.", { exact: true })).toBeVisible();
      break;
    case "complete": {
      await expect(page.getByText("Partial completion saved.", { exact: true })).toBeVisible();
      await button(`Review starting Database ${input.cache}`).click();
      const dialog = page.getByRole("dialog", { name: "Recreate ephemeral Database?" });
      await decide("Recreate ephemeral Database", dialog);
      await decide("Adopt observed Database");
      await decide("Check completion");
      await expect(page.getByText("Recovery complete.", { exact: true })).toBeVisible();
      break;
    }
    default:
      throw new Error("unknown recovery drill phase");
  }
} finally {
  await browser.close();
}
