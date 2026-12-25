import { focusManager } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type {
  App,
  AddDomainRequest,
  CloudflareConnection,
  ErrorResponse,
  Node,
  UpdateDomainRequest,
} from "@/api/generated/httpapi";
import { anAppListItem, appPageApi } from "@/test/app-fixtures";
import { aDeployment, aDomain, anApp, aProject } from "@/test/fixtures";
import { json, type Api, type ApiCall } from "@/test/network";
import { aNode } from "@/test/node-fixtures";
import { formatUTCDate, formatUTCDateTime } from "@/lib/format";
import { projectPageApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

type User = ReturnType<typeof renderApp>["user"];

// A Domain's change waits for its row's Save; press it, and wait until it's saved.
async function saveRow(user: User, hostname: string) {
  const strip = screen.getByRole("group", { name: `Unsaved change to ${hostname}` });
  await user.click(within(strip).getByRole("button", { name: "Save" }));
}
const saved = (hostname: string) => screen.findByText(`Saved: ${hostname}`);

const shop = aDomain({ hostname: "shop.example.com", created_at: "2026-11-01T09:00:00Z" });
const www = aDomain({ hostname: "www.shop.example.com", created_at: "2026-11-02T09:00:00Z" });
const app = anApp({
  id: "app7",
  name: "shop",
  internal_name: "shop-internal",
  domains: [shop, www],
});

describe("an App's Domains tab", () => {
  it("sits between Logs and Settings, at its own address, with a count", async () => {
    const { user } = renderApp("/apps/app7", { api: appPageApi(app) });
    const tabs = within(await screen.findByRole("navigation", { name: "App" }, { timeout: 3000 }));
    const names = tabs.getAllByRole("link").map((l) => l.textContent?.replace(/[\s\d]+$/, ""));
    expect(names.indexOf("Domains")).toBeGreaterThan(names.indexOf("Logs"));
    expect(names.indexOf("Domains")).toBeLessThan(names.indexOf("Settings"));

    await user.click(await tabs.findByRole("link", { name: "Domains 2" }));

    expect(window.location.pathname).toBe("/apps/app7/domains");
    expect(await screen.findByRole("region", { name: "Domains" })).toBeInTheDocument();
  });

  it("lists the Domains oldest first, with a DNS hint", async () => {
    renderApp("/apps/app7/domains", { api: appPageApi(app) });

    const panel = await screen.findByRole("region", { name: "Domains" });
    const rows = within(panel).getAllByRole("listitem");
    expect(rows.map((r) => within(r).getByRole("link").textContent)).toEqual([
      "shop.example.com",
      "www.shop.example.com",
    ]);
    expect(within(rows[0]!).getByRole("link")).toHaveAttribute("href", "http://shop.example.com");
    expect(panel).toHaveTextContent(/A record/);
    expect(panel).not.toHaveTextContent(/private/i);
  });

  it("says an App with no Domain is private, reached by its Internal name", async () => {
    renderApp("/apps/app7/domains", { api: appPageApi({ ...app, domains: [] }) });

    const panel = await screen.findByRole("region", { name: "Domains" });
    expect(panel).toHaveTextContent(/private/i);
    expect(panel).toHaveTextContent("shop-internal");
    expect(within(panel).queryByRole("list")).not.toBeInTheDocument();
  });

  it("adds a Domain", async () => {
    const added = aDomain({ hostname: "shop.example.net", created_at: "2026-11-03T09:00:00Z" });
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        "POST /api/v1/apps/app7/domains": () =>
          json<App>({ ...app, domains: [shop, www, added] }, { status: 201 }),
      },
    });
    const panel = await screen.findByRole("region", { name: "Domains" });
    const p = within(panel);

    await user.type(p.getByLabelText("Hostname"), "Shop.Example.net");
    await user.click(p.getByRole("button", { name: "Add Domain" }));

    expect(await p.findByRole("link", { name: "shop.example.net" })).toBeInTheDocument();
    expect(p.getByLabelText("Hostname")).toHaveValue("");
    const post = calls.find((c) => c.method === "POST" && c.path === "/api/v1/apps/app7/domains");
    expect(await post?.request.json()).toEqual({
      hostname: "Shop.Example.net",
      certificate_authority: "letsencrypt",
    } satisfies AddDomainRequest);
  });

  it("returns focus to the hostname after a delayed rejection, keeping what was typed", async () => {
    const rejected = Promise.withResolvers<Response>();
    const { user } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        "POST /api/v1/apps/app7/domains": () => rejected.promise,
      },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));
    const hostname = p.getByLabelText("Hostname");
    const add = p.getByRole("button", { name: "Add Domain" });

    await user.type(hostname, "blog.example.com");
    await user.click(add);
    await waitFor(() => expect(add).toBeDisabled());
    rejected.resolve(
      json<ErrorResponse>(
        { error: "domain blog.example.com is used by app blog", field: "hostname" },
        { status: 409 },
      ),
    );

    expect(await p.findByText("domain blog.example.com is used by app blog")).toBeVisible();
    expect(hostname).toHaveAttribute("aria-invalid", "true");
    expect(hostname).toHaveAccessibleDescription(/used by app blog/);
    expect(hostname).toHaveFocus();
    expect(hostname).toHaveValue("blog.example.com");
  });

  describe("removing a Domain", () => {
    const removeApi = (remove: Api[string]): Api => ({
      ...appPageApi(app),
      "DELETE /api/v1/apps/app7/domains/shop.example.com": remove,
    });
    const deletes = (calls: ApiCall[]) => calls.filter((c) => c.method === "DELETE");

    async function openDialog(user: ReturnType<typeof renderApp>["user"]) {
      const p = within(await screen.findByRole("region", { name: "Domains" }));
      await user.click(p.getByRole("button", { name: "Remove shop.example.com" }));
      return screen.getByRole("dialog", { name: "Remove shop.example.com?" });
    }

    it("asks first, naming the Domain, then removes it", async () => {
      const { user, calls } = renderApp("/apps/app7/domains", {
        api: removeApi(() => json<App>({ ...app, domains: [www] })),
      });

      const dialog = await openDialog(user);
      expect(dialog).toHaveAccessibleDescription(/stops answering for shop\.example\.com/);
      expect(deletes(calls)).toEqual([]);

      await user.click(within(dialog).getByRole("button", { name: "Remove Domain" }));

      expect(await screen.findByRole("link", { name: "Domains 1" })).toBeInTheDocument();
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      const list = within(screen.getByRole("region", { name: "Domains" }));
      expect(list.queryByRole("link", { name: "shop.example.com" })).not.toBeInTheDocument();
      expect(deletes(calls).map((c) => c.path)).toEqual([
        "/api/v1/apps/app7/domains/shop.example.com",
      ]);
    });

    it("keeps the Domain when cancelled or dismissed with Escape", async () => {
      const { user, calls } = renderApp("/apps/app7/domains", {
        api: removeApi(() => json<App>({ ...app, domains: [www] })),
      });

      const dialog = await openDialog(user);
      await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
      expect(dialog).not.toHaveAttribute("open");

      await openDialog(user);
      await user.keyboard("{Escape}");
      expect(dialog).not.toHaveAttribute("open");

      expect(deletes(calls)).toEqual([]);
      const list = within(screen.getByRole("region", { name: "Domains" }));
      expect(list.getByRole("link", { name: "shop.example.com" })).toBeInTheDocument();
    });

    it("shows the removal in flight and refuses a second press", async () => {
      let answer!: (r: Response) => void;
      const { user, calls } = renderApp("/apps/app7/domains", {
        api: removeApi(() => new Promise<Response>((resolve) => (answer = resolve))),
      });
      const dialog = within(await openDialog(user));

      await user.click(dialog.getByRole("button", { name: "Remove Domain" }));
      const pending = dialog.getByRole("button", { name: /Removing…/ });
      expect(within(pending).getByRole("img", { name: "In progress" })).toBeInTheDocument();
      expect(pending).toBeDisabled();
      await user.click(pending);
      expect(deletes(calls)).toHaveLength(1);

      answer(json<App>({ ...app, domains: [www] }));
      expect(await screen.findByRole("link", { name: "Domains 1" })).toBeInTheDocument();
    });

    it("shows a refusal in the dialog, which stays open", async () => {
      const { user } = renderApp("/apps/app7/domains", {
        api: removeApi(() =>
          json<ErrorResponse>({ error: "the proxy is reloading" }, { status: 503 }),
        ),
      });
      const dialog = await openDialog(user);

      await user.click(within(dialog).getByRole("button", { name: "Remove Domain" }));

      expect(
        await within(dialog).findByText(
          /Couldn't remove shop\.example\.com: the proxy is reloading/,
        ),
      ).toBeVisible();
      expect(dialog).toHaveAttribute("open");
    });
  });
});

describe("an App's redirects", () => {
  const old = aDomain({
    hostname: "old.shop.example.com",
    redirect_to: "shop.example.com",
    created_at: "2026-11-03T09:00:00Z",
  });
  const withRedirect = { ...app, domains: [shop, www, old] };
  const choice = (hostname: string) =>
    within(screen.getByRole("region", { name: "Domains" })).getByRole("combobox", {
      name: `${hostname}: serve or redirect`,
    });
  const optionsOf = (select: HTMLElement) =>
    within(select)
      .getAllByRole("option")
      .map((o) => o.textContent);

  it("offers serve or redirect per Domain, with only the App's serving Domains as targets", async () => {
    renderApp("/apps/app7/domains", { api: appPageApi(withRedirect) });
    await screen.findByRole("region", { name: "Domains" });

    expect(choice("www.shop.example.com")).toHaveDisplayValue("Serves");
    expect(optionsOf(choice("www.shop.example.com"))).toEqual([
      "Serves",
      "Redirects to shop.example.com",
    ]);
    expect(choice("old.shop.example.com")).toHaveDisplayValue("Redirects to shop.example.com");
    expect(optionsOf(choice("old.shop.example.com"))).toEqual([
      "Serves",
      "Redirects to shop.example.com",
      "Redirects to www.shop.example.com",
    ]);
  });

  it("switches a Domain to redirect, and back to serve", async () => {
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(withRedirect),
        "PATCH /api/v1/apps/app7/domains/www.shop.example.com": async (request) => {
          const { redirect_to } = (await request.clone().json()) as UpdateDomainRequest;
          return json<App>({
            ...withRedirect,
            domains: [shop, { ...www, redirect_to: redirect_to || undefined }, old],
          });
        },
      },
    });
    await screen.findByRole("region", { name: "Domains" });

    await user.selectOptions(choice("www.shop.example.com"), "Redirects to shop.example.com");
    expect(
      screen.getByRole("group", { name: "Unsaved change to www.shop.example.com" }),
    ).toHaveTextContent("It answers with a 308 to shop.example.com.");
    await saveRow(user, "www.shop.example.com");
    await saved("www.shop.example.com");
    expect(choice("www.shop.example.com")).toHaveDisplayValue("Redirects to shop.example.com");
    await user.selectOptions(choice("www.shop.example.com"), "Serves");
    await saveRow(user, "www.shop.example.com");
    await saved("www.shop.example.com");
    expect(choice("www.shop.example.com")).toHaveDisplayValue("Serves");

    const bodies = await Promise.all(
      calls.filter((c) => c.method === "PATCH").map((c) => c.request.json()),
    );
    expect(bodies).toEqual([
      { redirect_to: "shop.example.com" },
      { redirect_to: "" },
    ] satisfies UpdateDomainRequest[]);
  });

  it("shows why a change was refused", async () => {
    const { user } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(withRedirect),
        "PATCH /api/v1/apps/app7/domains/shop.example.com": () =>
          json<ErrorResponse>(
            {
              error:
                "old.shop.example.com redirects to shop.example.com: change that redirect first",
              field: "redirect_to",
            },
            { status: 409 },
          ),
      },
    });
    await screen.findByRole("region", { name: "Domains" });

    await user.selectOptions(choice("shop.example.com"), "Redirects to www.shop.example.com");
    await saveRow(user, "shop.example.com");

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "old.shop.example.com redirects to shop.example.com: change that redirect first",
    );
    // The draft stays, to fix or drop.
    expect(choice("shop.example.com")).toHaveDisplayValue("Redirects to www.shop.example.com");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(choice("shop.example.com")).toHaveDisplayValue("Serves");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("adds a redirect, choosing its target from the serving Domains", async () => {
    const added = aDomain({
      hostname: "shop.example.net",
      redirect_to: "www.shop.example.com",
      created_at: "2026-11-04T09:00:00Z",
    });
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(withRedirect),
        "POST /api/v1/apps/app7/domains": () =>
          json<App>({ ...withRedirect, domains: [shop, www, old, added] }, { status: 201 }),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));
    const mode = p.getByLabelText("Serve or redirect");
    expect(optionsOf(mode)).toEqual([
      "Serve the App",
      "Redirect to shop.example.com",
      "Redirect to www.shop.example.com",
    ]);

    await user.type(p.getByLabelText("Hostname"), "shop.example.net");
    await user.selectOptions(mode, "Redirect to www.shop.example.com");
    await user.click(p.getByRole("button", { name: "Add Domain" }));

    expect(await p.findByRole("link", { name: "shop.example.net" })).toBeInTheDocument();
    expect(mode).toHaveDisplayValue("Serve the App");
    const post = calls.find((c) => c.method === "POST" && c.path === "/api/v1/apps/app7/domains");
    expect(await post?.request.json()).toEqual({
      hostname: "shop.example.net",
      redirect_to: "www.shop.example.com",
      certificate_authority: "letsencrypt",
    } satisfies AddDomainRequest);
  });

  it("in the header, links the oldest serving Domain and counts only serving ones", async () => {
    const first = { ...old, created_at: "2026-10-01T09:00:00Z" };
    renderApp("/apps/app7", {
      api: appPageApi({ ...app, domains: [first, shop] }, [aDeployment({ app_id: "app7" })]),
    });

    const header = await screen.findByRole("region", { name: "Live Deployment" });
    expect(within(header).getByRole("link", { name: "shop.example.com" })).toBeInTheDocument();
    expect(header).not.toHaveTextContent("+");
  });
});

// The Public IP of the App's App Node decides whether a test domain is
// offered and what the DNS hint names.
const onAppNode = { ...app, public_ip: "198.51.100.7" };

describe("Use a test domain", () => {
  it("with a Public IP, adds <internal-name>.<public-ip>.sslip.io", async () => {
    const test = aDomain({ hostname: "shop-internal.198.51.100.7.sslip.io" });
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(onAppNode),
        "POST /api/v1/apps/app7/domains": () =>
          json<App>({ ...onAppNode, domains: [shop, www, test] }, { status: 201 }),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));

    await user.click(await p.findByRole("button", { name: "Use a test domain" }));

    expect(
      await p.findByRole("link", { name: "shop-internal.198.51.100.7.sslip.io" }),
    ).toHaveAttribute("href", "http://shop-internal.198.51.100.7.sslip.io");
    const post = calls.find((c) => c.method === "POST" && c.path === "/api/v1/apps/app7/domains");
    expect(await post?.request.json()).toEqual({
      hostname: "shop-internal.198.51.100.7.sslip.io",
      certificate_authority: "letsencrypt-staging",
    } satisfies AddDomainRequest);
  });

  it("with no Public IP, is not offered", async () => {
    renderApp("/apps/app7/domains", { api: appPageApi(app) });

    const p = within(await screen.findByRole("region", { name: "Domains" }));
    expect(p.getByRole("button", { name: "Add Domain" })).toBeInTheDocument();
    expect(p.queryByRole("button", { name: "Use a test domain" })).not.toBeInTheDocument();
  });

  it("shows a refused test domain's error on the Hostname field", async () => {
    const { user } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(onAppNode),
        "POST /api/v1/apps/app7/domains": () =>
          json<ErrorResponse>(
            {
              error: "domain shop-internal.198.51.100.7.sslip.io is already on this app",
              field: "hostname",
            },
            { status: 409 },
          ),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));

    await user.click(await p.findByRole("button", { name: "Use a test domain" }));

    expect(await p.findByText(/is already on this app/)).toBeVisible();
    expect(p.getByLabelText("Hostname")).toHaveAttribute("aria-invalid", "true");
    expect(p.getByLabelText("Hostname")).toHaveAccessibleDescription(/is already on this app/);
  });
});

describe("the Hostname field's DNS hint", () => {
  it("names the Public IP of the App's App Node when it is known", async () => {
    renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(onAppNode),
        "GET /api/v1/node": () => json<Node>(aNode({ public_ip: "203.0.113.9" })),
      },
    });

    const p = within(await screen.findByRole("region", { name: "Domains" }));
    await waitFor(() =>
      expect(p.getByLabelText("Hostname")).toHaveAccessibleDescription(
        /Point its DNS A record at 198\.51\.100\.7, the Public IP of the App Node it runs on\./,
      ),
    );
  });

  it("says the App Node's Public IP when it isn't known", async () => {
    renderApp("/apps/app7/domains", { api: appPageApi(app) });

    const p = within(await screen.findByRole("region", { name: "Domains" }));
    expect(p.getByLabelText("Hostname")).toHaveAccessibleDescription(
      /Point its DNS A record at the Public IP of the App Node it runs on\./,
    );
  });
});

describe("a Domain's DNS record", () => {
  const connection = {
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
  };

  it("is kept by Pantalan, the add form says, for a subdomain of the zone picked after it", async () => {
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        ...connection,
        "POST /api/v1/apps/app7/domains": () => json<App>(app, { status: 201 }),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));
    const zone = await p.findByRole("combobox", { name: "Cloudflare zone" });
    expect(zone).toHaveValue("example.com");

    await user.type(p.getByLabelText("Hostname"), "blog");

    expect(p.getByLabelText("Hostname")).toHaveAccessibleDescription(
      /Pantalan keeps its DNS A record in the Cloudflare zone example\.com\./,
    );
    await user.click(p.getByRole("button", { name: "Add Domain" }));
    await vi.waitFor(() => expect(calls.some((c) => c.method === "POST")).toBe(true));
    expect(await calls.find((c) => c.method === "POST")?.request.json()).toEqual({
      hostname: "blog.example.com",
      certificate_authority: "letsencrypt",
    } satisfies AddDomainRequest);
  });

  it("keeps the hostname typed while Zones were unavailable when they return", async () => {
    let names = ["example.com", "example.net"];
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        "GET /api/v1/cloudflare-connection": () =>
          json<CloudflareConnection>({
            connection: {
              account_id: "acc1",
              account_name: "Alice's Account",
              zones: names.map((name) => ({ id: name, name })),
              missing_permissions: [],
            },
            domains: [],
          }),
        "POST /api/v1/apps/app7/domains": () => json<App>(app, { status: 201 }),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));
    const zone = { name: "Cloudflare zone" };
    const picker = await p.findByRole("combobox", zone);
    const hostname = p.getByRole("textbox", { name: "Hostname" });
    await user.click(picker);
    await user.click(p.getByRole("option", { name: "example.net" }));
    await user.type(hostname, "blog");

    function refresh(next: string[]) {
      names = next;
      act(() => focusManager.setFocused(true));
      act(() => focusManager.setFocused(undefined));
    }
    refresh([]);
    await waitFor(() => expect(p.queryByRole("combobox", zone)).not.toBeInTheDocument());
    expect(hostname).toHaveValue("blog.example.net");
    await user.clear(hostname);
    await user.type(hostname, "vault.example.com");

    refresh(["example.com", "example.net"]);
    expect(await p.findByRole("combobox", zone)).toHaveValue("Another domain");
    expect(hostname).toHaveValue("vault.example.com");
    await user.click(p.getByRole("button", { name: "Add Domain" }));
    await waitFor(() => expect(calls.some((c) => c.method === "POST")).toBe(true));
    expect(await calls.find((c) => c.method === "POST")?.request.json()).toMatchObject({
      hostname: "vault.example.com",
    });
  });

  it("adds www as a serving Domain and @ as a redirect to it in the same zone", async () => {
    let current: App = { ...app, domains: [] };
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(current),
        ...connection,
        "POST /api/v1/apps/app7/domains": async (request) => {
          const { hostname, redirect_to } = (await request.clone().json()) as AddDomainRequest;
          current = {
            ...current,
            domains: [...current.domains, aDomain({ hostname, redirect_to })],
          };
          return json<App>(current, { status: 201 });
        },
      },
    });
    const panel = within(await screen.findByRole("region", { name: "Domains" }));
    await panel.findByRole("combobox", { name: "Cloudflare zone" });
    const hostname = panel.getByLabelText("Hostname");
    const add = panel.getByRole("button", { name: "Add Domain" });

    await user.type(hostname, "www");
    await user.click(add);
    await panel.findByRole("link", { name: "www.example.com" });

    await user.type(hostname, "@");
    await user.selectOptions(panel.getByLabelText("Serve or redirect"), "www.example.com");
    await user.click(add);
    expect(await panel.findByRole("link", { name: "example.com" })).toBeVisible();

    const added = calls.filter((c) => c.method === "POST");
    expect(await Promise.all(added.map((c) => c.request.json()))).toEqual([
      { hostname: "www.example.com", certificate_authority: "letsencrypt" },
      {
        hostname: "example.com",
        redirect_to: "www.example.com",
        certificate_authority: "letsencrypt",
      },
    ] satisfies AddDomainRequest[]);
  });

  it("is the Admin's to set, the add form says, for another domain typed whole", async () => {
    const { user } = renderApp("/apps/app7/domains", {
      api: { ...appPageApi(app), ...connection },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));
    const zone = await p.findByRole("combobox", { name: "Cloudflare zone" });

    await user.click(zone);
    await user.click(p.getByRole("option", { name: "Another domain" }));
    await user.type(p.getByLabelText("Hostname"), "shop.notexample.com");

    expect(p.getByLabelText("Hostname")).toHaveValue("shop.notexample.com");
    expect(p.getByLabelText("Hostname")).toHaveAccessibleDescription(
      /Point its DNS A record at the Public IP of the App Node it runs on\./,
    );
  });

  it("groups the Domains by who keeps their DNS record, those needing attention first", async () => {
    renderApp("/apps/app7/domains", {
      api: appPageApi({
        ...app,
        domains: [
          { ...shop, dns_record: { status: "managed" } },
          { ...www, dns_record: { status: "failed", error: "cloudflare: 503" } },
          aDomain({ hostname: "old.shop.example.com" }),
        ],
      }),
    });
    const panel = await screen.findByRole("region", { name: "Domains" });

    const groups = within(panel).getAllByRole("region");
    expect(groups.map((g) => g.getAttribute("aria-label"))).toEqual([
      "Needs attention",
      "Managed in Cloudflare",
      "Set by hand",
    ]);
    const hosts = (g: HTMLElement) =>
      within(g)
        .getAllByRole("listitem")
        .map((r) => within(r).getByRole("link").textContent);
    expect(hosts(groups[0]!)).toEqual(["www.shop.example.com"]);
    expect(hosts(groups[1]!)).toEqual(["shop.example.com"]);
    expect(hosts(groups[2]!)).toEqual(["old.shop.example.com"]);
  });

  it("shows on each row as managed or manual", async () => {
    renderApp("/apps/app7/domains", {
      api: appPageApi({ ...app, domains: [{ ...shop, dns_record: { status: "managed" } }, www] }),
    });
    const domains = within(await screen.findByRole("region", { name: "Domains" }));
    const [shopRow, wwwRow] = domains.getAllByRole("listitem");

    expect(within(shopRow!).getByText("DNS kept")).toBeVisible();
    expect(within(wwwRow!).getByText("DNS set by hand")).toBeVisible();
  });

  it("shows on its row as failed, with the reason", async () => {
    renderApp("/apps/app7/domains", {
      api: appPageApi({
        ...app,
        domains: [
          {
            ...shop,
            dns_record: { status: "failed", error: "cloudflare: 503 Service Unavailable" },
          },
        ],
      }),
    });
    const row = within(await screen.findByRole("region", { name: "Domains" })).getByRole(
      "listitem",
    );

    expect(within(row).getByText("DNS failed")).toBeVisible();
    expect(row).toHaveTextContent("cloudflare: 503 Service Unavailable");
  });

  // The API refuses an add with a conflict until it is answered.
  const conflicting = (added: App) => ({
    ...appPageApi(app),
    "POST /api/v1/apps/app7/domains": async (r: Request) =>
      "replace_dns_record" in (await r.clone().json())
        ? json<App>(added, { status: 201 })
        : json<ErrorResponse>(
            {
              error: "blog.example.com already has a CNAME record pointing at blogs.example.net.",
              field: "replace_dns_record",
            },
            { status: 409 },
          ),
  });
  const blog = aDomain({ hostname: "blog.example.com", created_at: "2026-11-03T09:00:00Z" });
  const posts = (calls: ApiCall[]) =>
    Promise.all(
      calls
        .filter((c) => c.method === "POST" && c.path === "/api/v1/apps/app7/domains")
        .map((c) => c.request.json()),
    );

  it.each([
    ["Replace it", true, "managed"],
    ["Keep it", false, "manual"],
  ] as const)(
    "with a conflict, is asked about when adding, saying what it points at; %s answers, keeping the picked authority",
    async (answer, replace, status) => {
      const { user, calls } = renderApp("/apps/app7/domains", {
        api: conflicting({
          ...app,
          domains: [shop, www, { ...blog, dns_record: { status } }],
        }),
      });
      const p = within(await screen.findByRole("region", { name: "Domains" }));
      await user.type(p.getByLabelText("Hostname"), "blog.example.com");
      await user.selectOptions(
        p.getByRole("combobox", { name: "Certificate authority" }),
        "Let's Encrypt staging",
      );
      await user.click(p.getByRole("button", { name: "Add Domain" }));

      const dialog = await screen.findByRole("dialog", {
        name: "Replace the DNS record of blog.example.com?",
      });
      expect(dialog).toHaveAccessibleDescription(
        /already has a CNAME record pointing at blogs\.example\.net\./,
      );
      await user.click(within(dialog).getByRole("button", { name: answer }));

      expect(await p.findByRole("link", { name: "blog.example.com" })).toBeInTheDocument();
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(p.queryByRole("alert")).not.toBeInTheDocument();
      expect(await posts(calls)).toEqual([
        { hostname: "blog.example.com", certificate_authority: "letsencrypt-staging" },
        {
          hostname: "blog.example.com",
          certificate_authority: "letsencrypt-staging",
          replace_dns_record: replace,
        },
      ] satisfies AddDomainRequest[]);
    },
  );

  it("with a conflict, is not added when the question is cancelled", async () => {
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: conflicting({ ...app, domains: [shop, www, blog] }),
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));
    await user.type(p.getByLabelText("Hostname"), "blog.example.com");
    await user.click(p.getByRole("button", { name: "Add Domain" }));

    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(await posts(calls)).toHaveLength(1);
    expect(p.getByLabelText("Hostname")).toHaveValue("blog.example.com");
  });

  it("shows a conflict on its row, with what it points at, and replaces it on confirm", async () => {
    const inConflict = {
      ...shop,
      dns_record: { status: "conflict", conflict: "an AAAA record pointing at 2001:db8::1" },
    };
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi({ ...app, domains: [inConflict, www] }),
        "POST /api/v1/apps/app7/domains/shop.example.com/dns-record/replace": () =>
          json<App>({ ...app, domains: [{ ...shop, dns_record: { status: "managed" } }, www] }),
      },
    });
    const domains = within(await screen.findByRole("region", { name: "Domains" }));
    const [shopRow, wwwRow] = domains.getAllByRole("listitem");
    expect(within(shopRow!).getByText("DNS conflict")).toBeVisible();
    expect(shopRow).toHaveTextContent("It already has an AAAA record pointing at 2001:db8::1");
    expect(within(wwwRow!).queryByRole("button", { name: /Replace it/ })).not.toBeInTheDocument();

    await user.click(
      within(shopRow!).getByRole("button", { name: "Replace it: shop.example.com" }),
    );

    // Replaced, it moves to the Domains managed in Cloudflare.
    const managed = within(await domains.findByRole("region", { name: "Managed in Cloudflare" }));
    expect(managed.getByRole("listitem")).toHaveTextContent("DNS kept");
    expect(calls.filter((c) => c.method === "POST")).toHaveLength(1);
  });
});

it("shows the Serving Public IP without claiming Origin CA DNS has switched", async () => {
  renderApp("/apps/app7/domains#dns-target", {
    api: appPageApi({
      ...app,
      public_ip: "203.0.113.21",
      serving_public_ip: "203.0.113.20",
      domains: [
        aDomain({
          hostname: shop.hostname,
          certificate_authority: "cloudflare-origin-ca",
          certificate: { status: "pending" },
          dns_record: { status: "managed" },
        }),
      ],
    }),
  });
  const panel = within(await screen.findByRole("region", { name: "Domains" }));
  const dnsTarget = panel.getByText(/Expected DNS target:/);
  expect(dnsTarget).toHaveTextContent("203.0.113.20");
  expect(dnsTarget).not.toHaveTextContent("203.0.113.21");
  expect(dnsTarget).toHaveFocus();
  expect(panel.getByTitle("The Public IP of the App Node serving this App")).toHaveTextContent(
    "203.0.113.20",
  );
  expect(panel.getByRole("region", { name: "Managed in Cloudflare" })).not.toHaveTextContent(
    "203.0.113.20",
  );
});

describe("a Domain's Cloudflare SSL mode", () => {
  const originCA = (hostname: string, mode?: string) =>
    aDomain({
      hostname,
      certificate_authority: "cloudflare-origin-ca",
      ...(mode && { cloudflare_ssl_mode: mode }),
    });
  const row = (hostname: string) =>
    within(screen.getByRole("region", { name: "Domains" }))
      .getAllByRole("listitem")
      .find((r) => within(r).queryByRole("link", { name: hostname }))!;

  it("warns on an Origin CA row whose zone isn't on Full (strict), naming the mode", async () => {
    renderApp("/apps/app7/domains", {
      api: appPageApi({
        ...app,
        domains: [
          originCA("shop.example.com", "flexible"),
          originCA("www.shop.example.com", "strict"),
          aDomain({ hostname: "le.shop.example.com" }),
        ],
      }),
    });
    await screen.findByRole("region", { name: "Domains" });

    expect(row("shop.example.com")).toHaveTextContent(
      "Cloudflare's SSL mode for this zone is Flexible, not Full (strict)",
    );
    expect(row("www.shop.example.com")).not.toHaveTextContent(/SSL mode/);
    expect(row("le.shop.example.com")).not.toHaveTextContent(/SSL mode/);
  });

  it("says on an Origin CA row when the mode couldn't be checked", async () => {
    renderApp("/apps/app7/domains", {
      api: appPageApi({ ...app, domains: [originCA("shop.example.com", "unchecked")] }),
    });
    await screen.findByRole("region", { name: "Domains" });

    expect(row("shop.example.com")).toHaveTextContent(
      "Couldn't check Cloudflare's SSL mode for this zone",
    );
    expect(row("shop.example.com")).toHaveTextContent(
      "Give the Cloudflare token Zone Settings Edit so Pantalan can check and set it.",
    );
  });
});

describe("an App's Domain link", () => {
  it("in the header, is the oldest Domain over http, with +N for the rest", async () => {
    renderApp("/apps/app7", { api: appPageApi(app, [aDeployment({ app_id: "app7" })]) });

    const header = await screen.findByRole("region", { name: "Live Deployment" });
    expect(within(header).getByRole("link", { name: "shop.example.com" })).toHaveAttribute(
      "href",
      "http://shop.example.com",
    );
    expect(header).toHaveTextContent("+1");
  });

  it("in the header, says Private when the App has no Domain", async () => {
    renderApp("/apps/app7", {
      api: appPageApi({ ...app, domains: [] }, [aDeployment({ app_id: "app7" })]),
    });

    const header = await screen.findByRole("region", { name: "Live Deployment" });
    expect(header).toHaveTextContent("Private");
    expect(within(header).queryByRole("link")).not.toBeInTheDocument();
  });

  it("on the App cards, follows the same rule", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(aProject(), [
        anAppListItem({ id: "a1", name: "web", domains: [shop, www] }),
        anAppListItem({ id: "a2", name: "worker", domains: [] }),
      ]),
    });

    const [web, worker] = within(await screen.findByRole("list", { name: "Apps" })).getAllByRole(
      "listitem",
    ) as [HTMLElement, HTMLElement];
    expect(within(web).getByRole("link", { name: "shop.example.com" })).toHaveAttribute(
      "href",
      "http://shop.example.com",
    );
    expect(web).toHaveTextContent("+1");
    expect(worker).toHaveTextContent("Private");
    expect(within(worker).getAllByRole("link")).toHaveLength(1); // only its name
  });
});

describe("a Domain with a Certificate", () => {
  const secure = { ...shop, certificate: { status: "issued", expires_at: "2027-03-04T05:06:07Z" } };
  const pending = { ...www, certificate: { status: "pending" } };
  const securedApp = { ...app, domains: [secure, pending] } satisfies App;

  it("is linked and copied over https in the Domains tab, the others over http", async () => {
    const { user } = renderApp("/apps/app7/domains", { api: appPageApi(securedApp) });

    const [secureRow, pendingRow] = within(
      await screen.findByRole("region", { name: "Domains" }),
    ).getAllByRole("listitem") as [HTMLElement, HTMLElement];
    for (const link of within(secureRow).getAllByRole("link", { hidden: true })) {
      expect(link).toHaveAttribute("href", "https://shop.example.com");
    }
    for (const link of within(pendingRow).getAllByRole("link", { hidden: true })) {
      expect(link).toHaveAttribute("href", "http://www.shop.example.com");
    }

    await user.click(within(secureRow).getByRole("button", { name: /^Copy/ }));
    expect(await navigator.clipboard.readText()).toBe("https://shop.example.com");
    await user.click(within(pendingRow).getByRole("button", { name: /^Copy/ }));
    expect(await navigator.clipboard.readText()).toBe("www.shop.example.com");
  });

  it("is linked and copied over https while a Certificate is still served, whatever its status", async () => {
    // Switching authority (pending) or failing to renew (failed): the old
    // Certificate is served meanwhile, and the proxy sends http to https.
    const served = { expires_at: "2027-03-04T05:06:07Z" };
    const { user } = renderApp("/apps/app7/domains", {
      api: appPageApi({
        ...app,
        domains: [
          { ...shop, certificate: { status: "pending", ...served } },
          { ...www, certificate: { status: "failed", error: "DNS problem", ...served } },
        ],
      }),
    });

    const rows = within(await screen.findByRole("region", { name: "Domains" })).getAllByRole(
      "listitem",
    );
    for (const [row, hostname] of [
      [rows[0]!, "shop.example.com"],
      [rows[1]!, "www.shop.example.com"],
    ] as const) {
      for (const link of within(row).getAllByRole("link", { hidden: true })) {
        expect(link).toHaveAttribute("href", `https://${hostname}`);
      }
      await user.click(within(row).getByRole("button", { name: /^Copy/ }));
      expect(await navigator.clipboard.readText()).toBe(`https://${hostname}`);
    }
  });

  it("is linked over https in the header", async () => {
    renderApp("/apps/app7", { api: appPageApi(securedApp, [aDeployment({ app_id: "app7" })]) });
    const header = await screen.findByRole("region", { name: "Live Deployment" });
    expect(within(header).getByRole("link", { name: "shop.example.com" })).toHaveAttribute(
      "href",
      "https://shop.example.com",
    );
  });

  it("is linked over https on the App cards", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(aProject(), [
        anAppListItem({ id: "a1", name: "web", domains: [secure] }),
      ]),
    });
    const card = within(await screen.findByRole("list", { name: "Apps" })).getByRole("listitem");
    expect(within(card).getByRole("link", { name: "shop.example.com" })).toHaveAttribute(
      "href",
      "https://shop.example.com",
    );
  });
});

describe("turning a Domain off and on", () => {
  const toggle = (hostname: string) =>
    within(screen.getByRole("region", { name: "Domains" })).getByRole("switch", {
      name: `${hostname} is on`,
    });

  it("shows each Domain's toggle, on or off", async () => {
    renderApp("/apps/app7/domains", {
      api: appPageApi({ ...app, domains: [shop, { ...www, enabled: false }] }),
    });
    await screen.findByRole("region", { name: "Domains" });

    expect(toggle("shop.example.com")).toBeChecked();
    expect(toggle("www.shop.example.com")).not.toBeChecked();
  });

  it("turns a Domain off, and back on", async () => {
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        "PATCH /api/v1/apps/app7/domains/shop.example.com": async (request) => {
          const { enabled } = (await request.clone().json()) as UpdateDomainRequest;
          return json<App>({ ...app, domains: [{ ...shop, enabled: enabled ?? true }, www] });
        },
      },
    });
    await screen.findByRole("region", { name: "Domains" });

    await user.click(toggle("shop.example.com"));
    await saveRow(user, "shop.example.com");
    await saved("shop.example.com");
    expect(toggle("shop.example.com")).not.toBeChecked();
    await user.click(toggle("shop.example.com"));
    await saveRow(user, "shop.example.com");
    await saved("shop.example.com");
    expect(toggle("shop.example.com")).toBeChecked();

    const bodies = await Promise.all(
      calls.filter((c) => c.method === "PATCH").map((c) => c.request.json()),
    );
    expect(bodies).toEqual([{ enabled: false }, { enabled: true }] satisfies UpdateDomainRequest[]);
  });

  it("holds a change until Save, saying what it does, and Cancel drops it", async () => {
    const { user, calls } = renderApp("/apps/app7/domains", { api: appPageApi(app) });
    await screen.findByRole("region", { name: "Domains" });

    await user.click(toggle("shop.example.com"));

    expect(toggle("shop.example.com")).not.toBeChecked();
    expect(
      screen.getByRole("group", { name: "Unsaved change to shop.example.com" }),
    ).toHaveTextContent("shop.example.com stops answering.");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(toggle("shop.example.com")).toBeChecked();
    expect(screen.queryByRole("group", { name: /Unsaved change/ })).not.toBeInTheDocument();
    expect(calls.some((c) => c.method === "PATCH")).toBe(false);
  });

  it("shows a spinner on the Domain's row while the change is saved", async () => {
    let answer!: (r: Response) => void;
    const { user } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        "PATCH /api/v1/apps/app7/domains/shop.example.com": () =>
          new Promise<Response>((resolve) => (answer = resolve)),
      },
    });
    await screen.findByRole("region", { name: "Domains" });
    const row = (hostname: string) => toggle(hostname).closest("li")!;
    expect(within(row("shop.example.com")).queryByRole("img", { name: "In progress" })).toBeNull();

    await user.click(toggle("shop.example.com"));
    await saveRow(user, "shop.example.com");

    expect(
      await within(row("shop.example.com")).findByRole("img", { name: "In progress" }),
    ).toBeInTheDocument();
    expect(toggle("shop.example.com")).toBeDisabled();
    expect(
      within(row("www.shop.example.com")).queryByRole("img", { name: "In progress" }),
    ).toBeNull();
    answer(json<App>({ ...app, domains: [{ ...shop, enabled: false }, www] }));
    await vi.waitFor(() =>
      expect(
        within(row("shop.example.com")).queryByRole("img", { name: "In progress" }),
      ).toBeNull(),
    );
  });

  it("shows why turning a Domain off was refused", async () => {
    const { user } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        "PATCH /api/v1/apps/app7/domains/shop.example.com": () =>
          json<ErrorResponse>(
            {
              error: "shop.example.net redirects to shop.example.com: change that redirect first",
              field: "enabled",
            },
            { status: 409 },
          ),
      },
    });
    await screen.findByRole("region", { name: "Domains" });

    await user.click(toggle("shop.example.com"));
    await saveRow(user, "shop.example.com");

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "shop.example.net redirects to shop.example.com: change that redirect first",
    );
    expect(toggle("shop.example.com")).not.toBeChecked();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(toggle("shop.example.com")).toBeChecked();
  });

  it("in the header, links the oldest serving Domain that's on", async () => {
    const third = aDomain({ hostname: "shop.example.net", created_at: "2026-11-03T09:00:00Z" });
    renderApp("/apps/app7", {
      api: appPageApi({ ...app, domains: [{ ...shop, enabled: false }, www, third] }, [
        aDeployment({ app_id: "app7" }),
      ]),
    });

    const header = await screen.findByRole("region", { name: "Live Deployment" });
    expect(within(header).getByRole("link", { name: "www.shop.example.com" })).toBeInTheDocument();
    expect(header).toHaveTextContent("+1");
  });

  it("in the header, says Off when every Domain is off", async () => {
    const off = [
      { ...shop, enabled: false },
      { ...www, enabled: false },
    ];
    renderApp("/apps/app7", {
      api: appPageApi({ ...app, domains: off }, [aDeployment({ app_id: "app7" })]),
    });
    const header = await screen.findByRole("region", { name: "Live Deployment" });
    expect(header).toHaveTextContent("Off");
    expect(header).not.toHaveTextContent("Private");
    expect(within(header).queryByRole("link")).not.toBeInTheDocument();
  });

  it("on the App cards, says Off when every Domain is off", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(aProject(), [
        anAppListItem({ id: "a1", name: "web", domains: [{ ...shop, enabled: false }] }),
      ]),
    });

    const card = within(await screen.findByRole("list", { name: "Apps" })).getByRole("listitem");
    expect(card).toHaveTextContent("Off");
    expect(within(card).getAllByRole("link")).toHaveLength(1); // only its name
  });
});

describe("a Domain's Certificate authority", () => {
  const authority = (hostname: string) =>
    within(screen.getByRole("region", { name: "Domains" })).getByRole("combobox", {
      name: `${hostname}: Certificate authority`,
    });

  it("shows each Domain's, with None, Let's Encrypt and Let's Encrypt staging to pick from", async () => {
    renderApp("/apps/app7/domains", {
      api: appPageApi({ ...app, domains: [shop, { ...www, certificate_authority: "none" }] }),
    });
    await screen.findByRole("region", { name: "Domains" });

    expect(authority("shop.example.com")).toHaveDisplayValue("Let's Encrypt");
    expect(authority("www.shop.example.com")).toHaveDisplayValue("None");
    expect(
      within(authority("shop.example.com"))
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual([
      "None",
      "Let's Encrypt",
      "Let's Encrypt staging",
      "Cloudflare Origin CA: needs a Cloudflare Connection that sees its zone",
    ]);
  });

  const connection = (zone: string, missing: string[] = []) => ({
    "GET /api/v1/cloudflare-connection": () =>
      json<CloudflareConnection>({
        connection: {
          account_id: "acc1",
          account_name: "Alice's Account",
          zones: [{ id: "z1", name: zone }],
          missing_permissions: missing,
        },
        domains: [],
      }),
  });
  const originCA = (hostname: string) =>
    within(authority(hostname)).getByRole("option", { name: /^Cloudflare Origin CA/ });

  it("offers Cloudflare Origin CA in a zone the Cloudflare Connection sees, saying it goes through Cloudflare's proxy", async () => {
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        ...connection("example.com"),
        "PATCH /api/v1/apps/app7/domains/shop.example.com": () =>
          json<App>({
            ...app,
            domains: [{ ...shop, certificate_authority: "cloudflare-origin-ca" }, www],
          }),
      },
    });
    await screen.findByRole("region", { name: "Domains" });
    await waitFor(() => expect(originCA("shop.example.com")).toBeEnabled());

    await user.selectOptions(authority("shop.example.com"), "Cloudflare Origin CA");
    expect(
      screen.getByRole("group", { name: "Unsaved change to shop.example.com" }),
    ).toHaveTextContent(
      "It gets a Cloudflare Origin CA Certificate, and is served to browsers through Cloudflare's proxy. Its whole zone goes on Cloudflare's Full (strict) SSL mode.",
    );
    await saveRow(user, "shop.example.com");
    await saved("shop.example.com");
    expect(authority("shop.example.com")).toHaveDisplayValue("Cloudflare Origin CA");

    const bodies = await Promise.all(
      calls.filter((c) => c.method === "PATCH").map((c) => c.request.json()),
    );
    expect(bodies).toEqual([
      { certificate_authority: "cloudflare-origin-ca" },
    ] satisfies UpdateDomainRequest[]);
  });

  it("disables Cloudflare Origin CA, saying why, outside a zone the Connection sees", async () => {
    renderApp("/apps/app7/domains", {
      api: { ...appPageApi(app), ...connection("example.org") },
    });
    await screen.findByRole("region", { name: "Domains" });

    expect(originCA("shop.example.com")).toBeDisabled();
    expect(originCA("shop.example.com")).toHaveTextContent(
      "Cloudflare Origin CA: needs a Cloudflare Connection that sees its zone",
    );
  });

  it("disables Cloudflare Origin CA, saying why, when the token lacks SSL and Certificates Edit", async () => {
    renderApp("/apps/app7/domains", {
      api: { ...appPageApi(app), ...connection("example.com", ["SSL and Certificates Edit"]) },
    });
    await screen.findByRole("region", { name: "Domains" });

    await waitFor(() =>
      expect(originCA("shop.example.com")).toHaveTextContent(
        "Cloudflare Origin CA: the Cloudflare token lacks SSL and Certificates Edit",
      ),
    );
    expect(originCA("shop.example.com")).toBeDisabled();
  });

  it("saves a change on Save, saying what it does", async () => {
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        "PATCH /api/v1/apps/app7/domains/shop.example.com": async (request) => {
          const { certificate_authority } = (await request.clone().json()) as UpdateDomainRequest;
          return json<App>({
            ...app,
            domains: [{ ...shop, certificate_authority: certificate_authority! }, www],
          });
        },
      },
    });
    await screen.findByRole("region", { name: "Domains" });

    await user.selectOptions(authority("shop.example.com"), "Let's Encrypt staging");
    expect(
      screen.getByRole("group", { name: "Unsaved change to shop.example.com" }),
    ).toHaveTextContent("It gets a staging Certificate, which browsers don't trust.");
    await saveRow(user, "shop.example.com");
    await saved("shop.example.com");
    expect(authority("shop.example.com")).toHaveDisplayValue("Let's Encrypt staging");

    const bodies = await Promise.all(
      calls.filter((c) => c.method === "PATCH").map((c) => c.request.json()),
    );
    expect(bodies).toEqual([
      { certificate_authority: "letsencrypt-staging" },
    ] satisfies UpdateDomainRequest[]);
  });
});

describe("the Add Domain form's Certificate authority", () => {
  const connection = (zone: string, missing: string[] = []) => ({
    "GET /api/v1/cloudflare-connection": () =>
      json<CloudflareConnection>({
        connection: {
          account_id: "acc1",
          account_name: "Alice's Account",
          zones: [{ id: "z1", name: zone }],
          missing_permissions: missing,
        },
        domains: [],
      }),
  });
  const picker = (p: ReturnType<typeof within>) =>
    p.getByRole("combobox", { name: "Certificate authority" });
  const originCA = (p: ReturnType<typeof within>) =>
    within(picker(p)).getByRole("option", { name: /^Cloudflare Origin CA/ });

  it("offers the row's authorities, Let's Encrypt picked first, DNS only", async () => {
    renderApp("/apps/app7/domains", { api: appPageApi(app) });
    const p = within(await screen.findByRole("region", { name: "Domains" }));

    expect(picker(p)).toHaveDisplayValue("Let's Encrypt");
    expect(
      within(picker(p))
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual([
      "None",
      "Let's Encrypt",
      "Let's Encrypt staging",
      "Cloudflare Origin CA: needs a Cloudflare Connection that sees its zone",
    ]);
    expect(picker(p)).toHaveAccessibleDescription("DNS only");
  });

  it("sends the picked authority with the new Domain", async () => {
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        "POST /api/v1/apps/app7/domains": () => json<App>(app, { status: 201 }),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));

    await user.type(p.getByLabelText("Hostname"), "new.example.com");
    await user.selectOptions(picker(p), "None");
    expect(picker(p)).toHaveAccessibleDescription("DNS only");
    await user.click(p.getByRole("button", { name: "Add Domain" }));

    await vi.waitFor(() => expect(calls.some((c) => c.method === "POST")).toBe(true));
    expect(await calls.find((c) => c.method === "POST")?.request.json()).toEqual({
      hostname: "new.example.com",
      certificate_authority: "none",
    } satisfies AddDomainRequest);
  });

  it("offers Cloudflare Origin CA once the hostname is in a zone the Connection sees, proxied through Cloudflare", async () => {
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        ...connection("example.com"),
        "POST /api/v1/apps/app7/domains": () => json<App>(app, { status: 201 }),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));
    await p.findByRole("combobox", { name: "Cloudflare zone" });
    expect(originCA(p)).toBeDisabled();

    await user.type(p.getByLabelText("Hostname"), "blog");

    expect(originCA(p)).toBeEnabled();
    expect(originCA(p)).toHaveTextContent(/^Cloudflare Origin CA$/);
    await user.selectOptions(picker(p), "Cloudflare Origin CA");
    expect(picker(p)).toHaveAccessibleDescription(
      "Proxied through Cloudflare, and puts the whole zone on Full (strict)",
    );
    await user.click(p.getByRole("button", { name: "Add Domain" }));

    await vi.waitFor(() => expect(calls.some((c) => c.method === "POST")).toBe(true));
    expect(await calls.find((c) => c.method === "POST")?.request.json()).toEqual({
      hostname: "blog.example.com",
      certificate_authority: "cloudflare-origin-ca",
    } satisfies AddDomainRequest);
  });

  it("falls back to Let's Encrypt when the hostname makes a picked Cloudflare Origin CA unavailable", async () => {
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi(app),
        ...connection("example.com"),
        "POST /api/v1/apps/app7/domains": () => json<App>(app, { status: 201 }),
      },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));
    const zone = await p.findByRole("combobox", { name: "Cloudflare zone" });
    await user.type(p.getByLabelText("Hostname"), "blog");
    await user.selectOptions(picker(p), "Cloudflare Origin CA");

    await user.click(zone);
    await user.click(p.getByRole("option", { name: "Another domain" }));
    await user.clear(p.getByLabelText("Hostname"));
    await user.type(p.getByLabelText("Hostname"), "shop.notexample.com");

    expect(picker(p)).toHaveDisplayValue("Let's Encrypt");
    expect(picker(p)).toHaveAccessibleDescription("DNS only");
    await user.click(p.getByRole("button", { name: "Add Domain" }));
    await vi.waitFor(() => expect(calls.some((c) => c.method === "POST")).toBe(true));
    expect(await calls.find((c) => c.method === "POST")?.request.json()).toEqual({
      hostname: "shop.notexample.com",
      certificate_authority: "letsencrypt",
    } satisfies AddDomainRequest);
  });

  it("disables Cloudflare Origin CA, saying why, for a hostname outside the zones the Connection sees", async () => {
    const { user } = renderApp("/apps/app7/domains", {
      api: { ...appPageApi(app), ...connection("example.com") },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));
    const zone = await p.findByRole("combobox", { name: "Cloudflare zone" });

    await user.click(zone);
    await user.click(p.getByRole("option", { name: "Another domain" }));
    await user.type(p.getByLabelText("Hostname"), "shop.notexample.com");

    expect(originCA(p)).toBeDisabled();
    expect(originCA(p)).toHaveTextContent(
      "Cloudflare Origin CA: needs a Cloudflare Connection that sees its zone",
    );
  });

  it("disables Cloudflare Origin CA, saying why, when the token lacks SSL and Certificates Edit", async () => {
    const { user } = renderApp("/apps/app7/domains", {
      api: { ...appPageApi(app), ...connection("example.com", ["SSL and Certificates Edit"]) },
    });
    const p = within(await screen.findByRole("region", { name: "Domains" }));
    await p.findByRole("combobox", { name: "Cloudflare zone" });

    await user.type(p.getByLabelText("Hostname"), "blog");

    expect(originCA(p)).toBeDisabled();
    expect(originCA(p)).toHaveTextContent(
      "Cloudflare Origin CA: the Cloudflare token lacks SSL and Certificates Edit",
    );
  });
});

describe("a Domain's Certificate status", () => {
  const row = (hostname: string) =>
    within(screen.getByRole("region", { name: "Domains" }))
      .getAllByRole("listitem")
      .find((r) => within(r).queryByRole("link", { name: hostname }))!;

  it("shows a badge for pending with a spinner, issued with its expiry, and failed with the error", async () => {
    renderApp("/apps/app7/domains", {
      api: appPageApi({
        ...app,
        domains: [
          { ...shop, certificate: { status: "issued", expires_at: "2027-03-04T05:06:07Z" } },
          { ...www, certificate: { status: "failed", error: "DNS problem: NXDOMAIN" } },
          aDomain({ hostname: "new.shop.example.com", certificate: { status: "pending" } }),
          aDomain({
            hostname: "plain.shop.example.com",
            certificate_authority: "none",
            certificate: { status: "none" },
          }),
          aDomain({
            hostname: "off.shop.example.com",
            enabled: false,
            certificate: { status: "none" },
          }),
        ],
      }),
    });
    await screen.findByRole("region", { name: "Domains" });

    expect(row("shop.example.com")).toHaveTextContent(
      `HTTPS until ${formatUTCDate("2027-03-04T05:06:07Z")}`,
    );
    expect(within(row("shop.example.com")).queryByRole("img", { name: "In progress" })).toBeNull();
    expect(row("www.shop.example.com")).toHaveTextContent(/Certificate failed/);
    expect(row("www.shop.example.com")).toHaveTextContent("DNS problem: NXDOMAIN");
    const pending = row("new.shop.example.com");
    expect(within(pending).getByRole("img", { name: "In progress" })).toBeInTheDocument();
    expect(pending).toHaveTextContent("Getting Certificate…");
    expect(pending).toHaveTextContent("Usually under a minute. This page updates on its own.");
    for (const quiet of [row("plain.shop.example.com"), row("off.shop.example.com")]) {
      expect(quiet).not.toHaveTextContent(/Certificate|HTTPS|under a minute/);
      expect(within(quiet).queryByRole("img", { name: "In progress" })).toBeNull();
    }
  });

  it("shows when a failed Certificate is retried next, and retries it now", async () => {
    const failed = {
      ...www,
      certificate: {
        status: "failed",
        error: "DNS problem: NXDOMAIN",
        next_retry_at: "2026-12-09T12:05:00Z",
      },
    };
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi({ ...app, domains: [shop, failed] }),
        "POST /api/v1/apps/app7/domains/www.shop.example.com/certificate/retry": () =>
          json<App>({ ...app, domains: [shop, { ...www, certificate: { status: "pending" } }] }),
      },
    });
    await screen.findByRole("region", { name: "Domains" });
    expect(row("www.shop.example.com")).toHaveTextContent("Next retry");
    expect(row("www.shop.example.com").querySelector("time")).toHaveAttribute(
      "title",
      expect.stringContaining(`${formatUTCDateTime("2026-12-09T12:05:00Z")} UTC`),
    );
    expect(
      within(row("shop.example.com")).queryByRole("button", { name: /Retry now/ }),
    ).not.toBeInTheDocument();

    await user.click(
      within(row("www.shop.example.com")).getByRole("button", {
        name: "Retry now: www.shop.example.com",
      }),
    );

    await vi.waitFor(() =>
      expect(row("www.shop.example.com")).toHaveTextContent("Getting Certificate…"),
    );
    expect(row("www.shop.example.com")).not.toHaveTextContent(/NXDOMAIN|Next retry/);
    expect(calls.filter((c) => c.method === "POST")).toHaveLength(1);
  });

  it("shows a spinner on Retry now while it is pending and ignores a second press", async () => {
    const failed = { ...www, certificate: { status: "failed", error: "DNS problem: NXDOMAIN" } };
    let answer!: (r: Response) => void;
    const { user, calls } = renderApp("/apps/app7/domains", {
      api: {
        ...appPageApi({ ...app, domains: [shop, failed] }),
        "POST /api/v1/apps/app7/domains/www.shop.example.com/certificate/retry": () =>
          new Promise<Response>((resolve) => (answer = resolve)),
      },
    });
    await screen.findByRole("region", { name: "Domains" });

    await user.click(
      within(row("www.shop.example.com")).getByRole("button", {
        name: "Retry now: www.shop.example.com",
      }),
    );

    const pending = await within(row("www.shop.example.com")).findByRole("button", {
      name: "Retrying: www.shop.example.com",
    });
    expect(within(pending).getByRole("img", { name: "In progress" })).toBeInTheDocument();
    expect(pending).toBeDisabled();
    await user.click(pending);
    expect(calls.filter((c) => c.method === "POST")).toHaveLength(1);
    answer(json<App>({ ...app, domains: [shop, { ...www, certificate: { status: "pending" } }] }));
    await vi.waitFor(() =>
      expect(row("www.shop.example.com")).toHaveTextContent("Getting Certificate…"),
    );
  });

  it("marks the App's header when a Domain that's on has a failed Certificate, linking the Domains tab", async () => {
    const failed = { ...www, certificate: { status: "failed", error: "DNS problem: NXDOMAIN" } };
    renderApp("/apps/app7", {
      api: appPageApi({ ...app, domains: [shop, failed] }, [aDeployment({ app_id: "app7" })]),
    });

    const pill = await screen.findByRole("link", { name: "Certificate failed" });
    expect(pill).toHaveAttribute("href", "/apps/app7/domains");
  });

  it("marks a staging Certificate untrusted by browsers", async () => {
    const issued = { status: "issued", expires_at: "2027-03-04T05:06:07Z" } as const;
    renderApp("/apps/app7/domains", {
      api: appPageApi({
        ...app,
        domains: [
          { ...shop, certificate_authority: "letsencrypt-staging", certificate: issued },
          { ...www, certificate: issued },
        ],
      }),
    });
    await screen.findByRole("region", { name: "Domains" });

    expect(row("shop.example.com")).toHaveTextContent(/untrusted by browsers/);
    expect(row("www.shop.example.com")).not.toHaveTextContent(/untrusted/);
  });

  it("reads the App again every few seconds while a Certificate is pending, then shows its expiry", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let current: App = { ...app, domains: [{ ...shop, certificate: { status: "pending" } }] };
    const { calls } = renderApp("/apps/app7/domains", {
      api: { ...appPageApi(app), "GET /api/v1/apps/app7": () => json<App>(current) },
    });
    await screen.findByText("Getting Certificate…");
    const reads = () => calls.filter((c) => c.path === "/api/v1/apps/app7").length;

    current = {
      ...app,
      domains: [{ ...shop, certificate: { status: "issued", expires_at: "2027-03-04T05:06:07Z" } }],
    };
    await act(() => vi.advanceTimersByTimeAsync(3_000));
    const issued = row("shop.example.com");
    expect(issued).toHaveTextContent(`HTTPS until ${formatUTCDate("2027-03-04T05:06:07Z")}`);
    expect(issued).not.toHaveTextContent(/Getting Certificate|under a minute/);
    expect(within(issued).queryByRole("img", { name: "In progress" })).toBeNull();

    // Nothing is pending any more: back to a read every 5 s.
    const settled = reads();
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(reads()).toBe(settled + 2);
  });
});
