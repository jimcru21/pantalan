import { useEffect, useRef } from "react";
import { Link, useParams } from "react-router";
import { isNotFound } from "@/api/apps";
import { useDeployment } from "@/api/deployments";
import { DeploymentStatus } from "@/apps/DeploymentStatus";
import {
  type TemplateSetup,
  TemplateSetupAbandoned,
  TemplateSetupBlocked,
  TemplateSetupComplete,
  TemplateSetupPending,
} from "@/api/generated/domain";
import { useProject } from "@/api/projects";
import {
  forgetTemplateAttempt,
  useChangeTemplateSetup,
  useTemplateSetup,
} from "@/api/template-setups";
import { Dialog } from "@/components/dialog";
import { buttonClass, FormAlert } from "@/components/form";
import { ReadError } from "@/components/read-error";
import { Loading, Spinner } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import { TemplateSetupBadge, templateSetupLabel } from "@/projects/TemplateSetups";
import { TemplateDomainStatus } from "@/projects/TemplateDomainStatus";
import { NotFoundPage, Page } from "@/shell/Page";

export function TemplateSetupPage() {
  const { projectId = "", setupId = "" } = useParams();
  const project = useProject(projectId);
  const query = useTemplateSetup(projectId, setupId);
  const projectPath = `/projects/${encodeURIComponent(projectId)}`;
  const setup = query.data;
  const slug = setup?.identity.slug;
  useEffect(() => {
    if (slug) forgetTemplateAttempt(projectId, slug, setupId);
  }, [projectId, setupId, slug]);
  if (isNotFound(query.error)) {
    return (
      <NotFoundPage
        title="Template Setup not found"
        back={{ to: projectPath, label: "Back to Project" }}
      >
        This Setup isn’t in the Project. Check the Project’s Template Setups.
      </NotFoundPage>
    );
  }
  return (
    <Page
      title={setup ? `Set up ${templateSetupLabel(setup)}` : undefined}
      loading="the Template Setup"
      crumbs={[
        { to: "/projects", label: "Projects" },
        { to: projectPath, label: project.data?.name ?? "Project" },
      ]}
      badge={
        setup && (
          <span role="status" aria-label="Template Setup status">
            <TemplateSetupBadge setup={setup} large />
          </span>
        )
      }
      meta={
        setup && (
          <p className="m-0 text-meta text-muted-foreground">
            {setup.template_name} · Revision {setup.identity.revision}
          </p>
        )
      }
    >
      <ReadError query={query} what="the Template Setup" />
      {setup ? (
        <SetupProgress key={setup.id} setup={setup} />
      ) : (
        !query.error && <Loading what="the Template Setup" />
      )}
    </Page>
  );
}

function SetupProgress({ setup }: { setup: TemplateSetup }) {
  const resume = useChangeTemplateSetup(setup.project_id, setup.id, "resume");
  const abandon = useChangeTemplateSetup(setup.project_id, setup.id, "abandon");
  const cancel = useRef<HTMLButtonElement>(null);
  const missing = setup.status === TemplateSetupAbandoned ? "Not created" : "Not yet created";
  const multiple = setup.apps.length > 1;
  return (
    <section aria-labelledby="setup-resources" className="grid max-w-2xl gap-3">
      <h2 id="setup-resources" className="m-0 text-sm font-semibold">
        Resources
      </h2>
      {setup.status === TemplateSetupPending && !!setup.databases?.length && (
        <p className="m-0 text-meta text-muted-foreground">
          Setup waits for every Database to run before queuing the first Deployments.
        </p>
      )}
      <ul className="m-0 list-none divide-y rounded-md border bg-card p-0">
        {setup.databases?.map((database) => (
          <li key={database.key} className="grid gap-1 p-4">
            <h3 className="m-0 font-semibold wrap-anywhere">
              {database.id ? (
                <Link to={`/databases/${encodeURIComponent(database.id)}`}>{database.name}</Link>
              ) : (
                database.name
              )}
            </h3>
            <p className="m-0 text-meta text-muted-foreground">
              Database{!database.id && ` · ${missing}`}
            </p>
          </li>
        ))}
        {setup.apps.map((app) => {
          const appPath = app.id && `/apps/${encodeURIComponent(app.id)}`;
          return (
            <li key={app.key} className="grid gap-2 p-4">
              <h3 className="m-0 font-semibold wrap-anywhere">
                {appPath ? <Link to={appPath}>{app.name}</Link> : app.name}
              </h3>
              {!appPath && <p className="m-0 text-meta text-muted-foreground">{missing}</p>}
              <dl className="m-0 grid gap-2 text-meta [&>div]:grid [&>div]:grid-cols-[7rem_minmax(0,1fr)] [&>div]:gap-3 [&_dd]:m-0 [&_dd]:wrap-anywhere [&_dt]:text-muted-foreground">
                {app.volumes.map((volume) => {
                  const path = <code className="font-mono text-code">{volume.path}</code>;
                  return (
                    <div key={volume.path}>
                      <dt>Volume</dt>
                      <dd>
                        {appPath && volume.id ? (
                          <Link to={`${appPath}/volumes`}>{path}</Link>
                        ) : (
                          <>
                            {path} · {missing}
                          </>
                        )}
                      </dd>
                    </div>
                  );
                })}
                <div>
                  <dt>First Deployment</dt>
                  <dd>
                    {app.id && app.deployment_id ? (
                      <FirstDeployment
                        appId={app.id}
                        deploymentId={app.deployment_id}
                        label={multiple ? `View first Deployment for ${app.name}` : undefined}
                      />
                    ) : (
                      "Not queued"
                    )}
                  </dd>
                </div>
                <TemplateDomainStatus app={app} status={setup.status} />
              </dl>
            </li>
          );
        })}
      </ul>
      {setup.status === TemplateSetupComplete && (
        <p className="m-0 text-meta text-muted-foreground">
          Setup is complete. Open an App’s Deployment to see its result and logs.
        </p>
      )}
      {setup.status === TemplateSetupAbandoned && (
        <p className="m-0 text-meta text-muted-foreground">
          No more setup work will run. Resources already created are unchanged.
        </p>
      )}
      {setup.status === TemplateSetupBlocked && (
        <>
          <FormAlert>{setup.blocker}</FormAlert>
          {resume.error && <FormAlert>{resume.error.message}</FormAlert>}
          <div className="flex flex-wrap gap-2">
            <Button
              disabled={resume.isPending || abandon.isPending}
              onClick={() => resume.mutate()}
            >
              {resume.isPending && <Spinner />}
              {resume.isPending ? "Resuming…" : "Resume Setup"}
            </Button>
            <Dialog
              label="Abandon"
              openerClass={buttonClass.danger}
              openerDisabled={resume.isPending || abandon.isPending}
              width="sm"
              described
              initialFocus={cancel}
              onOpen={() => abandon.reset()}
            >
              {({ titleId, descriptionId, close }) => (
                <form
                  className="grid gap-4 p-5"
                  onSubmit={(event) => {
                    event.preventDefault();
                    if (!abandon.isPending) abandon.mutate(undefined, { onSuccess: close });
                  }}
                >
                  <h2 id={titleId} className="m-0 text-sm font-semibold">
                    Abandon this Template Setup?
                  </h2>
                  <p id={descriptionId} className="m-0 text-meta">
                    Setup will not resume. Any resources already created will stay in the Project.
                  </p>
                  {abandon.error && <FormAlert>{abandon.error.message}</FormAlert>}
                  <div className="flex flex-wrap justify-end gap-2">
                    <Button type="button" variant="secondary" ref={cancel} onClick={close}>
                      Cancel
                    </Button>
                    <Button
                      type="submit"
                      variant="dangerConfirm"
                      disabled={abandon.isPending}
                      data-agent-confirm="Stops setup permanently and keeps its resources."
                    >
                      {abandon.isPending ? "Abandoning…" : "Abandon Setup"}
                    </Button>
                  </div>
                </form>
              )}
            </Dialog>
          </div>
        </>
      )}
    </section>
  );
}

function FirstDeployment({
  appId,
  deploymentId,
  label,
}: {
  appId: string;
  deploymentId: string;
  label?: string;
}) {
  const deployment = useDeployment(appId, deploymentId);
  const to = `/apps/${encodeURIComponent(appId)}/deployments/${encodeURIComponent(deploymentId)}`;
  return (
    <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
      {deployment.isError ? (
        <span className="text-muted-foreground">
          {isNotFound(deployment.error) ? "Removed" : "Status unavailable"}
        </span>
      ) : deployment.data ? (
        <DeploymentStatus status={deployment.data.status} />
      ) : (
        <span className="text-muted-foreground">Reading status…</span>
      )}
      {!isNotFound(deployment.error) && (
        <Link to={to} aria-label={label}>
          View first Deployment
        </Link>
      )}
    </span>
  );
}
