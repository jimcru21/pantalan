import type { ReactNode } from "react";
import { ApiError, isUnreachable } from "@/api/client";
import { buttonClass } from "@/components/form";
import { Spinner } from "@/components/spinner";
import { formatLocalTime } from "@/lib/format";
import { cn } from "@/lib/utils";

/** What ReadError needs of a TanStack query. */
type Read = {
  error: Error | null;
  data: unknown;
  dataUpdatedAt: number;
  isFetching: boolean;
  refetch: () => unknown;
};

/** The local clock time of a moment in ms, e.g. a query's dataUpdatedAt. */
export const clock = (ms: number) => formatLocalTime(new Date(ms).toISOString());

/** When what a query shows was read, set only while it can't be read again. */
export const staleSince = (q: Pick<Read, "error" | "data" | "dataUpdatedAt">) =>
  q.error && q.data !== undefined ? q.dataUpdatedAt : undefined;

/** True while Pantalan can't be reached for the query: a page's controls that need it are off. */
export const offline = (q: Pick<Read, "error">) => q.error !== null && isUnreachable(q.error);

/**
 * Why `what` (e.g. "the Apps") can't be read: in place of it before any
 * reading (an alert), or floating over the last reading, which it says is
 * from then (a status), with Try again now. Nothing while the query is fine.
 * `every`: how often the page tries again on its own, when it polls.
 * `part`: a part of a page whose own notice says when Pantalan can't be
 * reached, so then it says only that it couldn't be read, and only in
 * place of it.
 */
export function ReadError({
  query,
  what,
  every,
  part,
}: {
  query: Read;
  what: string;
  every?: string;
  part?: boolean;
}) {
  if (!query.error) return null;
  const since = staleSince(query);
  if (part && isUnreachable(query.error)) {
    return since ? null : (
      <p className="m-0 rounded-md border bg-card px-4 py-3 text-meta text-muted-foreground">
        Couldn't read {what}.
      </p>
    );
  }
  return (
    <div
      role={since ? "status" : "alert"}
      data-floating={(since && !part) || undefined}
      className={cn(
        "flex flex-wrap items-center justify-between gap-3 rounded-md px-4 py-3 text-meta",
        since ? "bg-secondary text-foreground" : "bg-destructive-soft text-destructive",
        // Over the last reading, it floats at the foot of the window, so
        // the page doesn't move as it comes and goes; the page's padding
        // makes room for it (Page).
        since &&
          !part &&
          "fixed right-6 bottom-4 left-[calc(var(--sidebar-width)+1.5rem)] z-20 border shadow-dialog max-sm:right-4 max-sm:left-[calc(var(--sidebar-width)+1rem)]",
      )}
    >
      <p className="m-0 max-w-[70ch]">
        {since
          ? `Couldn't read ${what} since ${clock(since)}, so what this page shows is from then. `
          : `Couldn't read ${what}. `}
        {explain(query.error)}
        {every && ` This page tries again every ${every}.`}
      </p>
      {/* Not disabled while trying: focus stays on it, and a second click only reads again. */}
      <button type="button" onClick={() => void query.refetch()} className={buttonClass.small}>
        {query.isFetching && <Spinner />}
        {query.isFetching ? "Trying…" : "Try again now"}
      </button>
    </div>
  );
}

/**
 * What went wrong, and where to look: a call that got no answer never
 * reached Pantalan; a 5xx is in Pantalan's log.
 */
export function explain(error: Error): ReactNode {
  if (!(error instanceof ApiError)) {
    return "The Dashboard can't reach Pantalan: check that it is running.";
  }
  if (error.status >= 500) {
    return (
      <>
        Pantalan answered “{error.message}”; its log says why:{" "}
        <code className="font-mono text-code">journalctl -u pantalan</code>.
      </>
    );
  }
  return `Pantalan answered “${error.message}”.`;
}
