import { Link, useNavigate } from "react-router";
import { useApps } from "@/api/apps";
import { DeploymentFailed, DeploymentLive, type DeploymentStatus } from "@/api/generated/domain";
import type { AppListItem } from "@/api/generated/httpapi";
import { useCreateProject, useProjects } from "@/api/projects";
import { Alert, Table, Td } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { formatUTCDate } from "@/lib/format";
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
      {error && !data && (
        <div className="rounded-lg border bg-card shadow-card">
          <Alert>{error.message}</Alert>
        </div>
      )}
      {data && (
        <Table
          label="Projects"
          head={["Name", "Apps", "Deployments", "Created"]}
          empty={
            data.length === 0 &&
            "No Projects yet. Create one with New Project, then add Apps to it."
          }
        >
          {data.map((p) => {
            const own = apps.data?.filter((a) => a.project_id === p.id);
            return (
              <tr key={p.id}>
                <Td>
                  <Link to={`/projects/${encodeURIComponent(p.id)}`} className="font-semibold">
                    {p.name}
                  </Link>
                </Td>
                <Td>{own?.length}</Td>
                <Td muted>{own && summary(own)}</Td>
                <Td muted>{formatUTCDate(p.created_at)}</Td>
              </tr>
            );
          })}
        </Table>
      )}
    </Page>
  );
}

// How many of apps' latest Deployments are live and how many failed.
function summary(apps: AppListItem[]): string {
  const count = (status: DeploymentStatus) =>
    apps.filter((a) => a.latest_deployment?.status === status).length;
  const live = count(DeploymentLive);
  const failed = count(DeploymentFailed);
  const parts = [live > 0 && `${live} live`, failed > 0 && `${failed} failed`];
  return parts.filter(Boolean).join(", ") || "None live or failed";
}
