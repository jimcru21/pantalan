import { screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { GitHubBranch, GitHubRepository } from "@/api/generated/domain";
import type { App, ErrorResponse, GitHubConnection } from "@/api/generated/httpapi";
import { appPageApi } from "@/test/app-fixtures";
import { aGitHubConnection, anApp, aProject } from "@/test/fixtures";
import { json, type Api } from "@/test/network";
import { openNewApp, projectsListApi } from "@/test/project-fixtures";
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

// The suggestions a combobox offers: its listbox's options.
function offered(input: HTMLElement): string[] {
  const list = document.getElementById(input.getAttribute("aria-controls") ?? "");
  return [...(list?.querySelectorAll("[role=option]") ?? [])].map((o) => o.textContent ?? "");
}

const gitHubFails = () =>
  json<ErrorResponse>(
    { error: "github: GET /installation/repositories: 503 Service Unavailable" },
    { status: 502 },
  );

describe("the App form's GitHub source", () => {
  it("opens with the Connection preselected and picks a repo, then a branch, starting on its default", async () => {
    const { user, calls, dialog } = await openNewApp({
      ...appPageApi(anApp({ id: "app9" }), []),
      ...githubApi([acme]),
      "POST /api/v1/apps": () => json<App>(anApp({ id: "app9" }), { status: 201 }),
    });
    const d = within(dialog);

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

  it("filters the repo list as you type and picks by keyboard or click", async () => {
    const { user, dialog } = await openNewApp(githubApi([acme]));
    const d = within(dialog);
    const repo = await d.findByRole("combobox", { name: "Repository" });
    await vi.waitFor(() => expect(offered(repo)).toEqual(["acme/shop", "acme/blog"]));

    await user.type(repo, "blo");
    expect(d.getByRole("listbox", { name: "Repositories" })).toBeVisible();
    expect(offered(repo)).toEqual(["acme/blog"]);
    await user.keyboard("{ArrowDown}{Enter}");
    expect(repo).toHaveValue("acme/blog");
    expect(d.getByLabelText("Branch")).toHaveValue("trunk");
    expect(dialog).toHaveAttribute("open"); // Enter picked, it didn't submit

    await user.click(repo);
    await user.click(d.getByRole("option", { name: "acme/shop" }));
    expect(repo).toHaveValue("acme/shop");
    expect(d.queryByRole("listbox", { name: "Repositories" })).not.toBeInTheDocument();
  });

  it("has a Git URL tab with the pasted URL and free-text branch, as before", async () => {
    const { user, dialog } = await openNewApp(githubApi([acme]));
    const d = within(dialog);

    await user.click(await d.findByRole("tab", { name: "Git URL" }));

    expect(d.getByRole("textbox", { name: "Repository" })).toHaveValue("");
    expect(d.getByRole("textbox", { name: "Branch" })).toHaveValue("main");
  });

  it("offers Connect GitHub when there is no Connection", async () => {
    const { user, dialog } = await openNewApp(githubApi([]));
    const d = within(dialog);

    await user.click(await d.findByRole("tab", { name: "GitHub" }));

    expect(d.getByRole("link", { name: "Connect GitHub" })).toHaveAttribute(
      "href",
      "/github-connections",
    );
    expect(d.queryByLabelText("Connection")).not.toBeInTheDocument();
  });

  it("shows GitHub failing inline, with a way to paste a URL instead", async () => {
    const { user, dialog } = await openNewApp({
      ...githubApi([acme]),
      "GET /api/v1/github-connections/conn1/repositories": gitHubFails,
    });
    const d = within(dialog);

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
  // app7's Settings tab, at its Source panel.
  async function openSource(api: Api) {
    const view = renderApp("/apps/app7/settings", { api });
    const panel = await screen.findByRole("region", { name: "Source" });
    return { ...view, panel, d: within(panel) };
  }

  it("opens on the GitHub tab when a Connection covers the repo's owner", async () => {
    const app = anApp({ id: "app7", repo_url: "https://github.com/ACME/blog.git", branch: "dev" });
    const { d } = await openSource(editApi(app, [acme]));

    expect(await d.findByRole("tab", { name: "GitHub", selected: true })).toBeInTheDocument();
    expect(await d.findByLabelText("Repository")).toHaveValue("acme/blog");
    expect(d.getByLabelText("Branch")).toHaveValue("dev");
  });

  it("opens on the Git URL tab when no Connection covers the repo's owner", async () => {
    const app = anApp({ id: "app7", repo_url: "https://gitlab.com/acme/blog.git" });
    const { d } = await openSource(editApi(app, [acme]));

    expect(await d.findByRole("tab", { name: "Git URL", selected: true })).toBeInTheDocument();
    expect(d.getByRole("textbox", { name: "Repository" })).toHaveValue(
      "https://gitlab.com/acme/blog.git",
    );
  });

  it("shows a saved repo the Connection no longer reads, and still saves it", async () => {
    const app = anApp({ id: "app7", repo_url: "https://github.com/acme/secret", branch: "main" });
    let sent: unknown;
    const { user, d } = await openSource({
      ...editApi(app, [acme]),
      "PUT /api/v1/apps/app7": async (req) => {
        sent = await req.json();
        return json<App>(app);
      },
    });

    const repo = await d.findByLabelText("Repository");
    expect(await d.findByText("Not readable by this Connection")).toBeInTheDocument();
    expect(repo).toHaveValue("acme/secret");
    await user.click(d.getByRole("button", { name: "Save Source" }));

    expect(await d.findByRole("status")).toHaveTextContent("Saved");
    expect(sent).toMatchObject({ repo_url: "https://github.com/acme/secret", branch: "main" });
  });
});
