import { useRef, useState } from "react";
import { Link, useNavigate } from "react-router";
import { troubleRank, useApps } from "@/api/apps";
import {
  AppStateDeploying,
  AppStateFailed,
  AppStateNotDeployed,
  AppStateRunning,
  AppStateStopped,
  FirstNodeID,
  NodeRoleApp,
  type Project,
} from "@/api/generated/domain";
import { type AppListItem, StatusSettingUp } from "@/api/generated/httpapi";
import { useCreateProject, useProjects } from "@/api/projects";
import { useNodes } from "@/api/nodes";
import { buttonClass, Field, inputClass } from "@/components/form";
import { appLooks, statusClass } from "@/apps/DeploymentStatus";
import { Table, Td } from "@/components/panel";
import { pillClass } from "@/components/status-pill";
import { ReadError, staleSince } from "@/components/read-error";
import { Loading, Pending } from "@/components/spinner";
import { formatUTCDate } from "@/lib/format";
import { cn } from "@/lib/utils";
import { NameButton } from "@/components/name-button";
import { Page } from "@/shell/Page";

/**
 * Every Project, each linking to its page with its number of Apps and how
 * their latest Deployments went, and New Project.
 */
export function ProjectsPage() {
  const projects = useProjects();
  const { data, error } = projects;
  const apps = useApps();
  const [nodeId, setNodeId] = useState("");
  const create = useCreateProject(nodeId);
  const appNodes = useAppNodes();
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
        <NameButton
          label="New Project"
          title="New Project"
          submitLabel="Create Project"
          primary
          save={create}
          onSaved={(p) => navigate(`/projects/${encodeURIComponent(p.id)}`)}
        >
          {/* With one App Node there is nothing to pick. */}
          {appNodes.length > 1 && (
            <Field
              label="App Node"
              hint="Its Apps and Databases run there. It can't be changed later."
            >
              {(c) => (
                <select
                  {...c}
                  name="node_id"
                  className={`${inputClass} h-10`}
                  value={nodeId || FirstNodeID}
                  onChange={(e) => setNodeId(e.target.value)}
                >
                  {appNodes.map((n) => (
                    <option key={n.id} value={n.id}>
                      {n.name}
                    </option>
                  ))}
                </select>
              )}
            </Field>
          )}
        </NameButton>
      }
    >
      {!data && !error && <Loading what="Projects" />}
      {error ? (
        <ReadError query={projects} what="the Projects" />
      ) : (
        <ReadError query={apps} what="the Apps" every="5 s" />
      )}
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
        // Old App states lose their colour: a signal colour means the state now.
        <div className={cn("grid", staleSince(apps) && "[&_tbody]:grayscale")}>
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
                    <Link
                      to={`/projects/${encodeURIComponent(p.id)}`}
                      className="font-semibold hover:underline"
                    >
                      {p.name}
                    </Link>
                  </Td>
                  <Td>{own ? own.length : <Pending />}</Td>
                  <Td>{own ? <Pills apps={own} /> : <Pending />}</Td>
                  <Td muted>{formatUTCDate(p.created_at)}</Td>
                </tr>
              );
            })}
          </Table>
        </div>
      )}
    </Page>
  );
}

// The App Nodes a new Project can run on: those set up, the Node Pantalan
// is installed on first, as the Nodes list has it.
function useAppNodes() {
  const nodes = useNodes();
  return (nodes.data ?? []).filter(
    (n) => n.role === NodeRoleApp && n.status.level !== StatusSettingUp,
  );
}

// How many of the Project's Apps are failed, deploying, running and
// stopped, each as a pill in that state's colours, or that there is
// nothing to count.
function Pills({ apps }: { apps: AppListItem[] }) {
  const none =
    apps.length === 0
      ? "No Apps"
      : apps.every((a) => a.state === AppStateNotDeployed) && "Not deployed";
  if (none) return <span className={cn(pillClass, statusClass(undefined))}>{none}</span>;
  return (
    <span className="flex flex-wrap gap-1.5">
      {[AppStateFailed, AppStateDeploying, AppStateRunning, AppStateStopped].map((state) => {
        const n = apps.filter((a) => a.state === state).length;
        const look = appLooks[state]!;
        return (
          n > 0 && (
            <span key={state} className={cn(pillClass, look.className)}>
              {n} {look.label.toLowerCase()}
            </span>
          )
        );
      })}
    </span>
  );
}
