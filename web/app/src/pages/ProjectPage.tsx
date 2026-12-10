import { useParams } from "react-router";
import { isNotFound, useApps } from "@/api/apps";
import { useProjectDatabases } from "@/api/databases";
import { useProject, useRenameProject } from "@/api/projects";
import { AppCards } from "@/apps/AppCards";
import { FormAlert } from "@/components/form";
import { ErrorCard } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { AddMenu } from "@/projects/AddMenu";
import { DeleteProjectButton } from "@/projects/DeleteProjectButton";
import { ProjectNameButton } from "@/projects/ProjectNameButton";
import { NotFoundPage, Page } from "@/shell/Page";

const toList = { to: "/projects", label: "Projects" };

/** One Project: its Apps and Databases, Add, Rename and Delete. */
export function ProjectPage() {
  const { projectId = "" } = useParams();
  const project = useProject(projectId);
  const apps = useApps();
  const databases = useProjectDatabases(projectId);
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
      <Page title="Project" crumbs={[toList]}>
        {project.error ? <FormAlert>{project.error.message}</FormAlert> : <Loading />}
      </Page>
    );
  }

  const p = project.data;
  const own = apps.data?.filter((a) => a.project_id === p.id);
  // A failed Databases list shows its error and leaves the canvas to the Apps.
  const dbs = databases.data ?? (databases.error ? [] : undefined);
  const empty = own?.length === 0 && dbs?.length === 0;
  return (
    <Page
      title={p.name}
      crumbs={[toList]}
      actions={
        <>
          {/* With nothing in the Project, Add is in the empty state instead. */}
          {!empty && <AddMenu projectId={p.id} />}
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
      {apps.error && !apps.data && <ErrorCard error={apps.error} />}
      {databases.error && <ErrorCard error={databases.error} />}
      {own && dbs && <AppCards apps={own} databases={dbs} projectId={p.id} />}
    </Page>
  );
}
