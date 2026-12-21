import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Backup, Project } from "@/api/generated/domain";
import type {
  AppListItem,
  AppUsage,
  AppUsageBucket,
  ContainerStats,
  Database,
  DatabaseStorage,
  NodeListItem,
  NodeUsage,
  NodeUsageBucket,
  DatabaseUsage,
  DatabaseUsageBucket,
  UsageBucket,
} from "@/api/generated/httpapi";
import { appPageApi } from "@/test/app-fixtures";
import { aDatabase, aDeployment, anApp, aProject, aRedisDatabase } from "@/test/fixtures";
import { json, type Api } from "@/test/network";
import { anAppNode, overviewApi } from "@/test/node-fixtures";
import { renderApp } from "@/test/render";

const app = anApp({ id: "app1", name: "web" });
const live = aDeployment({ id: "dep-live", app_id: "app1", status: "live" });
const start = Date.parse("2026-11-01T10:00:00Z");

// n groups of step seconds from 10:00 UTC, each a gap but those in points:
// index to [cpu, memory used]; the memory limit is 1 GiB.
function buckets(n: number, step: number, points: Record<number, [number, number]>): UsageBucket[] {
  return Array.from({ length: n }, (_, i) => {
    const p = points[i];
    return {
      at: new Date(start + i * step * 1000).toISOString().replace(".000", ""),
      cpu: p ? p[0] : null,
      memory_used: p ? p[1] : null,
      memory_limit: p ? 2 ** 30 : null,
    };
  });
}

// buckets with the App's Traffic in those of traffic: index to
// [requests, 5xx, p95 ms].
function withTraffic(
  bs: UsageBucket[],
  traffic: Record<number, [number, number, number]>,
): AppUsageBucket[] {
  return bs.map((b, i) => {
    const t = traffic[i];
    return { ...b, requests: t ? t[0] : null, errors: t ? t[1] : null, p95_ms: t ? t[2] : null };
  });
}

// An hour with points in its first and its 58th minute: a gap between,
// and the last minute a gap too.
const anHour: AppUsage = {
  range: "1h",
  step_seconds: 60,
  buckets: withTraffic(buckets(60, 60, { 0: [0.25, 100 * 2 ** 20], 57: [0.5, 300 * 2 ** 20] }), {
    0: [120, 0, 25],
    57: [30, 6, 1000],
  }),
  no_limit: false,
  deployments: [{ id: "dep-live", revision: "1111111aaaaaaaaa", live_at: "2026-11-01T10:30:00Z" }],
  crashes: [],
};

// The App page's API, its Usage answering byRange.
function usageApi(byRange: Record<string, AppUsage>): Api {
  return {
    ...appPageApi(app, [live]),
    "GET /api/v1/apps/app1/usage": (req) =>
      json<AppUsage>(byRange[new URL(req.url).searchParams.get("range") ?? ""]!),
  };
}

function hover(chart: Element, x: number) {
  fireEvent.mouseMove(chart, { clientX: x, clientY: 40 });
}

// A chart's region, once Recharts has drawn it.
async function chart(name: string) {
  const region = await screen.findByRole("region", { name });
  await waitFor(() => expect(region.querySelector("svg.recharts-surface")).not.toBeNull());
  return { region, svg: region.querySelector<SVGSVGElement>("svg.recharts-surface")! };
}

describe("the App's Usage tab", () => {
  it("is a tab of the App page charting CPU and memory over the last hour", async () => {
    const { user, calls } = renderApp("/apps/app1", { api: usageApi({ "1h": anHour }) });

    const tabs = await screen.findByRole("navigation", { name: "App" });
    await user.click(within(tabs).getByRole("link", { name: "Usage" }));

    const cpu = await chart("CPU");
    expect(window.location.pathname).toBe("/apps/app1/usage");
    expect(cpu.region).toHaveTextContent("Average 37.5%, highest 50.0%");
    const memory = await chart("Memory");
    expect(memory.region).toHaveTextContent("Highest 300.0 MiB of 1.0 GiB");
    expect(memory.region).toHaveTextContent("Dashed: its memory Limit");
    expect(calls.map((c) => c.path)).toContain("/api/v1/apps/app1/usage?range=1h");
    // The header's live Usage stays.
    expect(
      await within(screen.getByRole("region", { name: "Usage" })).findByText("100.0 MiB, no limit"),
    ).toBeInTheDocument();
  });

  it("switches between 1 h, 24 h and 7 d", async () => {
    const day: AppUsage = {
      ...anHour,
      range: "24h",
      step_seconds: 300,
      buckets: withTraffic(buckets(288, 300, { 3: [1, 2 ** 29] }), {}),
    };
    const { user, calls } = renderApp("/apps/app1/usage", {
      api: usageApi({ "1h": anHour, "24h": day }),
    });
    const range = await screen.findByRole("group", { name: "Range" });
    expect(within(range).getByRole("button", { name: "1 h" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );

    await user.click(within(range).getByRole("button", { name: "24 h" }));

    expect(within(range).getByRole("button", { name: "24 h" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(await screen.findByText(/Average 100\.0%, highest 100\.0%/)).toBeInTheDocument();
    expect(calls.map((c) => c.path)).toContain("/api/v1/apps/app1/usage?range=24h");
    expect(window.location.search).toBe("?range=24h");
  });

  it("shows the value under the pointer with its time, and a gap as no reading", async () => {
    renderApp("/apps/app1/usage", { api: usageApi({ "1h": anHour }) });
    const cpu = await chart("CPU");
    // The plot is between the value axis (64 px) and the right margin (16 px).
    const right = Number(cpu.svg.getAttribute("width")) - 16;
    const x = (minute: number) => 64 + ((right - 64) * minute) / 59;

    hover(cpu.svg, x(59)); // the last minute: a gap
    expect(await within(cpu.region).findByText(/No reading/)).toBeInTheDocument();
    hover(cpu.svg, x(57)); // the 58th minute
    expect(await within(cpu.region).findByText(/50\.0%/)).toBeInTheDocument();
  });

  it("marks each Deployment that went live with its revision", async () => {
    renderApp("/apps/app1/usage", { api: usageApi({ "1h": anHour }) });
    const cpu = await chart("CPU");
    const memory = await chart("Memory");
    expect(cpu.region).toHaveTextContent("1111111");
    expect(memory.region).toHaveTextContent("1111111");
  });

  it("marks each Crash on the charts, with its exit code under the pointer", async () => {
    const crashed: AppUsage = {
      ...anHour,
      crashes: [{ at: "2026-11-01T10:57:20Z", exit_code: 1, out_of_memory: false }],
    };
    renderApp("/apps/app1/usage", { api: usageApi({ "1h": crashed }) });
    const cpu = await chart("CPU");
    const memory = await chart("Memory");
    // A marker beside the Deployment's on each chart.
    expect(cpu.svg.querySelectorAll(".usage-crash")).toHaveLength(1);
    expect(memory.svg.querySelectorAll(".usage-crash")).toHaveLength(1);

    const right = Number(cpu.svg.getAttribute("width")) - 16;
    hover(cpu.svg, 64 + ((right - 64) * 57) / 59);
    expect(await within(cpu.region).findByText(/Crashed: exit code 1/)).toBeInTheDocument();
  });

  it("counts the Crashes in the range and lists each without hovering", async () => {
    const crashed: AppUsage = {
      ...anHour,
      crashes: [
        { at: "2026-11-01T10:20:00Z", exit_code: 1, out_of_memory: false },
        { at: "2026-11-01T10:57:20Z", exit_code: 137, out_of_memory: true },
      ],
    };
    renderApp("/apps/app1/usage", { api: usageApi({ "1h": crashed }) });

    const crashes = await screen.findByRole("region", { name: "Crashes" });
    expect(crashes).toHaveTextContent("2 Crashes in 1 h");
    const items = within(crashes).getAllByRole("listitem");
    expect(items.map((li) => li.textContent)).toEqual([
      expect.stringMatching(/exit code 1$/),
      expect.stringMatching(/out of memory$/),
    ]);
  });

  it("says when nothing crashed in the range", async () => {
    renderApp("/apps/app1/usage", { api: usageApi({ "1h": anHour }) });
    expect(await screen.findByRole("region", { name: "Crashes" })).toHaveTextContent(
      "No Crashes in 1 h",
    );
  });

  it("draws memory against the Node's for an App with no Limit, and says so", async () => {
    renderApp("/apps/app1/usage", { api: usageApi({ "1h": { ...anHour, no_limit: true } }) });
    expect((await chart("Memory")).region).toHaveTextContent(
      "Dashed: the Node's memory, as it has no Limit",
    );
  });

  it("charts its Traffic under CPU and memory, its Deployments marked", async () => {
    renderApp("/apps/app1/usage", { api: usageApi({ "1h": anHour }) });

    const requests = await chart("Requests");
    expect(requests.region).toHaveTextContent("150 requests in this range");
    expect(requests.region).toHaveTextContent("1111111");
    expect((await chart("5xx")).region).toHaveTextContent("6 answered with a server error");
    expect((await chart("p95 response time")).region).toHaveTextContent("Highest 1,000 ms");
  });

  it("shows no Traffic for an App with no Domain", async () => {
    const noDomain = anApp({ id: "app1", name: "web", domains: [] });
    renderApp("/apps/app1/usage", {
      api: {
        ...appPageApi(noDomain, [live]),
        "GET /api/v1/apps/app1/usage": () => json<AppUsage>(anHour),
      },
    });

    await chart("Memory");
    expect(screen.queryByRole("region", { name: "Requests" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "5xx" })).not.toBeInTheDocument();
  });

  it("charts an App that is down by its Traffic alone", async () => {
    const down: AppUsage = {
      ...anHour,
      buckets: withTraffic(buckets(60, 60, {}), { 59: [4, 4, 5] }),
    };
    renderApp("/apps/app1/usage", { api: usageApi({ "1h": down }) });

    expect((await chart("5xx")).region).toHaveTextContent("4 answered with a server error");
  });

  it("says nothing is recorded yet before the first point", async () => {
    const empty: AppUsage = {
      ...anHour,
      buckets: withTraffic(buckets(60, 60, {}), {}),
      deployments: [],
    };
    renderApp("/apps/app1/usage", { api: usageApi({ "1h": empty }) });

    expect(await screen.findByText(/Nothing recorded in this range yet/)).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "CPU" })).not.toBeInTheDocument();
  });
});

// buckets with the Database's connections and data size in those of
// queried: index to [connections, data bytes].
function withQueries(
  bs: UsageBucket[],
  queried: Record<number, [number, number]>,
): DatabaseUsageBucket[] {
  return bs.map((b, i) => {
    const q = queried[i];
    return { ...b, connections: q ? q[0] : null, data_bytes: q ? q[1] : null };
  });
}

// The Database page's API, its Usage answering usage.
function databaseApi(usage: DatabaseUsage, db = aDatabase()): Api {
  return {
    "GET /api/v1/databases/db1": () => json<Database>(db),
    "GET /api/v1/databases/db1/storage": () => json<DatabaseStorage>({ used: 1 }),
    "GET /api/v1/databases/db1/stats": () =>
      json<ContainerStats>({ memory_used: 1, memory_limit: 2, cpu: 0.1 }),
    "GET /api/v1/projects/p1": () => json<Project>(aProject()),
    "GET /api/v1/nodes": () => json<NodeListItem[]>([anAppNode()]),
    "GET /api/v1/databases/db1/usage": () => json<DatabaseUsage>(usage),
    // The Overview, which the page opens on.
    "GET /api/v1/databases/db1/backups": () => json<Backup[]>([]),
    "GET /api/v1/apps": () => json<AppListItem[]>([]),
  };
}

describe("the Database's Usage tab", () => {
  it("is a tab of the Database page charting CPU and memory against its Size", async () => {
    const usage: DatabaseUsage = {
      range: "1h",
      step_seconds: 60,
      buckets: withQueries(buckets(60, 60, { 59: [0.1, 200 * 2 ** 20] }), {}),
      max_connections: 30,
      crashes: [{ at: "2026-11-01T10:59:10Z", exit_code: 137, out_of_memory: true }],
    };
    const { user, calls } = renderApp("/databases/db1", { api: databaseApi(usage) });

    const tabs = await screen.findByRole("navigation", { name: "Database" });
    await user.click(within(tabs).getByRole("link", { name: "Usage" }));

    expect((await chart("Memory")).region).toHaveTextContent("Highest 200.0 MiB of 1.0 GiB");
    expect(window.location.pathname).toBe("/databases/db1/usage");
    expect((await chart("CPU")).region).toHaveTextContent("Average 10.0%");
    expect(calls.map((c) => c.path)).toContain("/api/v1/databases/db1/usage?range=1h");
    expect(await screen.findByRole("region", { name: "Crashes" })).toHaveTextContent(
      /1 Crash in 1 h.*out of memory/,
    );
  });

  it.each([
    ["PostgreSQL", aDatabase()],
    ["Redis, Persistence on,", aRedisDatabase()],
    ["Redis, Persistence off,", aRedisDatabase({ persistence: false })],
  ])(
    "charts a %s Database's open connections against its Size's maximum, and its data size",
    async (_, db) => {
      const usage: DatabaseUsage = {
        range: "1h",
        step_seconds: 60,
        buckets: withQueries(buckets(60, 60, { 50: [0.1, 2 ** 20], 58: [0.1, 2 ** 20] }), {
          50: [12, 3 * 2 ** 20],
          58: [7, 5 * 2 ** 20],
        }),
        max_connections: 50,
        crashes: [],
      };
      renderApp("/databases/db1/usage", { api: databaseApi(usage, db) });

      const connections = await chart("Connections");
      expect(connections.region).toHaveTextContent("Highest 12 of 50");
      expect(connections.region).toHaveTextContent("Dashed: the most its Size accepts");
      expect((await chart("Data size")).region).toHaveTextContent("Latest 5.0 MiB");
    },
  );

  it("leaves both out of the summaries while no query has answered", async () => {
    const usage: DatabaseUsage = {
      range: "1h",
      step_seconds: 60,
      buckets: withQueries(buckets(60, 60, { 59: [0.1, 2 ** 20] }), {}),
      max_connections: 30,
      crashes: [],
    };
    renderApp("/databases/db1/usage", { api: databaseApi(usage) });

    expect((await chart("Connections")).region).toHaveTextContent("No reading yet");
    expect((await chart("Data size")).region).toHaveTextContent("No reading yet");
  });
});

describe("the Node's Usage tab", () => {
  const GiB = 2 ** 30;
  // n groups of step seconds from 10:00 UTC, each a gap but those in
  // points: index to [cpu, memory used, load, /var/lib/docker used]; 8 GiB
  // of memory, a 100 GiB disk.
  function nodeBuckets(
    n: number,
    step: number,
    points: Record<number, [number, number, number, number]>,
  ): NodeUsageBucket[] {
    return Array.from({ length: n }, (_, i) => {
      const p = points[i];
      return {
        at: new Date(start + i * step * 1000).toISOString().replace(".000", ""),
        cpu: p ? p[0] : null,
        memory_used: p ? p[1] : null,
        memory_total: p ? 8 * GiB : null,
        load1: p ? p[2] : null,
        disks: p ? [{ path: "/var/lib/docker", used: p[3], total: 100 * GiB }] : [],
      };
    });
  }
  const hour: NodeUsage = {
    range: "1h",
    step_seconds: 60,
    buckets: nodeBuckets(60, 60, {
      0: [0.25, 2 * GiB, 0.5, 40 * GiB],
      57: [0.75, 6 * GiB, 1.5, 60 * GiB],
    }),
  };
  const day: NodeUsage = {
    range: "24h",
    step_seconds: 300,
    buckets: nodeBuckets(288, 300, { 3: [0.1, GiB, 0.2, 10 * GiB] }),
  };
  function nodeApi(byRange: Record<string, NodeUsage>): Api {
    return {
      ...overviewApi(),
      "GET /api/v1/node/usage": (req) =>
        json<NodeUsage>(byRange[new URL(req.url).searchParams.get("range") ?? ""]!),
    };
  }

  it("is a tab of Node inventory charting CPU, memory, load and each disk", async () => {
    const { user, calls } = renderApp("/nodes/node/inventory", { api: nodeApi({ "1h": hour }) });

    await user.click(await screen.findByRole("tab", { name: "Usage" }));

    expect(window.location.search).toBe("?tab=usage");
    const panel = await screen.findByRole("tabpanel", { name: "Usage" });
    expect(within(panel).getByRole("group", { name: "Range" })).toBeInTheDocument();
    expect((await chart("CPU")).region).toHaveTextContent("Average 50.0%, highest 75.0%");
    const memory = await chart("Memory");
    expect(memory.region).toHaveTextContent("Highest 6.0 GiB of 8.0 GiB");
    expect(memory.region).toHaveTextContent("Dashed: the Node's memory");
    expect((await chart("Load")).region).toHaveTextContent("Average 1.00, highest 1.50");
    expect((await chart("Disk /var/lib/docker")).region).toHaveTextContent(
      "Highest 60.0 GiB of 100.0 GiB",
    );
    expect(calls.map((c) => c.path)).toContain("/api/v1/node/usage?range=1h");
    // The Node has no Crashes.
    expect(screen.queryByRole("region", { name: "Crashes" })).not.toBeInTheDocument();
  });

  it("focuses the requested disk chart after Usage loads", async () => {
    renderApp("/nodes/node/inventory?tab=usage#disk-%2Fvar%2Flib%2Fdocker", {
      api: nodeApi({ "1h": hour }),
    });

    const disk = await screen.findByRole("region", { name: "Disk /var/lib/docker" });
    expect(disk.parentElement).toHaveFocus();
  });

  it("switches range and stays on the tab", async () => {
    const { user, calls } = renderApp("/nodes/node/inventory?tab=usage", {
      api: nodeApi({ "1h": hour, "24h": day }),
    });
    const range = await screen.findByRole("group", { name: "Range" });

    await user.click(within(range).getByRole("button", { name: "24 h" }));

    expect((await chart("Load")).region).toHaveTextContent("Average 0.20, highest 0.20");
    expect(calls.map((c) => c.path)).toContain("/api/v1/node/usage?range=24h");
    expect(new URLSearchParams(window.location.search).get("tab")).toBe("usage");
    expect(screen.getByRole("tab", { name: "Usage" })).toHaveAttribute("aria-selected", "true");

    await user.click(screen.getByRole("tab", { name: "Containers" }));
    await user.click(screen.getByRole("tab", { name: "Usage" }));
    expect((await chart("Load")).region).toHaveTextContent("Average 0.20, highest 0.20");
  });

  it("says nothing is recorded yet before the first point", async () => {
    renderApp("/nodes/node/inventory?tab=usage", {
      api: nodeApi({ "1h": { ...hour, buckets: nodeBuckets(60, 60, {}) } }),
    });

    expect(await screen.findByText(/Nothing recorded in this range yet/)).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Load" })).not.toBeInTheDocument();
  });
});
