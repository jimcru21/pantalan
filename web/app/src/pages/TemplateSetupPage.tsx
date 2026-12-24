import { useRef } from "react";
import { Link, useParams } from "react-router";
import { isNotFound } from "@/api/apps";
import {
  type TemplateSetup,
  TemplateSetupAbandoned,
  TemplateSetupBlocked,
  TemplateSetupComplete,
} from "@/api/generated/domain";
import { useProject } from "@/api/projects";
import { useChangeTemplateSetup, useTemplateSetup } from "@/api/template-setups";
import { Dialog } from "@/components/dialog";
import { buttonClass, FormAlert } from "@/components/form";
import { ReadError } from "@/components/read-error";
import { Loading, Spinner } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import { TemplateSetupBadge } from "@/projects/TemplateSetups";
import { NotFoundPage, Page } from "@/shell/Page";

export function TemplateSetupPage() {
  const { projectId = "", setupId = "" } = useParams();
  const project = useProject(projectId);
  const query = useTemplateSetup(projectId, setupId);
  const projectPath = `/projects/${encodeURIComponent(projectId)}`;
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
  const setup = query.data;
  return (
    <Page
      title={setup ? `Set up ${setup.app_name}` : undefined}
      loading="the Template Setup"
      crumbs={[
        { to: "/projects", label: "Projects" },
        { to: projectPath, label: project.data?.name ?? "Project" },
      ]}
      badge={
        setup && (
          <span role="status" aria-label="Template Setup status">
            <TemplateSetupBadge status={setup.status} large />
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
  const app = setup.app_id && `/apps/${encodeURIComponent(setup.app_id)}`;
  const deployment =
    app && setup.deployment_id && `${app}/deployments/${encodeURIComponent(setup.deployment_id)}`;
  const volume = <code className="font-mono text-code">{setup.volume_path}</code>;
  const missing = setup.status === TemplateSetupAbandoned ? "Not created" : "Not yet created";
  return (
    <section aria-labelledby="setup-resources" className="grid max-w-2xl gap-3">
      <h2 id="setup-resources" className="m-0 text-sm font-semibold">
        Resources
      </h2>
      <dl className="m-0 divide-y rounded-md border bg-card [&>div]:grid [&>div]:grid-cols-[7rem_minmax(0,1fr)] [&>div]:gap-3 [&>div]:px-4 [&>div]:py-3 [&_dd]:m-0 [&_dd]:wrap-anywhere [&_dt]:text-muted-foreground">
        <div>
          <dt>App</dt>
          <dd>{app ? <Link to={app}>{setup.app_name}</Link> : missing}</dd>
        </div>
        <div>
          <dt>Volume</dt>
          <dd>{app && setup.volume_id ? <Link to={`${app}/volumes`}>{volume}</Link> : missing}</dd>
        </div>
        <div>
          <dt>First Deployment</dt>
          <dd>{deployment ? <Link to={deployment}>View first Deployment</Link> : "Not queued"}</dd>
        </div>
      </dl>
      {setup.status === TemplateSetupComplete && (
        <p className="m-0 text-meta text-muted-foreground">
          Setup is complete. Check the Deployment for its result and logs.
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
                  <h2 id={titleId} className="m-0 text-base font-semibold">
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
