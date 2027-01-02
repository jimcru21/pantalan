import { screen, waitFor, within } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { expect, it } from "vitest";
import type { InstallationBackupVerification } from "@/api/generated/domain";
import { json } from "@/test/network";
import { renderApp } from "@/test/render";

const path = "/api/v1/installation-backup-verification";
const agent = createAgent();
const unset: InstallationBackupVerification = {
  verifier_revision: 0,
  valid: false,
  reason: "verifier_not_registered",
  message: "No verified Installation Backup.",
};

it("registers, imports with actionable errors, and immediately revokes verification", async () => {
  let saved = unset;
  const publicKey =
    "-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n-----END PUBLIC KEY-----";
  const receipt = {
    payload: {
      version: 1,
      artifact_digest: "sha256:" + "ab".repeat(32),
      installation_id: "installation",
      release: "v0.9.0",
      recipient_fingerprint: "recipient",
      captured_at: "2026-12-29T04:05:06Z",
      verified_at: "2026-12-29T05:06:07Z",
    },
    signature: "test-signature",
  };
  const { user, calls } = renderApp("/settings#installation-backup-verification", {
    api: {
      [`GET ${path}`]: () => json(saved),
      [`PUT ${path}/verifier`]: async (request) => {
        expect(await request.json()).toEqual({
          previous_revision: saved.verifier_revision,
          public_key: saved.verifier_revision === 0 ? publicKey : "",
        });
        saved =
          saved.verifier_revision === 0
            ? {
                verifier_revision: 1,
                verifier_fingerprint: "verifier-fingerprint",
                valid: false,
                reason: "receipt_missing",
                message: "Verify a retrieved Installation Backup off the Node.",
              }
            : { ...unset, verifier_revision: 2 };
        return json(saved);
      },
      [`POST ${path}`]: async (request) => {
        const body = await request.json();
        if (body.signature === "tampered") {
          return json(
            {
              field: "receipt",
              error: "The Verification receipt signature does not match the current verifier.",
            },
            { status: 400 },
          );
        }
        expect(body).toEqual(receipt);
        saved = {
          verifier_revision: 1,
          verifier_fingerprint: "verifier-fingerprint",
          valid: true,
          receipt: receipt.payload,
        };
        return json(saved);
      },
    },
  });
  const panel = within(
    await screen.findByRole("region", { name: "Installation Backup verification" }),
  );
  const publicInput = await panel.findByLabelText("Verifier public key file");
  await user.click(panel.getByText("Independent verifier (advanced)"));
  expect(agent.snapshot().some((entry) => entry.label === "Register verifier")).toBe(true);
  await user.upload(publicInput, new File([publicKey], "verifier.pub"));
  await user.click(panel.getByRole("button", { name: "Register verifier" }));
  expect(await panel.findByText("verifier-fingerprint")).toBeVisible();

  const importButton = panel.getByRole("button", { name: "Import receipt" });
  const receiptInput = panel.getByLabelText("Verification receipt file");
  await user.upload(
    receiptInput,
    new File(['{"recovery_key":"AGE-SECRET-KEY-fixture"}'], "recovery.json", {
      type: "application/json",
    }),
  );
  await user.click(importButton);
  expect(await panel.findByText(/Choose the Verification receipt JSON/)).toBeVisible();
  expect(calls.filter((call) => call.method === "POST" && call.path === path)).toHaveLength(0);

  const choose = (signature: string) =>
    user.upload(
      receiptInput,
      new File([JSON.stringify({ ...receipt, signature })], "receipt.json", {
        type: "application/json",
      }),
    );
  await choose("tampered");
  await user.click(importButton);
  expect(await panel.findByText(/signature does not match/)).toBeVisible();
  expect(receiptInput).toHaveFocus();
  await choose(receipt.signature);
  await user.click(importButton);
  expect(await panel.findByText("Current Verification receipt accepted.")).toBeVisible();
  expect(panel.getByText(receipt.payload.artifact_digest)).toBeVisible();

  const revoke = panel.getByRole("button", { name: "Revoke verifier" });
  await user.click(revoke);
  let dialog = within(screen.getByRole("dialog", { name: "Revoke the verifier?" }));
  await user.click(dialog.getByRole("button", { name: "Cancel" }));
  expect(revoke).toHaveFocus();
  expect(panel.getByText("Current Verification receipt accepted.")).toBeVisible();
  await user.click(revoke);
  dialog = within(screen.getByRole("dialog", { name: "Revoke the verifier?" }));
  await user.click(dialog.getByRole("button", { name: "Revoke trust" }));
  expect(await panel.findByText(unset.message!)).toBeVisible();
  expect(panel.queryByText(receipt.payload.artifact_digest)).not.toBeInTheDocument();
});

it("verifies a downloaded copy with the Recovery Kit, naming the file to correct", async () => {
  let saved = unset;
  let refuse = true;
  const { user, calls } = renderApp("/settings#installation-backup-verification", {
    api: {
      [`GET ${path}`]: () => json(saved),
      [`POST ${path}/copy`]: async (request) => {
        expect(await request.json()).toEqual([
          ["recovery_kit", "pantalan-recovery.txt"],
          ["backup", "node.backup"],
        ]);
        if (refuse) {
          return json(
            { field: "recovery_kit", error: "This Recovery Kit is for a different backup." },
            { status: 400 },
          );
        }
        saved = {
          verifier_revision: 0,
          valid: true,
          receipt: {
            version: 1,
            artifact_digest: "sha256:" + "ab".repeat(32),
            installation_id: "installation",
            release: "v1.0.0",
            recipient_fingerprint: "recipient",
            captured_at: "2026-12-29T04:05:06Z",
            verified_at: "2026-12-29T05:06:07Z",
          },
        };
        return json(saved);
      },
    },
  });
  const panel = within(
    await screen.findByRole("region", { name: "Installation Backup verification" }),
  );
  const backup = await panel.findByLabelText("Installation Backup file");
  const kit = panel.getByLabelText("Recovery Kit file");
  const verify = panel.getByRole("button", { name: "Verify backup" });
  const attempts = () => calls.filter((call) => call.path === `${path}/copy`);

  await user.click(verify);
  expect(await panel.findByText("Choose the Installation Backup you downloaded.")).toBeVisible();
  expect(backup).toHaveFocus();
  expect(attempts()).toHaveLength(0);

  await user.upload(backup, new File(["encrypted"], "node.backup"));
  await user.upload(kit, new File(["kit"], "pantalan-recovery.txt"));
  await waitFor(() => expect(verify).toBeEnabled());
  await user.click(verify);
  expect(await panel.findByText("This Recovery Kit is for a different backup.")).toBeVisible();
  expect(kit).toHaveFocus();

  refuse = false;
  await waitFor(() => expect(verify).toBeEnabled());
  await user.click(verify);
  expect(await panel.findByText(/Backup verified/)).toHaveTextContent(/Dec 30|30 Dec|2026-12-30/);
  expect(attempts()).toHaveLength(2);
});
