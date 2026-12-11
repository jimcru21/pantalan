import { useUpdateApp } from "@/api/app-mutations";
import { useDeploy } from "@/api/deployments";
import type { App } from "@/api/generated/domain";
import { AppForm, valuesOf } from "@/apps/AppForm";
import { Dialog } from "@/components/dialog";
import { buttonClass } from "@/components/form";

/**
 * The App page's Edit: a modal dialog holding the App form, starting from
 * the App's settings. It mounts only while open, so each opening starts
 * from what the App has now. Saving starts no Deployment: the settings
 * take effect on the next one, but a new Project or name applies to the
 * live one at once. Domains have their own tab.
 *
 * With `fix`, it is the way out of a failed Deployment: it opens as
 * `fix.label`, says what failed, and Save deploys too.
 */
export function EditAppButton({
  app,
  fix,
}: {
  app: App;
  fix?: { label: string; failure: string };
}) {
  const update = useUpdateApp(app.id);
  const deploy = useDeploy(app.id);

  return (
    <Dialog
      label={fix?.label ?? "Edit"}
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
            submitLabel={fix ? "Save and deploy" : "Save"}
            onCancel={close}
            note={
              fix
                ? `The newest Deployment failed: ${fix.failure} Saving starts a new Deployment.`
                : "Changes take effect on the next Deployment, but a new Project or name applies to the live one at once. Saving doesn't deploy."
            }
            onSubmit={(settings) =>
              update
                .mutateAsync(settings)
                .then(() => fix && deploy.mutateAsync({}))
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
