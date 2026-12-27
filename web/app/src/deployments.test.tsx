import { act, screen, waitFor, within } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { createAgent } from "@ui-sdk/react/agent";
import { describe, expect, it, vi } from "vitest";
import { deploymentsServer, unknownDeploymentApi } from "@/test/deployment-fixtures";
import type { Deployment } from "@/api/generated/domain";
import { aDeployment, anApp, appWithDeployments } from "@/test/fixtures";
import { json } from "@/test/network";
import { renderApp } from "@/test/render";

const app = anApp({ id: "app7", name: "shop", branch: "release" });
const appPath = "/api/v1/apps/app7";
const historyPath = `${appPath}/deployments`;
const live = aDeployment({
  id: "dep-live",
  app_id: "app7",
  ref: "v1",
  commit: "1111111aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  image: "pantalan/app7:dep-live",
  status: "live",
});

// The rows of a region's table, header first.
function rows(region: string) {
  return within(screen.getByRole("region", { name: region })).getAllByRole("row");
}

// The Deployments waiting behind the running one, in the order they run.
function queue() {
  return within(screen.getByRole("region", { name: "Queue" })).getAllByRole("listitem");
}

// The running Deployment's block.
function running() {
  return screen.getByRole("region", { name: "Deployment in progress" });
}

// The running Deployment's current step.
function currentStep() {
  return within(running())
    .getAllByRole("listitem")
    .find((s) => s.getAttribute("aria-current") === "step");
}

async function clickDeploy(user: UserEvent, label: string) {
  if (label === "Deploy without cache") {
    await user.click(await screen.findByRole("button", { name: "Deploy options" }));
  }
  await user.click(await screen.findByRole("button", { name: label }));
}

describe("the Deploy button", () => {
  it.each(["Deploy", "Deploy without cache"])(
    "%s checks fresh Volume removals and waits for confirmation",
    async (label) => {
      const server = deploymentsServer(app, [live]);
      const { user, calls } = renderApp("/apps/app7/deployments", { api: server.api });
      await screen.findByRole("button", { name: "Deploy" });
      const volume = { id: "v1", path: "/uploads", created_at: app.created_at };
      server.api[`GET ${appPath}`] = () =>
        json(
          appWithDeployments(
            {
              ...app,
              volumes: [
                { ...volume, removed: true },
                { ...volume, id: "v2", path: "/keep", removed: false },
              ],
            },
            [live],
          ),
        );

      await clickDeploy(user, label);
      const prompt = within(
        await screen.findByRole("dialog", { name: "Deploy and delete Volume files?" }),
      );
      expect(prompt.getByText("/uploads")).toBeVisible();
      expect(prompt.queryByText("/keep")).not.toBeInTheDocument();
      expect(prompt.getByRole("link", { name: "Review Volumes" })).toHaveAttribute(
        "href",
        "/apps/app7/volumes",
      );
      const cancel = prompt.getByRole("button", { name: "Cancel" });
      expect(cancel).toHaveFocus();
      await user.click(cancel);
      expect(calls.filter(({ method }) => method === "POST")).toHaveLength(0);

      await clickDeploy(user, label);
      const confirm = await screen.findByRole("button", { name: "Deploy and delete files" });
      expect(calls.filter(({ method }) => method === "POST")).toHaveLength(0);
      await user.click(confirm);

      await waitFor(() => expect(calls.filter(({ method }) => method === "POST")).toHaveLength(1));
      const post = calls.find(({ method }) => method === "POST")!;
      expect(post.path).toBe(historyPath);
      if (label === "Deploy without cache") {
        await expect(post.request.json()).resolves.toEqual({ no_cache: true });
      } else {
        await expect(post.request.text()).resolves.toBe("");
      }
    },
  );

  it("does not deploy when pending Volume removals cannot be checked", async () => {
    const server = deploymentsServer(app, [live]);
    const { user, calls } = renderApp("/apps/app7", { api: server.api });
    const deploy = await screen.findByRole("button", { name: "Deploy" });
    server.api[`GET ${appPath}`] = () => json({ error: "storage unavailable" }, { status: 500 });

    await user.click(deploy);

    expect(await screen.findByText(/Couldn't check for pending Volume deletions/)).toBeVisible();
    expect(calls.filter(({ method }) => method === "POST")).toHaveLength(0);
    expect(deploy).toBeEnabled();
  });

  it("queues a Git Deployment without cache and leaves ordinary Deploy available", async () => {
    const server = deploymentsServer(app, [live]);
    const { user, calls } = renderApp("/apps/app7", { api: server.api });
    const release = server.holdNextDeploy();

    const options = await screen.findByRole("button", { name: "Deploy options" });
    expect(screen.queryByText(/package caches may still be reused/i)).not.toBeInTheDocument();
    await user.click(options);
    const bypass = await screen.findByRole("button", { name: "Deploy without cache" });
    expect(bypass).toHaveAccessibleDescription(
      /package caches may still be reused; base images aren’t force-pulled/i,
    );
    const agent = createAgent();
    expect(agent.snapshot().map((entry) => entry.label)).toContain("Deploy without cache");
    await user.click(bypass);

    const pending = await screen.findByRole("button", { name: /Deploying without cache…/ });
    expect(within(pending).getByRole("img", { name: "In progress" })).toBeInTheDocument();
    expect(pending).toBeDisabled();
    expect(options).toBeDisabled();
    const [post] = calls.filter((c) => c.method === "POST");
    expect(post?.path).toBe(historyPath);
    await expect(post?.request.json()).resolves.toEqual({ no_cache: true });

    release();
    await within(screen.getByRole("region", { name: "Recent Deployments" })).findByText("Queued");
    expect(screen.getByRole("button", { name: "Deploy" })).toBeEnabled();
  });

  it("offers only ordinary Deploy for an Image App", async () => {
    const server = deploymentsServer(anApp({ ...app, build_type: "image", image: "busybox" }), [
      live,
    ]);
    renderApp("/apps/app7", { api: server.api });
    expect(await screen.findByRole("button", { name: "Deploy" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Deploy options" })).not.toBeInTheDocument();
  });

  it("deploys the branch's latest commit and shows the queued Deployment", async () => {
    const server = deploymentsServer(app, [live]);
    const { user, calls } = renderApp("/apps/app7", { api: server.api });

    await user.click(await screen.findByRole("button", { name: "Deploy" }));

    const [deploy, ...more] = calls.filter((c) => c.method === "POST");
    expect(more).toHaveLength(0);
    expect(deploy?.path).toBe("/api/v1/apps/app7/deployments");
    await expect(deploy?.request.text()).resolves.toBe("");
    // Newest first, under the header.
    await within(screen.getByRole("region", { name: "Recent Deployments" })).findByText("Queued");
    expect(rows("Recent Deployments")[1]).toHaveTextContent("dep-1");
    expect(rows("Recent Deployments")[2]).toHaveTextContent("Live");
    expect(within(running()).getByRole("heading")).toHaveTextContent("Deploying release");
    expect(currentStep()).toHaveTextContent(/^1Queued/);
    expect(screen.queryByRole("region", { name: "Queue" })).not.toBeInTheDocument();
  });

  it("shows a spinner and Deploying… while its request is in flight, and ignores a second press", async () => {
    const server = deploymentsServer(app, [live]);
    const { user, calls } = renderApp("/apps/app7", { api: server.api });
    const release = server.holdNextDeploy();

    await user.click(await screen.findByRole("button", { name: "Deploy" }));

    const pending = await screen.findByRole("button", { name: /Deploying…/ });
    expect(within(pending).getByRole("img", { name: "In progress" })).toBeInTheDocument();
    expect(pending).toBeDisabled();
    await user.click(pending);
    expect(calls.filter((c) => c.method === "POST")).toHaveLength(1);

    release();
    expect(await screen.findByRole("button", { name: "Deploy" })).toBeEnabled();
  });

  it("queues another Deployment for each click once the last is queued: the first runs, the rest wait in order", async () => {
    const server = deploymentsServer(app, [live]);
    const { user, calls } = renderApp("/apps/app7", { api: server.api });

    for (const id of ["dep-1", "dep-2", "dep-3"]) {
      const deploy = await screen.findByRole("button", { name: "Deploy" });
      await waitFor(() => expect(deploy).toBeEnabled());
      await user.click(deploy);
      await within(screen.getByRole("region", { name: "Recent Deployments" })).findByText(id);
    }
    await within(screen.getByRole("region", { name: "Queue" })).findByText("dep-3");

    expect(calls.filter((c) => c.method === "POST")).toHaveLength(3);
    // The queue runs oldest first: dep-1 runs, dep-2 then dep-3 wait.
    expect(currentStep()).toHaveTextContent("Queued");
    expect(queue()).toHaveLength(2);
    expect(queue()[0]).toHaveTextContent(/1.*dep-2.*Queued/);
    expect(queue()[1]).toHaveTextContent(/2.*dep-3.*Queued/);
    // The history stays newest first.
    const history = rows("Recent Deployments");
    expect(history[1]).toHaveTextContent("dep-3");
    expect(history[2]).toHaveTextContent("dep-2");
    expect(history[3]).toHaveTextContent("dep-1");
  });

  it("moves the queued Deployment's status on screen every 2 s until it is final", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const server = deploymentsServer(app, [live]);
    const { user, calls } = renderApp("/apps/app7", { api: server.api });
    const historyReads = () =>
      calls.filter((c) => c.method === "GET" && c.path === "/api/v1/apps/app7/deployments").length;

    await user.click(await screen.findByRole("button", { name: "Deploy" }));
    await screen.findByRole("region", { name: "Deployment in progress" });
    expect(currentStep()).toHaveTextContent("Queued");

    server.set("dep-1", { status: "building", commit: "2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" });
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(currentStep()).toHaveTextContent("Building");
    expect(within(running()).getByRole("heading")).toHaveTextContent(
      "Deploying release at 2222222",
    );

    server.set("dep-1", { status: "starting" });
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(currentStep()).toHaveTextContent("Starting");

    server.set("dep-1", { status: "live", finished_at: "2026-11-09T12:01:00Z" });
    server.set("dep-live", { status: "superseded" });
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(
      screen.queryByRole("region", { name: "Deployment in progress" }),
    ).not.toBeInTheDocument();
    expect(rows("Recent Deployments")[1]).toHaveTextContent(/dep-1.*Live|Live.*dep-1/);
    expect(screen.getByRole("region", { name: "Live Deployment" })).toHaveTextContent("2222222");

    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(historyReads()).toBe(0);
  });

  it.each(["Deploy", "Deploy without cache"])(
    "says why when the server refuses %s",
    async (name) => {
      const { user } = renderApp("/apps/app7", {
        api: {
          ...deploymentsServer(app, [live]).api,
          "POST /api/v1/apps/app7/deployments": () =>
            json({ error: "deploy queue is full" }, { status: 503 }),
        },
      });

      await clickDeploy(user, name);

      expect(await screen.findByRole("alert")).toHaveTextContent(
        "Couldn't start a Deployment: deploy queue is full",
      );
    },
  );

  it("shows nothing in progress and no queue when every Deployment has finished", async () => {
    renderApp("/apps/app7", { api: deploymentsServer(app, [live]).api });

    await screen.findByRole("region", { name: "Recent Deployments" });
    expect(
      screen.queryByRole("region", { name: "Deployment in progress" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Queue" })).not.toBeInTheDocument();
  });
});

describe("Took in the Recent Deployments", () => {
  it("counts from when a Deployment started, or from when it was queued if it never started", async () => {
    const quick = aDeployment({
      ...live,
      created_at: "2026-11-09T12:00:00Z",
      started_at: "2026-11-09T12:02:00Z",
      finished_at: "2026-11-09T12:02:04Z",
    });
    const neverStarted = aDeployment({
      id: "dep-never",
      app_id: "app7",
      status: "failed",
      error: "enqueue: queue closed",
      created_at: "2026-11-09T13:00:00Z",
      finished_at: "2026-11-09T13:00:03Z",
    });
    renderApp("/apps/app7", { api: deploymentsServer(app, [quick, neverStarted]).api });

    await screen.findByRole("region", { name: "Recent Deployments" });
    const took = (row: HTMLElement) => within(row).getAllByRole("cell").at(-1);
    const [, never, quicker] = rows("Recent Deployments");
    expect(never).toHaveTextContent("dep-never");
    expect(took(never!)).toHaveTextContent(/^3s$/);
    expect(quicker).toHaveTextContent("dep-live");
    expect(took(quicker!)).toHaveTextContent(/^4s$/);
  });
});

describe("Started", () => {
  const started = aDeployment({
    ...live,
    created_at: "2026-11-09T12:00:00Z",
    started_at: "2026-11-09T12:02:00Z",
    finished_at: "2026-11-09T12:02:04Z",
  });
  const neverStarted = aDeployment({
    id: "dep-never",
    app_id: "app7",
    status: "failed",
    error: "enqueue: queue closed",
    created_at: "2026-11-09T13:00:00Z",
    finished_at: "2026-11-09T13:00:03Z",
  });
  const api = () => deploymentsServer(app, [started, neverStarted]).api;
  // The cell of a table row under the given header.
  const cell = (region: string, row: number, header: string) => {
    const [head, ...body] = rows(region);
    const at = within(head!)
      .getAllByRole("columnheader")
      .findIndex((h) => h.textContent === header);
    return within(body[row]!).getAllByRole("cell")[at];
  };
  // The Started cell shows how long ago; its UTC time is on hover.
  const startedTitle = (region: string, row: number) =>
    cell(region, row, "Started")?.querySelector("time")?.getAttribute("title");

  it("shows when a Deployment left the queue, or when it was queued if it never did", async () => {
    renderApp("/apps/app7", { api: api() });
    await screen.findByRole("region", { name: "Recent Deployments" });
    expect(startedTitle("Recent Deployments", 0)).toContain("13:00:00 UTC");
    expect(startedTitle("Recent Deployments", 1)).toContain("12:02:00 UTC");
  });

  it("shows when it left the queue in the Deployments history", async () => {
    renderApp("/apps/app7/deployments", { api: api() });
    await screen.findByRole("region", { name: "Deployments" });
    expect(startedTitle("Deployments", 1)).toContain("12:02:00 UTC");
  });

  it("shows when it left the queue in the Deployment's window", async () => {
    const { user } = renderApp("/apps/app7", { api: api() });
    await user.click(await screen.findByRole("button", { name: "dep-live" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("Started").parentElement).toHaveTextContent("12:02:00");
  });

  it("shows when it was queued and when it started on its page", async () => {
    renderApp("/apps/app7/deployments/dep-live", { api: api() });
    expect((await screen.findByText("Started")).parentElement).toHaveTextContent("12:02:00");
    expect(screen.getByText("Queued").parentElement).toHaveTextContent("12:00:00");
  });
});

describe("a Deployment in progress", () => {
  const building = aDeployment({
    id: "dep-run",
    app_id: "app7",
    ref: "v2",
    commit: "2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    image: "",
    status: "building",
    created_at: "2026-11-09T15:14:02Z",
    finished_at: undefined,
  });

  // The four steps, in order.
  function steps() {
    return within(screen.getByRole("region", { name: "Deployment in progress" })).getAllByRole(
      "listitem",
    );
  }

  it("shows what is deployed and its four steps, the current one marked", async () => {
    renderApp("/apps/app7", { api: deploymentsServer(app, [live, building]).api });

    const block = await screen.findByRole("region", { name: "Deployment in progress" });
    expect(within(block).getByRole("heading")).toHaveTextContent("Deploying v2 at 2222222");
    expect(steps().map((s) => s.textContent)).toEqual([
      expect.stringMatching(/^✓Queued, done/),
      expect.stringMatching(/^2Building/),
      expect.stringMatching(/^3Starting/),
      expect.stringMatching(/^4Live$/),
    ]);
    expect(steps().map((s) => s.getAttribute("aria-current"))).toEqual([null, "step", null, null]);
  });

  it("ticks the time since it started", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.setSystemTime("2026-11-09T15:16:00Z");
    const started = { ...building, started_at: "2026-11-09T15:14:55Z" };
    renderApp("/apps/app7", { api: deploymentsServer(app, [live, started]).api });

    const block = await screen.findByRole("region", { name: "Deployment in progress" });
    expect(within(block).getByRole("timer")).toHaveTextContent("1m 5s");
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(within(block).getByRole("timer")).toHaveTextContent("1m 7s");
  });

  it("says Queued, not a time, until it starts", async () => {
    const queued = { ...building, status: "queued" as const, commit: "" };
    renderApp("/apps/app7", { api: deploymentsServer(app, [live, queued]).api });

    const block = await screen.findByRole("region", { name: "Deployment in progress" });
    expect(within(block).getByRole("timer")).toHaveTextContent(/^Queued$/);
  });

  it("opens its Deployment Log", async () => {
    const { user } = renderApp("/apps/app7", {
      api: {
        ...deploymentsServer(app, [live, building]).api,
        "GET /api/v1/apps/app7/deployments/dep-run/logs": () => json([]),
      },
    });

    await user.click(await screen.findByRole("button", { name: "View Deployment Log" }));

    expect(await screen.findByRole("dialog")).toHaveAccessibleName(/Deployment dep-run/);
  });
});

describe("a Deployment's page", () => {
  const failed = aDeployment({
    id: "dep-bad",
    app_id: "app7",
    ref: "v2",
    commit: "2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    image: "pantalan/app7:dep-bad",
    status: "failed",
    error: "build: exit status 1",
    created_at: "2026-11-09T12:00:00Z",
    finished_at: "2026-11-09T12:01:30Z",
  });

  it("opens an old Deployment and its own log from the address bar without reading history", async () => {
    const recent = ["dep-later-1", "dep-later-2", "dep-later-3"].map((id) =>
      aDeployment({ id, app_id: app.id, status: "cancelled" }),
    );
    const server = deploymentsServer(app, [failed, ...recent]);
    const { user, calls, eventSources } = renderApp("/apps/app7/deployments/dep-bad", {
      api: server.api,
    });

    expect(
      await screen.findByRole("heading", { level: 1, name: "Deployment dep-bad" }),
    ).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "shop" })).toHaveAttribute("href", "/apps/app7");
    const facts = screen.getByRole("region", { name: "Deployment" });
    for (const value of [
      "Failed",
      "v2",
      "2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      "pantalan/app7:dep-bad",
      "Nov 9, 2026, 12:00:00 UTC",
      "Nov 9, 2026, 12:01:30 UTC",
      "1m 30s",
      "build: exit status 1",
    ]) {
      expect(facts).toHaveTextContent(value);
    }
    const log = screen.getByRole("log", { name: "Deployment Log" });
    const stream = eventSources.latest("/api/v1/apps/app7/deployments/dep-bad/log/stream");
    if (!stream) throw new Error("the selected Deployment's log did not open");
    act(() => {
      stream.open();
      stream.emit("old revision build output\n", { id: "26" });
      stream.emit("failed", { type: "done" });
    });
    expect(log).toHaveTextContent("old revision build output");
    expect(
      calls
        .filter(({ path }) => path.startsWith("/api/v1/apps/app7/deployments"))
        .map(({ path }) => path),
    ).toEqual([`${historyPath}/dep-bad`]);

    await user.click(screen.getByRole("button", { name: "Redeploy this commit" }));
    expect(await screen.findByRole("heading", { name: "Deployment dep-1" })).toBeVisible();
    expect(calls.filter(({ method }) => method === "POST").map(({ path }) => path)).toEqual([
      `${historyPath}/dep-bad/redeploy`,
    ]);
    expect(calls.filter(({ path }) => path === historyPath)).toHaveLength(0);
  });

  it("counts Took from when it started, leaving out the time it was queued", async () => {
    const started = { ...failed, started_at: "2026-11-09T12:00:50Z" };
    renderApp("/apps/app7/deployments/dep-bad", { api: deploymentsServer(app, [started]).api });

    const facts = await screen.findByRole("region", { name: "Deployment" });
    expect(facts).toHaveTextContent("Took40s");
  });

  it("labels an Image Deployment's revision Digest, even once its App is git", async () => {
    const digest = "sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08";
    const pulled = aDeployment({
      id: "dep-img",
      app_id: "app7",
      ref: "nginx",
      commit: digest,
      build_type: "image",
    });
    renderApp("/apps/app7/deployments/dep-img", { api: deploymentsServer(app, [pulled]).api });

    const facts = await screen.findByRole("region", { name: "Deployment" });
    await screen.findByRole("link", { name: "shop" });
    expect(facts).toHaveTextContent(`Digest${digest}`);
    expect(facts).not.toHaveTextContent("Commit");
  });

  it("labels a git Deployment's revision Commit, even once its App is an Image", async () => {
    const image = anApp({ ...app, repo_url: "", branch: "", build_type: "image", image: "nginx" });
    renderApp("/apps/app7/deployments/dep-bad", { api: deploymentsServer(image, [failed]).api });

    const facts = await screen.findByRole("region", { name: "Deployment" });
    await screen.findByRole("link", { name: "shop" });
    expect(facts).toHaveTextContent("Commit2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb");
    expect(facts).not.toHaveTextContent("Digest");
  });

  it("moves its status from queued to live every 2 s and stops polling there", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const queued = aDeployment({
      id: "dep-new",
      app_id: "app7",
      ref: "release",
      commit: "",
      image: "",
      status: "queued",
      finished_at: undefined,
    });
    const server = deploymentsServer(app, [live, queued]);
    const { calls } = renderApp("/apps/app7/deployments/dep-new", { api: server.api });
    const read = () =>
      calls.filter((c) => c.path === "/api/v1/apps/app7/deployments/dep-new").length;
    const status = () => screen.getByRole("region", { name: "Deployment" });
    const appReads = () => calls.filter(({ path }) => path === appPath).length;
    await screen.findByRole("region", { name: "Deployment" });
    expect(status()).toHaveTextContent("Queued");

    server.set("dep-new", {
      status: "building",
      commit: "3333333ccccccccccccccccccccccccccccccccc",
    });
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(status()).toHaveTextContent("Building");
    expect(status()).toHaveTextContent("3333333ccccccccccccccccccccccccccccccccc");
    expect(appReads()).toBe(1);

    server.set("dep-new", { status: "starting", image: "pantalan/app7:dep-new" });
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(status()).toHaveTextContent("Starting");
    expect(appReads()).toBe(1);

    server.set("dep-new", { status: "live", finished_at: "2026-11-01T09:01:04Z" });
    server.set(live.id, { status: "superseded" });
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(status()).toHaveTextContent("Live");
    expect(status()).toHaveTextContent("Took4s");

    const settled = read();
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(read()).toBe(settled);
    expect(calls.filter(({ path }) => path === historyPath)).toHaveLength(0);
  });

  it("follows the Deployment serving a moved App after failure and successful replacement", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const moved = anApp({ ...app, project_id: "destination" });
    const original = { ...live, node_id: "original-node" };
    const building = {
      ...failed,
      status: "building" as const,
      node_id: "destination-node",
      error: undefined,
      finished_at: undefined,
    };
    const earlier = ["dep-earlier-1", "dep-earlier-2"].map((id) =>
      aDeployment({ id, app_id: app.id, status: "failed", node_id: "destination-node" }),
    );
    const replacement = aDeployment({
      id: "dep-replacement",
      app_id: app.id,
      ref: "v3",
      status: "queued",
      node_id: "destination-node",
    });
    const server = deploymentsServer(moved, [original, ...earlier, building, replacement]);
    // The App's first read precedes either new attempt; the selected read already sees building.
    let first = true;
    const readApp = server.api[`GET ${appPath}`]!;
    server.api[`GET ${appPath}`] = (req) => {
      if (!first) return readApp(req);
      first = false;
      return json(appWithDeployments(moved, [...earlier, original]));
    };
    const { calls } = renderApp("/apps/app7/deployments/dep-bad", { api: server.api });
    const read = () => calls.filter(({ path }) => path === `${historyPath}/dep-bad`).length;
    const page = await screen.findByRole("region", { name: "Deployment" });
    expect(page).toHaveTextContent("Building");
    expect(page).not.toHaveTextContent("still live");

    server.set("dep-bad", {
      status: "failed",
      error: "health check: no answer on port 8080",
      finished_at: "2026-11-09T12:01:30Z",
    });
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(page).toHaveTextContent("Failed");
    expect(page).toHaveTextContent("health check: no answer on port 8080");
    expect(await within(page).findByText(/still live/)).toHaveTextContent(
      "Deployment dep-live (v1 at 1111111)",
    );
    expect(within(page).getByRole("link", { name: "dep-live" })).toHaveAttribute(
      "href",
      "/apps/app7/deployments/dep-live",
    );
    expect(calls.filter(({ path }) => path === appPath)).toHaveLength(2);

    const failedReads = read();
    server.set(original.id, { status: "superseded" });
    server.set(replacement.id, { status: "live" });
    await act(() => vi.advanceTimersByTimeAsync(5_000));
    expect(within(page).getByText(/still live/)).toHaveTextContent(
      "Deployment dep-replacement (v3",
    );
    expect(within(page).queryByRole("link", { name: "dep-live" })).not.toBeInTheDocument();
    expect(page).toHaveTextContent("health check: no answer on port 8080");
    expect(read()).toBeGreaterThan(failedReads);

    const settled = read();
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(read()).toBe(settled);
    expect(calls.filter(({ path }) => path === historyPath)).toHaveLength(0);
  });

  it("reports a failed App read without hiding the selected failure or its log", async () => {
    const { api } = deploymentsServer(app, [live, failed]);
    api[`GET ${appPath}`] = () => json({ error: "storage unavailable" }, { status: 500 });
    const { calls } = renderApp("/apps/app7/deployments/dep-bad", { api });

    const page = await screen.findByRole("region", { name: "Deployment" });
    expect(
      await within(page).findByText(/couldn't check whether the App is still up/i),
    ).toBeVisible();
    expect(page).toHaveTextContent("build: exit status 1");
    expect(screen.getByRole("log", { name: "Deployment Log" })).toBeVisible();
    expect(calls.filter(({ path }) => path === historyPath)).toHaveLength(0);
  });

  it.each([
    ["no live Deployment", app, [failed]],
    ["a stopped live Deployment", { ...app, state: "stopped" as const }, [live, failed]],
  ])("doesn't claim anything is serving when the App has %s", async (_, current, deployments) => {
    renderApp("/apps/app7/deployments/dep-bad", {
      api: deploymentsServer(current, deployments).api,
    });

    const page = await screen.findByRole("region", { name: "Deployment" });
    await screen.findByRole("link", { name: "shop" });
    expect(page).toHaveTextContent("Failed");
    expect(page).not.toHaveTextContent(/still|serving/);
  });

  it("keeps focus on App tabs but moves it to the standalone Deployment page", async () => {
    const { user } = renderApp("/apps/app7", {
      api: deploymentsServer(app, [live, failed]).api,
    });

    const tabs = await screen.findByRole("navigation", { name: "App" });
    const deployments = within(tabs).getByRole("link", { name: "Deployments" });
    deployments.focus();
    await user.keyboard("{Enter}");

    const history = await screen.findByRole("region", { name: "Deployments" });
    expect(deployments).toHaveFocus();
    await user.click(within(history).getByRole("button", { name: "dep-bad" }));
    const dialog = await screen.findByRole("dialog", { name: /Deployment dep-bad/ });
    expect(within(dialog).getByRole("log", { name: "Deployment Log" })).toBeInTheDocument();
    expect(dialog).toHaveTextContent("build: exit status 1");
    await user.click(within(dialog).getByRole("link", { name: "Open Deployment page" }));

    expect(
      await screen.findByRole("heading", { level: 1, name: "Deployment dep-bad" }),
    ).toBeInTheDocument();
    expect(window.location.pathname).toBe("/apps/app7/deployments/dep-bad");
    expect(screen.getByRole("main")).toHaveFocus();
    window.history.back();
    expect(await screen.findByRole("heading", { level: 1, name: "shop" })).toBeInTheDocument();
    expect(screen.getByRole("main")).toHaveFocus();
  });

  it("focuses main when browser history opens a different Deployment on the same route", async () => {
    window.history.replaceState({ idx: 0 }, "", "/apps/app7/deployments/dep-live");
    window.history.pushState({ idx: 1 }, "", "/apps/app7/deployments/dep-bad");
    renderApp("/apps/app7/deployments/dep-bad", {
      api: deploymentsServer(app, [live, failed]).api,
    });
    const appLink = await screen.findByRole("link", { name: "shop" });
    appLink.focus();

    window.history.back();

    expect(
      await screen.findByRole("heading", { level: 1, name: "Deployment dep-live" }),
    ).toBeVisible();
    expect(screen.getByRole("main")).toHaveFocus();
  });

  it.each(["nosuch", "other-app-deployment"])(
    "shows a not-found page for %s under this App and does not open a log",
    async (id) => {
      const other = anApp({ id: "app8" });
      const theirs = aDeployment({ id: "other-app-deployment", app_id: other.id });
      const { calls, eventSources } = renderApp(`/apps/app7/deployments/${id}`, {
        api: {
          ...deploymentsServer(app, [live]).api,
          ...deploymentsServer(other, [theirs]).api,
          ...unknownDeploymentApi(app.id, id),
        },
      });

      expect(
        await screen.findByRole("heading", { name: "Deployment not found" }),
      ).toBeInTheDocument();
      expect(screen.getByText(/No Deployment of this App/)).toHaveTextContent(id);
      expect(screen.getByRole("link", { name: "Back to the App" })).toHaveAttribute(
        "href",
        "/apps/app7",
      );
      expect(eventSources.latest(`${historyPath}/${id}/log/stream`)).toBeUndefined();
      expect(
        calls.filter(({ path }) => path.includes("/deployments")).map(({ path }) => path),
      ).toEqual([`${historyPath}/${id}`]);
    },
  );

  it.each([
    ["offline", () => Promise.reject(new TypeError("offline")), /can't reach Pantalan/],
    [
      "a read error",
      () => json({ error: "storage unavailable" }, { status: 500 }),
      /storage unavailable/,
    ],
  ])("shows loading, then %s without opening the log", async (_, error, message) => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { promise: held, resolve: answer } = Promise.withResolvers<void>();
    const { eventSources } = renderApp("/apps/app7/deployments/dep-bad", {
      api: {
        ...deploymentsServer(app).api,
        [`GET ${historyPath}/dep-bad`]: async () => {
          await held;
          return error();
        },
      },
    });

    expect(await screen.findByText("Reading the Deployment…")).toBeInTheDocument();
    await act(async () => {
      answer();
      await vi.advanceTimersByTimeAsync(1_100);
    });
    expect(await screen.findByRole("alert")).toHaveTextContent(message);
    expect(eventSources.latest(`${historyPath}/dep-bad/log/stream`)).toBeUndefined();
  });
});

describe("the Deployment Log dialog", () => {
  const failed = aDeployment({
    id: "dep-bad",
    app_id: "app7",
    ref: "v2",
    commit: "2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    status: "failed",
    error: "build: exit status 1",
  });

  // The App's Deployments tab, with the dialog of Deployment `id` open.
  async function openDialog(deployments: Deployment[], id: string) {
    const server = deploymentsServer(app, deployments);
    const view = renderApp("/apps/app7/deployments", { api: server.api });
    const history = await screen.findByRole("region", { name: "Deployments" });
    const opener = within(history).getByRole("button", { name: id });
    await view.user.click(opener);
    const dialog = await screen.findByRole("dialog", { name: new RegExp(`Deployment ${id}`) });
    return { ...view, opener, dialog };
  }

  it("names the live Deployment in a failed Deployment's Log without loading history", async () => {
    const otherFailures = ["dep-other-1", "dep-other-2"].map((id) => ({ ...failed, id }));
    const server = deploymentsServer(app, [live, ...otherFailures, failed]);
    const { user, calls } = renderApp("/apps/app7", { api: server.api });
    const recent = await screen.findByRole("region", { name: "Recent Deployments" });
    await user.click(within(recent).getByRole("button", { name: "dep-bad" }));
    const dialog = await screen.findByRole("dialog", { name: /Deployment dep-bad/ });

    await waitFor(() =>
      expect(dialog).toHaveAccessibleDescription(
        /^build: exit status 1.*The App is still up: Deployment dep-live \(v1 at 1111111\) is still live\.$/,
      ),
    );
    expect(dialog.textContent).toMatch(/build: exit status 1.*Ref/);
    expect(dialog.textContent?.match(/build: exit status 1/g)).toHaveLength(1);
    expect(calls.filter(({ path }) => path === historyPath)).toHaveLength(0);
  });

  it("withdraws a stale serving claim in the Log when the App read fails", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { api } = deploymentsServer(app, [live, failed]);
    const { user } = renderApp("/apps/app7", { api });
    const recent = await screen.findByRole("region", { name: "Recent Deployments" });
    await user.click(within(recent).getByRole("button", { name: "dep-bad" }));
    const dialog = await screen.findByRole("dialog", { name: /Deployment dep-bad/ });
    expect(await within(dialog).findByText(/The App is still up/)).toBeVisible();

    api[`GET ${appPath}`] = () => json({ error: "storage unavailable" }, { status: 500 });
    await act(() => vi.advanceTimersByTimeAsync(5_000));
    expect(dialog).toHaveAccessibleDescription(/couldn't check whether the App is still up/i);
    expect(dialog).not.toHaveTextContent(/Deployment dep-live .* is still live/);
  });

  it("doesn't say the App is up when nothing is live", async () => {
    const { dialog } = await openDialog([failed], "dep-bad");

    expect(dialog).toHaveAccessibleDescription("build: exit status 1");
    await screen.findByRole("heading", { level: 1, name: "shop" });
    expect(dialog).not.toHaveTextContent(/still/);
  });

  it("redeploys a failed Deployment's commit from its footer", async () => {
    const { dialog, user, calls } = await openDialog([live, failed], "dep-bad");

    await user.click(within(dialog).getByRole("button", { name: "Redeploy this commit" }));

    const posts = calls.filter((c) => c.method === "POST").map((c) => c.path);
    expect(posts).toEqual(["/api/v1/apps/app7/deployments/dep-bad/redeploy"]);
    expect(
      await screen.findByRole("heading", { level: 1, name: "Deployment dep-1" }),
    ).toBeInTheDocument();
  });

  it("offers Redeploy for a superseded Deployment, with no callout", async () => {
    const old = aDeployment({ id: "dep-old", app_id: "app7", status: "superseded" });
    const { dialog } = await openDialog([old, live], "dep-old");

    expect(within(dialog).getByRole("button", { name: "Redeploy this commit" })).toBeVisible();
    expect(dialog).not.toHaveAccessibleDescription();
  });

  it("opens a rollback Deployment from a retained image without redeploying its commit", async () => {
    const target = aDeployment({
      id: "dep-old",
      app_id: app.id,
      status: "superseded",
      image_retained: true,
      rollback_available: true,
    });
    const { dialog, calls, user } = await openDialog([target, live], target.id);
    expect(within(dialog).getByText("Retained for rollback")).toBeVisible();
    expect(within(dialog).getByRole("button", { name: "Redeploy this commit" })).toBeVisible();

    const label = "Roll back to this image";
    expect(createAgent().snapshot()).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          label,
          confirm: "Deploys this image with the App's current configuration",
        }),
      ]),
    );
    within(dialog).getByRole("button", { name: label }).focus();
    await user.keyboard("{Enter}");

    const page = await screen.findByRole("heading", { name: "Deployment dep-1", level: 1 });
    expect(page).toBeVisible();
    expect(screen.getByRole("link", { name: target.id })).toHaveAttribute(
      "href",
      `/apps/app7/deployments/${target.id}`,
    );
    expect(calls.filter(({ method }) => method === "POST").map(({ path }) => path)).toEqual([
      `${historyPath}/${target.id}/rollback`,
    ]);
  });

  it("offers rollback for a verifiable image outside retention", async () => {
    const target = aDeployment({
      id: "dep-old",
      app_id: app.id,
      status: "superseded",
      rollback_available: true,
    });
    const { dialog } = await openDialog([target, live], target.id);
    expect(within(dialog).getByText("Image availability not guaranteed")).toBeVisible();
    expect(within(dialog).getByRole("button", { name: "Roll back to this image" })).toBeVisible();
  });

  it("offers no Redeploy for a failed Deployment that never resolved a commit", async () => {
    const { dialog } = await openDialog([live, { ...failed, commit: "" }], "dep-bad");

    expect(dialog).toHaveAccessibleDescription(/^build: exit status 1/);
    expect(within(dialog).queryByRole("button", { name: /Redeploy/ })).not.toBeInTheDocument();
  });

  it.each([
    ["live", live],
    [
      "in progress",
      aDeployment({
        id: "dep-new",
        app_id: "app7",
        status: "building",
        commit: "",
        finished_at: undefined,
      }),
    ],
  ])("shows no callout and no Redeploy for a %s Deployment", async (_, d) => {
    const { dialog } = await openDialog(d === live ? [live] : [live, d], d.id);

    expect(dialog).not.toHaveAccessibleDescription();
    expect(within(dialog).queryByRole("button", { name: /Redeploy/ })).not.toBeInTheDocument();
  });

  it("is modal: Escape closes it and focus returns to the opener", async () => {
    const { dialog, user, opener } = await openDialog([live, failed], "dep-bad");
    expect(dialog).toHaveAttribute("open");

    within(dialog).getByRole("link", { name: "Open Deployment page" }).focus();
    await user.keyboard("{Escape}");

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(opener).toHaveFocus();
  });
});
