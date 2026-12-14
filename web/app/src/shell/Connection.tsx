import { useIsFetching, useQueryClient } from "@tanstack/react-query";
import { CloudOff } from "lucide-react";
import { useEffect, useState } from "react";
import { isUnreachable } from "@/api/client";
import { focusRing } from "@/components/form";
import { clock } from "@/components/read-error";
import { Spinner } from "@/components/spinner";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";

// How long a read runs before the line says so: a quick one isn't worth a flicker.
const slowMs = 400;
// The beacon blinks at most this often: once a poll, not once a read.
const blinkMs = 4_000;

/**
 * The sidebar's line on the Dashboard's link to Pantalan: Connecting…
 * until its first answer; Live, with a beacon that blinks as reads land;
 * Reading… while one runs long; or, once a read gets no answer, that
 * Pantalan can't be reached (since when is in its tooltip), until a read
 * gets through again, when what failed meanwhile is read again. A button, so a
 * keyboard reaches its tooltip, which says when Pantalan last answered.
 * Only losing Pantalan and getting it back are read out: the rest come
 * and go with every poll.
 */
export function Connection({ collapsed }: { collapsed: boolean }) {
  const { last, down, lost, landed } = useReads();
  const slow = useSlow(useIsFetching() > 0);
  const [icon, text, tip] = down
    ? [
        <CloudOff aria-hidden className="size-4.5 flex-none text-sidebar-destructive" />,
        // No time here: the page's notice says from when what it shows is.
        "Can't reach Pantalan",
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
                className="size-2 rounded-full bg-sidebar-beacon animate-in fade-in zoom-in-50 duration-500 ease-out motion-reduce:animate-none"
              />
            </span>
          ),
          slow ? "Reading…" : "Live",
          `Pantalan last answered at ${clock(last)}.`,
        ];
  return (
    <>
      <Tooltip>
        <TooltipTrigger
          render={
            <button
              type="button"
              className={cn(
                "flex w-full cursor-help items-center gap-3 rounded-sm px-3.5 py-2.5 text-left text-meta",
                focusRing,
                down && "text-sidebar-destructive",
              )}
            >
              {icon}
              <span className={cn("min-w-0 max-sm:sr-only", collapsed && "sr-only")}>{text}</span>
            </button>
          }
        />
        <TooltipContent side="right">{tip}</TooltipContent>
      </Tooltip>
      <span aria-live="polite" className="sr-only">
        {down ? text : lost ? "Pantalan answers again." : ""}
      </span>
    </>
  );
}

// From every read's outcome: when Pantalan last answered, whether it has
// stopped answering, whether it ever did (to say it's back), and a count
// that moves as reads land, to blink on.
function useReads() {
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
