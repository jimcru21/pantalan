// The log streams: Server-Sent Events read with EventSource, never through
// TanStack Query. Both logs (the Deployment Log and the App Log) use this.
//
// Streams live in a store that <StreamsProvider> (in <App>) owns, not in
// the component showing them, so a stream opened with `keepRunning` goes
// on while the Admin is on another page and a page showing it again picks
// up the text it has gathered: nothing lost, nothing repeated. The browser
// reconnects a dropped stream on its own, sending the last event's id as
// Last-Event-ID; the server resumes from there.
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { LogReplay, StreamDone, StreamOmitted } from "@/api/generated/httpapi";
import { sessionState } from "@/api/sessions";

export type LogStream = {
  /** The output so far: at most LogReplay, starting at a line's start. */
  text: string;
  /** Absolute text offsets immediately after each retained App Log fragment. */
  appLog?: { offset: number; ends: ReadonlyMap<number, string> };
  /** Earlier output isn't in `text`: the server skipped it, or it was dropped here. */
  omitted: boolean;
  /**
   * open: connected (or reconnecting after a drop); done: the server said
   * the log is complete. The other three end the stream for good: the
   * server refused a (re)connect, and the session check said why.
   * signed-out: the session has ended (a 401); refused: the session is
   * live, so the server refused the stream itself (its App or Deployment
   * is gone, say); unreachable: the session check failed too.
   */
  state: "open" | "done" | "signed-out" | "refused" | "unreachable";
  /** The data of the done event, e.g. the Deployment's final status. */
  done?: string;
  /** The last data of each of the extra named events asked for. */
  events: Record<string, string>;
};

export type StreamOptions = {
  /** Keep the stream going, until done, when no page shows it. */
  keepRunning?: boolean;
  /** Retain the App Log message IDs, even when only the plain preview is open. */
  appLog?: boolean;
  /** Include App Log timestamps in the returned snapshot. */
  formatted?: boolean;
  /** Named events besides message, omitted and done to record in `events`. */
  events?: string[];
};

type Entry = {
  source: EventSource;
  snapshot: LogStream;
  formatted?: LogStream;
  listeners: Set<() => void>;
  keepRunning: boolean;
  events: string[];
  appLog?: { offset: number; ends: Map<number, string> };
  /** The animation frame that will tell listeners of the latest change, if one is due. */
  frame: number;
};

/** The open streams, by URL. */
class Streams {
  private entries = new Map<string, Entry>();

  /** Subscribes to url's stream, opening it if it isn't open. */
  subscribe(url: string, options: StreamOptions, listener: () => void): () => void {
    const entry = this.entries.get(url) ?? this.open(url, options);
    entry.listeners.add(listener);
    return () => {
      entry.listeners.delete(listener);
      // After this commit: React may unmount and mount the same view at
      // once (StrictMode), which shouldn't reconnect.
      queueMicrotask(() => {
        if (entry.listeners.size > 0) return;
        if (entry.keepRunning && entry.snapshot.state === "open") return;
        this.drop(url, entry);
      });
    };
  }

  snapshot(url: string, formatted = false): LogStream | undefined {
    const entry = this.entries.get(url);
    if (!formatted || !entry?.appLog) return entry?.snapshot;
    return (entry.formatted ??= {
      ...entry.snapshot,
      appLog: { offset: entry.appLog.offset, ends: new Map(entry.appLog.ends) },
    });
  }

  /**
   * Follows url's stream afresh, from the server's first answer: for a
   * stream that is done, to follow what comes next (the App Log of a new
   * Deployment). Whoever shows the old stream shows the new one.
   */
  restart(url: string): void {
    const entry = this.entries.get(url);
    if (!entry) return;
    entry.source.close();
    entry.source = new EventSource(url);
    entry.snapshot = notOpen;
    entry.formatted = undefined;
    if (entry.appLog) entry.appLog = { offset: 0, ends: new Map() };
    this.listen(url, entry);
    entry.listeners.forEach((l) => l());
  }

  closeAll(): void {
    for (const [url, entry] of this.entries) this.drop(url, entry);
  }

  private open(url: string, { keepRunning = false, events = [], appLog }: StreamOptions): Entry {
    const entry: Entry = {
      source: new EventSource(url),
      snapshot: notOpen,
      listeners: new Set(),
      keepRunning,
      events,
      appLog: appLog ? { offset: 0, ends: new Map() } : undefined,
      frame: 0,
    };
    this.entries.set(url, entry);
    this.listen(url, entry);
    return entry;
  }

  // Gathers what entry's EventSource sends into its snapshot.
  private listen(url: string, entry: Entry): void {
    const source = entry.source;
    const update = (change: Partial<LogStream>) => {
      if (entry.source !== source) return; // restarted since
      entry.snapshot = { ...entry.snapshot, ...change };
      entry.formatted = undefined;
      // One render a frame however many lines arrive: a render a line lays
      // the whole log out again each time, seconds for a backlog of long lines.
      entry.frame ||= requestAnimationFrame(() => {
        entry.frame = 0;
        entry.listeners.forEach((l) => l());
      });
      // Nobody is looking and nothing more will come: let it go.
      if (entry.listeners.size === 0 && entry.snapshot.state !== "open") this.drop(url, entry);
    };

    source.addEventListener("message", (e) => {
      if (entry.source !== source || !e.data) return;
      const change = append(entry.snapshot, e.data);
      const replay = entry.appLog;
      if (!replay) {
        update(change);
        return;
      }
      const end = replay.offset + entry.snapshot.text.length + e.data.length;
      replay.offset = end - change.text.length;
      for (const previous of replay.ends.keys()) {
        if (previous > replay.offset) break;
        replay.ends.delete(previous);
      }
      if (change.text.length > 0) replay.ends.set(end, e.lastEventId);
      update(change);
    });
    source.addEventListener(StreamOmitted, () => update({ omitted: true }));
    source.addEventListener(StreamDone, (e) => {
      source.close(); // or the browser would reconnect
      update({ state: "done", done: e.data });
    });
    for (const name of entry.events) {
      source.addEventListener(name, (e) =>
        update({ events: { ...entry.snapshot.events, [name]: e.data } }),
      );
    }
    // Ask the session check whether it was a 401 or the stream itself.
    onRefused(source, () =>
      sessionState().then((session) => update({ state: session === "live" ? "refused" : session })),
    );
  }

  private drop(url: string, entry: Entry): void {
    entry.source.close();
    if (this.entries.get(url) === entry) this.entries.delete(url);
  }
}

/**
 * Calls refused when the server refuses source's (re)connect (not 200
 * text/event-stream), not on a drop the browser retries. An EventSource
 * can't read the status: refused asks the session check why.
 */
export function onRefused(source: EventSource, refused: () => void): void {
  source.addEventListener("error", () => {
    // CONNECTING: the browser is retrying a drop. CLOSED: refused.
    if (source.readyState === EventSource.CLOSED) refused();
  });
}

// Appends text, dropping whole lines from the top past LogReplay, the
// server's first replay.
function append(log: LogStream, text: string): Pick<LogStream, "text"> & { omitted?: true } {
  const all = log.text + text;
  if (all.length <= LogReplay) return { text: all };
  const cut = all.indexOf("\n", all.length - LogReplay - 1);
  return { text: all.slice(cut < 0 ? all.length - LogReplay : cut + 1), omitted: true };
}

const StreamsContext = createContext<Streams | null>(null);

/** Owns the app's streams; closes them all when the app goes (a reload). */
export function StreamsProvider({ children }: { children: ReactNode }) {
  const [streams] = useState(() => new Streams());
  useEffect(() => () => streams.closeAll(), [streams]);
  return <StreamsContext.Provider value={streams}>{children}</StreamsContext.Provider>;
}

// What a stream shows before it has opened.
const notOpen: LogStream = { text: "", omitted: false, state: "open", events: {} };

/**
 * Follows the event stream at `url` (none while undefined): its text, as
 * the unnamed message events carry it, and its state. See StreamOptions.
 */
export function useLogStream(url: string | undefined, options: StreamOptions = {}): LogStream {
  const streams = useContext(StreamsContext);
  if (!streams) throw new Error("useLogStream needs a <StreamsProvider>");
  const { keepRunning, appLog, formatted } = options;
  const events = options.events?.join(" ") ?? ""; // a stable dependency
  const subscribe = useCallback(
    (listener: () => void) =>
      url
        ? streams.subscribe(
            url,
            { keepRunning, appLog, events: events ? events.split(" ") : [] },
            listener,
          )
        : () => {},
    [streams, url, keepRunning, appLog, events],
  );
  const getSnapshot = useCallback(
    () => (url ? streams.snapshot(url, formatted) : undefined) ?? notOpen,
    [streams, url, formatted],
  );
  return useSyncExternalStore(subscribe, getSnapshot);
}

/** Reads the current lifecycle in an event handler, before the next render. */
export function useIsLogStreamOpen(url: string): () => boolean {
  const streams = useContext(StreamsContext);
  if (!streams) throw new Error("useIsLogStreamOpen needs a <StreamsProvider>");
  return useCallback(() => streams.snapshot(url)?.state === "open", [streams, url]);
}

/**
 * A function that follows the stream at `url` afresh (see
 * Streams.restart), for a view that shows it with useLogStream.
 */
export function useRestartLogStream(url: string | undefined): () => void {
  const streams = useContext(StreamsContext);
  if (!streams) throw new Error("useRestartLogStream needs a <StreamsProvider>");
  return useCallback(() => {
    if (url) streams.restart(url);
  }, [streams, url]);
}
