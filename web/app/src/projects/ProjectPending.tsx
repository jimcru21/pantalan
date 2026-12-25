import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { ActionsReserve, Page } from "@/shell/Page";

export const projectCrumbs = [{ to: "/projects", label: "Projects" }];

export const canvasClass =
  "@container/canvas rounded-md border bg-[radial-gradient(var(--color-border)_1px,transparent_1px)] bg-size-[16px_16px]";
export const canvasGridClass =
  "m-0 grid grid-cols-1 gap-3 p-3 @min-[43rem]/canvas:grid-cols-[repeat(var(--cols),18rem)] @min-[43rem]/canvas:gap-x-12 @min-[43rem]/canvas:gap-y-8 @min-[43rem]/canvas:p-6 @min-[60rem]/canvas:gap-x-20 @min-[60rem]/canvas:gap-y-10 @min-[60rem]/canvas:p-10";
export const canvasCardClass =
  "flex min-w-0 flex-col gap-3 rounded-md border bg-card p-4 text-meta";

export function ProjectPending({ mainId }: { mainId?: string }) {
  return (
    <Page
      mainId={mainId}
      title={
        <span className="grid min-h-[1lh] items-center">
          <span className="sr-only">Project</span>
          <Skeleton className="h-[0.7em] w-[5em] max-w-full" />
        </span>
      }
      crumbs={projectCrumbs}
      actions={<ActionsReserve />}
    >
      <CanvasPending what="the Project" />
    </Page>
  );
}

export function CanvasPending({ what }: { what: string }) {
  return (
    <div role="status" className={canvasClass}>
      <span className="sr-only">Reading {what}…</span>
      <div aria-hidden className={cn(canvasGridClass, "[--cols:2]")}>
        <CanvasCardPending />
        <CanvasCardPending className="hidden @min-[43rem]/canvas:flex" />
      </div>
    </div>
  );
}

function CanvasCardPending({ className }: { className?: string }) {
  return (
    <div className={cn(canvasCardClass, className)}>
      <div className="flex min-w-0 items-center gap-3">
        <Skeleton className="size-9 shrink-0 rounded-full" />
        <div className="grid min-w-0 flex-1 gap-1.5">
          <Skeleton className="h-3 w-1/2" />
          <Skeleton className="h-2.5 w-3/4" />
        </div>
      </div>
      <div className="grid min-h-[1lh] items-center">
        <Skeleton className="h-2.5 w-20 max-w-full" />
      </div>
      <div className="box-content grid min-h-[1lh] items-center border-t pt-3">
        <Skeleton className="h-2.5 w-28 max-w-full" />
      </div>
    </div>
  );
}
