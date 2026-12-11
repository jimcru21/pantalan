import { useRef, useState } from "react";
import { Link, useNavigate } from "react-router";
import { isInProgress, troubleRank, useApps } from "@/api/apps";
import {
  AppStateStopped,
  DeploymentFailed,
  DeploymentLive,
  DeploymentQueued,
  type Project,
} from "@/api/generated/domain";
import type { AppListItem } from "@/api/generated/httpapi";
import { useCreateProject, useProjects } from "@/api/projects";
import { buttonClass, inputClass } from "@/components/form";
import { pillClass, statusClass } from "@/apps/DeploymentStatus";
import { ErrorCard, Table, Td } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { formatUTCDate } from "@/lib/format";
import { cn } from "@/lib/utils";
import { ProjectNameButton } from "@/projects/ProjectNameButton";
import { Page } from "@/shell/Page";

/**
 * Every Project, each linking to its page with its number of Apps and how
 * their latest Deployments went, and New Project.
 */
export function ProjectsPage() {
  const { data, error } = useProjects();
  const apps = useApps();
  const create = useCreateProject();
  const navigate = useNavigate();
  const [filter, setFilter] = useState("");
  const filterInput = useRef<HTMLInputElement>(null);
  const troubled = new Set(apps.data?.filter((a) => troubleRank(a) < 2).map((a) => a.project_id));
  // Trouble first, then oldest first: the API lists Projects by name.
  const rank = (p: Project) => (troubled.has(p.id) ? 0 : 1);
  const matching = data
    ?.filter((p) => p.name.toLowerCase().includes(filter.toLowerCase()))
    .sort(
      (a, b) =>
        rank(a) - rank(b) ||
        Date.parse(a.created_at) - Date.parse(b.created_at) ||
        a.id.localeCompare(b.id),
    );

  return (
    <Page
      title="Projects"
      actions={
        <ProjectNameButton
          label="New Project"
          title="New Project"
          submitLabel="Create Project"
          primary
          save={create}
          onSaved={(p) => navigate(`/projects/${encodeURIComponent(p.id)}`)}
        />
      }
    >
      {!data && !error && <Loading />}
      {error && !data && <ErrorCard error={error} />}
      {data && data.length > 0 && (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
          <label htmlFor="project-filter" className="sr-only">
            Filter Projects
          </label>
          <input
            id="project-filter"
            ref={filterInput}
            type="search"
            placeholder="Filter Projects by name"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            className={cn(inputClass, "max-w-90 flex-[1_1_16rem]")}
          />
        </div>
      )}
      {data && matching && (
        <Table
          label="Projects"
          head={["Name", "Apps", "Latest Deployments", "Created"]}
          empty={
            data.length === 0
              ? "No Projects yet. Create one with New Project, then add Apps to it."
              : matching.length === 0 && (
                  <span className="flex flex-wrap items-center gap-3">
                    No Project's name contains “{filter}”.
                    <button
                      type="button"
                      onClick={() => {
                        setFilter("");
                        filterInput.current?.focus();
                      }}
                      className={buttonClass.small}
                    >
                      Clear the filter
                    </button>
                  </span>
                )
          }
        >
          {matching.map((p) => {
            const own = apps.data?.filter((a) => a.project_id === p.id);
            return (
              <tr key={p.id}>
                <Td>
                  <Link to={`/projects/${encodeURIComponent(p.id)}`} className="font-semibold">
                    {p.name}
                  </Link>
                </Td>
                <Td>{own?.length}</Td>
                <Td>{own && <Pills apps={own} />}</Td>
                <Td muted>{formatUTCDate(p.created_at)}</Td>
              </tr>
            );
          })}
        </Table>
      )}
    </Page>
  );
}

// How many Apps are stopped, and how many of the others' latest
// Deployments failed, are on their way and are live, each as a pill in
// its status's colours, or that there is nothing to count.
function Pills({ apps }: { apps: AppListItem[] }) {
  const none =
    apps.length === 0 ? "No Apps" : !apps.some((a) => a.latest_deployment) && "Not deployed";
  if (none) return <span className={cn(pillClass, statusClass(undefined))}>{none}</span>;
  const running = apps.filter((a) => a.state !== AppStateStopped);
  const count = (is: (s: string) => boolean) =>
    running.filter((a) => a.latest_deployment && is(a.latest_deployment.status)).length;
  const pills = [
    [count((s) => s === DeploymentFailed), "failed", DeploymentFailed],
    [count(isInProgress), "in progress", DeploymentQueued],
    [count((s) => s === DeploymentLive), "live", DeploymentLive],
    [apps.length - running.length, "stopped", undefined],
  ] as const;
  return (
    <span className="flex flex-wrap gap-1.5">
      {pills.map(
        ([n, label, look]) =>
          n > 0 && (
            <span key={label} className={cn(pillClass, statusClass(look))}>
              {n} {label}
            </span>
          ),
      )}
    </span>
  );
}
