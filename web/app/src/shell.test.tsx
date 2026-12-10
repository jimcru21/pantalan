import { screen } from "@testing-library/react";
import type { Node } from "@/api/generated/httpapi";
import { describe, expect, it } from "vitest";
import { json, type Api } from "@/test/network";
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
    const shell = screen.getByRole("navigation", { name: "Dashboard" });

    await user.click(screen.getByRole("link", { name: "Projects" }));
    expect(await screen.findByRole("heading", { name: "Projects" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/projects");
    // The same sidebar element: the page swapped its content, not reloaded.
    expect(screen.getByRole("navigation", { name: "Dashboard" })).toBe(shell);

    window.history.back();
    expect(await screen.findByRole("heading", { name: "Overview" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/");

    window.history.forward();
    expect(await screen.findByRole("heading", { name: "Projects" })).toBeInTheDocument();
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
    await user.tab();
    const focused = document.activeElement;
    expect(focused).toHaveAccessibleName("Overview");
    expect(await screen.findByRole("tooltip")).toHaveTextContent("Overview");
  });

  it("names the Node in the footer with its status, linking to the Overview", async () => {
    const reasons = ["Disk / has under 10% free", "Container web is restarting"];
    const { user } = renderApp("/projects", {
      api: {
        ...shellApi,
        "GET /api/v1/node": () => json<Node>(aNode({ status: { level: "warn", reasons } })),
      },
    });

    const node = await screen.findByRole("link", { name: /^node-1/ });
    expect(node).toHaveTextContent("node-1");
    expect(node).toHaveTextContent("2 warnings");
    expect(node).toHaveAccessibleName(`node-1, 2 warnings: ${reasons.join("; ")}`);

    await user.click(node);
    expect(await screen.findByRole("heading", { name: "Overview" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/");
  });

  it("shows no count while the Node is ok", async () => {
    renderApp("/projects", { api: shellApi });

    const node = await screen.findByRole("link", { name: /^node-1/ });
    expect(node).toHaveAccessibleName("node-1: Healthy");
    expect(node).not.toHaveTextContent(/warning/);
  });

  it("keeps the Node's name and reasons on the collapsed rail, as its tooltip", async () => {
    const reason = "Docker unreachable: no such file";
    const { user } = renderApp("/projects", {
      api: {
        ...shellApi,
        "GET /api/v1/node": () =>
          json<Node>(aNode({ status: { level: "down", reasons: [reason] } })),
      },
    });
    await user.click(await screen.findByRole("button", { name: "Collapse sidebar" }));

    const node = await screen.findByRole("link", { name: /^node-1/ });
    expect(node).toHaveAccessibleName(`node-1, 1 problem: ${reason}`);
    // UI SDK shows a tooltip on keyboard focus, not on focus from a script.
    while (document.activeElement !== node) await user.tab();
    const tip = await screen.findByRole("tooltip");
    expect(tip).toHaveTextContent("node-1");
    expect(tip).toHaveTextContent(reason);
  });

  it("counts nothing and adds no colon while the status carries no reasons", async () => {
    renderApp("/projects", {
      api: {
        ...shellApi,
        "GET /api/v1/node": () => json<Node>(aNode({ status: { level: "warn", reasons: [] } })),
      },
    });

    const node = await screen.findByRole("link", { name: /^node-1/ });
    expect(node).toHaveAccessibleName("node-1");
    expect(node).toHaveTextContent(/^node-1$/);
  });

  it("keeps the Node's tooltip on a phone, where the rail shows without collapsing", async () => {
    const reason = "Disk / has under 10% free";
    const { user } = renderApp("/projects", {
      api: {
        ...shellApi,
        "GET /api/v1/node": () =>
          json<Node>(aNode({ status: { level: "warn", reasons: [reason] } })),
      },
    });

    // jsdom has no breakpoints: the sidebar is expanded, as it is on a phone.
    await user.hover(await screen.findByRole("link", { name: /^node-1/ }));
    expect(await screen.findByRole("tooltip")).toHaveTextContent(reason);
  });

  it("injects no <style> element, which the CSP would block", async () => {
    const { user } = renderApp("/", { api: shellApi });
    await user.click(await screen.findByRole("button", { name: "Collapse sidebar" }));
    focusFromTop();
    await user.tab();
    await screen.findByRole("tooltip");
    await user.click(screen.getByRole("link", { name: "Projects" }));
    await screen.findByRole("heading", { name: "Projects" });

    expect(document.querySelectorAll("style")).toHaveLength(0);
  });
});

// Moves focus back to the start of the page, so the next Tab lands on the
// first focusable element.
function focusFromTop() {
  (document.activeElement as HTMLElement | null)?.blur();
}
