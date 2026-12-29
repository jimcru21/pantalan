import { execFile } from "node:child_process";
import { generateKeyPairSync } from "node:crypto";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { expect, test } from "./fixtures";
import type { VerificationReceipt } from "../src/api/generated/domain";

const path = "/api/v1/installation-backup-verification";

test("imports a fully verified off-Node copy and revokes its verifier", async ({
  page,
  admin,
  api,
}) => {
  const dir = await mkdtemp(join(tmpdir(), "pantalan-verifier-"));
  const save = async (name: string, data: string | Buffer) => {
    const path = join(dir, name);
    await writeFile(path, data, { mode: 0o600 });
    return path;
  };
  const { privateKey, publicKey } = generateKeyPairSync("ed25519");
  const verifier = await save(
    "verifier-private.pem",
    privateKey.export({ type: "pkcs8", format: "pem" }),
  );
  const publicFile = await save(
    "verifier-public.pem",
    publicKey.export({ type: "spki", format: "pem" }),
  );
  const kitURL = "/api/v1/installation-backup-keys";
  const backupURL = "/api/v1/installation-backups";
  let backupID: string | undefined;
  try {
    const currentKit = await (await api.get(kitURL)).json();
    const generated = await api.post(kitURL, { data: { previous_revision: currentKit.revision } });
    expect(generated.ok()).toBe(true);
    const kit = await generated.json();
    const kitFile = await save(
      "recovery.json",
      JSON.stringify({ ...kit.keys, recovery_key: kit.recovery_key }),
    );
    const backup = await api.post(backupURL, { data: { destination: "local" } });
    expect(backup.ok()).toBe(true);
    const { id } = await backup.json();
    backupID = id;
    const copy = await api.get(`${backupURL}/${id}/download`);
    expect(copy.ok()).toBe(true);
    const artifact = await save("retrieved.backup", await copy.body());

    const bin =
      process.env.PANTALAN_BIN ?? fileURLToPath(new URL("../../../bin/pantalan", import.meta.url));
    const { stdout } = await promisify(execFile)(
      bin,
      ["installation-backup", "verify", "--verifier-key", verifier, artifact, kitFile],
      {
        env: { PANTALAN_DATA_DIR: join(dir, "no-installation") },
      },
    );
    const signed: VerificationReceipt = JSON.parse(stdout);
    const tampered = {
      ...signed,
      payload: { ...signed.payload, artifact_digest: `sha256:${"ab".repeat(32)}` },
    };
    const badReceipt = await save("tampered.json", JSON.stringify(tampered));
    const receipt = await save("receipt.json", stdout);

    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/settings#installation-backup-verification");
    await page.getByLabel("Username").fill(admin.username);
    await page.getByLabel("Password").fill(admin.password);
    await page.getByRole("button", { name: "Sign in" }).press("Enter");
    const panel = page.getByRole("region", { name: "Installation Backup verification" });
    await panel.getByLabel("Verifier public key file").setInputFiles(publicFile);
    await panel.getByRole("button", { name: "Register verifier" }).press("Enter");
    const input = panel.getByLabel("Verification receipt file");
    const upload = panel.getByRole("button", { name: "Import receipt" });
    await input.setInputFiles(badReceipt);
    await upload.press("Enter");
    await expect(panel.getByText(/signature does not match/)).toBeVisible();
    await expect(input).toBeFocused();
    await input.setInputFiles(receipt);
    await upload.press("Enter");
    await expect(panel.getByText("Current Verification receipt accepted.")).toBeVisible();
    await expect(panel.getByText(signed.payload.artifact_digest)).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
    expect((await (await api.get(path)).json()).valid).toBe(true);

    const revoke = panel.getByRole("button", { name: "Revoke verifier" });
    await revoke.press("Enter");
    const dialog = page.getByRole("dialog", { name: "Revoke the verifier?" });
    await expect(dialog.getByRole("button", { name: "Cancel" })).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(revoke).toBeFocused();
    await revoke.press("Enter");
    await dialog.getByRole("button", { name: "Revoke trust" }).press("Enter");
    await expect(panel.getByText("Register an independent verifier public key.")).toBeVisible();
    expect((await api.post(path, { data: signed })).status()).toBe(400);
  } finally {
    if (backupID) await api.delete(`${backupURL}/${backupID}`);
    const state = await (await api.get(path)).json();
    if (state.verifier_fingerprint) {
      await api.put(`${path}/verifier`, {
        data: { previous_revision: state.verifier_revision, public_key: "" },
      });
    }
    await rm(dir, { recursive: true, force: true });
  }
});
