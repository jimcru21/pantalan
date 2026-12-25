import {
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type RefObject,
} from "react";
import { Link } from "react-router";
import { Container, GitBranch } from "lucide-react";
import { BuildImage, DeploymentFailed } from "@/api/generated/domain";
import type { AppListItem, Database } from "@/api/generated/httpapi";
import { DeploymentLink } from "@/apps/DeploymentLog";
import { AppStatus } from "@/apps/DeploymentStatus";
import { DomainLink } from "@/apps/Domains";
import { columnsOf } from "@/apps/canvas-layout";
import { DatabaseCard } from "@/databases/DatabaseCard";
import { explainDeployError } from "@/lib/explain";
import { formatAge, formatRevision } from "@/lib/format";
import { cn } from "@/lib/utils";
import { AddMenu } from "@/projects/AddMenu";
import { canvasCardClass, canvasClass, canvasGridClass } from "@/projects/ProjectPending";

/**
 * Apps as cards, each with its Source's icon, name and Domain (or, for a
 * private App, the Internal name other Apps reach it by), the status
 * of its latest Deployment and how long ago it was, and its branch (or
 * Image, for an Image App) with the revision that Deployment resolved, and
 * the Apps it links to, in words. A failed App's card says what the error
 * means (the raw error only when it isn't a known one; the Deployment Log
 * has the detail) and opens its Deployment Log. The
 * name's link stretches over the whole card; the Domain's sits above it.
 * When the canvas has room, the cards sit in columns (see columnsOf), with
 * a dashed arrow for each Link and a caption saying what one is. In a narrow
 * canvas they stack. The list stays in creation order; the Project's Databases follow
 * the Apps, as cards of their own (see DatabaseCard).
 * With no Apps and no Databases, it offers Add in the Project.
 */
export function AppCards({
  apps,
  databases,
  projectId,
}: {
  apps: AppListItem[];
  databases: Database[];
  projectId: string;
}) {
  const emptyId = useId();
  const cards = useRef(new Map<string, HTMLLIElement>());
  if (apps.length === 0 && databases.length === 0) {
    return (
      <section
        aria-labelledby={emptyId}
        className="grid justify-items-start gap-3 rounded-md border border-dashed p-4"
      >
        <p id={emptyId} className="m-0 text-meta text-muted-foreground">
          No Apps in this Project yet.
        </p>
        <AddMenu projectId={projectId} />
      </section>
    );
  }
  const names = new Map([...apps, ...databases].map((a) => [a.id, a.name]));
  const place: Place = new Map();
  const columns = columnsOf([...apps, ...databases.map((db) => ({ id: db.id, links: [] }))]);
  const cardRef = (id: string) => (li: HTMLLIElement | null) => {
    if (li) cards.current.set(id, li);
    else cards.current.delete(id);
  };
  const cardStyle = (id: string) => {
    const [col, row] = place.get(id)!;
    return { "--row": row + 1, "--col": col + 1 } as CSSProperties;
  };
  columns.forEach((ids, col) => ids.forEach((id, row) => place.set(id, [col, row])));
  const linked = apps.some((a) => a.links.some((id) => names.has(id) && id !== a.id));
  return (
    <div className={canvasClass}>
      <div className="@min-[43rem]/canvas:overflow-x-auto">
        <div className="relative @min-[43rem]/canvas:w-max">
          <ul
            aria-label="Apps"
            style={{ "--cols": columns.length } as CSSProperties}
            className={cn(canvasGridClass, "list-none")}
          >
            {apps.map((app) => {
              const latest = app.latest_deployment;
              const { Icon, source, refLabel, refValue } =
                app.build_type === BuildImage
                  ? { Icon: Container, source: "Image", refLabel: "Image", refValue: app.image }
                  : {
                      Icon: GitBranch,
                      source: "Git repository",
                      refLabel: "Branch",
                      refValue: app.branch,
                    };
              return (
                <li
                  key={app.id}
                  ref={cardRef(app.id)}
                  style={cardStyle(app.id)}
                  className={cn(
                    cardClass,
                    latest?.status === DeploymentFailed && "border-destructive/40",
                  )}
                >
                  <div className="flex min-w-0 items-center gap-3">
                    <span className="grid size-9 shrink-0 place-items-center rounded-full bg-secondary text-muted-foreground">
                      <Icon role="img" aria-label={source} className="size-4.5" />
                    </span>
                    <div className="grid min-w-0">
                      <Link
                        to={`/apps/${encodeURIComponent(app.id)}`}
                        className="min-w-0 truncate font-semibold outline-none after:absolute after:inset-0"
                      >
                        {app.name}
                      </Link>
                      <span className="flex min-w-0 font-mono text-code">
                        {app.domains.length === 0 ? (
                          <span className="truncate text-muted-foreground">
                            Private: {app.internal_name}
                          </span>
                        ) : (
                          <DomainLink app={app} className="relative z-10" />
                        )}
                      </span>
                    </div>
                  </div>
                  <p className="m-0 flex items-center gap-2">
                    <AppStatus state={app.state} newest={latest} />
                    {/* shortcut: the age redraws only when the list's data changes; add a ticking clock if it reads stale. */}
                    {latest && (
                      <span className="text-muted-foreground">{formatAge(latest.created_at)}</span>
                    )}
                  </p>
                  {latest?.status === DeploymentFailed && (
                    <div className="grid justify-items-start gap-1">
                      {latest.error && (
                        <p className="m-0 [overflow-wrap:anywhere] text-destructive">
                          {explainDeployError(latest.error)?.says ?? latest.error}
                        </p>
                      )}
                      {/* Above the name's link, which stretches over the card. */}
                      <div className="relative z-10">
                        <DeploymentLink deployment={latest} label="View Deployment Log" />
                      </div>
                    </div>
                  )}
                  {app.links.length > 0 && (
                    <p className="m-0 text-muted-foreground wrap-anywhere">
                      Links to {app.links.map((id) => names.get(id) ?? id).join(", ")}
                    </p>
                  )}
                  <p className="mx-0 mt-auto mb-0 flex min-w-0 gap-2 border-t pt-3">
                    <span className="text-muted-foreground">{refLabel}</span>
                    <span className="truncate font-mono text-code">{refValue}</span>
                    {latest?.commit && (
                      <span className="ml-auto shrink-0 font-mono text-code text-muted-foreground">
                        {formatRevision(latest.commit)}
                      </span>
                    )}
                  </p>
                </li>
              );
            })}
            {databases.map((db) => (
              <DatabaseCard
                key={db.id}
                db={db}
                className={cardClass}
                style={cardStyle(db.id)}
                cardRef={cardRef(db.id)}
              />
            ))}
          </ul>
          {/* After the list, so its cards are in the lookup when the arrows measure them. */}
          {linked && <LinkArrows apps={apps} place={place} cards={cards} />}
        </div>
      </div>
      {linked && (
        <p className="m-0 hidden px-6 pb-6 text-meta text-muted-foreground @min-[43rem]/canvas:block @min-[60rem]/canvas:px-10">
          A dashed arrow is a Link: the App at its tail addresses the other by Internal name in its
          env vars.
        </p>
      )}
    </div>
  );
}

const cardClass = cn(
  canvasCardClass,
  "relative hover:border-primary has-[a:focus-visible]:ring-3 has-[a:focus-visible]:ring-ring @min-[43rem]/canvas:col-start-(--col) @min-[43rem]/canvas:row-start-(--row)",
);

/** Where each App's (or Database's) card sits on the canvas, by ID. */
type Place = Map<string, [col: number, row: number]>;

/**
 * A dashed arrow for each Link, drawn over the canvas from the cards' measured
 * boxes. An arrow leaves its card's side into the gap beside its column, and
 * when the linked App isn't in the next column it runs along the gap above
 * the linked App's row to the gap beside that App's column, so it never
 * crosses a card it doesn't join. Arrows going left sit a little below those
 * going right. Decoration: the cards say their Links in words.
 */
function LinkArrows({
  apps,
  place,
  cards,
}: {
  apps: AppListItem[];
  place: Place;
  cards: RefObject<Map<string, HTMLLIElement>>;
}) {
  const [paths, setPaths] = useState<string[]>([]);

  useLayoutEffect(() => {
    const box = cards.current;
    const grid = box.values().next().value?.parentElement;
    if (!grid) return;
    const measure = () => {
      const left: number[] = [];
      const right: number[] = [];
      for (const [id, [col]] of place) {
        const li = box.get(id)!;
        left[col] = Math.min(left[col] ?? Infinity, li.offsetLeft);
        right[col] = Math.max(right[col] ?? -Infinity, li.offsetLeft + li.offsetWidth);
      }
      const { columnGap, rowGap } = getComputedStyle(grid);
      const last = left.length - 1;
      // The middle of gap g, left of column g; gap last + 1 is right of the last column.
      const gap = (g: number) =>
        g === 0
          ? left[0]! - parseFloat(columnGap) / 2
          : g > last
            ? right[last]! + parseFloat(columnGap) / 2
            : (right[g - 1]! + left[g]!) / 2;
      const next: string[] = [];
      for (const app of apps) {
        for (const id of app.links) {
          const to = place.get(id);
          if (!to || id === app.id) continue;
          const [from] = place.get(app.id)!;
          const a = box.get(app.id)!;
          const b = box.get(id)!;
          // Right to a column further right; otherwise back left, or round
          // through the gap right of a shared column.
          const ahead = to[0] > from;
          const back = to[0] < from;
          const shift = ahead ? -6 : 6;
          const x1 = back ? a.offsetLeft : a.offsetLeft + a.offsetWidth;
          const x2 = ahead ? b.offsetLeft : b.offsetLeft + b.offsetWidth;
          const y1 = a.offsetTop + a.offsetHeight / 2 + shift;
          const y2 = b.offsetTop + b.offsetHeight / 2 + shift;
          // The gaps it leaves its column by and enters the linked App's column by.
          const leave = back ? from : from + 1;
          const enter = ahead ? to[0] : to[0] + 1;
          if (leave === enter) {
            const x = gap(leave);
            next.push(`M${x1} ${y1} C${x} ${y1}, ${x} ${y2}, ${x2} ${y2}`);
          } else {
            // Along the middle of the gap above the linked App's row.
            const lane = b.offsetTop - parseFloat(rowGap) / 2 + shift;
            const [l, e] = [gap(leave), gap(enter)];
            next.push(
              `M${x1} ${y1} Q${l} ${y1}, ${l} ${lane} L${e} ${lane} Q${e} ${y2}, ${x2} ${y2}`,
            );
          }
        }
      }
      // Only a change re-renders, so measuring after every render settles.
      setPaths((prev) => (prev.join() === next.join() ? prev : next));
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const resize = new ResizeObserver(measure);
    resize.observe(grid);
    return () => resize.disconnect();
  });

  return (
    <svg
      aria-hidden
      className="pointer-events-none absolute inset-0 hidden size-full fill-none @min-[43rem]/canvas:block"
    >
      <defs>
        <marker
          id="app-link-arrow"
          viewBox="0 0 8 8"
          refX="7"
          refY="4"
          markerWidth="8"
          markerHeight="8"
          markerUnits="userSpaceOnUse"
          orient="auto"
        >
          <path d="M0 0 L8 4 L0 8 z" className="fill-muted-foreground" />
        </marker>
      </defs>
      {paths.map((path, i) => (
        <path
          key={i}
          d={path}
          strokeWidth={2}
          strokeDasharray="6 6"
          strokeLinecap="round"
          markerEnd="url(#app-link-arrow)"
          className="stroke-muted-foreground"
        />
      ))}
    </svg>
  );
}
