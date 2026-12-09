import { useParams } from "react-router";
import { isNotFound, useApps } from "@/api/apps";
import { useProject, useRenameProject } from "@/api/projects";
import { AppCards } from "@/apps/AppCards";
import { NewAppButton } from "@/apps/NewAppButton";
import { FormAlert } from "@/components/form";
import { Alert } from "@/components/panel";
import { Loading } from "@/components/spinner";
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
        {project.error ? <FormAlert>{project.error.message}</FormAlert> : <Loading />}
      </Page>
    );
  }

  const p = project.data;
  const own = apps.data?.filter((a) => a.project_id === p.id);
  return (
    <Page
      title={p.name}
      up={toList}
      actions={
        <>
          {/* With no Apps, New App is in the empty state instead. */}
          {own?.length !== 0 && <NewAppButton projectId={p.id} />}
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
        <div className="rounded-lg border bg-card shadow-card">
          <Alert>{apps.error.message}</Alert>
        </div>
      )}
      {own && <AppCards apps={own} projectId={p.id} />}
    </Page>
  );
}
