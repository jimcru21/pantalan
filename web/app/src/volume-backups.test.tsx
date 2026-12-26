import { screen, waitFor, within } from "@testing-library/react";
import { createAgent } from "@ui-sdk/react/agent";
import { expect, test } from "vitest";
import type { VolumeBackup, VolumeBackupSchedule } from "@/api/generated/domain";
import type {
  App,
  ErrorResponse,
  RecoveryChecklistResponse,
  VolumeRestorePreviewRequest,
  VolumeRestoreStatus,
} from "@/api/generated/httpapi";
import type { RecoveryDecision, VolumeRestorePreview } from "@/api/generated/service";
import { anApp, aProject } from "./test/fixtures";
import { json, status } from "./test/network";
import { renderApp } from "./test/render";

const app = anApp({
  state: "stopped",
  volumes: [{ id: "v1", path: "/data", removed: false, created_at: "2026-12-01T10:00:00Z" }],
});
const base = "/api/v1/apps/app1";
const restore = `${base}/volume-restore`;
const history = `${base}/volume-backups`;
const utc = "2026-12-02T03:04:00Z";
const object = {
  endpoint: "https://s3.example.test",
  bucket: "archive",
  region: "us-east-1",
  key: "older/backup",
};
const backup: VolumeBackup = {
  id: "b1",
  app_id: "app1",
  node_id: "node",
  origin: "manual",
  phase: "done",
  status: "protected",
  volumes: [{ id: "v1", mount_path: "/data" }],
  revision: "old",
  started_at: utc,
  captured_at: utc,
  completed_at: utc,
  size: 1024,
  staged_bytes: 0,
  provider: "s3",
  object,
};
const preview: VolumeRestorePreview = {
  confirmation: "verified-preview",
  artifact_fingerprint: "artifact",
  object,
  captured_at: utc,
  target: {
    app_id: "app1",
    app_name: "hello",
    project_id: "p1",
    node_id: "node",
    node_name: "Local App Node",
  },
  captured_revision: "old",
  revision_differs: true,
  volumes: [{ id: "v1", path: "/data" }],
  download_bytes: 1024,
  data_bytes: 512,
  required_bytes: 4096,
  required_inodes: 1,
  target_free_bytes: 32768,
  keeps_existing_data: true,
  downtime_required: false,
  leaves_app_stopped: true,
};
const idle: VolumeRestoreStatus = {
  set: {
    id: "",
    app_id: "",
    node_id: "",
    phase: "",
    restored: false,
    sequence: 0,
    volumes: [],
    retained_bytes: 0,
    filesystem: [0, 0],
  },
};
const schedule: VolumeBackupSchedule = {
  enabled: false,
  time_utc: "02:00",
  capture_timeout_minutes: 30,
  stale: false,
};
const agent = createAgent();
const baseAPI = {
  [`GET ${base}`]: () => json<App>(app),
  "GET /api/v1/projects/p1": () => json(aProject()),
  [`GET ${history}`]: () => json<VolumeBackup[]>([backup]),
  [`GET ${base}/volume-backup-schedule`]: () => json(schedule),
  [`GET ${restore}`]: () => json(idle),
  "GET /api/v1/nodes": () => json([]),
};

test("opens App Backups from history even after Volumes are removed", async () => {
  const { user } = renderApp("/apps/app1/backups", {
    api: {
      ...baseAPI,
      [`GET ${base}`]: () => json<App>({ ...app, volumes: [] }),
    },
  });
  await user.click(await screen.findByRole("link", { name: "Backups" }));
  expect(await screen.findByText("Protected")).toBeVisible();
  expect(screen.getByText("/data")).toBeVisible();
});

test("uses one-operation secrets, then cancels the exact preview and restores keyboard focus", async () => {
  const { user, calls } = renderApp("/apps/app1/backups", {
    api: {
      ...baseAPI,
      [`POST ${restore}/preview`]: async (request) => {
        const body: VolumeRestorePreviewRequest = await request.json();
        expect(body).toMatchObject({
          backup_id: "b1",
          recovery_key: "one-use-key",
          read_credentials: { access_key: "one-use-access", secret_key: "one-use-secret" },
        });
        return json(preview);
      },
      [`POST ${restore}/preview/cancel`]: () => status(204),
    },
  });
  const trigger = await screen.findByRole("button", { name: /^Restore backup/ });
  trigger.focus();
  await user.keyboard("{Enter}");
  const dialog = await screen.findByRole("dialog", { name: "Prepare Volume Restore" });
  const form = within(dialog);
  const key = await form.findByLabelText("Recovery Key");
  expect(key).toHaveAttribute("type", "password");
  expect(agent.snapshot().find((entry) => entry.label === "Recovery Key")).toBeDefined();
  await user.type(form.getByLabelText("Installation ID"), "installation");
  await user.type(form.getByLabelText("Signing fingerprint"), "signer");
  await user.type(key, "one-use-key");
  await user.click(form.getByRole("checkbox", { name: "Use one-operation S3 read credentials" }));
  await user.type(form.getByLabelText("S3 access key"), "one-use-access");
  await user.type(form.getByLabelText("S3 secret key"), "one-use-secret");
  expect(JSON.stringify(agent.snapshot())).not.toContain("one-use-");
  await user.click(form.getByRole("button", { name: "Verify and preview" }));
  expect(await form.findByText(/captured revision differs/i)).toBeVisible();
  const confirmation = form.getByLabelText("Type the App name");
  expect(confirmation).toHaveFocus();
  expect(form.getByRole("button", { name: "Restore Volumes" })).toBeDisabled();
  await user.keyboard("{Escape}");
  expect(trigger).toHaveFocus();
  await waitFor(() =>
    expect(calls.some((call) => call.path === `${restore}/preview/cancel`)).toBe(true),
  );
  expect(calls.some((call) => call.method === "POST" && call.path === restore)).toBe(false);
  expect(JSON.stringify({ ...window.localStorage, ...window.sessionStorage })).not.toContain(
    "one-use-",
  );
});

test("shows blocked and stale protection and does not apply a rejected schedule", async () => {
  const { user, calls } = renderApp("/apps/app1/backups", {
    api: {
      ...baseAPI,
      [`GET ${base}/volume-backup-schedule`]: () =>
        json<VolumeBackupSchedule>({
          ...schedule,
          enabled: true,
          stale: true,
          blocked_reason: "Connect the App Node.",
          next_slot_at: utc,
          last_slot: { status: "missed", scheduled_at: utc, reason: "The capture window closed." },
        }),
      [`PUT ${base}/volume-backup-schedule`]: () =>
        json<ErrorResponse>({ error: "Try again when Pantalan is available." }, { status: 409 }),
    },
  });
  expect(await screen.findByText("Connect the App Node.", { exact: false })).toBeVisible();
  expect(screen.getByText(/Protection is stale/)).toBeVisible();
  expect(screen.getByText(/The capture window closed/)).toBeVisible();
  expect(screen.getByRole("button", { name: "Save schedule" })).toBeDisabled();
  const consent = screen.getByRole("checkbox", { name: /allow downtime at each daily capture/i });
  consent.focus();
  await user.keyboard(" ");
  await user.click(screen.getByRole("button", { name: "Save schedule" }));
  await screen.findByText(/Try again when Pantalan is available/);
  const put = calls.find((call) => call.method === "PUT");
  expect(await put?.request.json()).toEqual({
    enabled: true,
    time_utc: "02:00",
    capture_timeout_minutes: 30,
    allow_downtime: true,
  });
});

test("reconciles an interrupted operation only after explicit confirmation", async () => {
  let state: VolumeRestoreStatus = {
    set: {
      ...idle.set,
      id: "interrupted",
      node_id: "node",
      phase: "switching",
      volumes: preview.volumes,
    },
  };
  const path = `${restore}/interrupted/reconcile`;
  const { user, calls } = renderApp("/apps/app1/backups", {
    api: {
      ...baseAPI,
      [`GET ${restore}`]: () => json(state),
      [`POST ${path}`]: () => {
        state = {
          set: {
            ...state.set,
            phase: "retained",
            restored: true,
            activation_required: true,
            retained_bytes: 4096,
          },
        };
        return status(204);
      },
    },
  });
  const button = await screen.findByRole("button", { name: "Reconcile interrupted restore" });
  await user.click(button);
  const dialog = within(
    screen.getByRole("dialog", { name: "Resolve the interrupted Volume operation?" }),
  );
  expect(dialog.getByRole("button", { name: "Cancel" })).toHaveFocus();
  await user.keyboard("{Escape}");
  expect(button).toHaveFocus();
  expect(calls.some((call) => call.path === path)).toBe(false);
  await user.keyboard("{Enter}");
  await user.click(dialog.getByRole("button", { name: "Reconcile Volume data" }));
  expect(
    await screen.findByText("Restored Volume data selected · Activation required"),
  ).toBeVisible();
  expect(screen.getByText(/Retained set uses 4/)).toBeVisible();
  expect(screen.getByRole("button", { name: "Restore from exact S3 object" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Restore backup b1" })).toBeDisabled();
});

test.each(["missing", "exact"] as const)(
  "in Recovery Mode, authorizes restored data for a %s App without deploying it",
  async (inventoryStatus) => {
    const inspected: RecoveryChecklistResponse = {
      recovery_mode: true,
      checklist: {
        state: {
          access_reviewed: true,
          original_fenced: true,
          activated: true,
          partially_complete: false,
          complete: false,
          public_ip: "203.0.113.8",
          resolutions: {},
        },
        inventory: {
          nodes: [],
          apps: [
            {
              app_id: app.id,
              node_id: app.node_id,
              status: inventoryStatus,
              observed: [],
              restored_stopped: inventoryStatus === "exact" || undefined,
              expected_volume_names: ["pantalan-app1-volume-v1"],
              missing_volume_ids: [],
              removed_volume_ids: [],
            },
          ],
          databases: [],
          orphans: [],
          orphan_volumes: [],
        },
        domains: [],
        access_warning: "",
      },
    };
    const { user, calls } = renderApp("/apps/app1/backups", {
      api: {
        ...baseAPI,
        "GET /api/v1/recovery": () => json(inspected),
        [`GET ${restore}`]: () =>
          json<VolumeRestoreStatus>({
            set: {
              ...idle.set,
              id: "recovered",
              node_id: app.node_id,
              phase: "retained",
              restored: true,
              activation_required: true,
              volumes: preview.volumes,
            },
          }),
        "POST /api/v1/recovery/actions": async (request) => {
          const decision: RecoveryDecision = await request.json();
          expect(decision).toEqual({ action: "restore-app-data", id: app.id });
          inspected.checklist!.state.resolutions["app/" + app.id] = "restore-app-data";
          return status(204);
        },
      },
    });
    expect(await screen.findByText(/Recovery Mode suspends manual/)).toBeVisible();
    expect(screen.getByRole("button", { name: "Back up now" })).toBeDisabled();
    await user.click(
      await screen.findByRole("button", { name: "Review manual Deployment authorization" }),
    );
    await user.click(
      within(screen.getByRole("dialog", { name: "Authorize manual Deployment?" })).getByRole(
        "button",
        { name: "Authorize restored App data" },
      ),
    );
    expect(await screen.findByText("Manual Deployment authorized in Recovery Mode.")).toBeVisible();
    expect(
      calls.some((call) => call.method === "POST" && call.path === `${base}/deployments`),
    ).toBe(false);
  },
);

test("abandoning an interrupted restore confirms the fence on the recorded added App Node", async () => {
  const request = `${restore}/interrupted/abandon`;
  const { user, calls } = renderApp("/apps/app1/backups", {
    api: {
      ...baseAPI,
      [`GET ${restore}`]: () =>
        json<VolumeRestoreStatus>({
          set: { ...idle.set, id: "interrupted", node_id: "lost-node", phase: "switching" },
        }),
      [`POST ${request}`]: () => status(204),
    },
  });
  const button = await screen.findByRole("button", { name: "Abandon restore on lost Node" });
  await user.click(button);
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByText("lost-node")).toBeVisible();
  expect(calls.some((call) => call.path === request)).toBe(false);
  await user.click(dialog.getByRole("button", { name: "Confirm fence and abandon" }));
  await waitFor(() => expect(calls.some((call) => call.path === request)).toBe(true));
  expect(await calls.find((call) => call.path === request)?.request.json()).toEqual({
    confirm: true,
    fenced_node_id: "lost-node",
  });
});
