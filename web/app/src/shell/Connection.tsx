import { useIsFetching, useQueryClient } from "@tanstack/react-query";
import { CloudOff } from "lucide-react";
import { createContext, use, useEffect, useState, type ReactNode } from "react";
import { isUnreachable } from "@/api/client";
import { clock } from "@/components/read-error";
import { Spinner } from "@/components/spinner";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";

// How long a read runs before the line says so: a quick one isn't worth a flicker.
const slowMs = 400;
// The beacon blinks at most this often: once a poll, not once a read.
const blinkMs = 4_000;

const unreachable = "Can't reach Pantalan";
type ReadState = { last: number | undefined; down: boolean; lost: boolean; landed: number };
const ConnectionState = createContext<(ReadState & { slow: boolean }) | null>(null);

// Keep the read history and live region mounted as pages change.
export function ConnectionProvider({ children }: { children: ReactNode }) {
  const reads = useReads();
  const slow = useSlow(useIsFetching() > 0);
  return (
    <ConnectionState value={{ ...reads, slow }}>
      {children}
      <span aria-live="polite" className="sr-only">
        {reads.down ? unreachable : reads.lost ? "Pantalan answers again." : ""}
      </span>
    </ConnectionState>
  );
}

export function Connection({ collapsed, className }: { collapsed: boolean; className: string }) {
  const connection = use(ConnectionState);
  if (!connection) return null;
  const { last, down, landed, slow } = connection;
  const [icon, text, tip] = down
    ? [
        <CloudOff aria-hidden className="size-4.5 flex-none" />,
        unreachable,
        `No answer from Pantalan${last ? ` since ${clock(last)}` : ""}. Pages keep what they last read and try again on their own.`,
      ]
    : !last
      ? [<Spinner className="size-4.5" />, "Connecting…", "Waiting for Pantalan's first answer."]
      : [
          slow ? (
            <Spinner className="size-4.5" />
          ) : (
            <span aria-hidden className="grid size-4.5 flex-none place-items-center">
              {/* Remounted as reads land, so it blinks. */}
              <span
                key={landed}
                className="size-2 rounded-full bg-(--sidebar-ok) animate-in fade-in zoom-in-50 duration-500 ease-out motion-reduce:animate-none"
              />
            </span>
          ),
          slow ? "Reading…" : "Live",
          `Pantalan last answered at ${clock(last)}.`,
        ];
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            className={cn(
              className,
              "cursor-help text-meta",
              down && "text-(color:--sidebar-destructive)",
            )}
          >
            {icon}
            <span className={cn("max-sm:sr-only", collapsed && "sr-only")}>{text}</span>
          </button>
        }
      />
      <TooltipContent side="right">{tip}</TooltipContent>
    </Tooltip>
  );
}

// From every read's outcome: when Pantalan last answered, whether it has
// stopped answering, whether it ever did (to say it's back), and a count
// that moves as reads land, to blink on.
function useReads(): ReadState {
  const client = useQueryClient();
  const [last, setLast] = useState<number>();
  const [down, setDown] = useState(false);
  const [lost, setLost] = useState(false);
  const [landed, setLanded] = useState(0);
  useEffect(() => {
    let isDown = false;
    let blinked = 0;
    return client.getQueryCache().subscribe((event) => {
      if (event.type !== "updated") return;
      const { action } = event;
      if (action.type === "success" && !action.manual) {
        const now = Date.now();
        setLast(now);
        if (now - blinked >= blinkMs) {
          blinked = now;
          setLanded((n) => n + 1);
        }
        if (isDown) {
          isDown = false;
          setDown(false);
          // What failed while it was gone is read again now, not at its next poll.
          void client.refetchQueries({
            type: "active",
            predicate: (q) => q.state.status === "error",
          });
        }
      } else if (action.type === "error" && isUnreachable(action.error)) {
        isDown = true;
        setDown(true);
        setLost(true);
      }
    });
  }, [client]);
  return { last, down, lost, landed };
}

// True once `busy` has stayed true for slowMs.
function useSlow(busy: boolean) {
  const [slow, setSlow] = useState(false);
  useEffect(() => {
    if (!busy) return;
    const timer = setTimeout(() => setSlow(true), slowMs);
    return () => {
      clearTimeout(timer);
      setSlow(false);
    };
  }, [busy]);
  return busy && slow;
}
