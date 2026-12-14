import type { CSSProperties } from "react";
import { TriangleAlert } from "lucide-react";
import { Link } from "react-router";
import { DatabaseFailed, DatabaseStarting } from "@/api/generated/domain";
import type { Database } from "@/api/generated/httpapi";
import { idle, largePill, pillClass, spinning } from "@/apps/DeploymentStatus";
import { Spinner } from "@/components/spinner";
import { engines, sizeLabel } from "@/databases/engines";
import { cn } from "@/lib/utils";

/** How each state of a Database reads. */
export const databaseLooks: Record<string, { label: string; className: string; soft: string }> = {
  starting: { label: "Starting", className: "text-progress", soft: "bg-progress-soft" },
  running: { label: "Running", className: "text-ok", soft: "bg-ok-soft" },
  stopped: { label: "Stopped", className: idle, soft: "bg-secondary" },
  failed: { label: "Failed", className: "text-destructive", soft: "bg-destructive-soft" },
};

/** A Database's state as a badge, like a Deployment's status; `large` in its page's header. */
export function DatabaseState({ state, large }: { state: Database["state"]; large?: boolean }) {
  const look = databaseLooks[state] ?? { label: state, className: idle, soft: "bg-secondary" };
  return (
    <span
      className={cn(
        pillClass,
        look.className,
        large && [largePill, look.soft],
        state === DatabaseStarting && spinning,
      )}
    >
      {state === DatabaseStarting && <Spinner className="size-3" />}
      {look.label}
    </span>
  );
}

/**
 * A Database's card on the Project canvas, shaped like an App's: its
 * engine's logo where an App has its Source's icon, its name linking to
 * its page, its Internal name, state, engine and version, and Size.
 */
export function DatabaseCard({
  db,
  className,
  style,
  cardRef,
}: {
  db: Database;
  className: string;
  style: CSSProperties;
  cardRef: (li: HTMLLIElement | null) => void;
}) {
  const engine = engines[db.engine];
  return (
    <li
      ref={cardRef}
      style={style}
      className={cn(className, db.state === DatabaseFailed && "border-destructive/40")}
    >
      <div className="flex min-w-0 items-center gap-3">
        <span className="grid size-9 shrink-0 place-items-center rounded-full bg-secondary">
          {engine && <engine.Logo className="size-5" />}
        </span>
        <div className="grid min-w-0">
          <Link
            to={`/databases/${encodeURIComponent(db.id)}`}
            className="min-w-0 truncate font-semibold outline-none after:absolute after:inset-0"
          >
            {db.name}
          </Link>
          <span className="truncate font-mono text-code text-muted-foreground">
            Private: {db.internal_name}
          </span>
        </div>
      </div>
      <p className="m-0 flex items-center gap-2">
        <DatabaseState state={db.state} />
        {db.scheduled_backup_failed && (
          <span className="flex items-center gap-1 text-meta text-destructive">
            <TriangleAlert aria-hidden className="size-3.5" />
            Last daily Backup failed
          </span>
        )}
      </p>
      <p className="m-0 flex min-w-0 gap-2 border-t pt-3">
        <span className="truncate text-muted-foreground">
          {engine?.label ?? db.engine} {db.version}
        </span>
        <span className="ml-auto shrink-0">{sizeLabel(db.size)}</span>
      </p>
    </li>
  );
}
