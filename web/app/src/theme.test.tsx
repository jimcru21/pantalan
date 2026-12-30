import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { LoginInfo, SignInResponse } from "@/api/generated/httpapi";
import { aLoginInfo } from "@/test/fixtures";
import { json, status, type Api } from "@/test/network";
import { overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const dashboardApi: Api = overviewApi();
const signInApi: Api = {
  "GET /api/v1/login-info": () => json<LoginInfo>(aLoginInfo()),
  "POST /api/v1/sessions": () =>
    json<SignInResponse>({ challenge: "pending", next: "totp" }, { status: 202 }),
  "POST /api/v1/sessions/verify": () => status(204),
};

// The theme the page is in, as the stylesheet reads it.
function pageTheme() {
  return document.documentElement.dataset.theme;
}

describe("the theme", () => {
  it("opens dark with no saved choice, also when the operating system prefers light", async () => {
    vi.stubGlobal("matchMedia", (query: string) => ({
      matches: query.includes("light"),
      media: query,
      addEventListener() {},
      removeEventListener() {},
    }));
    renderApp("/", { api: dashboardApi });

    expect(
      await screen.findByRole("button", { name: "Switch to light theme" }),
    ).toBeInTheDocument();
    expect(pageTheme()).toBe("dark");
  });

  it("switches to light from the sidebar and back, naming the theme it switches to", async () => {
    const { user } = renderApp("/", { api: dashboardApi });

    await user.click(await screen.findByRole("button", { name: "Switch to light theme" }));
    expect(pageTheme()).toBe("light");

    await user.click(screen.getByRole("button", { name: "Switch to dark theme" }));
    expect(pageTheme()).toBe("dark");
    expect(screen.getByRole("button", { name: "Switch to light theme" })).toBeInTheDocument();
  });

  it("keeps the choice across a reload and a sign-out", async () => {
    const { user, reload } = renderApp("/", {
      api: { ...dashboardApi, ...signInApi, "DELETE /api/v1/sessions/current": () => status(204) },
    });
    await user.click(await screen.findByRole("button", { name: "Switch to light theme" }));

    reload();
    expect(await screen.findByRole("button", { name: "Switch to dark theme" })).toBeInTheDocument();
    expect(pageTheme()).toBe("light");

    await user.click(screen.getByRole("button", { name: "Sign out" }));
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
    reload();
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
    expect(pageTheme()).toBe("light");
  });

  it("keeps the toggle's name and tooltip on the collapsed rail", async () => {
    const { user } = renderApp("/", { api: dashboardApi });
    await user.click(await screen.findByRole("button", { name: "Collapse sidebar" }));

    const toggle = screen.getByRole("button", { name: "Switch to light theme" });
    await user.hover(toggle);
    expect(await screen.findByRole("tooltip")).toHaveTextContent("Switch to light theme");
  });

  it("keeps the toggle's tooltip on a phone, where the rail shows without collapsing", async () => {
    const { user } = renderApp("/", { api: dashboardApi });

    // jsdom has no breakpoints: the sidebar is expanded, as it is on a phone.
    await user.hover(await screen.findByRole("button", { name: "Switch to light theme" }));
    expect(await screen.findByRole("tooltip")).toHaveTextContent("Switch to light theme");
  });

  it("still switches with storage blocked, until the reload", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new DOMException("blocked", "SecurityError");
    });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("blocked", "SecurityError");
    });
    const { user, reload } = renderApp("/", { api: dashboardApi });

    await user.click(await screen.findByRole("button", { name: "Switch to light theme" }));
    expect(pageTheme()).toBe("light");

    reload();
    expect(
      await screen.findByRole("button", { name: "Switch to light theme" }),
    ).toBeInTheDocument();
    expect(pageTheme()).toBe("dark");
  });

  it("can be switched on the sign-in screen, and the choice carries into the Dashboard", async () => {
    const { user } = renderApp("/login", { api: { ...signInApi, ...dashboardApi } });

    await user.click(await screen.findByRole("button", { name: "Switch to light theme" }));
    expect(pageTheme()).toBe("light");

    await user.type(screen.getByLabelText("Username"), "alice");
    await user.type(screen.getByLabelText("Password"), "s3cret");
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    await user.type(await screen.findByLabelText("Authenticator code"), "012345{Enter}");

    expect(await screen.findByRole("heading", { name: "Overview" })).toBeInTheDocument();
    expect(pageTheme()).toBe("light");
    expect(screen.getByRole("button", { name: "Switch to dark theme" })).toBeInTheDocument();
  });
});
