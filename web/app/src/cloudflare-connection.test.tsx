import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { CloudflareConnection as Checked } from "@/api/generated/domain";
import type {
  CloudflareConnection,
  ErrorResponse,
  NotificationWebhook,
} from "@/api/generated/httpapi";
import { json, type ApiCall } from "@/test/network";
import { renderApp } from "@/test/render";

function aliceToken(missing: string[] = []): Checked {
  return {
    account_id: "acc1",
    account_name: "Alice's Account",
    zones: [
      { id: "z1", name: "example.com" },
      { id: "z2", name: "example.org" },
    ],
    missing_permissions: missing,
  };
}

// The rest of the Settings page.
const settingsApi = {
  "GET /api/v1/notifications/webhook": () => json<NotificationWebhook>({ host: "" }),
};

const sent = (calls: ApiCall[], method: string, path: string) =>
  calls
    .find((c) => c.method === method && c.path === path)
    ?.request.clone()
    .json();

describe("the Cloudflare Connection panel", () => {
  it("shows the saved Connection's account, zones and missing permissions", async () => {
    renderApp("/settings/network", {
      api: {
        ...settingsApi,
        "GET /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({
            connection: aliceToken(["SSL and Certificates Edit"]),
            domains: [],
          }),
      },
    });
    const panel = await screen.findByRole("region", { name: "Cloudflare Connection" });

    expect(await within(panel).findByText("Alice's Account")).toBeInTheDocument();
    expect(within(panel).getByText("example.com")).toBeInTheDocument();
    expect(within(panel).getByText("example.org")).toBeInTheDocument();
    expect(within(panel).getByText("Missing SSL and Certificates Edit")).toBeInTheDocument();
  });

  it("lists each zone, opening to the Domains in it", async () => {
    const { user } = renderApp("/settings/network", {
      api: {
        ...settingsApi,
        "GET /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({
            connection: aliceToken(),
            domains: ["blog.example.com", "shop.example.com"],
          }),
      },
    });
    const panel = await screen.findByRole("region", { name: "Cloudflare Connection" });

    const com = (await within(panel).findByText("example.com")).closest("details")!;
    const org = within(panel).getByText("example.org").closest("details")!;
    expect(com).toHaveTextContent("2 Domains");
    expect(org).toHaveTextContent("0 Domains");
    await user.click(within(com).getByText("example.com"));
    expect(com).toHaveAttribute("open");
    expect(within(com).getByText("blog.example.com")).toBeVisible();
    expect(within(org).getByText("No Domain in this zone yet.")).toBeInTheDocument();
  });

  it("says how to make a token, and what it needs, when none is set up", async () => {
    renderApp("/settings/network", {
      api: {
        ...settingsApi,
        "GET /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({ connection: null, domains: [] }),
      },
    });
    const panel = await screen.findByRole("region", { name: "Cloudflare Connection" });

    await within(panel).findByLabelText("API token");
    const steps = within(within(panel).getAllByRole("list")[0]!).getAllByRole("listitem");
    expect(steps[0]).toHaveTextContent("DNS Edit: Keeps the DNS records of Domains. Required.");
    expect(within(panel).getAllByRole("list")[0]).toHaveTextContent(
      "Zone Settings Edit: Sets a zone's SSL mode to Full (strict) for Cloudflare Origin CA.",
    );
  });

  it("checks a pasted token, shows what it sees, and saves it", async () => {
    let saved: Checked | null = null;
    const { user, calls } = renderApp("/settings/network", {
      api: {
        ...settingsApi,
        "GET /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({ connection: saved, domains: [] }),
        "POST /api/v1/cloudflare-connection/check": () =>
          json<Checked>(aliceToken(["Zone Settings Edit"])),
        "PUT /api/v1/cloudflare-connection": () => {
          saved = aliceToken(["Zone Settings Edit"]);
          return json<CloudflareConnection>({ connection: saved, domains: [] });
        },
      },
    });
    const panel = await screen.findByRole("region", { name: "Cloudflare Connection" });
    expect(
      await within(panel).findByRole("link", { name: "Make an API token in Cloudflare" }),
    ).toBeInTheDocument();

    await user.click(within(panel).getByLabelText("API token"));
    await user.paste("cf-token");

    expect(await within(panel).findByText("example.org")).toBeInTheDocument();
    expect(
      within(panel).getByText(
        "Zone Settings Edit: Pantalan can't set a zone's SSL mode to Full (strict) for Cloudflare Origin CA, nor check it.",
      ),
    ).toBeInTheDocument();
    expect(await sent(calls, "POST", "/api/v1/cloudflare-connection/check")).toEqual({
      token: "cf-token",
    });

    await user.click(within(panel).getByRole("button", { name: "Save token" }));

    expect(await within(panel).findByRole("button", { name: "Replace token" })).toBeInTheDocument();
    expect(await sent(calls, "PUT", "/api/v1/cloudflare-connection")).toEqual({
      token: "cf-token",
    });
  });

  it("shows a refused token beside its field", async () => {
    const refusal = "The token lacks DNS Edit: give it Zone, DNS, Edit in Cloudflare.";
    const { user } = renderApp("/settings/network", {
      api: {
        ...settingsApi,
        "GET /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({ connection: null, domains: [] }),
        "POST /api/v1/cloudflare-connection/check": () => json<Checked>(aliceToken(["DNS Edit"])),
        "PUT /api/v1/cloudflare-connection": () =>
          json<ErrorResponse>({ error: refusal, field: "token" }, { status: 400 }),
      },
    });
    const panel = await screen.findByRole("region", { name: "Cloudflare Connection" });

    await user.click(await within(panel).findByLabelText("API token"));
    await user.paste("dns-read-only");
    await user.click(within(panel).getByRole("button", { name: "Save token" }));

    expect(await within(panel).findByText(refusal)).toBeInTheDocument();
    expect(within(panel).getByLabelText("API token")).toHaveAttribute("aria-invalid", "true");
  });

  it("keeps the zone list on a failed refresh and updates it on retry", async () => {
    let unavailable = true;
    const { user, calls } = renderApp("/settings/network", {
      api: {
        ...settingsApi,
        "GET /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({
            connection: { ...aliceToken(), zones: [{ id: "z1", name: "example.com" }] },
            domains: [],
          }),
        "POST /api/v1/cloudflare-connection/refresh": () =>
          unavailable
            ? json<ErrorResponse>({ error: "Cloudflare unavailable" }, { status: 502 })
            : json<CloudflareConnection>({ connection: aliceToken(), domains: [] }),
      },
    });
    const panel = within(await screen.findByRole("region", { name: "Cloudflare Connection" }));
    const refresh = await panel.findByRole("button", { name: "Refresh zones" });

    await user.click(refresh);
    expect(await panel.findByText(/Cloudflare unavailable/)).toBeVisible();
    expect(panel.getByText("example.com")).toBeVisible();
    expect(panel.queryByText("example.org")).not.toBeInTheDocument();

    unavailable = false;
    await user.click(refresh);
    expect(await panel.findByText("example.org")).toBeVisible();
    expect(panel.getByText("Zones refreshed.")).toBeVisible();
    expect(panel.queryByText(/Cloudflare unavailable/)).not.toBeInTheDocument();
    const refreshCall = calls.find((c) => c.path === "/api/v1/cloudflare-connection/refresh");
    expect(refreshCall?.request.body).toBeNull();
  });

  it("replaces the token", async () => {
    const { user, calls } = renderApp("/settings/network", {
      api: {
        ...settingsApi,
        "GET /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({
            connection: aliceToken(["SSL and Certificates Edit"]),
            domains: [],
          }),
        "POST /api/v1/cloudflare-connection/check": () => json<Checked>(aliceToken()),
        "PUT /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({ connection: aliceToken(), domains: [] }),
      },
    });
    const panel = await screen.findByRole("region", { name: "Cloudflare Connection" });

    await user.click(await within(panel).findByRole("button", { name: "Replace token" }));
    await user.click(within(panel).getByLabelText("New API token"));
    await user.paste("wider-token");
    await user.click(within(panel).getByRole("button", { name: "Save token" }));

    expect(await within(panel).findByRole("button", { name: "Replace token" })).toBeInTheDocument();
    expect(within(panel).queryByText(/^Missing /)).not.toBeInTheDocument();
    expect(await sent(calls, "PUT", "/api/v1/cloudflare-connection")).toEqual({
      token: "wider-token",
    });
  });

  it("asks before removing the Connection", async () => {
    let connection: Checked | null = aliceToken();
    const { user, calls } = renderApp("/settings/network", {
      api: {
        ...settingsApi,
        "GET /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({ connection, domains: [] }),
        "DELETE /api/v1/cloudflare-connection": () => {
          connection = null;
          return json<CloudflareConnection>({ connection, domains: [] });
        },
      },
    });
    const panel = await screen.findByRole("region", { name: "Cloudflare Connection" });

    await user.click(
      await within(panel).findByRole("button", { name: "Remove Cloudflare Connection" }),
    );
    const dialog = await screen.findByRole("dialog", { name: "Remove the Cloudflare Connection?" });
    expect(calls.filter((c) => c.method === "DELETE")).toHaveLength(0);
    await user.click(within(dialog).getByRole("button", { name: "Remove Connection" }));

    expect(
      await within(panel).findByRole("link", { name: "Make an API token in Cloudflare" }),
    ).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "DELETE")).toHaveLength(1);
  });

  it("lists the Domains that depend on the Connection when asked to remove it", async () => {
    const { user } = renderApp("/settings/network", {
      api: {
        ...settingsApi,
        "GET /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({
            connection: aliceToken(),
            domains: ["blog.example.com", "shop.example.com"],
          }),
      },
    });
    const panel = await screen.findByRole("region", { name: "Cloudflare Connection" });

    await user.click(
      await within(panel).findByRole("button", { name: "Remove Cloudflare Connection" }),
    );
    const dialog = await screen.findByRole("dialog", { name: "Remove the Cloudflare Connection?" });

    const listed = within(within(dialog).getByRole("list")).getAllByRole("listitem");
    expect(listed.map((li) => li.textContent)).toEqual(["blog.example.com", "shop.example.com"]);
  });
});
