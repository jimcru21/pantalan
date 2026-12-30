import { act, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type {
  CurrentSession,
  DashboardDomain,
  ErrorResponse,
  NotificationWebhook,
  PasswordChangeRequest,
} from "@/api/generated/httpapi";
import { json, status, type Api, type ApiCall } from "@/test/network";
import { renderApp } from "@/test/render";

// The rest of the Settings page.
const settingsApi = {
  "GET /api/v1/notifications/webhook": () => json<NotificationWebhook>({ host: "" }),
  "GET /api/v1/dashboard-domain": () =>
    json<DashboardDomain>({
      hostname: "",
      certificate: { status: "none" },
      public_ip: "",
      dashboard_port: "8443",
      stranded_connections: [],
    }),
};

const changes = (calls: ApiCall[]) =>
  calls.filter((c) => c.method === "PUT" && c.path === "/api/v1/sessions/current/password");

async function openPanel(api: Api = {}) {
  const rendered = renderApp("/settings/account", { api: { ...settingsApi, ...api } });
  const panel = await screen.findByRole("region", { name: "Password" });
  return { ...rendered, panel };
}

describe("the Password panel", () => {
  it("changes the password, then clears its fields and says every other session was signed out", async () => {
    const { user, panel, calls } = await openPanel({
      "PUT /api/v1/sessions/current/password": () => status(204),
    });
    await user.type(within(panel).getByLabelText("Current password"), "old password here");
    await user.type(within(panel).getByLabelText("New password"), "correct horse battery staple");
    await user.type(
      within(panel).getByLabelText("New password again"),
      "correct horse battery staple",
    );
    await user.type(within(panel).getByLabelText("Current authenticator code"), "012345");
    const submit = within(panel).getByRole("button", { name: "Change password" });
    expect(submit).toHaveAccessibleDescription(/this browser stays signed in/i);
    await user.click(submit);

    expect(await within(panel).findByRole("status")).toHaveTextContent(
      "Password changed. Every other session was signed out.",
    );
    for (const label of [
      "Current password",
      "Current authenticator code",
      "New password",
      "New password again",
    ]) {
      expect(within(panel).getByLabelText(label)).toHaveValue("");
    }
    expect(await changes(calls)[0]?.request.clone().json()).toEqual<PasswordChangeRequest>({
      currentPassword: "old password here",
      newPassword: "correct horse battery staple",
      currentCode: "012345",
    });
  });

  it("names the Admin for password managers, so the new password is filed under their account", async () => {
    const { panel } = await openPanel({
      "GET /api/v1/sessions/current": () =>
        json<CurrentSession>({ username: "alice", authenticator_enabled: true }),
    });
    expect(await within(panel).findByDisplayValue("alice")).toHaveAttribute(
      "autocomplete",
      "username",
    );
  });

  it("refuses to submit while the two new passwords differ", async () => {
    const { user, panel, calls } = await openPanel();
    await user.type(within(panel).getByLabelText("Current password"), "old password here");
    await user.type(within(panel).getByLabelText("New password"), "correct horse battery staple");
    await user.type(
      within(panel).getByLabelText("New password again"),
      "correct horse battery stapel",
    );
    await user.type(within(panel).getByLabelText("Current authenticator code"), "012345");
    await user.click(within(panel).getByRole("button", { name: "Change password" }));

    expect(within(panel).getByLabelText("New password again")).toHaveAccessibleDescription(
      "The new passwords don't match.",
    );
    expect(changes(calls)).toHaveLength(0);
  });

  it("says the new passwords differ on leaving the second field", async () => {
    const { user, panel } = await openPanel();
    await user.type(within(panel).getByLabelText("New password"), "correct horse battery staple");
    await user.type(within(panel).getByLabelText("New password again"), "correct horse");
    await user.tab();

    const again = within(panel).getByLabelText("New password again");
    expect(again).toHaveAccessibleDescription("The new passwords don't match.");
    await user.type(again, " battery staple");
    expect(again).not.toHaveAccessibleDescription("The new passwords don't match.");
  });

  it("shows the server's error beside its field", async () => {
    const { user, panel } = await openPanel({
      "PUT /api/v1/sessions/current/password": () =>
        json<ErrorResponse>(
          {
            error: "authenticator code is incorrect, expired or already used",
            field: "currentCode",
          },
          { status: 400 },
        ),
    });
    await user.type(within(panel).getByLabelText("Current password"), "old password here");
    await user.type(within(panel).getByLabelText("New password"), "correct horse battery staple");
    await user.type(
      within(panel).getByLabelText("New password again"),
      "correct horse battery staple",
    );
    await user.type(within(panel).getByLabelText("Current authenticator code"), "012345");
    await user.click(within(panel).getByRole("button", { name: "Change password" }));

    const code = within(panel).getByLabelText("Current authenticator code");
    expect(await within(panel).findByText(/authenticator code is incorrect/i)).toBeVisible();
    expect(code).toHaveAccessibleDescription(
      expect.stringContaining("authenticator code is incorrect"),
    );
    expect(code).toHaveFocus();
  });

  it.each([
    { length: 14, error: "Use at least 15 characters." },
    { length: 15 },
    { length: 256 },
    { length: 257, error: "Use at most 256 characters." },
  ])("counts $length Unicode code points when changing the password", async ({ length, error }) => {
    const { user, panel, calls } = await openPanel({
      "PUT /api/v1/sessions/current/password": () => status(204),
    });
    const fields = within(panel);
    const value = "🚢".repeat(length);
    await user.type(fields.getByLabelText("Current password"), "old password here");
    await user.type(fields.getByLabelText("Current authenticator code"), "012345");
    const next = fields.getByLabelText("New password");
    await user.click(next);
    await user.paste(value);
    const repeat = fields.getByLabelText("New password again");
    await user.click(repeat);
    if (error) expect(next).toHaveAccessibleDescription(expect.stringContaining(error));
    await user.paste(value);
    await user.keyboard("{Enter}");

    if (error) {
      expect(next).toHaveFocus();
      expect(changes(calls)).toHaveLength(0);
    } else {
      expect(await fields.findByRole("status")).toHaveTextContent("Password changed.");
      expect(await changes(calls)[0]?.request.json()).toMatchObject({ newPassword: value });
    }
  });

  it("reveals only the chosen password, without submitting or clearing either field", async () => {
    const { user, panel, calls } = await openPanel();
    const fields = within(panel);
    const current = fields.getByLabelText("Current password");
    const next = fields.getByLabelText("New password");
    await user.type(current, "old password here");
    await user.type(next, "correct horse battery staple");

    const show = fields.getByRole("button", { name: "Show current password" });
    show.focus();
    await user.keyboard(" ");
    expect(current).toHaveAttribute("type", "text");
    expect(next).toHaveAttribute("type", "password");
    await user.click(fields.getByRole("button", { name: "Show new password" }));
    expect(current).toHaveAttribute("type", "password");
    expect(next).toHaveAttribute("type", "text");
    await user.click(fields.getByRole("button", { name: "Hide new password" }));
    expect(next).toHaveAttribute("type", "password");
    expect(next).toHaveValue("correct horse battery staple");
    expect(current).toHaveValue("old password here");
    expect(changes(calls)).toHaveLength(0);
  });

  it("says a wrong current password beside it, without sending the Admin to sign in", async () => {
    const { user, panel } = await openPanel({
      "PUT /api/v1/sessions/current/password": () =>
        json<ErrorResponse>(
          { error: "current password is incorrect", field: "currentPassword" },
          { status: 400 },
        ),
    });
    await user.type(within(panel).getByLabelText("Current password"), "not it");
    await user.type(within(panel).getByLabelText("New password"), "correct horse battery staple");
    await user.type(
      within(panel).getByLabelText("New password again"),
      "correct horse battery staple",
    );
    await user.type(within(panel).getByLabelText("Current authenticator code"), "012345");
    await user.click(within(panel).getByRole("button", { name: "Change password" }));

    expect(await within(panel).findByText("current password is incorrect")).toBeInTheDocument();
    expect(within(panel).getByLabelText("Current password")).toHaveAccessibleDescription(
      "current password is incorrect",
    );
    expect(screen.queryByRole("button", { name: "Sign in" })).not.toBeInTheDocument();
    expect(within(panel).getByLabelText("New password")).toHaveValue(
      "correct horse battery staple",
    );
  });

  it("lets a password manager save the new password", async () => {
    const { panel } = await openPanel();
    const form = panel.querySelector("form");
    expect(form?.querySelector('input[autocomplete="username"]')).not.toBeNull();
    expect(within(panel).getByLabelText("Current password")).toHaveAttribute(
      "autocomplete",
      "current-password",
    );
    for (const label of ["New password", "New password again"]) {
      expect(within(panel).getByLabelText(label)).toHaveAttribute("autocomplete", "new-password");
    }
  });
});

describe("the Password panel's wait", () => {
  async function changeWith(answer: () => Response) {
    const opened = await openPanel({ "PUT /api/v1/sessions/current/password": answer });
    const { user, panel } = opened;
    await user.type(within(panel).getByLabelText("Current password"), "old password here");
    await user.type(within(panel).getByLabelText("New password"), "correct horse battery staple");
    await user.type(
      within(panel).getByLabelText("New password again"),
      "correct horse battery staple",
    );
    await user.type(within(panel).getByLabelText("Current authenticator code"), "012345");
    await user.click(within(panel).getByRole("button", { name: "Change password" }));
    return opened;
  }

  it("counts down a throttled wait, without sending the Admin to sign in", async () => {
    // Only the clock and setInterval are fake: Testing Library's waits and
    // userEvent keep using the real setTimeout.
    vi.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
    const { panel } = await changeWith(() =>
      json<ErrorResponse>(
        { error: "too many failed sign-ins" },
        { status: 429, headers: { "Retry-After": "65" } },
      ),
    );

    const alert = await within(panel).findByRole("alert");
    expect(alert).toHaveTextContent("Too many attempts. Try again in 1 min 5 s");
    expect(within(panel).getByRole("button", { name: "Change password" })).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Sign in" })).not.toBeInTheDocument();

    act(() => vi.advanceTimersByTime(6_000));
    expect(alert).toHaveTextContent("Try again in 59 s");

    act(() => vi.advanceTimersByTime(59_000));
    expect(within(panel).queryByRole("alert")).not.toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: "Change password" })).toBeEnabled();
  });

  it("tells a busy Node apart from a wrong password, with the wait", async () => {
    const { panel } = await changeWith(() =>
      json<ErrorResponse>(
        { error: "too many sign-ins in progress" },
        { status: 503, headers: { "Retry-After": "5" } },
      ),
    );

    const alert = await within(panel).findByRole("alert");
    expect(alert).toHaveTextContent(/busy.*Try again in 5 s/);
    expect(alert).not.toHaveTextContent(/incorrect/i);
  });
});
