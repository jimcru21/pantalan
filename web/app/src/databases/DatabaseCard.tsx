import type { CSSProperties } from "react";
import { TriangleAlert } from "lucide-react";
import { Link } from "react-router";
import { DatabaseFailed, DatabaseStarting } from "@/api/generated/domain";
import type { Database } from "@/api/generated/httpapi";
import { pillClass } from "@/apps/DeploymentStatus";
import { Spinner } from "@/components/spinner";
import { engines, sizeLabel } from "@/databases/engines";
import { cn } from "@/lib/utils";

const looks: Record<string, { label: string; className: string }> = {
  starting: { label: "Starting", className: "bg-progress-soft text-progress" },
  running: { label: "Running", className: "bg-ok-soft text-ok" },
  stopped: { label: "Stopped", className: "bg-secondary text-muted-foreground" },
  failed: { label: "Failed", className: "bg-destructive-soft text-destructive" },
};

/** A Database's state as a pill, like a Deployment's status. */
export function DatabaseState({ state }: { state: Database["state"] }) {
  const look = looks[state] ?? { label: state, className: "bg-secondary text-muted-foreground" };
  return (
    <span className={cn(pillClass, look.className)}>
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
