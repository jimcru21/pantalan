import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { CloudflarePermission, ZoneRecord } from "@/api/generated/domain";
import type { CloudflareConnection } from "@/api/generated/httpapi";
import { anAppListItem, appsListApi } from "@/test/app-fixtures";
import { aDomain } from "@/test/fixtures";
import { type Api, json } from "@/test/network";
import { anAppNode, overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const shop = anAppListItem({
  id: "app7",
  name: "Shop",
  domains: [
    aDomain({ hostname: "shop.example.com", dns_record: { status: "managed" } }),
    aDomain({ hostname: "beta.other.net" }),
    aDomain({ hostname: "legacy.elsewhere.io" }),
  ],
});
const blog = anAppListItem({
  id: "app8",
  name: "Blog",
  domains: [
    aDomain({
      hostname: "blog.example.com",
      dns_record: { status: "conflict", conflict: "a CNAME record pointing at blogs.example.net" },
    }),
  ],
});

const connection = (missing: CloudflarePermission[] = []) =>
  json<CloudflareConnection>({
    connection: {
      account_id: "acc1",
      account_name: "Alice's Account",
      zones: [
        { id: "z3", name: "quiet.org" },
        { id: "z2", name: "other.net" },
        { id: "z1", name: "example.com" },
      ],
      missing_permissions: missing,
    },
    domains: [],
  });

const kept: ZoneRecord = {
  id: "a1",
  type: "A",
  name: "shop.example.com",
  content: "203.0.113.7",
  ttl: 1,
  priority: 0,
  proxied: false,
  kept: true,
  editable: true,
};
const mx: ZoneRecord = {
  id: "mx1",
  type: "MX",
  name: "example.com",
  content: "mail.example.com",
  ttl: 3600,
  priority: 10,
  proxied: false,
  kept: false,
  editable: true,
};
const ns: ZoneRecord = {
  id: "ns1",
  type: "NS",
  name: "example.com",
  content: "ada.ns.cloudflare.com",
  ttl: 86400,
  priority: 0,
  proxied: false,
  kept: false,
  editable: false,
};

function dnsApi(extra: Api = {}): Api {
  return {
    ...overviewApi(),
    ...appsListApi([shop, blog]),
    "GET /api/v1/nodes": () => json([anAppNode({ public_ip: "203.0.113.7" })]),
    "GET /api/v1/cloudflare-connection": () => connection(),
    ...extra,
  };
}

const cells = (table: HTMLElement) =>
  within(table)
    .getAllByRole("row")
    .slice(1)
    .map((r) =>
      within(r)
        .getAllByRole("cell")
        .map((c) => c.textContent),
    );

/** Opens the Zone example.com, whose records are `records`. */
async function openExampleCom(records: ZoneRecord[], extra: Api = {}) {
  const r = renderApp("/dns", {
    api: dnsApi({ "GET /api/v1/zones/example.com/records": () => json(records), ...extra }),
  });
  await r.user.click(await screen.findByRole("button", { name: /^example\.com/ }));
  const dialog = await screen.findByRole("dialog", { name: "example.com" });
  return { ...r, dialog: within(dialog) };
}

describe("the DNS page", () => {
  it("is in the sidebar, and shows what needs attention, the Zones by use and the Domains set by hand", async () => {
    const { user } = renderApp("/", { api: dnsApi() });
    await user.click(await screen.findByRole("link", { name: "DNS" }));

    expect(await screen.findByRole("heading", { level: 1, name: "DNS" })).toBeVisible();
    expect(await screen.findByText("3 Zones · 1 Domain kept · 1 need attention")).toBeVisible();
    expect(cells(await screen.findByRole("table", { name: "Domains needing attention" }))).toEqual([
      [
        "blog.example.com",
        "Blog",
        "DNS conflictIt already has a CNAME record pointing at blogs.example.net.",
        "Replace it",
      ],
    ]);
    const zones = within(screen.getByRole("region", { name: "Zones" }));
    expect(zones.getAllByRole("button").map((b) => b.textContent)).toEqual([
      "example.com1 need attention2 Domains",
      "other.net1 Domain",
      "quiet.orgNo Domains",
    ]);
    // beta.other.net is in a Zone, so Pantalan can keep it again; legacy.elsewhere.io isn't.
    expect(cells(screen.getByRole("table", { name: "Domains set by hand" }))).toEqual([
      ["beta.other.net", "Shop", "203.0.113.7", "Let Pantalan keep it"],
      ["legacy.elsewhere.io", "Shop", "203.0.113.7", ""],
    ]);
    expect(screen.getByRole("link", { name: "blog.example.com" })).toHaveAttribute(
      "href",
      "/apps/app8/domains",
    );
  });

  it("shows DNS guidance for the Serving Node, not the Project's legacy Node", async () => {
    renderApp("/dns", {
      api: dnsApi({
        ...appsListApi([{ ...shop, node_id: "assigned", serving_node_id: "serving" }]),
        "GET /api/v1/nodes": () =>
          json([
            anAppNode({ public_ip: "203.0.113.7" }),
            anAppNode({ id: "assigned", public_ip: "203.0.113.8" }),
            anAppNode({ id: "serving", public_ip: "203.0.113.9" }),
          ]),
      }),
    });

    const table = await screen.findByRole("table", { name: "Domains set by hand" });
    expect(await within(table).findAllByText("203.0.113.9")).toHaveLength(2);
  });

  it("opens a Zone's records, read from Cloudflare, with the Domain each is for", async () => {
    const { dialog } = await openExampleCom([kept, ns, mx]);

    const table = await dialog.findByRole("table", { name: "DNS records of example.com" });
    expect(cells(table)).toEqual([
      ["MX", "example.com", "10 mail.example.com", "1 hour", "", "", "EditDelete"],
      ["NS", "example.com", "ada.ns.cloudflare.com", "1 day", "", "", "Change it in Cloudflare"],
      ["A", "shop.example.com", "203.0.113.7", "Auto", "DNS only", "ShopDNS kept", "EditDelete"],
    ]);
    expect(dialog.getByText(/^3 records, read from Cloudflare at/)).toBeVisible();
  });

  it("warns that changing the record Pantalan keeps sets the Domain by hand, and saves it", async () => {
    const { user, dialog, calls } = await openExampleCom([kept], {
      "PUT /api/v1/zones/example.com/records/a1": () =>
        json<ZoneRecord>({ ...kept, content: "198.51.100.9", kept: false }),
    });
    await user.click(
      await dialog.findByRole("button", { name: "Edit the A record shop.example.com" }),
    );

    expect(dialog.getByText(/Saving a change sets its DNS record by hand/)).toBeVisible();
    const address = dialog.getByLabelText("IPv4 address");
    await user.clear(address);
    await user.type(address, "198.51.100.9");
    await user.click(dialog.getByRole("button", { name: "Save record" }));

    expect(await dialog.findByText("Saved the A record shop.example.com.")).toBeInTheDocument();
    const put = calls.find((c) => c.method === "PUT");
    expect(await put?.request.json()).toEqual({
      type: "A",
      name: "shop.example.com",
      content: "198.51.100.9",
      ttl: 1,
      priority: 0,
      proxied: false,
    });
    expect(
      dialog.getByRole("button", { name: "Edit the A record shop.example.com" }),
    ).toHaveFocus();
  });

  it("adds a record, showing what Cloudflare refused beside its field", async () => {
    let tries = 0;
    const { user, dialog } = await openExampleCom([], {
      "POST /api/v1/zones/example.com/records": () =>
        ++tries === 1
          ? json(
              { error: "Cloudflare refused the record: bad target", field: "content" },
              { status: 400 },
            )
          : json<ZoneRecord>(mx, { status: 201 }),
    });
    expect(await dialog.findByText("No records yet.")).toBeVisible();
    await user.click(dialog.getByRole("button", { name: "Add record" }));
    await user.selectOptions(dialog.getByLabelText("Type"), "MX");
    await user.type(dialog.getByLabelText("Mail server"), "mail.example.com");
    await user.click(dialog.getByRole("button", { name: "Add record" }));

    expect(await dialog.findByText("Cloudflare refused the record: bad target")).toBeVisible();
    expect(dialog.getByLabelText("Mail server")).toHaveValue("mail.example.com");
    await user.click(dialog.getByRole("button", { name: "Add record" }));
    expect(await dialog.findByText("Added the MX record example.com.")).toBeInTheDocument();
  });

  it("confirms a delete, and Escape from it goes back to the records", async () => {
    const { user, dialog, calls } = await openExampleCom([mx], {
      "DELETE /api/v1/zones/example.com/records/mx1": () => new Response(null, { status: 204 }),
    });
    await user.click(
      await dialog.findByRole("button", { name: "Delete the MX record example.com" }),
    );
    expect(
      dialog.getByText(
        "Cloudflare stops answering it at once. Pantalan keeps no copy to bring it back.",
      ),
    ).toBeVisible();
    await user.keyboard("{Escape}");
    expect(dialog.getByRole("table", { name: "DNS records of example.com" })).toBeVisible();

    await user.click(dialog.getByRole("button", { name: "Delete the MX record example.com" }));
    await user.click(dialog.getByRole("button", { name: "Delete record" }));

    expect(await dialog.findByText("Deleted the MX record example.com.")).toBeInTheDocument();
    expect(calls.some((c) => c.method === "DELETE")).toBe(true);
  });

  it("shows no records, rather than old ones, while Cloudflare can't be reached", async () => {
    const { dialog } = await openExampleCom([], {
      "GET /api/v1/zones/example.com/records": () =>
        json({ error: "cloudflare: 503 Service Unavailable" }, { status: 502 }),
    });

    expect(await dialog.findByRole("alert")).toHaveTextContent(/Cloudflare can't be reached/);
    expect(dialog.queryByRole("table")).toBeNull();
    expect(dialog.getByRole("button", { name: "Add record" })).toBeDisabled();
  });

  it("offers a Cloudflare Connection when there is none", async () => {
    renderApp("/dns", {
      api: { ...overviewApi(), ...appsListApi([]), "GET /api/v1/nodes": () => json([anAppNode()]) },
    });

    expect(await screen.findByText(/No Cloudflare Connection/)).toBeVisible();
    expect(screen.getByRole("link", { name: "Set up a Cloudflare Connection" })).toHaveAttribute(
      "href",
      "/settings#cloudflare",
    );
    expect(await screen.findByText("No Domains yet. An App's Domains tab adds one.")).toBeVisible();
  });
});
