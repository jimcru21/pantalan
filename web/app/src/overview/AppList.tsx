import { useState } from "react";
import { Link } from "react-router";
import type { AppListItem } from "@/api/generated/httpapi";
import { troubleRank, useApps } from "@/api/apps";
import { useProjectName } from "@/api/projects";
import { DomainLink } from "@/apps/Domains";
import { AppStatus } from "@/apps/DeploymentStatus";
import { buttonClass, inputClass } from "@/components/form";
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
  const [search, setSearch] = useState("");
  const [page, setPage] = useState(0);
  const all = query.data ?? [];
  const name = search.trim().toLowerCase();
  const matching = name ? all.filter((app) => app.name.toLowerCase().includes(name)) : [...all];
  matching.sort((a, b) => troubleRank(a) - troubleRank(b) || deployed(b) - deployed(a));
  const lastPage = Math.max(0, Math.ceil(matching.length / maxApps) - 1);
  const shownPage = name ? Math.min(page, lastPage) : 0;
  const start = shownPage * maxApps;
  const apps = matching.slice(start, start + maxApps);
  const projectName = useProjectName({ enabled: all.length > 0 });
  const since = staleSince(query);
  return (
    <section
      aria-label="Apps"
      className={cn(
        "@container min-w-0 overflow-hidden rounded-md border bg-card shadow-card",
        // Old states lose their colour: a signal colour means the state now.
        since && "[&_tbody]:grayscale",
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-3 border-b px-4 py-3">
        <div>
          <h2 className="m-0 text-sm font-semibold">Apps</h2>
          <p className="m-0 text-meta text-muted-foreground">Across all Projects</p>
        </div>
        {all.length > 0 && (
          <label className="flex min-w-0 gap-2 text-meta @max-[28rem]:w-full @max-[28rem]:flex-col @min-[28rem]:items-center">
            Find App by name
            <input
              type="search"
              className={cn(inputClass, "min-w-0 @min-[28rem]:w-44")}
              value={search}
              onChange={(event) => {
                setSearch(event.currentTarget.value);
                setPage(0);
              }}
            />
          </label>
        )}
      </div>
      <div
        role="region"
        aria-label="App results"
        tabIndex={apps.length > 0 ? 0 : undefined}
        className="overflow-x-auto focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring [&_th]:align-bottom [&_th]:whitespace-normal"
      >
        <Table
          bare
          stack="container"
          head={[
            "App",
            "Status",
            "Project",
            "Latest Deployment attempt revision",
            { label: "Latest attempt time", num: true },
          ]}
          empty={
            // The page's notice says why it can't be read.
            !query.data ? (
              query.error ? (
                "Couldn't read the Apps."
              ) : (
                <Loading what="Apps" />
              )
            ) : (
              apps.length === 0 &&
              (name && all.length ? (
                "No Apps match that name."
              ) : (
                <>
                  <span>{since ? `No Apps as of ${clock(since)}.` : "No Apps yet."}</span>{" "}
                  <Link to="/projects">Go to Projects</Link> to add your first App.
                </>
              ))
            )
          }
        >
          {apps.map((app) => {
            const d = app.latest_deployment;
            return (
              <tr key={app.id} className="relative hover:bg-secondary/50">
                <Td className="wrap-anywhere whitespace-normal">
                  <Link
                    to={`/apps/${encodeURIComponent(app.id)}`}
                    className="font-semibold outline-none after:absolute after:inset-0 focus-visible:after:ring-3 focus-visible:after:ring-ring focus-visible:after:ring-inset"
                  >
                    {app.name}
                  </Link>
                  {/* Above the row's link, so the Domain stays its own link. */}
                  <div className="relative text-xs">
                    <DomainLink app={app} />
                  </div>
                </Td>
                <Td>
                  <AppStatus state={app.state} newest={d} />
                </Td>
                <Td className="wrap-anywhere whitespace-normal @min-[36rem]:min-w-24">
                  <span
                    aria-hidden
                    className="hidden text-label text-muted-foreground @max-[36rem]:block"
                  >
                    Project
                  </span>
                  {projectName(app.project_id)}
                </Td>
                <Td className="wrap-anywhere whitespace-normal">
                  <span
                    aria-hidden
                    className="hidden text-label text-muted-foreground @max-[36rem]:block"
                  >
                    Latest Deployment attempt revision
                  </span>
                  {d ? (
                    <span className="font-mono text-code">
                      {[d.ref, d.commit && formatRevision(d.commit)].filter(Boolean).join(" @ ")}
                    </span>
                  ) : (
                    <span className="text-muted-foreground">–</span>
                  )}
                </Td>
                <Td num muted>
                  <span
                    aria-hidden
                    className="hidden text-label text-muted-foreground @max-[36rem]:block"
                  >
                    Latest attempt time
                  </span>
                  {d ? formatAge(d.finished_at ?? d.created_at) : "–"}
                </Td>
              </tr>
            );
          })}
        </Table>
      </div>
      {all.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3 border-t px-4 py-3 text-meta text-muted-foreground">
          <span role="status">
            {name
              ? matching.length > 0
                ? `Showing ${start + 1}–${start + apps.length} of ${matching.length} matching Apps.`
                : "No matching Apps."
              : `Showing ${apps.length} of ${all.length} Apps: trouble first, then newest Deployment attempts.`}
            {since && ` As last read at ${clock(since)}.`}
          </span>
          {name && lastPage > 0 && (
            <div className="flex flex-wrap gap-2">
              <button
                type="button"
                className={buttonClass.small}
                disabled={shownPage === 0}
                onClick={() => setPage(shownPage - 1)}
              >
                Previous matches
              </button>
              <button
                type="button"
                className={buttonClass.small}
                disabled={shownPage === lastPage}
                onClick={() => setPage(shownPage + 1)}
              >
                Next matches
              </button>
            </div>
          )}
          <Link to="/projects">All Projects</Link>
        </div>
      )}
    </section>
  );
}

// How many Apps the list shows at most.
const maxApps = 8;

// When the App's latest Deployment started; never deployed sorts last.
const deployed = ({ latest_deployment: d }: AppListItem) => (d ? Date.parse(d.created_at) : 0);
