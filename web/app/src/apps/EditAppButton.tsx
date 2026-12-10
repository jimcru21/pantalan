import { useUpdateApp } from "@/api/app-mutations";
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
 */
export function EditAppButton({ app }: { app: App }) {
  const update = useUpdateApp(app.id);

  return (
    <Dialog
      label="Edit"
      openerClass={buttonClass.small}
      width="lg"
      lazy
      onOpen={() => update.reset()}
    >
      {({ titleId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Edit {app.name}
          </h2>
          <AppForm
            bare
            movable
            limits
            initial={valuesOf(app)}
            submitLabel="Save"
            onCancel={close}
            note="Changes take effect on the next Deployment, but a new Project or name applies to the live one at once. Saving doesn't deploy."
            onSubmit={(settings) => update.mutateAsync(settings).then(() => close())}
            error={update.error}
            pending={update.isPending}
          />
        </div>
      )}
    </Dialog>
  );
}
