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
    await user.click(within(panel).getByRole("button", { name: "Change password" }));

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
          { error: "new password must be at least 15 characters", field: "newPassword" },
          { status: 400 },
        ),
    });
    await user.type(within(panel).getByLabelText("Current password"), "old password here");
    await user.type(within(panel).getByLabelText("New password"), "short");
    await user.type(within(panel).getByLabelText("New password again"), "short");
    await user.type(within(panel).getByLabelText("Current authenticator code"), "012345");
    await user.click(within(panel).getByRole("button", { name: "Change password" }));

    expect(
      await within(panel).findByText("new password must be at least 15 characters"),
    ).toBeInTheDocument();
    expect(within(panel).getByLabelText("New password")).toHaveAccessibleDescription(
      expect.stringContaining("new password must be at least 15 characters"),
    );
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
