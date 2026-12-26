import { focusManager } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Node, UnseenNotifications } from "@/api/generated/httpapi";
import { json, status, type Api } from "@/test/network";
import { aNode, overviewApi } from "@/test/node-fixtures";
import { projectsListApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

// What the pages behind the shell fetch.
const shellApi: Api = { ...overviewApi(), ...projectsListApi([]) };

describe("the Dashboard shell", () => {
  it("shows the page the address bar names", async () => {
    renderApp("/projects", { api: shellApi });

    expect(await screen.findByRole("heading", { name: "Projects" })).toBeInTheDocument();
    const nav = screen.getByRole("navigation", { name: "Dashboard" });
    expect(nav).toContainElement(screen.getByRole("link", { name: "Projects" }));
    expect(screen.getByRole("link", { name: "Projects" })).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("link", { name: "Overview" })).not.toHaveAttribute("aria-current");
    // The nav styling reaches the link through TooltipTrigger's render.
    expect(screen.getByRole("link", { name: "Projects" })).toHaveClass("rounded-sm");
  });

  it("moves between Overview and Projects without a reload, with back and forward", async () => {
    const { user } = renderApp("/", { api: shellApi });
    expect(await screen.findByRole("heading", { name: "Overview" })).toBeInTheDocument();
    const shell = within(screen.getByRole("navigation", { name: "Dashboard" }));
    const work = within(shell.getByRole("list", { name: "Work" }));
    const infrastructure = within(shell.getByRole("list", { name: "Infrastructure" }));
    expect(infrastructure.getByRole("link", { name: "Nodes" })).toHaveAttribute("href", "/nodes");

    const bell = screen.getByRole("button", { name: "Notifications" });
    await user.click(work.getByRole("link", { name: "Projects" }));
    await screen.findByRole("button", { name: "New Project" });
    expect(screen.getByRole("heading", { name: "Projects" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects");
    // The same sidebar element: the page swapped its content, not reloaded.
    expect(shell.getByRole("list", { name: "Work" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Notifications" })).toBe(bell);
    expect(work.getByRole("link", { name: "Projects" })).toHaveAttribute("aria-current", "page");

    window.history.back();
    await screen.findByRole("region", { name: "Node" });
    expect(screen.getByRole("heading", { name: "Overview" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/");

    window.history.forward();
    await screen.findByRole("button", { name: "New Project" });
    expect(screen.getByRole("heading", { name: "Projects" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects");
  });

  it("moves focus to the new page, so it is read from its start", async () => {
    const { user } = renderApp("/", { api: shellApi });
    expect(await screen.findByRole("heading", { name: "Overview" })).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "Projects" }));

    await waitFor(() => expect(screen.getByRole("main")).toHaveFocus());
    expect(screen.getByRole("heading", { name: "Projects" })).toBeInTheDocument();
  });

  it("keeps the connection status in the sidebar as Pantalan goes offline and returns", async () => {
    let down = false;
    // Pantalan gone: every read gets no answer.
    const api: Api = Object.fromEntries(
      Object.entries<Api[string]>({
        ...shellApi,
        "GET /api/v1/node": () => json<Node>(aNode()),
        "GET /api/v1/sessions/current": () => status(204),
        "GET /api/v1/notifications/unseen": () => json<UnseenNotifications>({ count: 0 }),
      }).map(([route, answer]) => [
        route,
        (request: Request) => {
          if (down) throw new TypeError("Failed to fetch");
          return answer(request);
        },
      ]),
    );
    renderApp("/", { api });
    await screen.findByRole("heading", { name: "Overview" });
    const sidebar = within(screen.getByRole("complementary"));
    const live = await sidebar.findByRole("button", { name: "Live" });
    expect(screen.getByRole("button", { name: "Live" })).toBe(live);

    down = true;
    act(() => focusManager.setFocused(true)); // refetch now, as the next poll would
    act(() => focusManager.setFocused(undefined));
    expect(
      await screen.findByText("Can't reach Pantalan", {
        selector: "[aria-live] *, [aria-live]",
      }),
    ).toBeInTheDocument();
    expect(sidebar.getByRole("button", { name: "Can't reach Pantalan" })).toBeInTheDocument();

    down = false;
    act(() => focusManager.setFocused(true));
    act(() => focusManager.setFocused(undefined));
    expect(await screen.findByText("Live")).toBeInTheDocument();
    expect(
      screen.getByText("Pantalan answers again.", { selector: "[aria-live]" }),
    ).toBeInTheDocument();
  });

  it("says it is connecting until Pantalan first answers", async () => {
    // No read ever lands.
    const never = () => new Promise<Response>(() => {});
    renderApp("/", {
      api: Object.fromEntries(
        Object.keys({
          ...shellApi,
          "GET /api/v1/node": never,
          "GET /api/v1/notifications/unseen": never,
          "GET /api/v1/upgrade": never,
          "GET /api/v1/recovery": never,
        }).map((route) => [route, never]),
      ),
    });

    expect(await screen.findByRole("button", { name: /Connecting…/ })).toBeInTheDocument();
    expect(screen.queryByText("Live")).not.toBeInTheDocument();
  });

  it("shows a not-found page for an address no page has", async () => {
    renderApp("/no/such/page", { api: shellApi });

    expect(await screen.findByRole("heading", { name: "Page not found" })).toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "Dashboard" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to the Overview" })).toHaveAttribute("href", "/");
  });

  it("remembers a collapsed sidebar across a reload", async () => {
    const { user, reload } = renderApp("/", { api: shellApi });
    const collapse = await screen.findByRole("button", { name: "Collapse sidebar" });
    expect(collapse).toHaveAttribute("aria-expanded", "true");

    await user.click(collapse);
    expect(screen.getByRole("button", { name: "Expand sidebar" })).toHaveAttribute(
      "aria-expanded",
      "false",
    );

    reload();
    const expand = await screen.findByRole("button", { name: "Expand sidebar" });
    expect(expand).toHaveAttribute("aria-expanded", "false");

    await user.click(expand);
    reload();
    expect(await screen.findByRole("button", { name: "Collapse sidebar" })).toBeInTheDocument();
  });

  it("keeps the nav labels reachable while the sidebar is collapsed", async () => {
    const { user } = renderApp("/", { api: shellApi });
    await user.click(await screen.findByRole("button", { name: "Collapse sidebar" }));

    // Each link keeps its accessible name and shows it as a tooltip on focus.
    focusFromTop();
    await user.tab(); // the skip link
    await user.tab(); // expand sidebar
    await user.tab();
    const focused = document.activeElement;
    expect(focused).toHaveAccessibleName("Overview");
    expect(await screen.findByRole("tooltip")).toHaveTextContent("Overview");
  });

  it("injects no <style> element, which the CSP would block", async () => {
    const { user } = renderApp("/", { api: shellApi });
    await user.click(await screen.findByRole("button", { name: "Collapse sidebar" }));
    focusFromTop();
    await user.tab(); // the skip link
    await user.tab(); // expand sidebar
    await user.tab();
    await screen.findByRole("tooltip");
    await user.click(screen.getByRole("link", { name: "Projects" }));
    await screen.findByRole("button", { name: "New Project" });

    expect(document.querySelectorAll("style")).toHaveLength(0);
  });
});

describe("the skip link", () => {
  it("comes first, and moves focus past the sidebar to the page", async () => {
    const { user } = renderApp("/", { api: shellApi });
    await screen.findByRole("button", { name: "Collapse sidebar" });

    focusFromTop();
    await user.tab();
    expect(document.activeElement).toHaveAccessibleName("Skip to content");
    await user.keyboard("{Enter}");

    expect(document.activeElement).toBe(screen.getByRole("main"));
  });
});

// Moves focus back to the start of the page, so the next Tab lands on the
// first focusable element.
function focusFromTop() {
  (document.activeElement as HTMLElement | null)?.blur();
}
