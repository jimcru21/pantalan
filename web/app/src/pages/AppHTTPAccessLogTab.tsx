import { useId, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { onlineManager, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button } from "@ui-sdk/react/button";
import { Input } from "@ui-sdk/react/input";
import { useOutletContext } from "react-router";
import { request } from "@/api/client";
import type { HTTPAccessEntry } from "@/api/generated/domain";
import type { HTTPAccessLog } from "@/api/generated/httpapi";
import { appPaths } from "@/api/paths";
import { buttonClass, Field, focusRing, inputClass } from "@/components/form";
import { Alert, Panel } from "@/components/panel";
import { Loading } from "@/components/spinner";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { formatLocalTime, formatUTCDateTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import {
  emptyHTTPFilters,
  type AppLogsTabContext,
  type HTTPFilters,
  type HTTPStatus,
} from "@/pages/AppLogsLayout";

export function AppHTTPAccessLogTab() {
  const { app, httpFilters, setHTTPFilters } = useOutletContext<AppLogsTabContext>();
  const path = appPaths.httpAccessLog(app.id);
  const queryKey = [path];
  const client = useQueryClient();
  const note = useId();
  const capture = useMutation({
    mutationFn: (enabled: boolean) =>
      request<{ confirmed: false } | undefined>(path, { method: "PUT", json: { enabled } }),
    onMutate: () => client.cancelQueries({ queryKey }),
    onSuccess: (pending, enabled) => {
      client.setQueryData<HTTPAccessLog>(
        queryKey,
        (previous) =>
          previous && {
            ...previous,
            available: pending === undefined,
            enabled,
            entries: [],
            generation: undefined,
          },
      );
    },
    onError: () => {
      client.setQueryData<HTTPAccessLog>(
        queryKey,
        (previous) =>
          previous && { ...previous, available: false, entries: [], generation: undefined },
      );
    },
    onSettled: () => {
      void client.invalidateQueries({ queryKey });
    },
  });
  const online = useSyncExternalStore(
    onlineManager.subscribe,
    () => onlineManager.isOnline(),
    () => true,
  );
  const { data, isError, fetchStatus } = useQuery({
    queryKey,
    queryFn: ({ signal }) => request<HTTPAccessLog>(path, { signal }),
    enabled: !capture.isPending,
    refetchInterval: 1_000,
    refetchOnReconnect: "always",
    gcTime: 0,
    retry: false,
  });
  const offline = !online || fetchStatus === "paused";
  const requestUnavailable = offline || isError;
  useLayoutEffect(() => {
    // Don't show the last successful response while the reconnect fetch is still pending.
    if (offline && data?.available) {
      client.setQueryData<HTTPAccessLog>([path], {
        ...data,
        available: false,
        generation: undefined,
        entries: [],
      });
    }
  }, [client, data, offline, path]);

  return (
    <Panel title="Recent HTTP Access Log">
      {data && (
        <div className="flex flex-wrap items-end justify-between gap-3 px-4 py-3">
          <div className="grid max-w-prose gap-1">
            <p className="m-0 text-meta text-muted-foreground">
              Serving Node: <span className="font-medium text-foreground">{data.node_name}</span>
            </p>
            {data.available && !requestUnavailable && !data.enabled && (
              <p className="m-0 font-medium">Capture is disabled.</p>
            )}
            {!requestUnavailable && (
              <p id={note} className="m-0 text-meta text-muted-foreground">
                {!data.available
                  ? "Not all relevant Nodes have confirmed the capture state or purge."
                  : data.enabled
                    ? "Disabling capture clears recent responses."
                    : "Paths can contain secrets even without query strings. Recent responses are kept in memory only."}
              </p>
            )}
          </div>
          {(data.enabled || data.available) && !requestUnavailable && (
            <Button
              className={data.enabled ? buttonClass.danger : buttonClass.primary}
              aria-describedby={note}
              disabled={capture.isPending}
              focusableWhenDisabled
              data-agent-confirm={
                data.enabled
                  ? "Turns off capture and asks the Nodes to clear recent responses"
                  : "Enables capture of request paths, which can contain secrets"
              }
              onClick={() => capture.mutate(!data.enabled)}
            >
              {data.enabled ? "Disable capture" : "Enable capture"}
            </Button>
          )}
        </div>
      )}
      {capture.error && <Alert>{capture.error.message}</Alert>}
      {requestUnavailable || data?.available === false ? (
        <Alert>HTTP Access Log is unavailable.</Alert>
      ) : !data ? (
        <div className="px-4 py-3">
          <Loading what="the HTTP Access Log" />
        </div>
      ) : data.enabled && !capture.isPending ? (
        <>
          <HTTPAccessFilterControls filters={httpFilters} setFilters={setHTTPFilters} />
          <HTTPAccessRows key={data.generation} entries={data.entries} filters={httpFilters} />
        </>
      ) : null}
    </Panel>
  );
}

const statuses: HTTPStatus[] = ["All", "4xx", "5xx"];

function HTTPAccessFilterControls({
  filters,
  setFilters,
}: {
  filters: HTTPFilters;
  setFilters: (filters: HTTPFilters) => void;
}) {
  const hint = useId();
  return (
    <div className="grid gap-1.5 border-t px-4 py-3">
      <div className="flex flex-wrap items-end gap-2">
        <div className="w-full max-w-80">
          <Field label="Filter responses">
            {(control) => (
              <Input
                {...control}
                aria-describedby={hint}
                type="search"
                value={filters.text}
                onValueChange={(text) => setFilters({ ...filters, text })}
                className={`${inputClass} [&::-webkit-search-cancel-button]:hidden`}
              />
            )}
          </Field>
        </div>
        <Field label="HTTP status">
          {(control) => (
            <Select
              items={statuses}
              value={filters.status}
              onValueChange={(status) => status && setFilters({ ...filters, status })}
            >
              <SelectTrigger
                {...control}
                aria-label="HTTP status"
                className="min-w-24 data-[size=default]:h-10"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent alignItemWithTrigger={false}>
                <SelectGroup>
                  {statuses.map((status) => (
                    <SelectItem key={status} value={status}>
                      {status}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
          )}
        </Field>
        <Button
          className={buttonClass.secondary}
          disabled={!filters.text && filters.status === "All"}
          focusableWhenDisabled
          onClick={() => setFilters(emptyHTTPFilters)}
        >
          Clear filters
        </Button>
      </div>
      <p id={hint} className="m-0 text-xs text-muted-foreground">
        Only filters loaded responses.
      </p>
    </div>
  );
}

const columns = ["Time", "Method", "Domain", "Path", "Status", "First response"] as const;
const firstResponse = (entry: HTTPAccessEntry) => `${entry.first_response_ms.toFixed(1)} ms`;

function HTTPAccessRows({
  entries,
  filters: { text, status },
}: {
  entries: HTTPAccessEntry[];
  filters: HTTPFilters;
}) {
  const box = useRef<HTMLDivElement>(null);
  const bottom = useRef(0);
  const [paused, setPaused] = useState<HTTPAccessEntry[]>();
  const snapshot = paused ?? entries;
  const rows = useMemo(() => {
    const query = text.toLowerCase();
    if (!query && status === "All") return snapshot;
    const statusClass = status === "4xx" ? 4 : 5;
    return snapshot.filter(
      (entry) =>
        (status === "All" || Math.floor(entry.status / 100) === statusClass) &&
        (!query ||
          entry.method.toLowerCase().includes(query) ||
          entry.domain.toLowerCase().includes(query) ||
          entry.path.toLowerCase().includes(query) ||
          String(entry.status).includes(query) ||
          firstResponse(entry).includes(query) ||
          formatLocalTime(entry.at).toLowerCase().includes(query) ||
          `${formatUTCDateTime(entry.at)} UTC`.toLowerCase().includes(query)),
    );
  }, [snapshot, text, status]);

  useLayoutEffect(() => {
    const el = box.current;
    if (!el || paused) return;
    const follow = () => {
      bottom.current = Math.max(0, el.scrollHeight - el.clientHeight);
      el.scrollTo({ top: bottom.current, behavior: "instant" });
    };
    follow();
    const resize = new ResizeObserver(follow);
    resize.observe(el);
    return () => resize.disconnect();
  }, [rows, paused]);

  return (
    <>
      <div
        ref={box}
        role="log"
        aria-label="Captured HTTP responses"
        aria-live="off"
        tabIndex={0}
        onKeyDown={(event) => {
          if (event.key === "Home" && !event.ctrlKey && !event.metaKey && !event.altKey) {
            // Chromium's native Home animation can undo a subsequent Jump to latest.
            event.preventDefault();
            event.currentTarget.scrollTo({ top: 0, behavior: "instant" });
          }
        }}
        onScroll={({ currentTarget: el }) => {
          if (
            !paused &&
            bottom.current === el.scrollHeight - el.clientHeight &&
            bottom.current - el.scrollTop > 4
          ) {
            setPaused(snapshot);
          }
        }}
        className={cn(
          "max-h-[55vh] min-h-24 overflow-auto border-t bg-log px-4 text-log-foreground",
          focusRing,
          "focus-visible:outline-offset-[-3px]",
        )}
      >
        {rows.length ? (
          <table className="w-full table-fixed border-collapse font-mono text-xs leading-[1.55] max-sm:stack-table [&_td]:align-top max-sm:[&_td]:px-1.5 sm:[&_td]:px-2 sm:[&_td]:py-2">
            <colgroup className="max-sm:hidden">
              <col className="w-24" />
              <col className="w-18" />
              <col className="w-1/4" />
              <col />
              <col className="w-14" />
              <col className="w-28" />
            </colgroup>
            <thead className="sticky top-0 bg-log text-left font-sans text-log-muted">
              <tr>
                {columns.map((name) => (
                  <th
                    key={name}
                    scope="col"
                    className="px-2 py-2 font-semibold whitespace-nowrap last:text-right"
                  >
                    {name}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody className="divide-y divide-log-muted/20">
              {rows.map((entry) => (
                <tr key={entry.at}>
                  <td className="whitespace-nowrap text-log-muted">
                    <time dateTime={entry.at} title={`${formatUTCDateTime(entry.at)} UTC`}>
                      {formatLocalTime(entry.at)}
                    </time>
                  </td>
                  <td className="[overflow-wrap:anywhere]">{entry.method}</td>
                  <td className="[overflow-wrap:anywhere]">{entry.domain}</td>
                  <td className="[overflow-wrap:anywhere] max-sm:basis-full">{entry.path}</td>
                  <td>{entry.status}</td>
                  <td className="text-right whitespace-nowrap">{firstResponse(entry)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        ) : (
          <p role="status" className="my-3 text-meta text-log-muted">
            {snapshot.length
              ? "No matches in loaded responses."
              : "No HTTP responses captured yet."}
          </p>
        )}
      </div>
      {paused && (
        <div className="flex flex-wrap items-center justify-between gap-2 border-t px-4 py-2">
          <span className="text-meta text-muted-foreground">Auto-scroll paused</span>
          <Button
            className={buttonClass.small}
            onClick={() => {
              setPaused(undefined);
              box.current?.focus({ preventScroll: true });
            }}
          >
            Jump to latest
          </Button>
        </div>
      )}
    </>
  );
}
