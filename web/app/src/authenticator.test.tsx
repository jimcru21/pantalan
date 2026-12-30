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
  const panel = within(
    await screen.findByRole("region", { name: "Authenticator and recovery codes" }),
  );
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
    await user.click(await panel.findByRole("button", { name: "Turn on two-factor sign-in" }));
    expect(panel.queryByLabelText("Current authenticator code")).not.toBeInTheDocument();
    await prove("Set up authenticator");
    await user.type(await panel.findByLabelText("New authenticator code"), "234567{Enter}");
    await panel.findByText(codes[0]!);
    expect(panel.getByText("Two-factor sign-in is off.")).toBeVisible();
    await user.click(panel.getByRole("checkbox", { name: /I saved/ }));
    await user.click(panel.getByRole("button", { name: "Confirm safekeeping" }));
    await user.click(await panel.findByRole("button", { name: "Turn off two-factor sign-in" }));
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
    expect(await panel.findByText(setup.secret)).toBeVisible();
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
    expect(panel.getByRole("button", { name: "Confirm safekeeping" })).toBeDisabled();
    await user.click(panel.getByRole("checkbox", { name: /I saved/ }));
    await user.click(panel.getByRole("button", { name: "Confirm safekeeping" }));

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
    const submit = panel.getByRole("button", { name: "Generate new codes" });
    await user.click(submit);
    expect(calls.some(({ path }) => path === regenerationPath)).toBe(false);
    await view.prove("Generate new codes");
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
    await user.click(panel.getByRole("button", { name: "Confirm safekeeping" }));
    expect(await panel.findByRole("status")).toHaveTextContent("New sign-in recovery codes saved.");
    expect(panel.queryByText(codes[9]!)).not.toBeInTheDocument();
    expect(calls.some(({ path }) => path.endsWith("/confirm"))).toBe(false);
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
