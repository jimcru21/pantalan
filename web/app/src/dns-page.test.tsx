import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { CloudflareConnection } from "@/api/generated/httpapi";
import { anAppListItem, appsListApi } from "@/test/app-fixtures";
import { aDomain } from "@/test/fixtures";
import { json } from "@/test/network";
import { anAppNode, overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const shop = anAppListItem({
  id: "app7",
  name: "Shop",
  domains: [
    aDomain({ hostname: "shop.example.com", dns_record: { status: "managed" } }),
    aDomain({ hostname: "beta.other.net" }),
  ],
});
const blog = anAppListItem({
  id: "app8",
  name: "Blog",
  domains: [
    aDomain({
      hostname: "blog.example.com",
      dns_record: { status: "conflict", conflict: "a CNAME record" },
    }),
  ],
});

describe("the DNS page", () => {
  it("is in the sidebar and lists the DNS records kept through Cloudflare, those needing attention first, beside where they point", async () => {
    const { user } = renderApp("/", {
      api: {
        ...overviewApi(),
        ...appsListApi([shop, blog]),
        "GET /api/v1/nodes": () => json([anAppNode({ public_ip: "203.0.113.7" })]),
        "GET /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({
            connection: {
              account_id: "acc1",
              account_name: "Alice's Account",
              zones: [{ id: "z1", name: "example.com" }],
              missing_permissions: [],
            },
            domains: [],
          }),
      },
    });
    await user.click(await screen.findByRole("link", { name: "DNS" }));

    expect(await screen.findByRole("heading", { level: 1, name: "DNS" })).toBeVisible();
    expect(
      await screen.findByText(/through the Cloudflare Connection to Alice's Account, in 1 zone/),
    ).toBeVisible();
    const rows = within(await screen.findByRole("table", { name: "DNS records" }))
      .getAllByRole("row")
      .slice(1)
      .map((r) =>
        within(r)
          .getAllByRole("cell")
          .map((c) => c.textContent),
      );
    // beta.other.net is set by hand, so it is left out.
    expect(rows).toEqual([
      ["blog.example.com", "Blog", "example.com", "DNS conflict"],
      ["shop.example.com", "Shop", "example.com", "DNS managed"],
    ]);
    expect(screen.getByRole("link", { name: "blog.example.com" })).toHaveAttribute(
      "href",
      "/apps/app8/domains",
    );
    // Beside them: the Public IP of the App Node, from its Project, and each zone's count.
    const aside = within(screen.getByRole("complementary", { name: "Where DNS records point" }));
    expect(await aside.findByText("203.0.113.7")).toBeVisible();
    expect(aside.getByText("example.com").closest("li")).toHaveTextContent("example.com2 Domains");
  });

  it("says DNS records are set by hand with no Cloudflare Connection", async () => {
    renderApp("/dns", {
      api: { ...overviewApi(), ...appsListApi([]), "GET /api/v1/nodes": () => json([anAppNode()]) },
    });

    expect(await screen.findByText(/No Cloudflare Connection/)).toBeVisible();
    expect(await screen.findByText("No Domains yet. An App's Domains tab adds one.")).toBeVisible();
  });
});
