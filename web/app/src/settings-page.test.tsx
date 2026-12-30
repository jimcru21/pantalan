import { screen, waitFor, within } from "@testing-library/react";
import { expect, it } from "vitest";
import type { InstallationBackupKeys } from "@/api/generated/domain";
import { json } from "@/test/network";
import { renderApp } from "@/test/render";

it("shows only the selected Settings group and follows browser history", async () => {
  const { user, reload } = renderApp("/settings");
  const tabs = within(await screen.findByRole("navigation", { name: "Settings" }));
  const system = tabs.getByRole("link", { name: "System" });
  const network = tabs.getByRole("link", { name: "Network" });
  expect(system).toHaveAttribute("aria-current", "page");
  expect(screen.getByRole("region", { name: "Upgrades" })).toBeVisible();
  expect(screen.getByRole("region", { name: "Backup destination" })).toBeVisible();
  expect(screen.queryByRole("region", { name: "Dashboard Domain" })).not.toBeInTheDocument();

  network.focus();
  await user.keyboard("{Enter}");
  expect(network).toHaveAttribute("aria-current", "page");
  expect(network).toHaveFocus();
  expect(screen.getByRole("region", { name: "Dashboard Domain" })).toBeVisible();
  expect(screen.getByRole("region", { name: "Cloudflare Connection" })).toBeVisible();
  expect(screen.queryByRole("region", { name: "Upgrades" })).not.toBeInTheDocument();

  await user.click(tabs.getByRole("link", { name: "Account" }));
  expect(screen.getByRole("region", { name: "Password" })).toBeVisible();
  expect(screen.queryByRole("region", { name: "Cloudflare Connection" })).not.toBeInTheDocument();
  for (const term of ["Release", "Dashboard Domain", "Cloudflare"]) {
    expect(screen.queryByText(term, { selector: "dt" })).not.toBeInTheDocument();
  }

  window.history.back();
  await waitFor(() => expect(network).toHaveAttribute("aria-current", "page"));
  reload();
  expect(await screen.findByRole("region", { name: "Dashboard Domain" })).toBeVisible();
});

it.each([
  ["upgrades", "", "System", "Upgrades"],
  ["backup-destination", "", "System", "Backup destination"],
  ["dashboard-domain", "/network", "Network", "Dashboard Domain"],
  ["cloudflare", "/network", "Network", "Cloudflare Connection"],
  ["password", "/account", "Account", "Password"],
])("opens a saved #%s link in the right group", async (hash, path, tab, region) => {
  renderApp(`/settings#${hash}`);
  expect(await screen.findByRole("region", { name: region })).toBeVisible();
  const tabs = within(screen.getByRole("navigation", { name: "Settings" }));
  expect(tabs.getByRole("link", { name: tab })).toHaveAttribute("aria-current", "page");
  expect(window.location.pathname + window.location.hash).toBe(`/settings${path}#${hash}`);
});

it("cannot confirm the current recipient while displaying a superseded Recovery Kit", async () => {
  const unset: InstallationBackupKeys = {
    installation_id: "",
    recipient: "",
    recipient_fingerprint: "",
    signing_fingerprint: "",
    revision: "",
    confirmed: false,
  };
  const generated: InstallationBackupKeys = {
    installation_id: "installation",
    recipient: "recipient-a",
    recipient_fingerprint: "fingerprint-a",
    signing_fingerprint: "trusted-signer",
    revision: "revision-a",
    confirmed: false,
  };
  const replaced = {
    ...generated,
    recipient: "recipient-b",
    recipient_fingerprint: "fingerprint-b",
    revision: "revision-b",
  };
  let saved = unset;
  const { user } = renderApp("/settings", {
    api: {
      "GET /api/v1/installation-backup-keys": () => json(saved),
      "POST /api/v1/installation-backup-keys": () => {
        saved = replaced; // Another operator rotated before the status refresh.
        return json({ keys: generated, recovery_key: "fixture", instructions: "" });
      },
    },
  });
  const panel = within(await screen.findByRole("region", { name: "Installation Backup keys" }));
  await user.click(await panel.findByRole("button", { name: "Generate Recovery Kit" }));
  expect(await panel.findByText(/This kit was superseded/)).toBeVisible();
  expect(panel.getByText("fingerprint-b")).toBeVisible();
  expect(panel.getByRole("button", { name: "Download Recovery Kit" })).toBeVisible();
  expect(panel.getByRole("button", { name: "I’ve stored the kit and key offline" })).toBeDisabled();
  await user.click(panel.getByRole("button", { name: "Dismiss kit" }));
  expect(panel.queryByRole("button", { name: "Download Recovery Kit" })).not.toBeInTheDocument();
  expect(panel.getByRole("button", { name: "I’ve stored the kit and key offline" })).toBeEnabled();
});

it("jumps to and focuses the two-factor heading without discarding a password draft", async () => {
  const { user } = renderApp("/settings/account");
  const password = await screen.findByLabelText("New password", { exact: true });
  await user.type(password, "unfinished");
  const jump = screen.getByRole("link", { name: "Jump to two-factor sign-in" });
  jump.focus();
  await user.keyboard("{Enter}");
  expect(window.location.hash).toBe("#authenticator");
  expect(screen.getByRole("heading", { name: "Two-factor sign-in" })).toHaveFocus();
  expect(password).toHaveValue("unfinished");
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});

it("retries a failed Account status read for password and two-factor controls", async () => {
  let available = false;
  const { user } = renderApp("/settings/account", {
    api: {
      "GET /api/v1/sessions/current": () =>
        available
          ? json({ username: "alice", authenticator_enabled: true })
          : json({ error: "Account status unavailable" }, { status: 400 }),
    },
  });
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent(/couldn't read account status/i);
  const change = screen.getByRole("button", { name: "Change password" });
  expect(change).toBeDisabled();
  expect(screen.queryByRole("button", { name: "Replace authenticator" })).not.toBeInTheDocument();

  available = true;
  await user.click(within(alert).getByRole("button", { name: "Try again now" }));
  expect(await screen.findByRole("button", { name: "Replace authenticator" })).toBeEnabled();
  expect(change).toBeEnabled();
  expect(screen.getByLabelText("Current authenticator code")).toBeRequired();
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
});

it("focuses the visible password field on a saved Password link", async () => {
  renderApp("/settings#password");
  const field = await screen.findByLabelText("Current password");
  await waitFor(() => expect(field).toHaveFocus());
});

it.each([
  ["Bucket", "/settings", "Account"],
  ["Hostname", "/settings/network", "Account"],
  ["API token", "/settings/network", "Account"],
  ["Current password", "/settings/account", "Network"],
])("guards an unfinished %s edit", async (label, path, nextTab) => {
  const { user, calls } = renderApp(path);
  if (label === "Bucket") {
    await user.click(await screen.findByRole("button", { name: "Set up S3 destination" }));
  }
  const input = await screen.findByLabelText(label, { exact: true });
  const tabs = within(screen.getByRole("navigation", { name: "Settings" }));
  const next = tabs.getByRole("link", { name: nextTab });
  await user.type(input, "unfinished");
  await user.click(next);
  const prompt = await screen.findByRole("dialog", { name: "Leave Settings?" });
  await user.click(within(prompt).getByRole("button", { name: "Keep editing" }));
  expect(input).toHaveValue("unfinished");

  await user.click(next);
  await user.click(within(prompt).getByRole("button", { name: "Discard and leave" }));
  expect(next).toHaveAttribute("aria-current", "page");
  expect(input).not.toBeInTheDocument();
  expect(calls.every(({ method }) => method === "GET")).toBe(true);
});
