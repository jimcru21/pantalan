import { Link } from "react-router";
import type { AppListItem } from "@/api/generated/httpapi";
import { troubleRank, useApps } from "@/api/apps";
import { useProjectName } from "@/api/projects";
import { DomainLink } from "@/apps/Domains";
import { AppStatus } from "@/apps/DeploymentStatus";
import { Table, Td } from "@/components/panel";
import { clock, staleSince } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { cn } from "@/lib/utils";
import { formatAge, formatRevision } from "@/lib/format";

/**
 * Apps across every Project, one row each with its Project: trouble first
 * (a stopped App isn't),
 * then the newest Deployments, capped so the Overview doesn't grow with
 * the number of Projects.
 */
export function AppList() {
  const query = useApps();
  const all = [...(query.data ?? [])].sort(
    (a, b) => troubleRank(a) - troubleRank(b) || deployed(b) - deployed(a),
  );
  const apps = all.slice(0, maxApps);
  const projectName = useProjectName({ enabled: all.length > 0 });
  const since = staleSince(query);
  return (
    <section
      aria-label="Apps"
      className={cn(
        "min-w-0 overflow-x-auto rounded-md border bg-card shadow-card",
        // Old states lose their colour: a signal colour means the state now.
        since && "[&_tbody]:grayscale",
      )}
    >
      <h2 className="m-0 border-b px-4 py-3 text-sm font-semibold">Apps</h2>
      <Table
        bare
        head={["Status", "App", "Project", "Revision", { label: "Deployed", num: true }]}
        empty={
          // The page's notice says why it can't be read.
          !query.data ? (
            query.error ? (
              "Couldn't read the Apps."
            ) : (
              <Loading what="Apps" />
            )
          ) : (
            apps.length === 0 && "No Apps yet."
          )
        }
      >
        {apps.map((app) => {
          const d = app.latest_deployment;
          return (
            <tr key={app.id} className="relative hover:bg-secondary/50">
              <Td>
                <AppStatus state={app.state} newest={d} />
              </Td>
              <Td>
                <Link
                  to={`/apps/${encodeURIComponent(app.id)}`}
                  className="font-semibold outline-none after:absolute after:inset-0 focus-visible:after:ring-3 focus-visible:after:ring-ring"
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
                {d ? (
                  [d.ref, d.commit && formatRevision(d.commit)].filter(Boolean).join(" @ ")
                ) : (
                  <span className="text-muted-foreground">–</span>
                )}
              </Td>
              <Td num muted>
                {d ? formatAge(d.finished_at ?? d.created_at) : "–"}
              </Td>
            </tr>
          );
        })}
      </Table>
      {all.length > 0 && (
        <p className="m-0 flex flex-wrap justify-between gap-3 border-t px-4 py-3 text-meta text-muted-foreground">
          <span>
            Showing {apps.length} of {all.length} Apps: trouble first, then newest Deployments.
            {since && ` As last read at ${clock(since)}.`}
          </span>
          <Link to="/projects">All Projects</Link>
        </p>
      )}
    </section>
  );
}

// How many Apps the list shows at most.
const maxApps = 8;

// When the App's latest Deployment started; never deployed sorts last.
const deployed = ({ latest_deployment: d }: AppListItem) => (d ? Date.parse(d.created_at) : 0);
