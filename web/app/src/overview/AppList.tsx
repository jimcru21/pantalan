import { Link } from "react-router";
import type { AppListItem } from "@/api/generated/httpapi";
import { isInProgress, useApps } from "@/api/apps";
import { useProjects } from "@/api/projects";
import { DomainLink } from "@/apps/Domains";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import { Table, Td } from "@/components/panel";
import { formatAge, formatRevision } from "@/lib/format";

/**
 * Apps across every Project, one row each with its Project: trouble first,
 * then the newest Deployments, capped so the Overview doesn't grow with
 * the number of Projects.
 */
export function AppList() {
  const all = [...(useApps().data ?? [])].sort(
    (a, b) => rank(a) - rank(b) || deployed(b) - deployed(a),
  );
  const apps = all.slice(0, shown);
  const projects = useProjects({ enabled: all.length > 0 });
  const projectName = (id: string) => projects.data?.find((p) => p.id === id)?.name ?? "";
  return (
    <section
      aria-label="Apps"
      className="min-w-0 overflow-x-auto rounded-md border bg-card shadow-card"
    >
      <h2 className="m-0 border-b px-4 py-3 text-sm font-semibold">Apps</h2>
      <Table
        bare
        head={["Status", "App", "Project", "Revision", { label: "Deployed", num: true }]}
        empty={apps.length === 0 && "No Apps yet."}
      >
        {apps.map((app) => {
          const d = app.latest_deployment;
          return (
            <tr key={app.id} className="relative hover:bg-secondary/50">
              <Td>
                <DeploymentStatus status={d?.status} />
              </Td>
              <Td>
                <Link
                  to={`/apps/${encodeURIComponent(app.id)}`}
                  className="font-semibold outline-none after:absolute after:inset-0 focus-visible:after:ring-3 focus-visible:after:ring-accent"
                >
                  {app.name}
                </Link>
                {/* Above the row's link, so the Domain stays its own link. */}
                <div className="relative text-xs">
                  <DomainLink app={app} />
                </div>
              </Td>
              <Td>{projectName(app.project_id)}</Td>
              <Td mono>
                {d && [d.ref, d.commit && formatRevision(d.commit)].filter(Boolean).join(" @ ")}
              </Td>
              <Td num muted>
                {d && formatAge(d.finished_at ?? d.created_at)}
              </Td>
            </tr>
          );
        })}
      </Table>
      {all.length > 0 && (
        <p className="m-0 flex flex-wrap justify-between gap-3 border-t px-4 py-3 text-meta text-muted-foreground">
          Showing {apps.length} of {all.length} Apps: trouble first, then newest Deployments.
          <Link to="/projects">All Projects</Link>
        </p>
      )}
    </section>
  );
}

// How many Apps the list shows at most.
const shown = 8;

// Failed first, then on its way, then the rest.
function rank({ latest_deployment: d }: AppListItem): number {
  return d?.status === "failed" ? 0 : d && isInProgress(d.status) ? 1 : 2;
}

// When the App's latest Deployment started; never deployed sorts last.
const deployed = ({ latest_deployment: d }: AppListItem) => (d ? Date.parse(d.created_at) : 0);
