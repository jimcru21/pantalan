import { useId } from "react";
import { Link } from "react-router";
import { Container, GitBranch } from "lucide-react";
import { BuildImage } from "@/api/generated/domain";
import type { AppListItem } from "@/api/generated/httpapi";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { DomainLink } from "@/apps/Domains";
import { NewAppButton } from "@/apps/NewAppButton";
import { formatAge, formatRevision } from "@/lib/format";

/**
 * Apps as cards, each with its Source's icon, name and Domain, the status
 * of its latest Deployment and how long ago it was, and its branch (or
 * Image, for an Image App) with the revision that Deployment resolved, and
 * the Apps it links to, in words. The
 * name's link stretches over the whole card; the Domain's sits above it.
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
  return (
    <ul
      aria-label="Apps"
      className="m-0 grid list-none grid-cols-1 gap-3 p-0 sm:grid-cols-2 xl:grid-cols-3"
    >
      {apps.map((app) => {
        const image = app.build_type === BuildImage;
        const d = app.latest_deployment;
        const Icon = image ? Container : GitBranch;
        return (
          <li
            key={app.id}
            className="relative grid min-w-0 gap-3 rounded-lg border bg-card p-4 text-meta shadow-card hover:border-primary has-[a:focus-visible]:ring-3 has-[a:focus-visible]:ring-accent"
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
              <span className="truncate font-mono text-code">{image ? app.image : app.branch}</span>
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
  );
}
