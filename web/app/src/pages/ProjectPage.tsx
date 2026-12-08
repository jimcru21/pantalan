import { Link, useParams } from "react-router";
import { isNotFound, useApps } from "@/api/apps";
import { useProject, useRenameProject } from "@/api/projects";
import { AppsTable } from "@/apps/AppsTable";
import { buttonClass, FormAlert } from "@/components/form";
import { Alert } from "@/components/panel";
import { DeleteProjectButton } from "@/projects/DeleteProjectButton";
import { ProjectNameButton } from "@/projects/ProjectNameButton";
import { NotFoundPage, Page } from "@/shell/Page";

const toList = { to: "/projects", label: "All Projects" };

/** One Project: its Apps, New App, Rename and Delete. */
export function ProjectPage() {
  const { projectId = "" } = useParams();
  const project = useProject(projectId);
  const apps = useApps();
  const rename = useRenameProject(projectId);

  if (isNotFound(project.error)) {
    return (
      <NotFoundPage title="Project not found" back={{ to: "/projects", label: "Back to Projects" }}>
        No Project has the ID <code className="font-mono text-code">{projectId}</code>. It may have
        been deleted.
      </NotFoundPage>
    );
  }
  if (!project.data) {
    return (
      <Page title="Project" up={toList}>
        {project.error && <FormAlert>{project.error.message}</FormAlert>}
      </Page>
    );
  }

  const p = project.data;
  return (
    <Page
      title={p.name}
      up={toList}
      actions={
        <>
          <Link
            to={`/projects/${encodeURIComponent(p.id)}/apps/new`}
            className={buttonClass.primary}
          >
            New App
          </Link>
          <ProjectNameButton
            key={p.name}
            label="Rename"
            title={`Rename ${p.name}`}
            submitLabel="Rename"
            initial={p.name}
            save={rename}
          />
          <DeleteProjectButton project={p} />
        </>
      }
    >
      {apps.error && !apps.data && (
        <div className="rounded-lg border bg-card shadow-xs">
          <Alert>{apps.error.message}</Alert>
        </div>
      )}
      {apps.data && (
        <AppsTable
          apps={apps.data.filter((a) => a.project_id === p.id)}
          empty="No Apps in this Project yet."
        />
      )}
    </Page>
  );
}
