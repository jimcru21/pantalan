import type { ReactNode } from "react";
import { buttonClass } from "@/components/form";

/**
 * The notice that the kernel killed something in a container for running
 * out of memory, and Docker restarted it. `children` says what and how
 * to give it more; Dismiss runs `dismiss`.
 */
export function OutOfMemoryNotice({
  children,
  dismiss,
}: {
  children: ReactNode;
  dismiss: { mutate: () => void; isPending: boolean; error: Error | null };
}) {
  return (
    <div
      role="status"
      aria-label="Out of memory"
      className="flex flex-wrap items-center justify-between gap-3 rounded-md border bg-card px-4 py-3 text-meta shadow-card"
    >
      <span>{children}</span>
      <button
        type="button"
        className={buttonClass.small}
        disabled={dismiss.isPending}
        onClick={() => dismiss.mutate()}
      >
        Dismiss
      </button>
      {dismiss.error && (
        <p role="alert" className="m-0 basis-full text-destructive">
          {dismiss.error.message}
        </p>
      )}
    </div>
  );
}
