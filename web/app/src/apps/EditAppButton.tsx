import { useUpdateApp } from "@/api/app-mutations";
import { useDeploy } from "@/api/deployments";
import type { App } from "@/api/generated/domain";
import { valuesOf } from "@/apps/AppFields";
import { AppForm } from "@/apps/AppForm";
import { useVolumeDeletionGuard } from "@/apps/useVolumeDeletionGuard";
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
  return (
    <Dialog label={fix.label} openerClass={buttonClass.small} width="lg" lazy>
      {({ titleId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Edit {app.name}
          </h2>
          <RecoveryForm app={app} failure={fix.failure} close={close} />
        </div>
      )}
    </Dialog>
  );
}

function RecoveryForm({ app, failure, close }: { app: App; failure: string; close: () => void }) {
  const update = useUpdateApp(app.id);
  const deploy = useDeploy(app.id);
  const guard = useVolumeDeletionGuard(app.id);

  return (
    <>
      {guard.notice}
      <AppForm
        bare
        movable
        hasServingDomain={app.domains.some((d) => !d.redirect_to)}
        initial={valuesOf(app)}
        submitLabel="Save and deploy"
        onCancel={close}
        note={`The newest Deployment failed: ${failure} Saving starts a new Deployment.`}
        onSubmit={async (settings) => {
          if (!(await guard.confirm())) return;
          await update.mutateAsync(settings);
          await deploy.mutateAsync({});
          close();
        }}
        error={update.error ?? deploy.error}
        pending={guard.checking || update.isPending || deploy.isPending}
      />
    </>
  );
}
