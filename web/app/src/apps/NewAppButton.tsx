import { useEffect, useId, useRef, useState } from "react";
import { useNavigate } from "react-router";
import { useCreateApp } from "@/api/app-mutations";
import { AppForm, newApp } from "@/apps/AppForm";
import { buttonClass } from "@/components/form";

/**
 * The Project page's New App: a modal dialog holding the App form, for an
 * App in this Project. A created App opens on its own page. A native
 * <dialog>, like DeleteAppButton's, so no <style> is injected. The form
 * mounts only while the dialog is open, so it starts empty each time and
 * nothing it needs (GitHub Connections, repos) is fetched until then.
 */
export function NewAppButton({ projectId }: { projectId: string }) {
  const create = useCreateApp();
  const navigate = useNavigate();
  const dialog = useRef<HTMLDialogElement>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const titleId = useId();

  // After the form has mounted, so showModal focuses its first field.
  useEffect(() => {
    if (open) dialog.current?.showModal();
  }, [open]);

  const close = () => dialog.current?.close();

  return (
    <>
      <button
        ref={opener}
        type="button"
        onClick={() => {
          create.reset();
          setOpen(true);
        }}
        className={buttonClass.primary}
      >
        New App
      </button>
      <dialog
        ref={dialog}
        aria-labelledby={titleId}
        onClose={() => {
          setOpen(false);
          opener.current?.focus();
        }}
        className="m-auto max-h-[calc(100dvh-2rem)] w-[min(42rem,calc(100vw-2rem))] overflow-y-auto rounded-lg border bg-card p-0 text-foreground shadow-lg backdrop:bg-black/40"
      >
        {open && (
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
                  if (!dialog.current?.open) return;
                  close();
                  void navigate(`/apps/${encodeURIComponent(app.id)}`);
                })
              }
              error={create.error}
              pending={create.isPending}
            />
          </div>
        )}
      </dialog>
    </>
  );
}
