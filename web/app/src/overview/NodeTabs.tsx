// UI SDK mounts only the open tab's panel, so only that tab is fetched and polled.
import { useCallback, useState, type ReactNode } from "react";
import { Link, useLocation, useSearchParams } from "react-router";
import type { ContainerPort, NodeContainer, NodeEvent } from "@/api/generated/httpapi";
import {
  isDockerUnreachable,
  useNodeContainers,
  useNodeDocker,
  useNodeEvents,
  useNodeImages,
  useNodeUsage,
} from "@/api/node";
import { Alert, Facts, Panel, Table, Td } from "@/components/panel";
import { ReadError } from "@/components/read-error";
import { Loading, Spinner } from "@/components/spinner";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { NodeCharts, UsageHistory, useUsageRange } from "@/components/usage-history";
import {
  formatBytes,
  formatCount,
  formatLocalTime,
  formatPercentTenths,
  formatUTCDate,
  formatUTCTime,
} from "@/lib/format";
import { InventoryFilters, InventoryResults, InventorySelect } from "./InventoryControls";

const tabs = [
  { value: "containers", label: "Containers", panel: ContainersTab },
  { value: "images", label: "Images", panel: ImagesTab },
  { value: "docker", label: "Docker", panel: DockerTab },
  { value: "events", label: "Events", panel: EventsTab },
  { value: "usage", label: "Usage", panel: UsageTab },
] as const;

function tabParams(params: URLSearchParams, tab: string) {
  const next = new URLSearchParams(params);
  if (tab === "containers") next.delete("tab");
  else next.set("tab", tab);
  return next;
}

export function NodeTabs() {
  const [params, setParams] = useSearchParams();
  const open = tabs.find(({ value }) => value === params.get("tab"))?.value ?? "containers";
  return (
    <Tabs
      id="docker"
      value={open}
      onValueChange={(tab) => {
        if (tab && tab !== open) setParams(tabParams(params, tab), { replace: true });
      }}
      className="min-w-0 gap-3"
    >
      <TabsList
        variant="line"
        aria-label="Node inventory tabs"
        className="h-auto w-full justify-start gap-1 overflow-x-auto border-b p-0 max-sm:pr-8 max-sm:[mask-image:linear-gradient(to_right,#000_calc(100%-2rem),transparent)]"
      >
        {tabs.map(({ value, label }) => (
          <TabsTrigger
            key={value}
            value={value}
            className="flex-none rounded-none border-0 border-b-2 border-transparent px-3 py-2 text-muted-foreground after:hidden data-[selected]:border-primary data-[selected]:text-foreground dark:group-data-[variant=line]/tabs-list:data-[selected]:border-primary"
          >
            {label}
          </TabsTrigger>
        ))}
      </TabsList>
      {tabs.map(({ value, panel: Panel }) => (
        <TabsContent key={value} value={value} className="grid min-w-0 gap-3">
          <Panel />
        </TabsContent>
      ))}
    </Tabs>
  );
}

function ContainersTab() {
  const [params] = useSearchParams();
  const q = params.get("q") ?? "";
  const requestedState = params.get("state");
  const state =
    requestedState === "trouble" || requestedState === "running" || requestedState === "not-running"
      ? requestedState
      : "";
  return <ContainersInventory key={JSON.stringify([q, state])} q={q} state={state} />;
}

function ContainersInventory({ q, state }: { q: string; state: string }) {
  const [filters, setFilters] = useState({ page: 1, q, state });
  const query = useNodeContainers(filters);
  const { data, error } = query;
  return (
    <>
      <InventoryFilters
        searchLabel="Search containers"
        search={filters.q}
        onSearch={(q) => setFilters({ ...filters, q, page: 1 })}
      >
        <InventorySelect
          label="Container state"
          value={filters.state}
          onChange={(state) => setFilters({ ...filters, state, page: 1 })}
          options={[
            ["", "All states"],
            ["running", "Running"],
            ["not-running", "Not running"],
            ["trouble", "Trouble"],
          ]}
        />
      </InventoryFilters>
      <InventoryResults
        label="Containers"
        query={query}
        every="5 s"
        onPageChange={(page) => setFilters({ ...filters, page })}
        unavailable={error && isDockerUnreachable(error) && <DockerUnreachable error={error} />}
      >
        <Table
          label="Containers"
          // What's checked most first, so it stays in view: Image and Ports scroll off first.
          head={[
            "Name",
            "State",
            { label: "CPU", num: true },
            { label: "Memory", num: true },
            "Uptime",
            "Image",
            "Ports",
          ]}
          empty={
            !data ? (
              <Loading what="containers" />
            ) : !data.total ? (
              filters.q.trim() || filters.state ? (
                "No containers match your filters."
              ) : (
                "No containers on this Node."
              )
            ) : null
          }
        >
          {data?.items.map((c) => {
            const running = c.state === "running";
            return (
              <tr key={c.id}>
                <Td>
                  <span
                    title={c.name}
                    className="inline-block max-w-[18rem] truncate align-bottom font-mono text-code font-medium"
                  >
                    {c.name}
                  </span>
                  {/* An App's container links to it; with no name, its App is gone. */}
                  {c.app &&
                    (c.app.name ? (
                      <Link
                        to={`/apps/${encodeURIComponent(c.app.id)}`}
                        title="Pantalan App"
                        className="ml-1.5 inline-block rounded-full bg-accent px-1.75 py-px align-[1px] text-2xs font-semibold text-primary no-underline hover:underline"
                      >
                        {c.app.name}
                      </Link>
                    ) : (
                      <span
                        title={`App ${c.app.id}, deleted`}
                        className="ml-1.5 inline-block rounded-full bg-secondary px-1.75 py-px align-[1px] text-2xs font-semibold text-muted-foreground"
                      >
                        Deleted App
                      </span>
                    ))}
                </Td>
                <Td bad={c.trouble !== undefined}>
                  {running ? ["running", c.health].filter(Boolean).join(" · ") : c.status}
                </Td>
                <Td num>{c.stats?.cpu === undefined ? "–" : formatPercentTenths(c.stats.cpu)}</Td>
                <Td num>{memory(c)}</Td>
                <Td>{running ? uptime(c.status) : "–"}</Td>
                <Td mono>
                  <span
                    title={c.image}
                    className="inline-block max-w-[14rem] truncate align-bottom"
                  >
                    {c.image}
                  </span>
                </Td>
                <Td mono>
                  <span
                    title={formatPorts(c.ports)}
                    className="inline-block max-w-[16rem] truncate align-bottom"
                  >
                    {formatPorts(c.ports)}
                  </span>
                </Td>
              </tr>
            );
          })}
        </Table>
      </InventoryResults>
    </>
  );
}

function memory(c: NodeContainer): string {
  if (!c.stats) return "–";
  return `${formatBytes(c.stats.memory_used)} / ${formatBytes(c.stats.memory_limit)}`;
}

// How long Docker says a running container has been up: its status "Up 3
// hours (healthy)" without the "Up" and the health.
function uptime(status: string): string {
  const up = status.replace(/^Up /, "").replace(/ \([^)]*\)$/, "");
  return up || "–";
}

// "127.0.0.1:49153→8080/tcp" when published, "5432/tcp" when not. The
// API has already left out the IPv6 twin of a port published on every
// IPv4 address.
function formatPorts(ports: ContainerPort[]): string {
  const out = ports.map((p) => {
    if (p.public_port === undefined) return `${p.private_port}/${p.type}`;
    const ip = p.ip?.includes(":") ? `[${p.ip}]` : (p.ip ?? "");
    return `${ip}:${p.public_port}→${p.private_port}/${p.type}`;
  });
  return out.length ? [...new Set(out)].join(", ") : "–";
}

function ImagesTab() {
  const [filters, setFilters] = useState({ page: 1, q: "", state: "", sort: "" });
  const query = useNodeImages(filters);
  const { data, error } = query;
  return (
    <>
      <InventoryFilters
        searchLabel="Search images"
        search={filters.q}
        onSearch={(q) => setFilters({ ...filters, q, page: 1 })}
      >
        <InventorySelect
          label="Image usage"
          value={filters.state}
          onChange={(state) => setFilters({ ...filters, state, page: 1 })}
          options={[
            ["", "All images"],
            ["unused", "Unused"],
          ]}
        />
        <InventorySelect
          label="Image sort"
          value={filters.sort}
          onChange={(sort) => setFilters({ ...filters, sort, page: 1 })}
          options={[
            ["", "Newest"],
            ["size", "Largest"],
          ]}
        />
      </InventoryFilters>
      <InventoryResults
        label="Images"
        query={query}
        every="30 s"
        onPageChange={(page) => setFilters({ ...filters, page })}
        unavailable={error && isDockerUnreachable(error) && <DockerUnreachable error={error} />}
      >
        <Table
          label="Images"
          head={["Repository:tag", { label: "Size", num: true }, "Created", "In use"]}
          empty={
            !data ? (
              <Loading what="images" />
            ) : !data.total ? (
              filters.q.trim() || filters.state ? (
                "No images match your filters."
              ) : (
                "No images on this Node."
              )
            ) : null
          }
        >
          {data?.items.map((img) => (
            <tr key={img.id}>
              <Td mono>{img.tags.length ? img.tags.join(", ") : "<none>:<none>"}</Td>
              <Td num>{formatBytes(img.size)}</Td>
              <Td>{formatUTCDate(img.created)}</Td>
              <Td>
                {img.in_use ? "In use" : <span className="text-muted-foreground">Unused</span>}
              </Td>
            </tr>
          ))}
        </Table>
      </InventoryResults>
    </>
  );
}

function DockerTab() {
  const [params] = useSearchParams();
  const { hash } = useLocation();
  const focusDiskUsage = useCallback(
    (target: HTMLDivElement | null) => {
      if (target && hash === "#disk-usage") {
        target.focus({ preventScroll: true });
        target.scrollIntoView?.();
      }
    },
    [hash],
  );
  const query = useNodeDocker();
  const { data, error, refetch, isFetching } = query;
  if (error && !isFetching) {
    if (isDockerUnreachable(error)) {
      return <DockerUnreachable error={error} onRetry={() => void refetch()} />;
    }
    if (!data) return <ReadError query={query} what="Docker's details" part />;
  }
  if (!data) {
    return (
      <Panel title="Engine">
        <div className="px-4 py-3">
          <Loading what="Docker's details" />
        </div>
      </Panel>
    );
  }
  const facts: [string, ReactNode][] = [
    ["Version", data.version],
    [
      "API version",
      <>
        {data.api_version}{" "}
        <span className="text-muted-foreground">
          daemon accepts {data.min_api_version}–{data.max_api_version}
        </span>
      </>,
    ],
    ["Storage driver", data.driver],
    ["Cgroup", `v${data.cgroup_version}${data.cgroup_driver ? ` (${data.cgroup_driver})` : ""}`],
    ["Root dir", <span className="font-mono text-code">{data.root_dir}</span>],
    [
      "Warnings",
      data.warnings.length ? (
        <ul className="list-disc pl-4.5 text-warn">
          {data.warnings.map((w) => (
            <li key={w}>{w}</li>
          ))}
        </ul>
      ) : (
        "None"
      ),
    ],
  ];
  const du = data.disk_usage;
  return (
    <>
      <ReadError query={query} what="Docker's details" part />
      <Panel
        title="Engine"
        action={
          <button
            type="button"
            onClick={() => void refetch()}
            disabled={isFetching}
            className="inline-flex cursor-pointer items-center gap-1.5 rounded-sm border px-2.5 py-1.25 font-medium hover:bg-secondary disabled:cursor-default disabled:opacity-60"
          >
            {isFetching && <Spinner />}
            {isFetching ? "Refreshing…" : "Refresh"}
          </button>
        }
      >
        <Facts facts={facts} />
      </Panel>
      <div id="disk-usage" tabIndex={-1} ref={focusDiskUsage} className="min-w-0">
        <Panel
          title="Disk usage"
          action={
            du && <span className="text-muted-foreground">as of {formatLocalTime(du.at)}</span>
          }
        >
          {data.disk_usage_error ? (
            <Alert>{data.disk_usage_error}</Alert>
          ) : (
            du && (
              <Table
                bare
                head={[
                  "Kind",
                  { label: "Total", num: true },
                  { label: "Active", num: true },
                  { label: "Size", num: true },
                  { label: "Reclaimable", num: true },
                ]}
              >
                {(
                  [
                    ["Images", du.images],
                    ["Containers", du.containers],
                    ["Volumes", du.volumes],
                    ["Build cache", du.build_cache],
                  ] as const
                ).map(([kind, use]) => (
                  <tr key={kind}>
                    <Td>
                      {kind === "Images" ? (
                        <Link to={`?${tabParams(params, "images")}`}>{kind}</Link>
                      ) : (
                        kind
                      )}
                    </Td>
                    <Td num>{formatCount(use.total)}</Td>
                    <Td num>{formatCount(use.active)}</Td>
                    <Td num>{formatBytes(use.size)}</Td>
                    <Td num>{formatBytes(use.reclaimable)}</Td>
                  </tr>
                ))}
              </Table>
            )
          )}
        </Panel>
      </div>
    </>
  );
}

function EventsTab() {
  const query = useNodeEvents();
  const { data, error } = query;
  if (isDockerUnreachable(error)) return <DockerUnreachable error={error!} />;
  if (error && !data) return <ReadError query={query} what="the events" every="5 s" part />;
  return (
    <>
      <ReadError query={query} what="the events" every="5 s" part />
      <div className="min-w-0 overflow-x-auto rounded-md border bg-card shadow-card">
        {data?.stream_error && (
          <Alert>Not connected to Docker's event stream, retrying: {data.stream_error}</Alert>
        )}
        <Table
          bare
          head={["Time (UTC)", "Container", "Event", "Detail", "Image"]}
          empty={
            !data ? (
              <Loading what="events" />
            ) : (
              data.events.length === 0 && "No container events since Pantalan started."
            )
          }
        >
          {data?.events.flatMap((ev, i) => {
            const detail = eventDetail(ev);
            const row = (
              <tr key={i}>
                <Td mono>{formatUTCTime(ev.time)}</Td>
                <Td>
                  <b>{ev.container ?? ev.container_id}</b>
                </Td>
                <Td bad={["die", "oom", "kill"].includes(ev.action) || ev.health === "unhealthy"}>
                  {ev.action}
                </Td>
                <Td>{detail}</Td>
                <Td mono>{ev.image}</Td>
              </tr>
            );
            if (!ev.gap_before) return [row];
            return [
              row,
              <tr key={`${i}-gap`}>
                <td
                  colSpan={5}
                  className="bg-warn-soft px-4 py-2 text-center text-xs font-semibold text-warn"
                >
                  Stream reconnected: earlier events may be missing
                </td>
              </tr>,
            ];
          })}
        </Table>
      </div>
    </>
  );
}

/** The Node's Usage over a range: CPU, memory, load and each disk. */
function UsageTab() {
  const [range, setRange] = useUsageRange();
  return (
    <UsageHistory
      query={useNodeUsage(range)}
      range={range}
      onRange={setRange}
      memoryLine="the Node's memory"
      memoryAnchor="memory"
      more={(u) => <NodeCharts buckets={u.buckets} step={u.step_seconds} />}
    />
  );
}

function eventDetail(ev: NodeEvent): string {
  if (ev.health) return ev.health;
  if (ev.exit_code !== undefined) return `exit code ${ev.exit_code}`;
  if (ev.signal) return `signal ${ev.signal}`;
  return "";
}

// The card for Docker's 503, in place of what it would show: Docker's
// state, not a stale reading. Polling carries on, so the tab recovers on
// its own.
function DockerUnreachable({ error, onRetry }: { error: Error; onRetry?: () => void }) {
  return (
    <div
      role="alert"
      className="grid gap-1.5 rounded-md border bg-card px-4 py-8 text-center shadow-card"
    >
      <p className="m-0 font-bold">Docker unreachable</p>
      <p className="m-0 text-muted-foreground">{error.message}</p>
      <p className="m-0 text-muted-foreground">
        Check the daemon on the Node with{" "}
        <code className="font-mono text-code">systemctl status docker</code>.
      </p>
      {onRetry && (
        <p className="m-0 mt-1.5">
          <button
            type="button"
            onClick={onRetry}
            className="cursor-pointer rounded-sm border px-2.5 py-1.25 font-medium hover:bg-secondary"
          >
            Refresh
          </button>
        </p>
      )}
    </div>
  );
}
