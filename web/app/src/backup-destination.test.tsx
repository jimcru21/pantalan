import { screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
import {
  BackupProviderCustom,
  BackupProviderHetzner,
  type InstallationBackupStatus,
} from "@/api/generated/domain";
import type { BackupDestinationSettings, ErrorResponse } from "@/api/generated/httpapi";
import { json } from "@/test/network";
import { renderApp } from "@/test/render";

it("sets up S3, requires fresh keys on edit, and returns new Backups to local storage", async () => {
  const destination = {
    provider: BackupProviderCustom,
    endpoint: "https://storage.example.com",
    bucket: "db-backups",
    region: "test-region",
  };
  let stored: BackupDestinationSettings["destination"] = null;
  const { user, calls } = renderApp("/settings", {
    api: {
      "GET /api/v1/backup-destination": () =>
        json<BackupDestinationSettings>({ destination: stored }),
      "GET /api/v1/installation-backups": () =>
        json<InstallationBackupStatus>({
          daily: false,
          has_recipient: true,
          destination_configured: !!stored,
          schedule_blocked: stored ? undefined : "Set up an S3 Backup destination.",
          overdue: false,
          backups: [],
        }),
      "PUT /api/v1/backup-destination": () => {
        stored = destination;
        return json<BackupDestinationSettings>({ destination: stored });
      },
      "DELETE /api/v1/backup-destination": () => {
        stored = null;
        return json<BackupDestinationSettings>({ destination: stored });
      },
    },
  });
  const panel = within(await screen.findByRole("region", { name: "Backup destination" }));
  expect(await panel.findByText("New Backups are stored on this Node.")).toBeVisible();
  const installation = within(screen.getByRole("region", { name: "Installation Backups" }));
  expect(await installation.findByRole("button", { name: "Upload to S3" })).toBeDisabled();
  await user.click(panel.getByRole("button", { name: "Set up S3 destination" }));

  const provider = panel.getByRole("combobox", { name: "Provider" });
  await user.selectOptions(provider, BackupProviderHetzner);
  expect(panel.getByLabelText("HTTPS endpoint")).toHaveAttribute(
    "placeholder",
    "https://fsn1.your-objectstorage.com",
  );
  await user.selectOptions(provider, BackupProviderCustom);
  await user.type(panel.getByLabelText("HTTPS endpoint"), destination.endpoint);
  await user.type(panel.getByLabelText("Bucket"), destination.bucket);
  await user.type(panel.getByLabelText("Region"), destination.region);
  await user.type(panel.getByLabelText("Access key"), "first-access");
  await user.type(panel.getByLabelText("Secret key"), "first-secret");
  await user.click(panel.getByRole("button", { name: "Save destination" }));

  expect(await panel.findByText(destination.bucket)).toBeVisible();
  expect(installation.getByRole("button", { name: "Upload to S3" })).toBeEnabled();
  expect(panel.getByText("Not verified by Pantalan")).toBeVisible();
  expect(panel.getByRole("button", { name: "Edit destination" })).toHaveFocus();
  expect(
    panel.getByText(/retrieve that exact object using your S3 read credentials/),
  ).toBeVisible();
  expect(panel.queryByLabelText("Secret key")).not.toBeInTheDocument();
  const put = calls.find((c) => c.method === "PUT" && c.path === "/api/v1/backup-destination");
  expect(await put?.request.clone().json()).toEqual({
    ...destination,
    access_key: "first-access",
    secret_key: "first-secret",
  });
  const tabs = within(screen.getByRole("navigation", { name: "Settings" }));
  await user.click(tabs.getByRole("link", { name: "Account" }));
  await user.click(tabs.getByRole("link", { name: "System" }));
  const reopened = within(await screen.findByRole("region", { name: "Backup destination" }));
  expect(await reopened.findByText("Not verified by Pantalan")).toBeVisible();
  expect(reopened.queryByText("Backup destination saved.")).not.toBeInTheDocument();
  await user.click(reopened.getByRole("button", { name: "Edit destination" }));
  expect(reopened.getByLabelText("HTTPS endpoint")).toHaveValue(destination.endpoint);
  expect(reopened.getByLabelText("Access key")).toHaveValue("");
  expect(reopened.getByLabelText("Secret key")).toHaveValue("");
  await user.click(reopened.getByRole("button", { name: "Save destination" }));
  expect(calls.filter((c) => c.method === "PUT")).toHaveLength(1);
  await user.click(reopened.getByRole("button", { name: "Cancel" }));
  expect(reopened.getByRole("button", { name: "Edit destination" })).toHaveFocus();

  await user.click(reopened.getByRole("button", { name: "Remove destination" }));
  const dialog = screen.getByRole("dialog", { name: "Remove the S3 destination?" });
  expect(dialog).toHaveAccessibleDescription(/No S3 objects will be deleted/);
  await user.click(within(dialog).getByRole("button", { name: "Remove S3 destination" }));
  expect(await reopened.findByText("New Backups are stored on this Node.")).toBeVisible();
  expect(
    within(screen.getByRole("region", { name: "Installation Backups" })).getByRole("button", {
      name: "Upload to S3",
    }),
  ).toBeDisabled();
  expect(reopened.queryByText("Not verified by Pantalan")).not.toBeInTheDocument();
  expect(reopened.getByRole("button", { name: "Set up S3 destination" })).toHaveFocus();
});

it("keeps the existing destination when a replacement is rejected", async () => {
  const { user } = renderApp("/settings", {
    api: {
      "GET /api/v1/backup-destination": () =>
        json<BackupDestinationSettings>({
          destination: {
            provider: BackupProviderHetzner,
            endpoint: "https://fsn1.your-objectstorage.com",
            bucket: "current-backups",
            region: "fsn1",
          },
        }),
      "PUT /api/v1/backup-destination": () =>
        json<ErrorResponse>(
          { error: "Enter an HTTPS endpoint", field: "endpoint" },
          { status: 400 },
        ),
    },
  });
  const panel = within(await screen.findByRole("region", { name: "Backup destination" }));
  await user.click(await panel.findByRole("button", { name: "Edit destination" }));
  const endpoint = panel.getByLabelText("HTTPS endpoint");
  await user.clear(endpoint);
  await user.type(endpoint, "http://storage.example.com");
  await user.type(panel.getByLabelText("Access key"), "replacement-access");
  await user.type(panel.getByLabelText("Secret key"), "replacement-secret");
  await user.click(panel.getByRole("button", { name: "Save destination" }));

  expect(await panel.findByText("Enter an HTTPS endpoint")).toBeVisible();
  expect(endpoint).toHaveFocus();
  await user.click(panel.getByRole("button", { name: "Cancel" }));
  expect(panel.getByText("https://fsn1.your-objectstorage.com")).toBeVisible();
});
