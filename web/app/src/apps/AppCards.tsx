import { Link } from "react-router";
import { BuildImage } from "@/api/generated/domain";
import type { AppListItem } from "@/api/generated/httpapi";
import { DeploymentStatus } from "@/apps/DeploymentStatus";

/**
 * Apps as cards, each with its name, the status of its latest Deployment,
 * its domain and branch (or Image, for an Image App). The name's link stretches over the whole card.
 */
export function AppCards({ apps }: { apps: AppListItem[] }) {
  if (apps.length === 0) {
    return (
      <p className="m-0 rounded-lg border border-dashed p-4 text-meta text-muted-foreground">
        No Apps in this Project yet.
      </p>
    );
  }
  return (
    <ul
      aria-label="Apps"
      className="m-0 grid list-none grid-cols-1 gap-3 p-0 sm:grid-cols-2 xl:grid-cols-3"
    >
      {apps.map((app) => (
        <li
          key={app.id}
          className="relative min-w-0 rounded-lg border bg-card p-4 text-meta shadow-xs hover:border-primary has-[a:focus-visible]:ring-3 has-[a:focus-visible]:ring-accent"
        >
          <div className="flex items-center justify-between gap-3">
            <Link
              to={`/apps/${encodeURIComponent(app.id)}`}
              className="min-w-0 truncate font-semibold outline-none after:absolute after:inset-0"
            >
              {app.name}
            </Link>
            <DeploymentStatus status={app.latest_deployment?.status} />
          </div>
          <p className="mt-2 mb-0 truncate font-mono text-code">{app.domain}</p>
          <p className="mt-1 mb-0 flex min-w-0 gap-2">
            <span className="text-muted-foreground">
              {app.build_type === BuildImage ? "Image" : "Branch"}
            </span>
            <span className="truncate font-mono text-code">
              {app.build_type === BuildImage ? app.image : app.branch}
            </span>
          </p>
        </li>
      ))}
    </ul>
  );
}
