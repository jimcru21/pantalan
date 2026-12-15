import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { DashboardDomain, NotificationWebhook } from "@/api/generated/httpapi";
import { json, type ApiCall } from "@/test/network";
import { renderApp } from "@/test/render";

// jsdom's page is at localhost: a Dashboard Domain of "localhost" is the
// hostname the browser is on.
function domainOf(hostname: string): DashboardDomain {
  return {
    hostname,
    certificate: hostname
      ? { status: "issued", expires_at: "2027-03-01T00:00:00Z" }
      : { status: "none" },
    public_ip: "203.0.113.7",
    dashboard_port: "8443",
    stranded_connections: [],
  };
}

// The rest of the Settings page.
const settingsApi = {
  "GET /api/v1/notifications/webhook": () => json<NotificationWebhook>({ host: "" }),
};

const removals = (calls: ApiCall[]) =>
  calls.filter((c) => c.method === "DELETE" && c.path === "/api/v1/dashboard-domain");

describe("the Dashboard Domain panel", () => {
  it("sets the Dashboard Domain, naming the Public IP its DNS must point at", async () => {
    const { user, calls } = renderApp("/settings", {
      api: {
        ...settingsApi,
        "GET /api/v1/dashboard-domain": () => json<DashboardDomain>(domainOf("")),
        "PUT /api/v1/dashboard-domain": () => json<DashboardDomain>(domainOf("dash.example.com")),
      },
    });
    const panel = await screen.findByRole("region", { name: "Dashboard Domain" });
    expect(await within(panel).findByText(/203\.0\.113\.7/)).toBeInTheDocument();

    await user.type(within(panel).getByRole("textbox", { name: "Hostname" }), "dash.example.com");
    await user.click(within(panel).getByRole("button", { name: "Set" }));

    expect(
      await within(panel).findByRole("link", { name: "dash.example.com" }),
    ).toBeInTheDocument();
    const put = calls.find((c) => c.method === "PUT" && c.path === "/api/v1/dashboard-domain");
    expect(await put?.request.clone().json()).toEqual({ hostname: "dash.example.com" });
  });

  it("asks before removing the hostname the browser is on, naming where the Dashboard stays", async () => {
    const { user, calls } = renderApp("/settings", {
      api: {
        ...settingsApi,
        "GET /api/v1/dashboard-domain": () => json<DashboardDomain>(domainOf("localhost")),
        "DELETE /api/v1/dashboard-domain": () => json<DashboardDomain>(domainOf("")),
      },
    });
    const panel = await screen.findByRole("region", { name: "Dashboard Domain" });
    await user.click(await within(panel).findByRole("button", { name: "Remove" }));

    const dialog = await screen.findByRole("dialog", { name: "Remove localhost?" });
    expect(dialog).toHaveTextContent("https://203.0.113.7:8443");
    expect(removals(calls)).toHaveLength(0);
    await user.click(within(dialog).getByRole("button", { name: "Remove" }));
    expect(await within(panel).findByText("No Dashboard Domain is set.")).toBeInTheDocument();
    expect(removals(calls)).toHaveLength(1);
  });

  it("removes a hostname the browser isn't on without asking", async () => {
    const { user, calls } = renderApp("/settings", {
      api: {
        ...settingsApi,
        "GET /api/v1/dashboard-domain": () => json<DashboardDomain>(domainOf("dash.example.com")),
        "DELETE /api/v1/dashboard-domain": () => json<DashboardDomain>(domainOf("")),
      },
    });
    const panel = await screen.findByRole("region", { name: "Dashboard Domain" });
    await user.click(await within(panel).findByRole("button", { name: "Remove" }));

    expect(await within(panel).findByText("No Dashboard Domain is set.")).toBeInTheDocument();
    expect(removals(calls)).toHaveLength(1);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});
