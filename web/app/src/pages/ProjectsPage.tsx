import { Link, useNavigate } from "react-router";
import { useCreateProject, useProjects } from "@/api/projects";
import { Alert, Table, Td } from "@/components/panel";
import { formatUTCDate } from "@/lib/format";
import { ProjectNameButton } from "@/projects/ProjectNameButton";
import { Page } from "@/shell/Page";

/** Every Project, each linking to its page, and New Project. */
export function ProjectsPage() {
  const { data, error } = useProjects();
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
      {error && !data && (
        <div className="rounded-lg border bg-card shadow-xs">
          <Alert>{error.message}</Alert>
        </div>
      )}
      {data && (
        <Table
          label="Projects"
          head={["Name", "Created"]}
          empty={
            data.length === 0 &&
            "No Projects yet. Create one with New Project, then add Apps to it."
          }
        >
          {data.map((p) => (
            <tr key={p.id}>
              <Td>
                <Link to={`/projects/${encodeURIComponent(p.id)}`} className="font-semibold">
                  {p.name}
                </Link>
              </Td>
              <Td muted>{formatUTCDate(p.created_at)}</Td>
            </tr>
          ))}
        </Table>
      )}
    </Page>
  );
}
