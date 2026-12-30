import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { AuthenticatorSetupResponse } from "@/api/generated/httpapi";
import { json, status, type Api } from "@/test/network";
import { renderApp } from "@/test/render";

const setup: AuthenticatorSetupResponse = {
  challenge: "replace-setup",
  secret: "TEST-REPLACEMENT-KEY",
  otpauth_uri: "otpauth://totp/Pantalan:alice?secret=TESTREPLACEMENTKEY&issuer=Pantalan",
};
const codes = Array.from({ length: 10 }, (_, index) => `TEST-NEW-CODE-${index + 1}`);
const authenticatorPath = "/api/v1/sessions/current/authenticator";
const regenerationPath = "/api/v1/sessions/current/recovery-codes";

async function openAccount(api: Api) {
  const view = renderApp("/settings/account", { api });
  const panel = within(await screen.findByRole("region", { name: "Two-factor sign-in" }));
  return {
    ...view,
    panel,
    async prove(buttonName: string) {
      await view.user.type(panel.getByLabelText("Current password"), "current password");
      const code = panel.queryByLabelText("Current authenticator code");
      if (code) await view.user.type(code, "012345");
      await view.user.click(panel.getByRole("button", { name: buttonName }));
    },
  };
}

describe("Account authenticator", () => {
  it("turns two-factor sign-in on after safekeeping and off only after fresh proof", async () => {
    const { user, panel, prove, calls } = await openAccount({
      "GET /api/v1/sessions/current": () =>
        json({ username: "alice", authenticator_enabled: false }),
      [`POST ${authenticatorPath}`]: () => json(setup),
      "POST /api/v1/sessions/verify": () => json({ challenge: "activate", codes }),
      "POST /api/v1/sessions/confirm": () => status(204),
      [`DELETE ${authenticatorPath}`]: () => status(204),
    });
    const turnOn = await panel.findByRole("button", { name: "Turn on two-factor sign-in" });
    expect(panel.getByText(/when you turn it on, save your recovery codes/i)).toBeVisible();
    expect(panel.queryByText(/lost your authenticator/i)).not.toBeInTheDocument();
    await user.click(turnOn);
    expect(panel.queryByLabelText("Current authenticator code")).not.toBeInTheDocument();
    expect(panel.getByText("Step 1 of 3: Confirm your identity")).toBeVisible();
    await prove("Set up authenticator");
    await user.type(await panel.findByLabelText("New authenticator code"), "234567{Enter}");
    await panel.findByText(codes[0]!);
    expect(panel.getByText("Two-factor sign-in is off.")).toBeVisible();
    expect(panel.getByText("Step 3 of 3: Save recovery codes")).toBeVisible();
    const activate = panel.getByRole("button", { name: "Turn on two-factor sign-in" });
    expect(activate).toBeDisabled();
    await user.click(panel.getByRole("checkbox", { name: /I saved/ }));
    await user.click(activate);
    const turnOff = await panel.findByRole("button", { name: "Turn off two-factor sign-in" });
    expect(panel.getByText(/lost your authenticator/i)).toBeVisible();
    await user.click(turnOff);
    expect(panel.getByLabelText("Current authenticator code")).toBeRequired();
    await prove("Confirm turn off");
    expect(await panel.findByRole("button", { name: "Turn on two-factor sign-in" })).toBeVisible();
    expect(
      await calls
        .find(({ method, path }) => method === "DELETE" && path === authenticatorPath)
        ?.request.json(),
    ).toEqual({ currentPassword: "current password", currentCode: "012345" });
  });

  it("keeps replacement pending until verification and safekeeping, and can abandon it", async () => {
    const view = await openAccount({
      [`POST ${authenticatorPath}`]: () => json(setup),
      "POST /api/v1/sessions/verify": () => json({ challenge: "activate", codes }),
      "POST /api/v1/sessions/confirm": () => status(204),
    });
    const { user, panel, calls } = view;
    await user.click(await panel.findByRole("button", { name: "Replace authenticator" }));
    expect(panel.getByText(/current authenticator will keep working/i)).toBeVisible();
    expect(panel.getByLabelText("Current password")).toHaveFocus();
    await view.prove("Set up new authenticator");
    expect(
      await panel.findByRole("heading", { name: "Add Pantalan to your authenticator app" }),
    ).toHaveFocus();
    expect(panel.getByText("Step 2 of 3: Verify your authenticator")).toBeVisible();
    await user.tab();
    expect(panel.getByRole("button", { name: "Copy manual setup key" })).toHaveFocus();
    await user.tab();
    expect(panel.getByLabelText("New authenticator code")).toHaveFocus();
    await user.click(panel.getByRole("button", { name: "Cancel" }));
    expect(panel.getByRole("button", { name: "Replace authenticator" })).toHaveFocus();
    expect(panel.queryByText(setup.secret)).not.toBeInTheDocument();
    expect(calls.some(({ path }) => path.endsWith("/confirm"))).toBe(false);

    await user.click(panel.getByRole("button", { name: "Replace authenticator" }));
    await view.prove("Set up new authenticator");
    const submitted = calls.filter(({ path }) => path === authenticatorPath);
    expect(await submitted[1]?.request.json()).toEqual({
      currentPassword: "current password",
      currentCode: "012345",
    });
    await user.type(await panel.findByLabelText("New authenticator code"), "234567{Enter}");
    expect(await panel.findByText(codes[0]!)).toBeVisible();
    expect(panel.queryByText(setup.secret)).not.toBeInTheDocument();
    const replace = panel.getByRole("button", { name: "Replace authenticator" });
    expect(replace).toBeDisabled();
    await user.click(panel.getByRole("checkbox", { name: /I saved/ }));
    await user.click(replace);

    expect(await panel.findByRole("status")).toHaveTextContent(/other sessions were signed out/i);
    expect(panel.queryByText(codes[0]!)).not.toBeInTheDocument();
    expect(await calls.find(({ path }) => path.endsWith("/confirm"))?.request.json()).toEqual({
      challenge: "activate",
      saved: true,
    });
    expect(window.location.pathname).toBe("/settings/account");
  });

  it("requires fresh proof to regenerate, then removes the one-time codes when saved", async () => {
    let reject = true;
    const view = await openAccount({
      [`POST ${regenerationPath}`]: () =>
        reject
          ? json(
              { field: "currentCode", error: "enter a fresh authenticator code" },
              { status: 400 },
            )
          : json({ codes }),
    });
    const { user, panel, calls } = view;
    await user.click(await panel.findByRole("button", { name: "Regenerate recovery codes" }));
    expect(panel.getByText(/immediately revokes every previous/i)).toBeVisible();
    const submit = panel.getByRole("button", { name: "Replace recovery codes" });
    await user.click(submit);
    expect(calls.some(({ path }) => path === regenerationPath)).toBe(false);
    await view.prove("Replace recovery codes");
    const code = panel.getByLabelText("Current authenticator code");
    expect(await panel.findByText("enter a fresh authenticator code")).toBeVisible();
    expect(code).toHaveFocus();
    expect(code).toHaveAccessibleDescription(/enter a fresh authenticator code/);
    reject = false;
    await user.clear(code);
    await user.type(code, "123456{Enter}");
    expect(await panel.findByText("Previous recovery codes are no longer valid.")).toBeVisible();
    expect(panel.getByRole("list", { name: "Sign-in recovery codes" })).toHaveTextContent(
      codes[9]!,
    );
    await user.click(panel.getByRole("checkbox", { name: /I saved/ }));
    await user.click(panel.getByRole("button", { name: "Finish saving recovery codes" }));
    expect(await panel.findByRole("status")).toHaveTextContent("New sign-in recovery codes saved.");
    expect(panel.queryByText(codes[9]!)).not.toBeInTheDocument();
    expect(calls.some(({ path }) => path.endsWith("/confirm"))).toBe(false);
  });

  it("blocks leaving during rotation and warns before leaving newly regenerated codes", async () => {
    const rotation = Promise.withResolvers<Response>();
    const { user, panel, prove } = await openAccount({
      [`POST ${regenerationPath}`]: () => rotation.promise,
    });
    await user.click(await panel.findByRole("button", { name: "Regenerate recovery codes" }));
    await prove("Replace recovery codes");
    const network = within(screen.getByRole("navigation", { name: "Settings" })).getByRole("link", {
      name: "Network",
    });
    await user.click(network);
    const dialog = await screen.findByRole("dialog", { name: "Leave Settings?" });
    expect(dialog).toHaveAccessibleDescription(/new recovery codes are being generated/i);
    expect(within(dialog).queryByRole("button", { name: /leave/i })).not.toBeInTheDocument();

    rotation.resolve(json({ codes }));
    await within(dialog).findByRole("button", { name: "Leave without saving" });
    expect(dialog).toHaveAccessibleDescription(/previous recovery codes are already invalid/i);
    expect(dialog).toHaveAccessibleDescription(/can’t view these new codes again/i);
    await user.click(within(dialog).getByRole("button", { name: "Keep saving codes" }));
    expect(panel.getByRole("list", { name: "Sign-in recovery codes" })).toBeVisible();

    await user.click(network);
    await user.click(
      within(await screen.findByRole("dialog")).getByRole("button", {
        name: "Leave without saving",
      }),
    );
    expect(network).toHaveAttribute("aria-current", "page");
    expect(screen.queryByText(codes[0]!)).not.toBeInTheDocument();
  });

  it("does not end the session while rotating codes or without confirming their loss", async () => {
    const rotation = Promise.withResolvers<Response>();
    const { user, panel, prove, calls } = await openAccount({
      [`POST ${regenerationPath}`]: () => rotation.promise,
      "DELETE /api/v1/sessions/current": () => status(204),
      "GET /api/v1/login-info": () =>
        json({ hostname: "Node", address: "localhost", admin_exists: true }),
    });
    const signOut = screen.getByRole("button", { name: /^Sign out$/ });
    const endedSession = () =>
      calls.some(({ method, path }) => method === "DELETE" && path === "/api/v1/sessions/current");
    await user.click(await panel.findByRole("button", { name: "Regenerate recovery codes" }));
    await prove("Replace recovery codes");
    await user.click(signOut);

    const dialog = await screen.findByRole("dialog", { name: "Sign out?" });
    expect(dialog).toHaveAccessibleDescription(/new recovery codes are being generated/i);
    expect(within(dialog).queryByRole("button", { name: /sign out/i })).not.toBeInTheDocument();
    expect(endedSession()).toBe(false);

    rotation.resolve(json({ codes }));
    await within(dialog).findByRole("button", { name: "Sign out without saving" });
    expect(dialog).toHaveAccessibleDescription(/previous recovery codes are already invalid/i);
    await user.click(within(dialog).getByRole("button", { name: "Keep saving codes" }));
    expect(panel.getByRole("list", { name: "Sign-in recovery codes" })).toBeVisible();
    expect(endedSession()).toBe(false);

    await user.click(signOut);
    await user.click(
      within(await screen.findByRole("dialog", { name: "Sign out?" })).getByRole("button", {
        name: "Sign out without saving",
      }),
    );
    expect(await screen.findByRole("heading", { name: "Sign in to the Dashboard" })).toBeVisible();
    expect(endedSession()).toBe(true);
  });

  it.each([
    { enabled: false, conflict: "verify" },
    { enabled: true, conflict: "confirm" },
  ])("explains how to retry a setup rejected during $conflict", async ({ enabled, conflict }) => {
    const stale = () => json({ error: "stale challenge" }, { status: 409 });
    const { user, panel, prove } = await openAccount({
      "GET /api/v1/sessions/current": () =>
        json({ username: "alice", authenticator_enabled: enabled }),
      [`POST ${authenticatorPath}`]: () => json(setup),
      "POST /api/v1/sessions/verify": () =>
        conflict === "verify" ? stale() : json({ challenge: "activate", codes }),
      "POST /api/v1/sessions/confirm": stale,
    });
    const start = enabled ? "Replace authenticator" : "Turn on two-factor sign-in";
    await user.click(await panel.findByRole("button", { name: start }));
    await prove(enabled ? "Set up new authenticator" : "Set up authenticator");
    await user.type(await panel.findByLabelText("New authenticator code"), "234567{Enter}");
    if (conflict === "confirm") {
      await user.click(await panel.findByRole("checkbox", { name: /I saved/ }));
      await user.click(panel.getByRole("button", { name: start }));
    }

    const alert = await panel.findByRole("alert");
    expect(alert).toHaveTextContent(/recovery codes from this attempt weren’t activated/i);
    if (enabled) expect(alert).toHaveTextContent(/didn’t change your existing authenticator/i);
    expect(panel.getByText(`Two-factor sign-in is ${enabled ? "on" : "off"}.`)).toBeVisible();
    expect(panel.queryByText(codes[0]!)).not.toBeInTheDocument();
    await user.click(panel.getByRole("button", { name: start }));
    expect(panel.getByLabelText("Current password")).toHaveFocus();
    expect(panel.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("distinguishes recovery with a saved code from recovery on the installation Node", async () => {
    const { panel } = await openAccount({});
    expect(
      await panel.findByText(/password and an unused recovery code on the sign-in page/i),
    ).toBeVisible();
    expect(
      panel.getByRole("link", { name: "Authenticator recovery instructions" }),
    ).toHaveAttribute(
      "href",
      expect.stringMatching(/administration\.md#lost-password-or-authenticator$/),
    );
  });

  it("signs out immediately if the session is revoked during a security draft", async () => {
    const view = await openAccount({
      [`POST ${authenticatorPath}`]: () => json({ error: "not signed in" }, { status: 401 }),
      "GET /api/v1/login-info": () =>
        json({ hostname: "Node", address: "localhost", admin_exists: true }),
    });
    await view.user.click(await view.panel.findByRole("button", { name: "Replace authenticator" }));
    await view.prove("Set up new authenticator");
    expect(await screen.findByRole("heading", { name: "Sign in to the Dashboard" })).toBeVisible();
    expect(screen.queryByRole("dialog", { name: "Leave Settings?" })).not.toBeInTheDocument();
    expect(window.location.search).toBe("?next=%2Fsettings%2Faccount");
  });
});
