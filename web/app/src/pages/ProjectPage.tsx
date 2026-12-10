import { useParams } from "react-router";
import { isNotFound, useApps } from "@/api/apps";
import { useProject, useRenameProject } from "@/api/projects";
import { FormAlert } from "@/components/form";
import { ErrorCard } from "@/components/panel";
import { Loading } from "@/components/spinner";
import { DeleteProjectButton } from "@/projects/DeleteProjectButton";
import { ProjectNameButton } from "@/projects/ProjectNameButton";
import { useAddDatabasePrototype } from "@/prototype/AddDatabasePrototype";
import { NotFoundPage, Page } from "@/shell/Page";

const toList = { to: "/projects", label: "Projects" };

/** One Project: its Apps, New App, Rename and Delete. */
export function ProjectPage() {
  const { projectId = "" } = useParams();
  const project = useProject(projectId);
  const apps = useApps();
  const rename = useRenameProject(projectId);
  const proto = useAddDatabasePrototype(projectId); // PROTOTYPE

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
  return (
    <Page
      title={p.name}
      crumbs={[toList]}
      actions={
        <>
          {proto.addButton}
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
      {own && proto.body(own)}
    </Page>
  );
}
