import { focusManager } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { App, AppListItem } from "@/api/generated/httpapi";
import { anAppListItem, appPageApi, appsListApi, unknownAppApi } from "@/test/app-fixtures";
import { aDeployment, anApp, aProject, appWithDeployments } from "@/test/fixtures";
import { json, status } from "@/test/network";
import { projectPageApi, projectsListApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";
import { setHidden } from "@/test/visibility";

describe("an App's page while Pantalan can't be reached", () => {
  it("turns the App's status Unknown, and Deploy, Stop and Restart off", async () => {
    const app = anApp();
    const api = appPageApi(app);
    const route = `GET /api/v1/apps/${app.id}`;
    let down = false;
    renderApp(`/apps/${app.id}`, {
      api: {
        ...api,
        [route]: (request: Request) => {
          if (down) throw new TypeError("Failed to fetch");
          return api[route]!(request);
        },
      },
    });
    expect(await screen.findByRole("button", { name: "Deploy" })).toBeEnabled();

    down = true;
    act(() => focusManager.setFocused(true)); // refetch now, as the next poll would
    act(() => focusManager.setFocused(undefined));

    expect(
      await screen.findByRole("button", {
        name: /^Status: Unknown\. Couldn't read the App since \d\d:\d\d:\d\d; it was Running then\.$/,
      }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Deploy" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Stop" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Restart" })).toBeDisabled();
  });

  it("turns off Deploy before the first Deployment too", async () => {
    const app = { ...anApp(), state: "not_deployed" as const, domains: [] };
    const api = appPageApi(app, []);
    const route = `GET /api/v1/apps/${app.id}`;
    let down = false;
    renderApp(`/apps/${app.id}`, {
      api: {
        ...api,
        [route]: (request: Request) => {
          if (down) throw new TypeError("Failed to fetch");
          return api[route]!(request);
        },
      },
    });
    const first = await screen.findByRole("region", { name: "Before the first Deployment" });
    expect(within(first).getByRole("button", { name: "Deploy" })).toBeEnabled();

    down = true;
    act(() => focusManager.setFocused(true)); // refetch now, as the next poll would
    act(() => focusManager.setFocused(undefined));

    await waitFor(() =>
      expect(within(first).getByRole("button", { name: "Deploy" })).toBeDisabled(),
    );
    for (const deploy of screen.getAllByRole("button", { name: "Deploy" })) {
      expect(deploy).toBeDisabled();
    }
  });
});

describe("a page still loading", () => {
  it("keeps an App heading separate from its loading status", async () => {
    const app = anApp();
    renderApp(`/apps/${app.id}`, {
      api: {
        ...appPageApi(app),
        [`GET /api/v1/apps/${app.id}`]: () => new Promise<Response>(() => {}),
      },
    });

    expect(await screen.findByText("Reading the App…")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 1, name: "App" })).toBeVisible();
  });

  it("shows a Project's Apps while its Databases still load", async () => {
    renderApp("/projects/p1", {
      api: {
        ...projectPageApi(aProject()),
        "GET /api/v1/apps": () => json<AppListItem[]>([anAppListItem({ name: "shop-web" })]),
        "GET /api/v1/databases": () => new Promise<Response>(() => {}),
      },
    });

    expect(await screen.findByRole("list", { name: "Apps" })).toHaveTextContent("shop-web");
  });
});

describe("the old Apps address", () => {
  it("sends /apps to the Projects page", async () => {
    renderApp("/apps", { api: projectsListApi([aProject()]) });

    await waitFor(() => expect(window.location.pathname).toBe("/projects"));
    expect(screen.getByRole("heading", { level: 1, name: "Projects" })).toBeInTheDocument();
  });
});

describe("a Project's Apps", () => {
  it("update their status on their own every 5 s", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let [state, status] = ["deploying", "building"];
    renderApp("/projects/p1", {
      api: {
        ...projectPageApi(aProject()),
        "GET /api/v1/apps": () =>
          json<AppListItem[]>([
            anAppListItem({ state, latest_deployment: aDeployment({ status }) }),
          ]),
      },
    });
    const card = () => within(screen.getByRole("list", { name: "Apps" })).getByRole("listitem");
    await screen.findByRole("list", { name: "Apps" });
    expect(card()).toHaveTextContent("Deploying");

    [state, status] = ["running", "live"];
    await act(() => vi.advanceTimersByTimeAsync(4_000));
    expect(card()).toHaveTextContent("Deploying");
    await act(() => vi.advanceTimersByTimeAsync(1_000));
    expect(card()).toHaveTextContent("Running");
  });

  it("pause while the browser tab is hidden and catch up on return", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { calls } = renderApp("/projects/p1", {
      api: projectPageApi(aProject(), [anAppListItem()]),
    });
    const fetched = () => calls.filter((c) => c.path === "/api/v1/apps").length;
    await screen.findByRole("list", { name: "Apps" });

    await act(async () => setHidden(true));
    await act(() => vi.advanceTimersByTimeAsync(60_000));
    expect(fetched()).toBe(1);

    await act(async () => setHidden(false));
    await vi.waitFor(() => expect(fetched()).toBe(2));
  });
});

describe("an Image App", () => {
  const image = anApp({
    id: "app8",
    name: "proxy",
    repo_url: "",
    branch: "",
    build_type: "image",
    image: "ghcr.io/example/proxy:1.4",
  });
  const digest = "sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08";

  it("shows its Image in place of repository and branch on its page, and its digest short", async () => {
    renderApp("/apps/app8/settings", {
      api: appPageApi(image, [
        aDeployment({ app_id: "app8", ref: image.image, commit: digest, build_type: "image" }),
      ]),
    });

    const source = await screen.findByRole("region", { name: "Source" });
    expect(await within(source).findByLabelText("Image")).toHaveValue("ghcr.io/example/proxy:1.4");
    expect(within(source).queryByLabelText("Repository")).not.toBeInTheDocument();
    expect(within(source).queryByLabelText("Branch")).not.toBeInTheDocument();
    const live = screen.getByRole("region", { name: "Live Deployment" });
    expect(live).toHaveTextContent(/Revision\s*\S+ @ 9f86d08/);
    expect(within(live).getByTitle(digest)).toHaveTextContent(/^9f86d08$/);
  });

  it("labels each Deployment's revision by the Source it ran, not the App's now", async () => {
    const git = anApp({
      ...image,
      repo_url: "https://github.com/example/proxy.git",
      branch: "main",
      build_type: "dockerfile",
      image: "",
    });
    renderApp("/apps/app8/deployments", {
      api: appPageApi(git, [
        aDeployment({
          id: "dep2",
          app_id: "app8",
          ref: image.image,
          commit: digest,
          build_type: "image",
        }),
        aDeployment({ id: "dep1", app_id: "app8", status: "superseded" }),
      ]),
    });

    const live = await screen.findByRole("region", { name: "Live Deployment" });
    expect(live).toHaveTextContent(/Revision\s*\S+ @ 9f86d08/);
    const history = await screen.findByRole("region", { name: "Deployments" });
    expect(within(history).getByRole("columnheader", { name: "Revision" })).toBeInTheDocument();
  });

  it("shows its Image on its Project's card", async () => {
    renderApp("/projects/p1", {
      api: projectPageApi(aProject(), [anAppListItem({ ...image })]),
    });

    const list = await screen.findByRole("list", { name: "Apps" });
    const card = within(list).getByRole("listitem");
    expect(card).toHaveTextContent(/Image\s*ghcr\.io\/example\/proxy:1\.4/);
    expect(card).not.toHaveTextContent("Branch");
  });
});

describe("an App's page", () => {
  const app = anApp({
    id: "app7",
    name: "shop",
    internal_name: "shop-internal",
    repo_url: "https://github.com/example/shop.git",
    branch: "release",
    build_type: "dockerfile",
    port: 3000,
  });
  const live = aDeployment({
    id: "dep1",
    app_id: "app7",
    ref: "v1",
    commit: "1111111aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    image: "pantalan/shop:1111111",
    status: "live",
  });
  const failed = aDeployment({
    id: "dep2",
    app_id: "app7",
    ref: "v2",
    commit: "2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    status: "failed",
    error: "build failed: exit status 1",
  });
  const queued = aDeployment({
    id: "dep3",
    app_id: "app7",
    ref: "v3",
    commit: "",
    image: "",
    status: "queued",
    finished_at: undefined,
  });

  it("shows what's live under its name", async () => {
    renderApp("/apps/app7", { api: appPageApi(app, [queued, failed, live]) });

    const current = await screen.findByRole("region", { name: "Live Deployment" });
    // One fact: ref @ commit.
    expect(current).toHaveTextContent(/Revision\s*v1 @ 1111111/);
    // Running, though a newer Deployment failed and another is queued.
    expect(screen.getByRole("heading", { level: 1, name: "shop" }).parentElement).toHaveTextContent(
      "Running",
    );
  });

  it("opens on Overview: what's on its way, and its newest Deployments", async () => {
    renderApp("/apps/app7", { api: appPageApi(app, [queued, failed, live]) });

    const tabs = within(await screen.findByRole("navigation", { name: "App" }));
    expect(tabs.getByRole("link", { name: "Overview" })).toHaveAttribute("aria-current", "page");
    expect(await screen.findByRole("region", { name: "Deployment in progress" })).toHaveTextContent(
      "Deploying v3",
    );
    const recent = within(screen.getByRole("region", { name: "Recent Deployments" })).getAllByRole(
      "row",
    );
    expect(recent).toHaveLength(4);
    expect(recent[1]).toHaveTextContent("Queued");
    expect(recent[2]).toHaveTextContent("Failed");
    expect(recent[3]).toHaveTextContent("Live");
  });

  it("shows its live container's memory against its limit and current CPU on Overview", async () => {
    renderApp("/apps/app7", { api: appPageApi({ ...app, memory_limit_mb: 256 }, [failed, live]) });

    const usage = await screen.findByRole("region", { name: "Usage" });
    expect(await within(usage).findByText("100.0 of 256.0 MiB")).toBeInTheDocument();
    expect(within(usage).getByText("12.5%")).toBeInTheDocument();
  });

  it("says its memory has no limit when it sets none, rather than the Node's as one", async () => {
    renderApp("/apps/app7", { api: appPageApi({ ...app, memory_limit_mb: null }, [failed, live]) });

    const usage = await screen.findByRole("region", { name: "Usage" });
    expect(await within(usage).findByText("100.0 MiB, no limit")).toBeInTheDocument();
  });

  it("shows no usage on Overview with no live Deployment", async () => {
    const { calls } = renderApp("/apps/app7", {
      api: appPageApi({ ...app, state: "deploying" }, [queued, failed]),
    });

    await screen.findByRole("region", { name: "Recent Deployments" });
    expect(screen.queryByRole("region", { name: "Usage" })).not.toBeInTheDocument();
    expect(calls.some((c) => c.path.endsWith("/stats"))).toBe(false);
  });

  it("shows no usage on Overview when the live Deployment's container isn't running", async () => {
    const api = appPageApi(app, [failed, live]);
    api["GET /api/v1/apps/app7/stats"] = () => status(409);
    const { calls } = renderApp("/apps/app7", { api });

    await waitFor(() => expect(calls.some((c) => c.path.endsWith("/stats"))).toBe(true));
    await screen.findByRole("region", { name: "Recent Deployments" });
    await waitFor(() =>
      expect(screen.queryByRole("region", { name: "Usage" })).not.toBeInTheDocument(),
    );
  });

  it("says it was killed for running out of memory, when, suggests a higher Limit, and dismisses that", async () => {
    const api = appPageApi({ ...app, out_of_memory_at: "2026-11-02T03:04:05Z" }, [failed, live]);
    api["DELETE /api/v1/apps/app7/out-of-memory"] = () => {
      api["GET /api/v1/apps/app7"] = () => json<App>(appWithDeployments(app, [failed, live]));
      return status(204);
    };
    const { user, calls } = renderApp("/apps/app7", { api });

    const notice = await screen.findByRole("status", { name: "Out of memory" });
    expect(notice).toHaveTextContent("shop was killed for running out of memory");
    expect(notice.querySelector("time")).toHaveAttribute(
      "title",
      expect.stringContaining("Nov 2, 2026, 03:04:05 UTC"),
    );
    expect(within(notice).getByRole("link", { name: "Raise its memory Limit" })).toHaveAttribute(
      "href",
      "/apps/app7/settings#limits",
    );

    await user.click(within(notice).getByRole("button", { name: "Dismiss" }));

    await waitFor(() =>
      expect(screen.queryByRole("status", { name: "Out of memory" })).not.toBeInTheDocument(),
    );
    expect(calls.filter((c) => c.method === "DELETE").map((c) => c.path)).toEqual([
      "/api/v1/apps/app7/out-of-memory",
    ]);
  });

  it("shows no out-of-memory notice when it wasn't killed", async () => {
    renderApp("/apps/app7", { api: appPageApi(app, [failed, live]) });

    await screen.findByRole("region", { name: "Recent Deployments" });
    expect(screen.queryByRole("status", { name: "Out of memory" })).not.toBeInTheDocument();
  });

  it("goes from tab to tab, each at its own address", async () => {
    const { user } = renderApp("/apps/app7", { api: appPageApi(app, [failed, live]) });
    const tabs = within(await screen.findByRole("navigation", { name: "App" }));

    // Ordered by use, each at its own address.
    expect(
      tabs
        .getAllByRole("link")
        .map((l) => [l.textContent?.replace(/\s*\d*$/, ""), l.getAttribute("href")]),
    ).toEqual([
      ["Overview", "/apps/app7"],
      ["Env vars", "/apps/app7/env"],
      ["Deployments", "/apps/app7/deployments"],
      ["Logs", "/apps/app7/logs"],
      ["Usage", "/apps/app7/usage"],
      ["Domains", "/apps/app7/domains"],
      ["Volumes", "/apps/app7/volumes"],
      ["Settings", "/apps/app7/settings"],
    ]);
    // The counts say what's inside.
    expect(await tabs.findByRole("link", { name: "Deployments 2" })).toBeInTheDocument();
    await user.click(tabs.getByRole("link", { name: "Settings" }));

    expect(await screen.findByRole("region", { name: "General" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/apps/app7/settings");
    expect(tabs.getByRole("link", { name: "Settings" })).toHaveAttribute("aria-current", "page");
    expect(tabs.getByRole("link", { name: "Overview" })).not.toHaveAttribute("aria-current");
    expect(screen.queryByRole("region", { name: "Recent Deployments" })).not.toBeInTheDocument();
  });

  it("shows its settings on the Settings tab", async () => {
    renderApp("/apps/app7/settings", { api: appPageApi(app, [queued, failed, live]) });

    const general = await screen.findByRole("region", { name: "General" });
    expect(within(general).getByRole("textbox", { name: "Name" })).toHaveValue(app.name);
    expect(general).toHaveTextContent(/Internal name\s*shop-internal/);
    const source = screen.getByRole("region", { name: "Source" });
    expect(await within(source).findByLabelText("Repository")).toHaveValue(
      "https://github.com/example/shop.git",
    );
    expect(within(source).getByLabelText("Branch")).toHaveValue("release");
    const build = screen.getByRole("region", { name: "Build" });
    expect(within(build).getByLabelText("Build type")).toHaveValue("dockerfile");
    const port = screen.getByRole("region", { name: "Port" });
    expect(within(port).getByRole("textbox", { name: "Port" })).toHaveValue("3000");
  });

  it("shows its whole Deployment history on the Deployments tab", async () => {
    renderApp("/apps/app7/deployments", { api: appPageApi(app, [queued, failed, live]) });

    await screen.findByRole("region", { name: "Deployments" });
    const history = within(screen.getByRole("region", { name: "Deployments" })).getAllByRole("row");
    // The header, then newest first.
    expect(history).toHaveLength(4);
    expect(history[1]).toHaveTextContent("Queued");
    expect(history[1]).toHaveTextContent("v3");
    expect(history[2]).toHaveTextContent("Failed");
    expect(history[2]).toHaveTextContent("2222222");
    expect(history[2]).toHaveTextContent("build failed: exit status 1");
    expect(history[3]).toHaveTextContent("Live");
    expect(history[3]).toHaveTextContent("1111111");
  });

  it("shows the port its live Deployment detected when the App sets none", async () => {
    renderApp("/apps/app7/settings", {
      api: appPageApi({ ...app, port: 0 }, [aDeployment({ ...live, port: 8080 })]),
    });

    const port = await screen.findByRole("region", { name: "Port" });
    expect(within(port).getByRole("textbox", { name: "Port" })).toHaveValue("");
    expect(port).toHaveTextContent("Its live Deployment detected port 8080.");
  });

  it("says the port will be detected when the App sets none and nothing is live", async () => {
    renderApp("/apps/app7/settings", { api: appPageApi({ ...app, port: 0 }, [failed]) });

    const port = await screen.findByRole("region", { name: "Port" });
    expect(within(port).getByRole("textbox", { name: "Port" })).toHaveAttribute(
      "placeholder",
      "Detect automatically",
    );
    expect(port).not.toHaveTextContent("detected");
  });

  it("says when nothing is live and it has never been deployed", async () => {
    renderApp("/apps/app7", { api: appPageApi({ ...app, state: "not_deployed" }, []) });

    const current = await screen.findByRole("region", { name: "Live Deployment" });
    expect(current).toHaveTextContent("No live Deployment, so nothing is serving it.");
    expect(screen.queryByRole("region", { name: "Recent Deployments" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "App Log" })).not.toBeInTheDocument();
    expect(screen.getByText("Not deployed")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Deployments 0" })).toBeInTheDocument();
    expect(
      screen.queryByRole("region", { name: "Deployment in progress" }),
    ).not.toBeInTheDocument();
  });

  it("before its first Deployment, shows what it will run with, each with where to change it, and Deploy", async () => {
    renderApp("/apps/app7", {
      api: appPageApi({ ...app, state: "not_deployed", domains: [] }, []),
    });

    const first = await screen.findByRole("region", { name: "Before the first Deployment" });
    expect(first).toHaveTextContent("https://github.com/example/shop.git on release");
    expect(first).toHaveTextContent("None: only Apps in its Project will reach it");
    expect(
      within(first)
        .getAllByRole("link", { name: "Change" })
        .map((l) => l.getAttribute("href")),
    ).toEqual([
      "/apps/app7/settings#source",
      "/apps/app7/settings#port",
      "/apps/app7/env",
      "/apps/app7/domains",
    ]);
    expect(within(first).getByRole("button", { name: "Deploy" })).toBeInTheDocument();
  });

  it("before its first Deployment, lands Change next to Port on the Port panel, its field focused", async () => {
    const { user } = renderApp("/apps/app7", {
      api: appPageApi({ ...app, state: "not_deployed", domains: [] }, []),
    });

    const first = await screen.findByRole("region", { name: "Before the first Deployment" });
    await user.click(within(first).getAllByRole("link", { name: "Change" })[1]!);

    const port = await screen.findByRole("region", { name: "Port" });
    await waitFor(() => expect(within(port).getByRole("textbox", { name: "Port" })).toHaveFocus());
  });

  it("before its first Deployment, lands Change next to Source on the Source panel, its first field focused", async () => {
    const { user } = renderApp("/apps/app7", {
      api: appPageApi({ ...app, state: "not_deployed", domains: [] }, []),
    });

    const first = await screen.findByRole("region", { name: "Before the first Deployment" });
    await user.click(within(first).getAllByRole("link", { name: "Change" })[0]!);

    const source = await screen.findByRole("region", { name: "Source" });
    await waitFor(() => expect(within(source).getByLabelText("Repository")).toHaveFocus());
  });

  it("lands Raise its memory Limit on the Limits panel, its first field focused", async () => {
    const { user } = renderApp("/apps/app7", {
      api: appPageApi({ ...app, out_of_memory_at: "2026-11-02T03:04:05Z" }, [failed, live]),
    });

    const notice = await screen.findByRole("status", { name: "Out of memory" });
    await user.click(within(notice).getByRole("link", { name: "Raise its memory Limit" }));

    const limits = await screen.findByRole("region", { name: "Limits" });
    await waitFor(() => expect(within(limits).getByLabelText(/CPU limit/)).toHaveFocus());
  });

  it("offers the API's deploy call to copy on its Settings tab", async () => {
    renderApp("/apps/app7/settings", { api: appPageApi(app, []) });

    const api = await screen.findByRole("region", { name: "API" });
    expect(api).toHaveTextContent(
      `curl -X POST ${window.location.origin}/api/v1/apps/app7/deployments -H "Authorization: Bearer $PANTALAN_ADMIN_TOKEN"`,
    );
  });

  it("shows where it is as breadcrumbs: Projects, its Project, the App", async () => {
    renderApp("/apps/app7", {
      api: appPageApi(app, [live], aProject({ id: "p1", name: "Storefront" })),
    });

    await screen.findByRole("heading", { level: 1, name: app.name });
    const crumbs = within(screen.getByRole("navigation", { name: "Breadcrumb" }));
    expect(await crumbs.findByRole("link", { name: "Storefront" })).toHaveAttribute(
      "href",
      "/projects/p1",
    );
    expect(crumbs.getByRole("link", { name: "Projects" })).toHaveAttribute("href", "/projects");
    expect(crumbs.getAllByRole("link")).toHaveLength(2);
    expect(crumbs.getByText(app.name)).toHaveAttribute("aria-current", "page");
  });

  it("switches directly to another App in the same Project", async () => {
    const sibling = anApp({ id: "worker", name: "Worker" });
    const outside = anApp({ id: "outside", name: "Outside", project_id: "other" });
    const { user } = renderApp("/apps/app7", {
      api: {
        ...appPageApi(app, [live]),
        ...appPageApi(sibling),
        ...appsListApi([app, sibling, outside].map((item) => anAppListItem(item))),
      },
    });

    await user.click(await screen.findByRole("button", { name: "Switch App" }));
    const picker = within(await screen.findByRole("dialog", { name: "Apps in this Project" }));
    const worker = await picker.findByRole("link", { name: "Worker" });
    expect(picker.queryByRole("link", { name: "Outside" })).not.toBeInTheDocument();
    expect(picker.queryByRole("link", { name: app.name })).not.toBeInTheDocument();
    await user.click(worker);
    expect(await screen.findByRole("heading", { name: "Worker", level: 1 })).toBeVisible();
    expect(window.location.pathname).toBe("/apps/worker");
  });

  it("explains when there are no other Apps and retries a failed list on reopen", async () => {
    const list = vi
      .fn()
      .mockImplementationOnce(() => status(503))
      .mockImplementation(() => json([anAppListItem(app)]));
    const { user } = renderApp("/apps/app7", {
      api: { ...appPageApi(app, [live]), "GET /api/v1/apps": list },
    });

    const switcher = await screen.findByRole("button", { name: "Switch App" });
    await user.click(switcher);
    await screen.findByText("Couldn't load Apps. Close and reopen to retry.");
    await user.keyboard("{Escape}");
    await user.click(switcher);
    expect(await screen.findByText("No other Apps in this Project.")).toBeVisible();
  });

  it("is reached from its Project's page and left with back and forward", async () => {
    const { user } = renderApp("/projects/p1", {
      api: { ...projectPageApi(aProject(), [anAppListItem(app)]), ...appPageApi(app, [live]) },
    });

    await user.click(await screen.findByRole("link", { name: "shop" }));
    expect(await screen.findByRole("heading", { level: 1, name: "shop" })).toBeInTheDocument();
    expect(window.location.pathname).toBe("/apps/app7");
    // Under Projects in the sidebar.
    const sidebar = within(screen.getByRole("navigation", { name: "Dashboard" }));
    expect(sidebar.getByRole("link", { name: "Projects" })).toHaveAttribute("aria-current", "page");

    window.history.back();
    expect(await screen.findByRole("list", { name: "Apps" })).toBeInTheDocument();
    window.history.forward();
    expect(await screen.findByRole("heading", { level: 1, name: "shop" })).toBeInTheDocument();
  });

  it("shows a not-found page for an unknown App ID", async () => {
    renderApp("/apps/nosuch", { api: unknownAppApi("nosuch") });

    expect(await screen.findByRole("heading", { name: "App not found" })).toBeInTheDocument();
    expect(screen.getByText(/No App has the ID/)).toHaveTextContent("nosuch");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to Projects" })).toHaveAttribute(
      "href",
      "/projects",
    );
  });
});
