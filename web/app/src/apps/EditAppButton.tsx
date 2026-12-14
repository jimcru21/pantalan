import { useUpdateApp } from "@/api/app-mutations";
import { useDeploy } from "@/api/deployments";
import type { App } from "@/api/generated/domain";
import { valuesOf } from "@/apps/AppFields";
import { AppForm } from "@/apps/AppForm";
import { Dialog } from "@/components/dialog";
import { buttonClass } from "@/components/form";

/**
 * The way out of a failed Deployment: a modal dialog holding the App form,
 * starting from the App's settings, that opens as `fix.label`, says what
 * failed, and whose Save saves, then deploys. It mounts only while open,
 * so each opening starts from what the App has now. Settings are otherwise
 * edited in place on the App's Settings tab.
 */
export function EditAppButton({ app, fix }: { app: App; fix: { label: string; failure: string } }) {
  const update = useUpdateApp(app.id);
  const deploy = useDeploy(app.id);

  return (
    <Dialog
      label={fix.label}
      openerClass={buttonClass.small}
      width="lg"
      lazy
      onOpen={() => {
        update.reset();
        deploy.reset();
      }}
    >
      {({ titleId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Edit {app.name}
          </h2>
          <AppForm
            bare
            movable
            initial={valuesOf(app)}
            submitLabel="Save and deploy"
            onCancel={close}
            note={`The newest Deployment failed: ${fix.failure} Saving starts a new Deployment.`}
            onSubmit={(settings) =>
              update
                .mutateAsync(settings)
                .then(() => deploy.mutateAsync({}))
                .then(() => close())
            }
            error={update.error ?? deploy.error}
            pending={update.isPending || deploy.isPending}
          />
        </div>
      )}
    </Dialog>
  );
}
