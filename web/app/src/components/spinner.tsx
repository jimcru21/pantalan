import type { ReactNode } from "react";
import { LoaderCircle } from "lucide-react";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

/**
 * The one sign that something is in flight, in the colour of the text
 * around it. It has a name for screen readers, and under reduced motion it
 * turns slower rather than stopping, so it still says something runs.
 */
export function Spinner({ className }: { className?: string }) {
  return (
    <LoaderCircle
      role="img"
      aria-label="In progress"
      className={cn(
        "size-3.5 flex-none animate-spin [animation-duration:var(--duration-spin)] motion-reduce:[animation-duration:calc(var(--duration-spin)*3)]",
        className,
      )}
    />
  );
}

/** For what takes a Loading's place: it fades in, so data lands rather than pops. */
export const arrive =
  "animate-in fade-in duration-(--duration-open) ease-out motion-reduce:animate-none";

/** A page's content that takes a Loading's place, fading in, laid out as Page lays out its own. */
export function Arrive({ children }: { children: ReactNode }) {
  return (
    <div className={cn("grid min-w-0 grid-cols-[minmax(0,1fr)] content-start gap-5", arrive)}>
      {children}
    </div>
  );
}

/**
 * In place of a figure not read yet: "…", read out as "Reading". "–"
 * stays for a figure there is none of.
 */
export function Pending() {
  return (
    <span className="text-muted-foreground">
      <span aria-hidden>…</span>
      <span className="sr-only">Reading</span>
    </span>
  );
}

export function Loading({ what, layout }: { what?: string; layout?: "rows" | "panel" }) {
  return (
    <div role="status">
      <span className="sr-only">{what ? `Reading ${what}…` : "Reading…"}</span>
      {layout === "rows" ? (
        <div className="divide-y rounded-md border bg-card">
          {["w-3/4", "w-1/2", "w-2/3"].map((width) => (
            <div key={width} className="grid grid-cols-3 items-center gap-4 px-4 py-4">
              <Skeleton className={cn("h-3.5", width)} />
              <Skeleton className="h-3 w-1/2" />
              <Skeleton className="h-3 w-3/4 justify-self-end" />
            </div>
          ))}
        </div>
      ) : layout === "panel" ? (
        <div className="grid gap-3 rounded-md border bg-card p-4">
          <Skeleton className="h-3.5 w-32 max-w-full" />
          <Skeleton className="h-3 w-3/4 max-w-md" />
          <Skeleton className="h-3 w-1/2 max-w-xs" />
          <Skeleton className="h-3 w-2/3 max-w-sm" />
        </div>
      ) : (
        <Skeleton className="my-1 h-3.5 w-32 max-w-full" />
      )}
    </div>
  );
}
