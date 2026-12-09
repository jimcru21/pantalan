import { useId, useLayoutEffect, useRef, useState, type CSSProperties } from "react";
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
  if (apps.length === 0) {
    return (
      <section
        aria-labelledby={emptyId}
        className="grid justify-items-start gap-3 rounded-lg border border-dashed p-4"
      >
        <p id={emptyId} className="m-0 text-meta text-muted-foreground">
          No Apps in this Project yet.
        </p>
        <NewAppButton projectId={projectId} />
      </section>
    );
  }
  const names = new Map(apps.map((a) => [a.id, a.name]));
  const place = new Map<string, [row: number, col: number]>();
  const rows = rowsOf(apps);
  rows.forEach((ids, row) => ids.forEach((id, col) => place.set(id, [row, col])));
  return (
    <div className="sm:overflow-x-auto sm:rounded-lg sm:border sm:bg-[radial-gradient(var(--color-border)_1px,transparent_1px)] sm:bg-size-[16px_16px]">
      <div className="relative sm:w-max">
        <Wires apps={apps} place={place} />
        <ul
          aria-label="Apps"
          style={{ "--cols": Math.max(...rows.map((r) => r.length)) } as CSSProperties}
          className="m-0 grid list-none grid-cols-1 gap-3 p-0 sm:grid-cols-[repeat(var(--cols),18rem)] sm:gap-10 sm:p-10"
        >
          {apps.map((app) => {
            const image = app.build_type === BuildImage;
            const d = app.latest_deployment;
            const Icon = image ? Container : GitBranch;
            const [row, col] = place.get(app.id)!;
            return (
              <li
                key={app.id}
                data-app={app.id}
                style={{ "--row": row + 1, "--col": col + 1 } as CSSProperties}
                className="relative grid min-w-0 content-start gap-3 sm:col-start-(--col) sm:row-start-(--row) rounded-lg border bg-card p-4 text-meta shadow-card hover:border-primary has-[a:focus-visible]:ring-3 has-[a:focus-visible]:ring-accent"
              >
                <div className="flex min-w-0 items-center gap-3">
                  <span className="grid size-9 shrink-0 place-items-center rounded-full bg-secondary text-muted-foreground">
                    <Icon
                      role="img"
                      aria-label={image ? "Image" : "Git repository"}
                      className="size-4.5"
                    />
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
                  {d ? (
                    <>
                      <DeploymentStatus status={d.status} />
                      {/* shortcut: the age redraws only when the list's data changes; add a ticking clock if it reads stale. */}
                      <span className="text-muted-foreground">{formatAge(d.created_at)}</span>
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
                  <span className="text-muted-foreground">{image ? "Image" : "Branch"}</span>
                  <span className="truncate font-mono text-code">
                    {image ? app.image : app.branch}
                  </span>
                  {d?.commit && (
                    <span className="ml-auto shrink-0 font-mono text-code text-muted-foreground">
                      {formatRevision(d.commit)}
                    </span>
                  )}
                </p>
              </li>
            );
          })}
        </ul>
      </div>
    </div>
  );
}

// Room between rows and columns, and around the canvas: sm:gap-10 and sm:p-10.
const gap = 40;

/**
 * A dashed arrow for each Link, drawn over the canvas from the cards' measured
 * boxes. A wire runs in the gaps between rows, and down the gap left of the
 * linked App's column when it spans more than one row, so it never crosses a
 * card it doesn't join. Wires going up sit a little right of those going down.
 * Decoration: the cards say their Links in words.
 */
function Wires({
  apps,
  place,
}: {
  apps: AppListItem[];
  place: Map<string, [row: number, col: number]>;
}) {
  const svg = useRef<SVGSVGElement>(null);
  const [paths, setPaths] = useState<string[]>([]);

  useLayoutEffect(() => {
    const measure = () => {
      const box = new Map<string, HTMLElement>();
      svg.current?.parentElement
        ?.querySelectorAll<HTMLElement>("li[data-app]")
        .forEach((li) => box.set(li.dataset.app!, li));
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
          const m1 = below(down ? from : from - 1);
          const m2 = below(down ? to[0] - 1 : to[0]);
          if (m1 === m2) {
            next.push(`M${x1} ${y1} C${x1} ${m1}, ${x2} ${m1}, ${x2} ${y2}`);
          } else {
            const g = b.offsetLeft - gap / 2;
            next.push(
              `M${x1} ${y1} Q${x1} ${m1}, ${g} ${m1} L${g} ${m2} Q${x2} ${m2}, ${x2} ${y2}`,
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
      ref={svg}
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
      {paths.map((d, i) => (
        <path
          key={i}
          d={d}
          strokeWidth={1.5}
          strokeDasharray="5 4"
          markerEnd="url(#app-link-arrow)"
          className="stroke-muted-foreground"
        />
      ))}
    </svg>
  );
}
