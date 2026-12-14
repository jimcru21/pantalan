import type { ReactNode } from "react";
import { LoaderCircle } from "lucide-react";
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

/**
 * What a page or region shows while its first load is in flight, naming
 * what it reads ("Reading Backups…"): the Dashboard's one word for it,
 * as in Reading… and Couldn't read. A status, so it is read out; the
 * spinner's own name would only repeat it.
 */
export function Loading({ what }: { what?: string }) {
  return (
    <p role="status" className="m-0 flex items-center gap-2 text-muted-foreground">
      <span aria-hidden className="contents">
        <Spinner className="size-4" />
      </span>
      {what ? `Reading ${what}…` : "Reading…"}
    </p>
  );
}
