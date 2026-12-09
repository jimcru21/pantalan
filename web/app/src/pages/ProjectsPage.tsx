import { useRef, useState } from "react";
import { Link, useNavigate } from "react-router";
import { isInProgress, useApps } from "@/api/apps";
import type { DeploymentStatus, Project } from "@/api/generated/domain";
import type { AppListItem } from "@/api/generated/httpapi";
import { useCreateProject, useProjects } from "@/api/projects";
import { buttonClass, inputClass } from "@/components/form";
import { pillClass } from "@/apps/DeploymentStatus";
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
  const troubled = new Set(
    apps.data
      ?.filter((a) => a.latest_deployment && inTrouble(a.latest_deployment.status))
      .map((a) => a.project_id),
  );
  // Trouble first, then oldest first: the API lists Projects by name.
  const rank = (p: Project) => (troubled.has(p.id) ? 0 : 1);
  const shown = data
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
          <span className="text-meta text-muted-foreground">
            Projects with trouble are listed first.
          </span>
        </div>
      )}
      {data && shown && (
        <Table
          label="Projects"
          head={["Name", "Apps", "Latest Deployments", "Created"]}
          empty={
            data.length === 0
              ? "No Projects yet. Create one with New Project, then add Apps to it."
              : shown.length === 0 && (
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
          {shown.map((p) => {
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

// Whether a latest Deployment needs the Admin: failed or still on its way.
function inTrouble(status: DeploymentStatus): boolean {
  return status === "failed" || isInProgress(status);
}

// How many of apps' latest Deployments failed, are on their way and are
// live, each as a pill in its status's colours, or that there is nothing
// to count.
function Pills({ apps }: { apps: AppListItem[] }) {
  const none =
    apps.length === 0 ? "No Apps" : !apps.some((a) => a.latest_deployment) && "Not deployed";
  if (none)
    return <span className={cn(pillClass, "bg-secondary text-muted-foreground")}>{none}</span>;
  const count = (is: (s: string) => boolean) =>
    apps.filter((a) => a.latest_deployment && is(a.latest_deployment.status)).length;
  const pills = [
    [count((s) => s === "failed"), "failed", "bg-destructive-soft text-destructive"],
    [count(isInProgress), "in progress", "bg-progress-soft text-progress"],
    [count((s) => s === "live"), "live", "bg-ok-soft text-ok"],
  ] as const;
  return (
    <span className="flex flex-wrap gap-1.5">
      {pills.map(
        ([n, label, colours]) =>
          n > 0 && (
            <span key={label} className={cn(pillClass, colours)}>
              {n} {label}
            </span>
          ),
      )}
    </span>
  );
}
