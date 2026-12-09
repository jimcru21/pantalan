import { useNavigate } from "react-router";
import { useCreateApp } from "@/api/app-mutations";
import { AppForm, newApp } from "@/apps/AppForm";
import { Dialog } from "@/components/dialog";
import { buttonClass } from "@/components/form";

/**
 * The Project page's New App: a modal dialog holding the App form, for an
 * App in this Project. A created App opens on its own page. The form
 * mounts only while the dialog is open, so it starts empty each time and
 * nothing it needs (GitHub Connections, repos) is fetched until then.
 */
export function NewAppButton({ projectId }: { projectId: string }) {
  const create = useCreateApp();
  const navigate = useNavigate();

  return (
    <Dialog
      label="New App"
      openerClass={buttonClass.primary}
      width="lg"
      lazy
      onOpen={() => create.reset()}
    >
      {({ titleId, close, isOpen }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            New App
          </h2>
          <AppForm
            bare
            initial={{ ...newApp, project_id: projectId }}
            submitLabel="Create App"
            onCancel={close}
            onSubmit={(settings) =>
              create.mutateAsync(settings).then((app) => {
                // Closed while creating: the Admin backed out, so stay; the App shows in the list.
                if (!isOpen()) return;
                close();
                void navigate(`/apps/${encodeURIComponent(app.id)}`);
              })
            }
            error={create.error}
            pending={create.isPending}
          />
        </div>
      )}
    </Dialog>
  );
}
