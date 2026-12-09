import { screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { GitHubBranch, GitHubRepository } from "@/api/generated/domain";
import type { App, ErrorResponse, GitHubConnection } from "@/api/generated/httpapi";
import { appPageApi } from "@/test/app-fixtures";
import { aGitHubConnection, anApp, aProject } from "@/test/fixtures";
import { json, type Api } from "@/test/network";
import { projectPageApi, projectsListApi } from "@/test/project-fixtures";
import { renderApp } from "@/test/render";

const acme = aGitHubConnection();
const shop: GitHubRepository = {
  full_name: "acme/shop",
  url: "https://github.com/acme/shop",
  default_branch: "main",
  private: true,
};
const blog: GitHubRepository = {
  full_name: "acme/blog",
  url: "https://github.com/acme/blog",
  default_branch: "trunk",
  private: false,
};

// The GitHub Connections, acme's repos and the branches of each.
function githubApi(conns: GitHubConnection[], repos: GitHubRepository[] = [shop, blog]): Api {
  const api: Api = {
    "GET /api/v1/github-connections": () => json<GitHubConnection[]>(conns),
    "GET /api/v1/github-connections/conn1/repositories": () => json<GitHubRepository[]>(repos),
  };
  for (const [repo, names] of [
    ["acme/shop", ["main"]],
    ["acme/blog", ["trunk", "dev", "release"]],
  ] as const) {
    api[`GET /api/v1/github-connections/conn1/repositories/${repo}/branches`] = () =>
      json<GitHubBranch[]>(names.map((name) => ({ name })));
  }
  return api;
}

// The suggestions a searchable input offers: its datalist's options.
function offered(input: HTMLElement): string[] {
  const list = document.getElementById(input.getAttribute("list") ?? "");
  return [...(list?.querySelectorAll("option") ?? [])].map((o) => o.value);
}

const gitHubFails = () =>
  json<ErrorResponse>(
    { error: "github: GET /installation/repositories: 503 Service Unavailable" },
    { status: 502 },
  );

// The Project page with New App clicked; d queries the New App dialog.
async function openNewApp(api: Api) {
  const r = renderApp("/projects/p1", { api: { ...projectPageApi(aProject(), []), ...api } });
  await r.user.click(await screen.findByRole("button", { name: "New App" }));
  return { ...r, d: within(screen.getByRole("dialog", { name: "New App" })) };
}

describe("the App form's GitHub source", () => {
  it("opens with the Connection preselected and picks a repo, then a branch, starting on its default", async () => {
    const { user, calls, d } = await openNewApp({
      ...githubApi([acme]),
      "POST /api/v1/apps": () => json<App>(anApp({ id: "app9" }), { status: 201 }),
      ...appPageApi(anApp({ id: "app9" }), []),
    });

    expect(await d.findByRole("tab", { name: "GitHub", selected: true })).toBeInTheDocument();
    expect(d.getByLabelText("Connection")).toHaveValue("conn1");
    expect(
      d.getByRole("link", { name: "Repo not listed? Choose repositories on GitHub" }),
    ).toHaveAttribute("href", acme.repositories_url);
    await vi.waitFor(() =>
      expect(offered(d.getByLabelText("Repository"))).toEqual(["acme/shop", "acme/blog"]),
    );

    await user.type(d.getByLabelText("Repository"), "acme/blog");

    const branch = d.getByLabelText("Branch");
    expect(branch).toHaveValue("trunk");
    expect(d.getByRole("link", { name: "View Repository" })).toHaveAttribute("href", blog.url);
    await vi.waitFor(() => expect(offered(branch)).toEqual(["trunk", "dev", "release"]));
    await user.clear(branch);
    await user.type(branch, "nosuch");
    await user.tab();
    expect(branch).toHaveValue("trunk"); // pick-only: back to the last branch picked
    await user.clear(branch);
    await user.type(branch, "release");
    await user.type(d.getByLabelText("Name"), "blog");
    await user.click(d.getByRole("button", { name: "Create App" }));

    await screen.findByRole("heading", { level: 1, name: "hello" });
    const post = calls.find((c) => c.method === "POST");
    expect(await post?.request.json()).toMatchObject({
      repo_url: "https://github.com/acme/blog",
      branch: "release",
    });
  });

  it("has a Git URL tab with the pasted URL and free-text branch, as before", async () => {
    const { user, d } = await openNewApp(githubApi([acme]));

    await user.click(await d.findByRole("tab", { name: "Git URL" }));

    expect(d.getByRole("textbox", { name: "Repository" })).toHaveValue("");
    expect(d.getByRole("textbox", { name: "Branch" })).toHaveValue("main");
  });

  it("offers Connect GitHub when there is no Connection", async () => {
    const { user, d } = await openNewApp(githubApi([]));

    await user.click(await d.findByRole("tab", { name: "GitHub" }));

    expect(d.getByRole("link", { name: "Connect GitHub" })).toHaveAttribute(
      "href",
      "/github-connections",
    );
    expect(d.queryByLabelText("Connection")).not.toBeInTheDocument();
  });

  it("shows GitHub failing inline, with a way to paste a URL instead", async () => {
    const { user, d } = await openNewApp({
      ...githubApi([acme]),
      "GET /api/v1/github-connections/conn1/repositories": gitHubFails,
    });

    const alert = await d.findByRole("alert");
    expect(alert).toHaveTextContent("503 Service Unavailable");
    await user.click(within(alert).getByRole("button", { name: "Paste a URL instead" }));

    expect(d.getByRole("tab", { name: "Git URL", selected: true })).toBeInTheDocument();
    expect(d.getByRole("textbox", { name: "Repository" })).toBeInTheDocument();
  });
});

describe("editing an App's source", () => {
  const editApi = (app: App, conns: GitHubConnection[], repos?: GitHubRepository[]) => ({
    ...appPageApi(app, []),
    ...projectsListApi([aProject()]),
    ...githubApi(conns, repos),
  });

  it("opens on the GitHub tab when a Connection covers the repo's owner", async () => {
    const app = anApp({ id: "app7", repo_url: "https://github.com/ACME/blog.git", branch: "dev" });
    renderApp("/apps/app7/edit", { api: editApi(app, [acme]) });

    expect(await screen.findByRole("tab", { name: "GitHub", selected: true })).toBeInTheDocument();
    expect(await screen.findByLabelText("Repository")).toHaveValue("acme/blog");
    expect(screen.getByLabelText("Branch")).toHaveValue("dev");
  });

  it("opens on the Git URL tab when no Connection covers the repo's owner", async () => {
    const app = anApp({ id: "app7", repo_url: "https://gitlab.com/acme/blog.git" });
    renderApp("/apps/app7/edit", { api: editApi(app, [acme]) });

    expect(await screen.findByRole("tab", { name: "Git URL", selected: true })).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Repository" })).toHaveValue(
      "https://gitlab.com/acme/blog.git",
    );
  });

  it("shows a saved repo the Connection no longer reads, and still saves it", async () => {
    const app = anApp({ id: "app7", repo_url: "https://github.com/acme/secret", branch: "main" });
    let sent: unknown;
    const { user } = renderApp("/apps/app7/edit", {
      api: {
        ...editApi(app, [acme]),
        "PUT /api/v1/apps/app7": async (req) => {
          sent = await req.json();
          return json<App>(app);
        },
      },
    });

    const repo = await screen.findByLabelText("Repository");
    expect(await screen.findByText("Not readable by this Connection")).toBeInTheDocument();
    expect(repo).toHaveValue("acme/secret");
    await user.click(screen.getByRole("button", { name: "Save" }));

    await screen.findByRole("heading", { level: 1, name: "hello" });
    expect(sent).toMatchObject({ repo_url: "https://github.com/acme/secret", branch: "main" });
  });
});
