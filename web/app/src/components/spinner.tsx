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

/** What a page shows while its first load is in flight. */
export function Loading() {
  return (
    <p className="m-0 flex items-center gap-2 text-muted-foreground">
      <Spinner className="size-4" />
      Loading…
    </p>
  );
}
