import { act, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type {
  AppEnv,
  AppListItem,
  AuthenticatorSetupResponse,
  LoginInfo,
  SignInRequest,
  SignInResponse,
} from "@/api/generated/httpapi";
import { anAppListItem, appPageApi, appsListApi } from "@/test/app-fixtures";
import { aLoginInfo, anApp } from "@/test/fixtures";
import { json, status, type Api, type ApiCall } from "@/test/network";
import { overviewApi } from "@/test/node-fixtures";
import { projectPageApi, projectsListApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";
import { setHidden } from "@/test/visibility";
import { sessionCheckMs } from "@/api/sessions";

// The sign-in API as a Node with one Admin answers it.
function signInApi(
  signIn: Api[string] = () =>
    json<SignInResponse>({ challenge: "pending", next: "totp" }, { status: 202 }),
): Api {
  return {
    "GET /api/v1/login-info": () => json<LoginInfo>(aLoginInfo()),
    "POST /api/v1/sessions": signIn,
    "POST /api/v1/sessions/verify": () => status(204),
  };
}

// Fills in the form and submits it, as the Admin would.
async function signInAs(
  user: ReturnType<typeof renderApp>["user"],
  username: string,
  password = "s3cret",
) {
  await user.type(await screen.findByLabelText("Username"), username);
  await user.type(screen.getByLabelText("Password"), password);
  await user.click(screen.getByRole("button", { name: "Sign in" }));
}

describe("the sign-in screen", () => {
  it("opens the requested Dashboard page after password-only sign-in", async () => {
    const { user, calls } = renderApp("/login?next=%2Fprojects", {
      api: { ...signInApi(() => status(204)), ...projectsListApi([]) },
    });
    await signInAs(user, "alice");
    await screen.findByRole("heading", { name: "Projects" });
    expect(window.location.pathname).toBe("/projects");
    expect(calls.some(({ path }) => path === "/api/v1/sessions/verify")).toBe(false);
  });

  it("names the Node and keeps the certificate fingerprint hint", async () => {
    renderApp("/login", { api: signInApi() });

    expect(await screen.findByText("203.0.113.7:8443")).toBeInTheDocument();
    expect(screen.getByText(/node-1/)).toBeInTheDocument();
    expect(screen.getByText("sudo pantalan tls fingerprint")).toBeInTheDocument();
    expect(document.querySelectorAll("style"), "the CSP blocks <style>").toHaveLength(0);
  });

  it("lets a password manager fill and save the username and password", async () => {
    renderApp("/login", { api: signInApi() });

    const username = await screen.findByLabelText("Username");
    const password = screen.getByLabelText("Password");
    expect(username).toHaveAttribute("autocomplete", "username");
    expect(username).toHaveAttribute("name", "username");
    expect(password).toHaveAttribute("autocomplete", "current-password");
    expect(password).toHaveAttribute("type", "password");
    expect(password).toHaveAttribute("name", "password");
    expect(username.closest("form")).toBe(password.closest("form"));
  });

  it("says the same thing for any wrong username or password", async () => {
    const { user } = renderApp("/login", {
      api: signInApi(() => json({ error: "incorrect username or password" }, { status: 401 })),
    });

    await signInAs(user, "mallory", "guess");

    expect(await screen.findByRole("alert")).toHaveTextContent("Incorrect username or password.");
    expect(window.location.pathname).toBe("/login");
    expect(screen.getByLabelText("Username")).toHaveValue("mallory");
  });

  it("counts down a throttled wait, still naming the reset-password command", async () => {
    // Only the clock and setInterval are fake: Testing Library's waits and
    // userEvent keep using the real setTimeout.
    vi.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
    const { user } = renderApp("/login", {
      api: signInApi(() =>
        json(
          { error: "too many failed sign-ins, try again later" },
          { status: 429, headers: { "Retry-After": "65" } },
        ),
      ),
    });

    await signInAs(user, "alice");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Too many attempts. Try again in 1 min 5 s");
    expect(alert).toHaveTextContent("sudo pantalan admin reset-password");
    expect(screen.getByRole("button", { name: "Sign in" })).toBeDisabled();

    act(() => vi.advanceTimersByTime(6_000));
    expect(alert).toHaveTextContent("Try again in 59 s");
    expect(alert).toHaveTextContent("sudo pantalan admin reset-password");

    act(() => vi.advanceTimersByTime(59_000));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Sign in" })).toBeEnabled();
  });

  it("tells a busy Node apart from a wrong password", async () => {
    const { user } = renderApp("/login", {
      api: signInApi(() =>
        json(
          { error: "too many sign-ins in progress" },
          { status: 503, headers: { "Retry-After": "5" } },
        ),
      ),
    });

    await signInAs(user, "alice");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/busy.*try again/i);
    expect(alert).not.toHaveTextContent(/incorrect/i);
  });

  it("shows the admin create command instead of the form when there's no Admin", async () => {
    renderApp("/login", {
      api: { "GET /api/v1/login-info": () => json(aLoginInfo({ admin_exists: false })) },
    });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "sudo pantalan admin create --username NAME",
    );
    expect(screen.queryByLabelText("Password")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Sign in" })).not.toBeInTheDocument();
  });

  it("switches to the admin create command when the Admin is gone by sign-in time", async () => {
    const { user } = renderApp("/login", {
      api: signInApi(() => json({ error: "no admin exists" }, { status: 403 })),
    });

    await signInAs(user, "alice");

    expect(await screen.findByRole("alert")).toHaveTextContent("sudo pantalan admin create");
    expect(screen.queryByLabelText("Password")).not.toBeInTheDocument();
  });
});

describe("an ended session", () => {
  it("sends the browser to sign in on any 401, then back to where it was", async () => {
    let signedIn = false;
    const { user } = renderApp("/projects/p1?sort=name", {
      api: {
        ...projectPageApi(),
        ...signInApi(),
        "POST /api/v1/sessions/verify": () => {
          signedIn = true;
          return status(204);
        },
        "GET /api/v1/apps": () =>
          signedIn
            ? json<AppListItem[]>([anAppListItem({ name: "hello" })])
            : new Response("unauthorized\n", { status: 401 }),
      },
    });

    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/login");
    expect(new URLSearchParams(window.location.search).get("next")).toBe("/projects/p1?sort=name");

    await signInAs(user, "alice");
    await user.type(await screen.findByLabelText("Authenticator code"), "012345{Enter}");

    expect(await screen.findByText("hello")).toBeInTheDocument();
    expect(window.location.pathname + window.location.search).toBe("/projects/p1?sort=name");
  });
});

// admin reset-password must sign out every open page within a minute,
// even one that never polls, like the env editor.
describe("the session check", () => {
  const app = anApp({ id: "app7", name: "shop" });
  // An App's Env vars tab with its env editor open: it asks the server nothing once it's shown.
  function envEditorApi(session: () => Response): Api {
    return {
      ...signInApi(),
      ...appPageApi(app, []),
      ...appsListApi([anAppListItem(app)]),
      "GET /api/v1/apps/app7/env": () => json<AppEnv>({ env: "A=1\n" }),
      "GET /api/v1/sessions/current": session,
    };
  }
  // Opens the env editor on the App's Env vars tab.
  async function openEnvEditor(user: ReturnType<typeof renderApp>["user"]) {
    await user.click(await screen.findByRole("button", { name: "Edit env vars" }));
    expect(
      await within(screen.getByRole("dialog")).findByLabelText("Env vars, values hidden"),
    ).toBeVisible();
  }
  const checks = (calls: ApiCall[]) =>
    calls.filter((c) => c.path === "/api/v1/sessions/current").length;

  it("sends a page that never polls to sign in within 30 s of its session ending", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let live = true;
    const { user } = renderApp("/apps/app7/env", {
      api: envEditorApi(() =>
        live ? status(204) : json({ error: "not signed in" }, { status: 401 }),
      ),
    });
    await openEnvEditor(user);

    live = false; // admin reset-password
    await act(() => vi.advanceTimersByTimeAsync(30_000));

    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
    expect(new URLSearchParams(window.location.search).get("next")).toBe("/apps/app7/env");
  });

  it("leaves a live session's page where it is", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { user, calls } = renderApp("/apps/app7/env", { api: envEditorApi(() => status(204)) });
    await openEnvEditor(user);

    await act(() => vi.advanceTimersByTimeAsync(6 * sessionCheckMs));

    expect(checks(calls)).toBe(6);
    expect(window.location.pathname).toBe("/apps/app7/env");
    expect(screen.getByRole("dialog")).toBeVisible();
  });

  it("pauses in a hidden tab and checks again as soon as it's shown", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let live = true;
    const { user, calls } = renderApp("/apps/app7/env", {
      api: envEditorApi(() =>
        live ? status(204) : json({ error: "not signed in" }, { status: 401 }),
      ),
    });
    await openEnvEditor(user);

    await act(async () => setHidden(true));
    live = false;
    await act(() => vi.advanceTimersByTimeAsync(5 * 60_000));
    expect(checks(calls)).toBe(0);

    await act(async () => setHidden(false));

    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
    expect(checks(calls)).toBe(1);
  });
});

describe("signing out", () => {
  it("ends the session on the server, then shows the sign-in screen", async () => {
    const { user, calls } = renderApp("/projects", {
      api: {
        ...signInApi(),
        ...projectsListApi([]),
        "DELETE /api/v1/sessions/current": () => status(204),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Sign out" }));

    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
    expect(window.location.pathname + window.location.search).toBe("/login");
    expect(calls.map((c) => `${c.method} ${c.path}`)).toContain("DELETE /api/v1/sessions/current");
  });

  it("stays signed in, and says so, when the server can't end the session", async () => {
    const { user } = renderApp("/", {
      api: {
        ...overviewApi(),
        "DELETE /api/v1/sessions/current": () => json({ error: "internal error" }, { status: 500 }),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Sign out" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/sign-out failed/i);
    expect(window.location.pathname).toBe("/");
  });
});

const setup: AuthenticatorSetupResponse = {
  challenge: "verify-setup",
  secret: "TESTMANUALKEY",
  otpauth_uri: "otpauth://totp/Pantalan:alice?secret=TESTMANUALKEY&issuer=Pantalan",
};
const codes = Array.from({ length: 10 }, (_, index) => `TEST-RECOVERY-${index + 1}`);

describe("setting up two-factor sign-in", () => {
  it.each([
    { next: "enrollment", method: "enrollment", label: "Enrollment code" },
    { next: "totp", method: "recovery", label: "Sign-in recovery code" },
  ])(
    "authorizes $method, verifies the new authenticator and requires safekeeping before sign-in",
    async ({ next, method, label }) => {
      const { user, calls } = renderApp("/login?next=%2Fprojects", {
        api: {
          ...signInApi(() =>
            json<SignInResponse>({ challenge: "authorize-setup", next }, { status: 202 }),
          ),
          "POST /api/v1/sessions/authorize": () => json(setup),
          "POST /api/v1/sessions/verify": () => json({ challenge: "save-codes", codes }),
          "POST /api/v1/sessions/confirm": () => status(204),
        },
      });

      await signInAs(user, "alice");
      if (method === "recovery") {
        await user.click(
          await screen.findByRole("button", { name: "Use a sign-in recovery code" }),
        );
      } else {
        expect(await screen.findByText("sudo pantalan admin enrollment-code")).toBeVisible();
      }
      const authorization = await screen.findByLabelText(label);
      expect(authorization).toHaveFocus();
      expect(screen.queryByRole("img", { name: /setup QR/ })).not.toBeInTheDocument();
      await user.keyboard("OPERATOR-CODE{Enter}");

      expect(await screen.findByRole("img", { name: /setup QR/ })).toBeVisible();
      expect(screen.getByText(setup.secret)).toBeVisible();
      const verification = screen.getByLabelText("Authenticator code");
      expect(verification).toHaveFocus();
      await user.keyboard("12345{Enter}");
      expect(calls.filter(({ path }) => path.endsWith("/verify"))).toHaveLength(0);
      await user.keyboard("6{Enter}");

      const list = await screen.findByRole("list", { name: "Sign-in recovery codes" });
      expect(
        within(list)
          .getAllByRole("listitem")
          .map((item) => item.textContent),
      ).toEqual(codes);
      expect(screen.queryByText(setup.secret)).not.toBeInTheDocument();
      expect(screen.queryByRole("heading", { name: "Projects" })).not.toBeInTheDocument();
      const confirm = screen.getByRole("button", { name: "Confirm safekeeping" });
      expect(confirm).toBeDisabled();
      const saved = screen.getByRole("checkbox", { name: /I saved/ });
      saved.focus();
      await user.keyboard(" {Tab}{Enter}");

      expect(await screen.findByRole("status")).toHaveTextContent(/sign in with your password/i);
      expect(screen.getByLabelText("Username")).toHaveFocus();
      expect(screen.queryByText(codes[0]!)).not.toBeInTheDocument();
      expect(window.location.search).toBe("?next=%2Fprojects");
      const posted = async (endpoint: string) =>
        calls.find(({ path }) => path.endsWith(endpoint))?.request.json();
      expect(await posted("/authorize")).toEqual({
        challenge: "authorize-setup",
        method,
        code: "OPERATOR-CODE",
      });
      expect(await posted("/verify")).toEqual({ challenge: "verify-setup", code: "123456" });
      expect(await posted("/confirm")).toEqual({ challenge: "save-codes", saved: true });
    },
  );

  it("discards interrupted setup on refresh, including codes not yet confirmed", async () => {
    const { user, calls, reload } = renderApp("/login", {
      api: {
        ...signInApi(() =>
          json<SignInResponse>({ challenge: "first", next: "enrollment" }, { status: 202 }),
        ),
        "POST /api/v1/sessions/authorize": () => json(setup),
        "POST /api/v1/sessions/verify": () => json({ challenge: "save-codes", codes }),
      },
    });
    await signInAs(user, "alice");
    await user.type(await screen.findByLabelText("Enrollment code"), "OPERATOR-CODE{Enter}");
    await user.type(await screen.findByLabelText("Authenticator code"), "123456{Enter}");
    expect(await screen.findByText(codes[0]!)).toBeVisible();

    reload();

    expect(await screen.findByLabelText("Username")).toHaveValue("");
    expect(screen.queryByText(codes[0]!)).not.toBeInTheDocument();
    expect(screen.queryByRole("img", { name: /setup QR/ })).not.toBeInTheDocument();
    expect(calls.some(({ path }) => path.endsWith("/confirm"))).toBe(false);
  });

  it("focuses a rejected authenticator code and restarts when the challenge is no longer valid", async () => {
    let expired = false;
    const { user } = renderApp("/login", {
      api: {
        ...signInApi(),
        "POST /api/v1/sessions/verify": () =>
          expired
            ? json(
                { error: "sign-in or setup expired or was superseded; start again" },
                { status: 409 },
              )
            : json({ field: "code", error: "authenticator code is incorrect" }, { status: 400 }),
      },
    });

    await signInAs(user, "alice");
    const field = await screen.findByLabelText("Authenticator code");
    await user.type(field, "123456");
    await user.click(screen.getByRole("button", { name: "Verify code" }));
    expect(await screen.findByText("authenticator code is incorrect")).toBeVisible();
    expect(field).toHaveFocus();
    expect(field).toHaveAccessibleDescription(/authenticator code is incorrect/);
    expired = true;
    await user.keyboard("{Enter}");

    expect(await screen.findByRole("alert")).toHaveTextContent(/expired or was superseded/i);
    expect(screen.getByLabelText("Username")).toHaveFocus();
    expect(screen.queryByLabelText("Authenticator code")).not.toBeInTheDocument();
  });

  it("waits after a throttled authenticator attempt, including if the Admin starts over", async () => {
    vi.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
    const { user } = renderApp("/login", {
      api: {
        ...signInApi(),
        "POST /api/v1/sessions/verify": () =>
          json(
            { error: "too many failed sign-ins, try again later" },
            { status: 429, headers: { "Retry-After": "9" } },
          ),
      },
    });

    await signInAs(user, "alice");
    await user.type(await screen.findByLabelText("Authenticator code"), "123456{Enter}");
    expect(await screen.findByRole("alert")).toHaveTextContent("Try again in 9 s");
    expect(screen.getByRole("button", { name: "Verify code" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "Start over" }));
    const submit = screen.getByRole("button", { name: "Sign in" });
    expect(submit).toBeDisabled();
    act(() => vi.advanceTimersByTime(9_000));
    expect(submit).toBeEnabled();
  });
});

describe("signing in", () => {
  it("returns to the address the Admin asked for", async () => {
    const { user, calls } = renderApp("/login?next=%2Fprojects", {
      api: { ...signInApi(), ...projectsListApi([]) },
    });

    await signInAs(user, "alice");
    const code = await screen.findByLabelText("Authenticator code");
    expect(code).toHaveFocus();
    expect(screen.queryByRole("heading", { name: "Projects" })).not.toBeInTheDocument();
    expect(window.location.pathname).toBe("/login");
    await user.keyboard("012345{Enter}");

    expect(await screen.findByRole("heading", { name: "Projects" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects");
    const verified = calls.find((c) => c.path === "/api/v1/sessions/verify")!;
    expect(await verified.request.json()).toEqual({ challenge: "pending", code: "012345" });
    const signIn = calls.find((c) => c.method === "POST")!;
    expect(await signIn.request.json()).toEqual<SignInRequest>({
      username: "alice",
      password: "s3cret",
    });
  });

  it("never follows a requested address off the Node", async () => {
    const { user } = renderApp("/login?next=%2F%2Fevil.example%2F", {
      api: { ...signInApi(), ...overviewApi() },
    });

    await signInAs(user, "alice");

    await screen.findByLabelText("Authenticator code");
    await user.keyboard("012345{Enter}");
    expect(await screen.findByRole("heading", { name: "Overview" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/");
  });
});
