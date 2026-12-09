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
import { BuildImage } from "@/api/generated/domain";
import type { AppListItem } from "@/api/generated/httpapi";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { DomainLink } from "@/apps/Domains";
import { NewAppButton } from "@/apps/NewAppButton";
import { rowsOf } from "@/apps/canvas-layout";
import { formatAge, formatRevision } from "@/lib/format";

/**
 * Apps as cards, each with its Source's icon, name and Domain, the status
 * of its latest Deployment and how long ago it was, and its branch (or
 * Image, for an Image App) with the revision that Deployment resolved, and
 * the Apps it links to, in words. The
 * name's link stretches over the whole card; the Domain's sits above it.
 * From the small breakpoint up, the cards sit on a canvas in rows (see
 * rowsOf), with a dashed arrow for each Link; below it they stack. Either
 * way the list stays in creation order.
 * With no Apps, it offers New App in the Project.
 */
export function AppCards({ apps, projectId }: { apps: AppListItem[]; projectId: string }) {
  const emptyId = useId();
  const cards = useRef(new Map<string, HTMLLIElement>());
  if (apps.length === 0) {
    return (
      <section
        aria-labelledby={emptyId}
        className="grid justify-items-start gap-3 rounded-md border border-dashed p-4"
      >
        <p id={emptyId} className="m-0 text-meta text-muted-foreground">
          No Apps in this Project yet.
        </p>
        <NewAppButton projectId={projectId} />
      </section>
    );
  }
  const names = new Map(apps.map((a) => [a.id, a.name]));
  const place: Place = new Map();
  const rows = rowsOf(apps);
  rows.forEach((ids, row) => ids.forEach((id, col) => place.set(id, [row, col])));
  return (
    <div className="sm:overflow-x-auto sm:rounded-md sm:border sm:bg-[radial-gradient(var(--color-border)_1px,transparent_1px)] sm:bg-size-[16px_16px]">
      <div className="relative sm:w-max">
        <ul
          aria-label="Apps"
          style={{ "--cols": Math.max(...rows.map((r) => r.length)) } as CSSProperties}
          className="m-0 grid list-none grid-cols-1 gap-3 p-0 sm:grid-cols-[repeat(var(--cols),18rem)] sm:gap-10 sm:p-10"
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
            const [row, col] = place.get(app.id)!;
            return (
              <li
                key={app.id}
                ref={(li) => {
                  if (li) cards.current.set(app.id, li);
                  else cards.current.delete(app.id);
                }}
                style={{ "--row": row + 1, "--col": col + 1 } as CSSProperties}
                className="relative grid min-w-0 content-start gap-3 sm:col-start-(--col) sm:row-start-(--row) rounded-md border bg-card p-4 text-meta shadow-card hover:border-primary has-[a:focus-visible]:ring-3 has-[a:focus-visible]:ring-accent"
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
                      <DomainLink app={app} className="relative z-10" />
                    </span>
                  </div>
                </div>
                <p className="m-0 flex items-center gap-2">
                  {latest ? (
                    <>
                      <DeploymentStatus status={latest.status} />
                      {/* shortcut: the age redraws only when the list's data changes; add a ticking clock if it reads stale. */}
                      <span className="text-muted-foreground">{formatAge(latest.created_at)}</span>
                    </>
                  ) : (
                    <span className="text-muted-foreground">Never deployed</span>
                  )}
                </p>
                {app.links.length > 0 && (
                  <p className="m-0 text-muted-foreground">
                    Links to {app.links.map((id) => names.get(id) ?? id).join(", ")}
                  </p>
                )}
                <p className="m-0 flex min-w-0 gap-2 border-t pt-3">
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
        </ul>
        {/* After the list, so its cards are in the lookup when the arrows measure them. */}
        <LinkArrows apps={apps} place={place} cards={cards} />
      </div>
    </div>
  );
}

/** Where each App's card sits on the canvas, by App ID. */
type Place = Map<string, [row: number, col: number]>;

/**
 * A dashed arrow for each Link, drawn over the canvas from the cards' measured
 * boxes. An arrow runs in the gaps between rows, and down the gap left of the
 * linked App's column when it spans more than one row, so it never crosses a
 * card it doesn't join. Arrows going up sit a little right of those going down.
 * Decoration: the cards say their Links in words.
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
    const measure = () => {
      const box = cards.current;
      const top: number[] = [];
      const bottom: number[] = [];
      for (const [id, [row]] of place) {
        const li = box.get(id)!;
        top[row] = Math.min(top[row] ?? Infinity, li.offsetTop);
        bottom[row] = Math.max(bottom[row] ?? -Infinity, li.offsetTop + li.offsetHeight);
      }
      // The middle of the gap between row r and the row below it.
      const below = (r: number) => (bottom[r]! + top[r + 1]!) / 2;
      const next: string[] = [];
      for (const app of apps) {
        for (const id of app.links) {
          const to = place.get(id);
          if (!to) continue;
          const [from] = place.get(app.id)!;
          const a = box.get(app.id)!;
          const b = box.get(id)!;
          const down = to[0] > from;
          const shift = down ? -6 : 6;
          const x1 = a.offsetLeft + a.offsetWidth / 2 + shift;
          const x2 = b.offsetLeft + b.offsetWidth / 2 + shift;
          const y1 = down ? bottom[from]! : top[from]!;
          const y2 = down ? top[to[0]]! : bottom[to[0]]!;
          // The gaps it leaves its row by and enters the linked App's row by.
          const leave = below(down ? from : from - 1);
          const enter = below(down ? to[0] - 1 : to[0]);
          if (leave === enter) {
            next.push(`M${x1} ${y1} C${x1} ${leave}, ${x2} ${leave}, ${x2} ${y2}`);
          } else {
            // Down the middle of the gap left of the linked App's column.
            const lane =
              b.offsetLeft - parseFloat(getComputedStyle(b.parentElement!).columnGap) / 2;
            next.push(
              `M${x1} ${y1} Q${x1} ${leave}, ${lane} ${leave} L${lane} ${enter} Q${x2} ${enter}, ${x2} ${y2}`,
            );
          }
        }
      }
      // Only a change re-renders, so measuring after every render settles.
      setPaths((prev) => (prev.join() === next.join() ? prev : next));
    };
    measure();
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  });

  return (
    <svg
      aria-hidden
      className="pointer-events-none absolute inset-0 hidden size-full fill-none sm:block"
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
          strokeWidth={1.5}
          strokeDasharray="5 4"
          markerEnd="url(#app-link-arrow)"
          className="stroke-muted-foreground"
        />
      ))}
    </svg>
  );
}
