import { Link, useParams } from "react-router";
import { EngineMariaDB, FirstNodeID } from "@/api/generated/domain";
import { useNodes } from "@/api/nodes";
import { isNotFound, useApps } from "@/api/apps";
import { useProjectDatabases } from "@/api/databases";
import { useProject, useSaveProjectSettings } from "@/api/projects";
import { AppCards } from "@/apps/AppCards";
import { ReadError } from "@/components/read-error";
import { Arrive, Loading } from "@/components/spinner";
import { AddMenu } from "@/projects/AddMenu";
import { DeleteProjectButton } from "@/projects/DeleteProjectButton";
import { NameButton } from "@/components/name-button";
import { UploadLimitButton } from "@/projects/UploadLimitButton";
import { NotFoundPage, Page } from "@/shell/Page";

const toList = { to: "/projects", label: "Projects" };

/** One Project: its Apps and Databases, Add, Rename, its Upload limit and Delete. */
export function ProjectPage() {
  const { projectId = "" } = useParams();
  const project = useProject(projectId);
  const apps = useApps();
  const databases = useProjectDatabases(projectId);
  const settings = useSaveProjectSettings(projectId);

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
      <Page loading="the Project" crumbs={[toList]}>
        {project.error ? (
          <ReadError query={project} what="the Project" />
        ) : (
          <Loading what="the Project" />
        )}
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
      meta={<AppNode nodeId={p.node_id} />}
      actions={
        <>
          {/* With nothing in the Project, Add is in the empty state instead. */}
          {!empty && <AddMenu projectId={p.id} />}
          <NameButton
            key={p.name}
            label="Rename"
            title={`Rename ${p.name}`}
            submitLabel="Rename"
            initial={p.name}
            save={{
              ...settings,
              mutate: (name, opts) =>
                settings.mutate({ name, upload_limit_mb: p.upload_limit_mb }, opts),
            }}
          />
          {/* The Upload limit is phpMyAdmin's, so only a MariaDB Database makes it matter. */}
          {dbs?.some((d) => d.engine === EngineMariaDB) && <UploadLimitButton project={p} />}
          <DeleteProjectButton project={p} />
        </>
      }
    >
      {apps.error ? (
        <ReadError query={apps} what="the Apps" every="5 s" />
      ) : (
        <ReadError query={databases} what="the Databases" every="5 s" />
      )}
      {/* The Apps as soon as they're known; the Databases, and the Apps' Links to them, join them as they load. */}
      {own && (dbs || own.length > 0) ? (
        <Arrive>
          <AppCards
            apps={dbs ? own : own.map((a) => ({ ...a, links: [] }))}
            databases={dbs ?? []}
            projectId={p.id}
          />
        </Arrive>
      ) : (
        !apps.error && <Loading what="Apps and Databases" />
      )}
    </Page>
  );
}

/** The App Node a Project runs on, by its Node name, linking to its page. */
function AppNode({ nodeId }: { nodeId: string }) {
  const node = useNodes().data?.find((n) => n.id === nodeId);
  return (
    <dl className="m-0 flex items-center gap-1.5 text-meta text-muted-foreground">
      <dt>App Node</dt>
      <dd className="m-0 font-mono text-code text-foreground">
        {node ? (
          // The Overview is the first Node's page.
          <Link to={node.id === FirstNodeID ? "/" : `/nodes/${encodeURIComponent(node.id)}`}>
            {node.name}
          </Link>
        ) : (
          "…"
        )}
      </dd>
    </dl>
  );
}
