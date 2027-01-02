import { act, screen, waitFor, within } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { expect, it, vi } from "vitest";
import type {
  InstallationBackup,
  InstallationBackupKeys,
  InstallationBackupStatus,
} from "@/api/generated/domain";
import { json, status } from "@/test/network";
import { renderApp } from "@/test/render";

const path = "/api/v1/installation-backups";
let approved = false;
const agent = createAgent({ allow: (step) => !step.confirm || approved });

const ready: InstallationBackupStatus = {
  daily: false,
  has_recipient: true,
  destination_configured: true,
  overdue: false,
  backups: [],
};

function aBackup(over: Partial<InstallationBackup> = {}): InstallationBackup {
  return {
    id: "local-1",
    destination: "local",
    scheduled: false,
    started_at: "2026-12-10T02:00:00Z",
    completed_at: "2026-12-10T02:00:03Z",
    release: "v0.20.0",
    recipient_fingerprint: "recipient-for-this-copy",
    ...over,
  };
}

async function installationPanel() {
  return within(await screen.findByRole("region", { name: "Installation Backups" }));
}

it("creates local and S3 copies, exposes only the encrypted local download, and confirms local deletion", async () => {
  const local = aBackup({ available: true });
  const remote = aBackup({
    id: "uploaded-1",
    destination: "s3",
    bucket: "installation-archive",
    object_key: "installation-backups/uploaded-1.age",
  });
  const kept: InstallationBackup[] = [];
  let refuseDelete = true;
  const { user, calls } = renderApp("/settings#installation-backups", {
    api: {
      [`GET ${path}`]: () => json<InstallationBackupStatus>({ ...ready, backups: kept }),
      [`POST ${path}`]: async (request) => {
        const body: unknown = await request.json();
        if (JSON.stringify(body) === '{"destination":"local"}') kept.unshift(local);
        else if (JSON.stringify(body) === '{"destination":"s3"}') kept.unshift(remote);
        else return status(400);
        return json(kept[0], { status: 201 });
      },
      [`DELETE ${path}/local-1`]: () => {
        if (refuseDelete)
          return json({ error: "The local copy could not be removed." }, { status: 409 });
        kept.splice(kept.indexOf(local), 1);
        return status(204);
      },
    },
  });
  const panel = await installationPanel();
  await panel.findByRole("button", { name: "Create local copy" });
  const labels = agent
    .snapshot()
    .filter((entry) => !entry.offPage)
    .map((entry) => entry.label);
  expect(labels).toEqual(
    expect.arrayContaining([
      "Daily Installation Backup to S3",
      "Create local copy",
      "Upload to S3",
    ]),
  );
  expect((await agent.act({ steps: [{ ref: "Create local copy", action: "press" }] })).ok).toBe(
    true,
  );
  const download = await panel.findByRole("link", { name: /Download encrypted copy/ });
  expect(download).toHaveAttribute("href", `${path}/local-1/download`);
  expect(download).toHaveAttribute("download");

  const upload = { steps: [{ ref: "Upload to S3", action: "press" }] };
  expect((await agent.act(upload)).ok).toBe(false);
  expect(
    calls.filter(({ method, path: requested }) => method === "POST" && requested === path),
  ).toHaveLength(1);
  approved = true;
  try {
    expect((await agent.act(upload)).ok).toBe(true);
  } finally {
    approved = false;
  }
  const remoteKey = await panel.findByText("installation-backups/uploaded-1.age");
  const remoteRow = remoteKey.closest("li")!;
  expect(within(remoteRow).queryByRole("button")).not.toBeInTheDocument();
  expect(within(remoteRow).queryByRole("link")).not.toBeInTheDocument();

  const remove = panel.getByRole("button", { name: "Delete local copy local-1" });
  remove.focus();
  await user.keyboard("{Enter}");
  const dialog = screen.getByRole("dialog", { name: "Delete this local Installation Backup?" });
  const cancel = within(dialog).getByRole("button", { name: "Cancel" });
  expect(cancel).toHaveFocus();
  await user.keyboard("{Escape}");
  expect(dialog).not.toBeVisible();
  expect(remove).toHaveFocus();
  await user.keyboard("{Enter}");
  const confirm = { steps: [{ ref: "Permanently delete", action: "press" }] };
  expect((await agent.act(confirm)).ok).toBe(false);
  expect(calls.filter(({ method }) => method === "DELETE")).toHaveLength(0);
  approved = true;
  try {
    expect((await agent.act(confirm)).ok).toBe(true);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "The local copy could not be removed.",
    );
    expect(download).toBeInTheDocument();
    refuseDelete = false;
    expect((await agent.act(confirm)).ok).toBe(true);
  } finally {
    approved = false;
  }
  await waitFor(() => expect(download).not.toBeInTheDocument());
  expect(await panel.findByText("Local copy deleted.")).toBeVisible();
  expect(panel.getByRole("heading", { name: "Installation Backup history" })).toHaveFocus();
  expect(remoteRow).toBeVisible();
});

it("uses the keyboard to enable the schedule, then lets the Admin disable it while blocked", async () => {
  let daily = false;
  let scheduleBlocked: string | undefined;
  const { user } = renderApp("/settings", {
    api: {
      [`GET ${path}`]: () =>
        json<InstallationBackupStatus>({
          ...ready,
          daily,
          schedule_blocked: scheduleBlocked,
          overdue: daily,
        }),
      [`PUT ${path}/schedule`]: async (request) => {
        const body: unknown = await request.json();
        if (JSON.stringify(body) === '{"daily":true}') {
          daily = true;
          scheduleBlocked = "The Recovery Kit is no longer confirmed.";
        } else if (JSON.stringify(body) === '{"daily":false}') daily = false;
        else return status(400);
        return status(204);
      },
    },
  });
  const panel = await installationPanel();
  const control = await panel.findByRole("switch", { name: "Daily Installation Backup to S3" });
  expect(control).not.toBeChecked();
  expect(control).toHaveAccessibleDescription(/02:00 UTC/);
  control.focus();
  await user.keyboard(" ");
  await waitFor(() => expect(control).toBeChecked());
  expect(await panel.findByText(/On, but blocked.*no longer confirmed/)).toBeVisible();
  expect(panel.getByRole("alert")).toHaveTextContent(/no successful scheduled S3 upload/i);
  expect(control).toHaveFocus();
  await user.keyboard(" ");
  await waitFor(() => expect(control).not.toBeChecked());
  expect(control).toBeDisabled();
});

it("refreshes schedule readiness immediately after Recovery Kit confirmation", async () => {
  const keys: InstallationBackupKeys = {
    installation_id: "this-installation",
    signing_fingerprint: "signer",
    recipient: "age1fixture",
    recipient_fingerprint: "recipient",
    revision: "kit-a",
    confirmed: false,
  };
  const { user } = renderApp("/settings", {
    api: {
      "GET /api/v1/installation-backup-keys": () => json(keys),
      "POST /api/v1/installation-backup-keys/confirm": () => {
        keys.confirmed = true;
        return status(204);
      },
      [`GET ${path}`]: () =>
        json<InstallationBackupStatus>({
          ...ready,
          schedule_blocked: keys.confirmed ? undefined : "Confirm safekeeping of the Recovery Kit.",
        }),
    },
  });
  const panel = await installationPanel();
  const control = await panel.findByRole("switch", { name: "Daily Installation Backup to S3" });
  expect(control).toBeDisabled();
  await user.click(
    await screen.findByRole("button", { name: "I’ve stored the kit and key offline" }),
  );
  await waitFor(() => expect(control).toBeEnabled());
});

it("retains the last upload’s coordinates, Release, recipient and age when a newer scheduled upload fails", async () => {
  const at = new Date(Date.now() - 49 * 60 * 60_000).toISOString();
  const uploaded = aBackup({
    id: "old-s3-copy",
    destination: "s3",
    endpoint: "https://historical-storage.example.com",
    bucket: "prior-bucket",
    region: "prior-region",
    object_key: "installation-backups/old-s3-copy.age",
    completed_at: at,
    started_at: at,
  });
  const failed = aBackup({
    id: "latest-scheduled-copy",
    destination: "s3",
    scheduled: true,
    started_at: new Date().toISOString(),
    completed_at: new Date().toISOString(),
    error: "The provider refused this upload.",
  });
  renderApp("/settings#installation-backups", {
    api: {
      [`GET ${path}`]: () =>
        json<InstallationBackupStatus>({
          ...ready,
          daily: true,
          destination_configured: false,
          schedule_blocked: "Set up an S3 Backup destination.",
          last_off_node_copy: uploaded,
          last_scheduled_attempt: failed,
          overdue: true,
          backups: [failed],
        }),
    },
  });
  const panel = await installationPanel();
  expect(
    await panel.findByText(/no successful scheduled S3 upload in the last 24 hours/),
  ).toBeVisible();
  expect(panel.getAllByRole("alert").some((alert) => alert.textContent === failed.error)).toBe(
    true,
  );
  const previous = panel.getByRole("heading", {
    name: "Last successful off-Node copy",
  }).parentElement!;
  for (const text of [
    "2d ago",
    uploaded.endpoint,
    uploaded.region,
    uploaded.bucket,
    uploaded.object_key,
    uploaded.release,
    uploaded.recipient_fingerprint,
  ])
    expect(previous).toHaveTextContent(text!);
  expect(previous).toHaveTextContent(/does not verify that the object still exists/i);
  expect(previous).toHaveTextContent(/bucket’s lifecycle rules/i);
  expect(panel.getByRole("button", { name: "Upload to S3" })).toBeDisabled();
});

it("updates the off-Node copy age even when the receipt has not changed", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  vi.setSystemTime(new Date("2026-12-10T02:01:53Z"));
  try {
    const copy = aBackup({ destination: "s3" });
    renderApp("/settings#installation-backups", {
      api: {
        [`GET ${path}`]: () =>
          json<InstallationBackupStatus>({ ...ready, last_off_node_copy: copy }),
      },
    });
    const panel = await installationPanel();
    expect(await panel.findByText(/\(1m ago\)/)).toBeVisible();
    await act(() => vi.advanceTimersByTimeAsync(15_100));
    expect(await panel.findByText(/\(2m ago\)/)).toBeVisible();
  } finally {
    vi.useRealTimers();
  }
});

it("offers the download and verification of a local copy it just made", async () => {
  const local = aBackup({ available: true });
  const kept: InstallationBackup[] = [];
  const { user } = renderApp("/settings#installation-backups", {
    api: {
      [`GET ${path}`]: () => json<InstallationBackupStatus>({ ...ready, backups: kept }),
      [`POST ${path}`]: () => {
        kept.push(local);
        return json(local, { status: 201 });
      },
    },
  });
  const panel = await installationPanel();
  await user.click(await panel.findByRole("button", { name: "Create local copy" }));
  expect(await panel.findByRole("link", { name: "1. Download this backup" })).toHaveAttribute(
    "href",
    `${path}/local-1/download`,
  );
  expect(panel.getByRole("link", { name: "2. Verify this backup" })).toHaveAttribute(
    "href",
    "/settings#installation-backup-verification",
  );
});
