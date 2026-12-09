import { screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ErrorResponse, GitHubConnection, GitHubManifestOffer } from "@/api/generated/httpapi";
import { aGitHubConnection } from "@/test/fixtures";
import { json, status, type Api } from "@/test/network";
import { renderApp } from "@/test/render";

const acme = aGitHubConnection();
const alice = aGitHubConnection({
  id: "conn2",
  account_name: "alice",
  account_type: "User",
  app_url: "https://github.com/apps/pantalan-node-1-zz9q",
  installation_id: 0,
  installation_url: "",
  repositories_url: "https://github.com/apps/pantalan-node-1-zz9q/installations/new",
});

function listApi(conns: GitHubConnection[]): Api {
  return { "GET /api/v1/github-connections": () => json<GitHubConnection[]>(conns) };
}

const offer: GitHubManifestOffer = {
  post_url: "https://github.com/organizations/acme/settings/apps/new?state=s1",
  state: "s1",
  manifest: {
    name: "pantalan-node-1-ab2c",
    url: window.location.origin,
    hook_attributes: { url: `${window.location.origin}/webhooks/github`, active: true },
    redirect_url: `${window.location.origin}/github-connections/created`,
    setup_url: `${window.location.origin}/github-connections`,
    public: false,
    default_permissions: { contents: "read", metadata: "read" },
    default_events: ["push"],
  },
};

afterEach(() => {
  vi.restoreAllMocks();
});

describe("the GitHub page", () => {
  it("is the sidebar's GitHub entry", async () => {
    renderApp("/github-connections", { api: listApi([]) });

    expect(await screen.findByRole("heading", { level: 1, name: "GitHub" })).toBeInTheDocument();
    const nav = screen.getByRole("navigation", { name: "Dashboard" });
    expect(within(nav).getByRole("link", { name: "GitHub" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(await screen.findByText("No GitHub Connections yet.")).toBeInTheDocument();
  });

  it("lists each Connection with its account, type, App, repositories link and creation", async () => {
    renderApp("/github-connections", { api: listApi([acme, alice]) });

    const table = await screen.findByRole("table", { name: "GitHub Connections" });
    const acmeRow = await within(table).findByRole("row", { name: /acme/ });
    expect(acmeRow).toHaveTextContent("Organization");
    expect(acmeRow).toHaveTextContent("Installed");
    expect(acmeRow).toHaveTextContent("Nov 1, 2026");
    expect(within(acmeRow).getByRole("link", { name: "App on GitHub" })).toHaveAttribute(
      "href",
      acme.app_url,
    );
    expect(
      within(acmeRow).getByRole("link", { name: "Choose repositories on GitHub" }),
    ).toHaveAttribute("href", acme.repositories_url);

    const aliceRow = within(table).getByRole("row", { name: /alice/ });
    expect(aliceRow).toHaveTextContent("User");
    expect(aliceRow).toHaveTextContent("Not installed");
    expect(
      within(aliceRow).getByRole("link", { name: "Choose repositories on GitHub" }),
    ).toHaveAttribute("href", alice.repositories_url);
  });
});

describe("connecting GitHub", () => {
  it("posts the manifest the server made to GitHub, for the organization typed", async () => {
    const submit = vi.spyOn(HTMLFormElement.prototype, "submit").mockImplementation(() => {});
    const { user, calls } = renderApp("/github-connections", {
      api: {
        ...listApi([]),
        "POST /api/v1/github-connections/manifests": () => json(offer),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Connect GitHub" }));
    const dialog = screen.getByRole("dialog", { name: "Connect GitHub" });
    await user.type(within(dialog).getByLabelText("Organization (optional)"), "acme");
    await user.click(within(dialog).getByRole("button", { name: "Continue to GitHub" }));

    await vi.waitFor(() => expect(submit).toHaveBeenCalledTimes(1));
    const posted = submit.mock.contexts[0] as HTMLFormElement;
    const call = calls.find((c) => c.method === "POST");
    expect(await call?.request.json()).toEqual({
      organization: "acme",
      dashboard_url: window.location.origin,
    });
    expect(posted.method).toBe("post");
    expect(posted.action).toBe(offer.post_url);
    const field = posted.elements.namedItem("manifest") as HTMLInputElement;
    expect(JSON.parse(field.value)).toEqual(offer.manifest);
  });

  it("asks for the signed-in user's own account when no organization is typed", async () => {
    vi.spyOn(HTMLFormElement.prototype, "submit").mockImplementation(() => {});
    const { user, calls } = renderApp("/github-connections", {
      api: {
        ...listApi([]),
        "POST /api/v1/github-connections/manifests": () => json(offer),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Connect GitHub" }));
    await user.click(screen.getByRole("button", { name: "Continue to GitHub" }));

    await vi.waitFor(() => expect(calls.some((c) => c.method === "POST")).toBe(true));
    expect(await calls.find((c) => c.method === "POST")?.request.json()).toEqual({
      dashboard_url: window.location.origin,
    });
  });

  it("shows a refusal beside the organization and stays open", async () => {
    const { user } = renderApp("/github-connections", {
      api: {
        ...listApi([]),
        "POST /api/v1/github-connections/manifests": () =>
          json<ErrorResponse>(
            { error: "organization must be a GitHub organization's name", field: "organization" },
            { status: 400 },
          ),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Connect GitHub" }));
    const dialog = screen.getByRole("dialog", { name: "Connect GitHub" });
    await user.type(within(dialog).getByLabelText("Organization (optional)"), "a/b");
    await user.click(within(dialog).getByRole("button", { name: "Continue to GitHub" }));

    expect(
      await within(dialog).findByText("organization must be a GitHub organization's name"),
    ).toBeInTheDocument();
    expect(within(dialog).getByLabelText("Organization (optional)")).toHaveValue("a/b");
  });

  it("saves the Connection GitHub returns with, then offers to install the App", async () => {
    const { calls } = renderApp("/github-connections/created?code=c1&state=s1", {
      api: { "POST /api/v1/github-connections": () => json(alice, { status: 201 }) },
    });

    const install = await screen.findByRole("link", { name: "Install on GitHub" });
    expect(install).toHaveAttribute("href", alice.repositories_url);
    expect(screen.getByText(/alice/)).toBeInTheDocument();
    const posts = calls.filter((c) => c.method === "POST");
    expect(posts).toHaveLength(1);
    expect(await posts[0]?.request.json()).toEqual({ code: "c1", state: "s1" });
  });

  it("says why GitHub's return couldn't be saved, with a way back", async () => {
    renderApp("/github-connections/created?code=c1&state=old", {
      api: {
        "POST /api/v1/github-connections": () =>
          json<ErrorResponse>(
            { error: "this GitHub connect link has expired", field: "state" },
            { status: 400 },
          ),
      },
    });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "this GitHub connect link has expired",
    );
    expect(screen.getByRole("link", { name: "Back to GitHub Connections" })).toHaveAttribute(
      "href",
      "/github-connections",
    );
  });
});

describe("removing a Connection", () => {
  it("asks first, removes it, then asks the Admin to delete the App on GitHub", async () => {
    let removed = false;
    const { user, calls } = renderApp("/github-connections", {
      api: {
        "GET /api/v1/github-connections": () =>
          json<GitHubConnection[]>(removed ? [alice] : [acme, alice]),
        [`DELETE /api/v1/github-connections/${acme.id}`]: () => {
          removed = true;
          return status(204);
        },
      },
    });
    const table = await screen.findByRole("table", { name: "GitHub Connections" });
    const row = await within(table).findByRole("row", { name: /acme/ });

    await user.click(within(row).getByRole("button", { name: "Remove" }));
    const dialog = screen.getByRole("dialog", { name: "Remove the GitHub Connection for acme?" });
    expect(dialog).toHaveAccessibleDescription(/can no longer read acme's private repos/);
    await user.click(within(dialog).getByRole("button", { name: "Remove Connection" }));

    const notice = await screen.findByRole("status");
    expect(notice).toHaveTextContent("Removed the GitHub Connection for acme");
    expect(within(notice).getByRole("link", { name: "Delete the App on GitHub" })).toHaveAttribute(
      "href",
      "https://github.com/organizations/acme/settings/apps/pantalan-node-1-ab2c/advanced",
    );
    expect(calls.filter((c) => c.method === "DELETE").map((c) => c.path)).toEqual([
      `/api/v1/github-connections/${acme.id}`,
    ]);
    await vi.waitFor(() =>
      expect(within(table).queryByRole("row", { name: /acme/ })).not.toBeInTheDocument(),
    );
  });

  it("deletes nothing on Cancel", async () => {
    const { user, calls } = renderApp("/github-connections", { api: listApi([alice]) });
    const row = await screen.findByRole("row", { name: /alice/ });

    await user.click(within(row).getByRole("button", { name: "Remove" }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(calls.some((c) => c.method === "DELETE")).toBe(false);
  });
});

describe("sending a Connection's pushes to this address", () => {
  it("points the App's webhook at the Dashboard the Admin is using", async () => {
    const moved = { ...acme, webhook_url: `${window.location.origin}/webhooks/github` };
    const { user, calls } = renderApp("/github-connections", {
      api: {
        ...listApi([acme]),
        [`PUT /api/v1/github-connections/${acme.id}/webhook-url`]: () => json(moved),
      },
    });
    const row = await screen.findByRole("row", { name: /acme/ });

    await user.click(within(row).getByRole("button", { name: "Send pushes to this address" }));

    expect(await within(row).findByRole("status")).toHaveTextContent(
      `Pushes now go to ${window.location.origin}`,
    );
    const put = calls.find((c) => c.method === "PUT");
    expect(await put?.request.json()).toEqual({ dashboard_url: window.location.origin });
  });

  it("shows a spinner while it is pending and ignores a second press", async () => {
    let answer!: (r: Response) => void;
    const { user, calls } = renderApp("/github-connections", {
      api: {
        ...listApi([acme]),
        [`PUT /api/v1/github-connections/${acme.id}/webhook-url`]: () =>
          new Promise<Response>((resolve) => (answer = resolve)),
      },
    });
    const row = await screen.findByRole("row", { name: /acme/ });

    await user.click(within(row).getByRole("button", { name: "Send pushes to this address" }));

    const pending = await within(row).findByRole("button", { name: /Sending…/ });
    expect(within(pending).getByRole("img", { name: "In progress" })).toBeInTheDocument();
    expect(pending).toBeDisabled();
    await user.click(pending);
    expect(calls.filter((c) => c.method === "PUT")).toHaveLength(1);
    answer(json(acme));
    expect(await within(row).findByRole("status")).toHaveTextContent("Pushes now go to");
  });

  it("shows GitHub's refusal on the row", async () => {
    const { user } = renderApp("/github-connections", {
      api: {
        ...listApi([acme]),
        [`PUT /api/v1/github-connections/${acme.id}/webhook-url`]: () =>
          json<ErrorResponse>(
            { error: "github: PATCH /app/hook/config: 503 Service Unavailable" },
            { status: 502 },
          ),
      },
    });
    const row = await screen.findByRole("row", { name: /acme/ });

    await user.click(within(row).getByRole("button", { name: "Send pushes to this address" }));

    expect(await within(row).findByRole("alert")).toHaveTextContent("503 Service Unavailable");
  });
});
