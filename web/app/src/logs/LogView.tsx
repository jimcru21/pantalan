import { useLayoutEffect, useRef, useState, type ReactNode, type UIEvent } from "react";
import type { LogStream } from "@/api/streams";
import { buttonClass } from "@/components/form";
import { cn } from "@/lib/utils";

// Why a stream ended for good without done.
const refusals: Partial<Record<LogStream["state"], string>> = {
  "signed-out": "Signed out, reload to sign in.",
  refused: "The server refused this log stream. Reload to try again.",
  unreachable: "Can't reach Pantalan to check the session. Reload to try again.",
};

// With isStreamOpen, only the displayed buffer freezes; status stays live outside it.
export function LogView({
  stream,
  label,
  empty = "No output yet.",
  end = "End of the log.",
  className,
  isStreamOpen,
  renderOutput,
}: {
  stream: LogStream;
  label: string;
  empty?: ReactNode;
  end?: ReactNode;
  className?: string;
  isStreamOpen?: () => boolean;
  renderOutput?: (output: LogStream) => ReactNode;
}) {
  const box = useRef<HTMLDivElement>(null);
  const refusal = refusals[stream.state];
  const pinned = useRef(true);
  const [paused, setPaused] = useState<LogStream>();
  const output = paused ?? stream;
  const { text, omitted } = output;
  const done = stream.state === "done";
  const formatted = renderOutput !== undefined;

  useLayoutEffect(() => {
    const el = box.current;
    if (!el || paused || !pinned.current) return;
    const dialog = isStreamOpen && el.closest<HTMLDialogElement>("dialog:not([open])");
    if (!dialog) {
      el.scrollTop = el.scrollHeight;
      return;
    }

    // A lazy native dialog mounts its log before showModal gives it a layout.
    const opened = new MutationObserver(() => {
      if (!dialog.open) return;
      el.scrollTop = el.scrollHeight;
      opened.disconnect();
    });
    opened.observe(dialog, { attributeFilter: ["open"] });
    return () => opened.disconnect();
  }, [text, omitted, paused, isStreamOpen, renderOutput]);

  useLayoutEffect(() => {
    const el = box.current;
    if (!el || !formatted || paused || typeof ResizeObserver === "undefined") return;
    // Wrapped rows can reflow after a window resize or while the sidebar animates.
    const resize = new ResizeObserver(() => {
      if (pinned.current) el.scrollTop = el.scrollHeight;
    });
    resize.observe(el);
    return () => resize.disconnect();
  }, [formatted, paused]);

  function onScroll({ currentTarget: el }: UIEvent<HTMLDivElement>) {
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight <= 4;
    if (!isStreamOpen) {
      pinned.current = atBottom;
    } else if (!paused && !atBottom && isStreamOpen()) {
      setPaused(output);
    }
  }

  function jumpToLatest() {
    setPaused(undefined);
    box.current?.focus({ preventScroll: true });
  }

  return (
    <div className="grid">
      <div
        ref={box}
        role="log"
        aria-label={label}
        // Focusable, so the keyboard can scroll it.
        tabIndex={0}
        onScroll={onScroll}
        className={cn(
          "max-h-[60vh] min-h-24 overflow-auto bg-log px-4 py-3 font-mono text-xs leading-[1.55] text-log-foreground",
          formatted && "[overflow-anchor:none]",
          className,
        )}
      >
        {omitted && <p className="m-0 text-log-muted italic">Earlier output omitted</p>}
        {text
          ? (renderOutput?.(output) ?? (
              <pre className="m-0 font-[inherit] whitespace-pre-wrap [overflow-wrap:anywhere]">
                {text}
              </pre>
            ))
          : (paused || stream.state === "open") && <p className="m-0 text-log-muted">{empty}</p>}
        {!isStreamOpen && done && <p className="m-0 text-log-muted">{end}</p>}
      </div>
      {paused && (
        <div className="flex flex-wrap items-center justify-between gap-2 border-t px-4 py-2">
          <span className="text-meta text-muted-foreground">Auto-scroll paused</span>
          <button type="button" className={buttonClass.small} onClick={jumpToLatest}>
            Jump to latest
          </button>
        </div>
      )}
      {isStreamOpen && (
        <div aria-live="polite">
          {done && <div className="border-t px-4 py-3 text-meta text-muted-foreground">{end}</div>}
        </div>
      )}
      {refusal && (
        <p role="status" className="m-0 border-t px-4 py-3 text-destructive">
          {refusal}
        </p>
      )}
    </div>
  );
}
