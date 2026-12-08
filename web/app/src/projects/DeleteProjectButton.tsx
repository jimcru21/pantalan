import { useId, useRef, type FormEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router";
import type { Project } from "@/api/generated/domain";
import { forgetProject, useDeleteProject } from "@/api/projects";
import { buttonClass, FormAlert } from "@/components/form";
import { cn } from "@/lib/utils";

/**
 * The Project page's Delete: a dialog to confirm. Success lands on the
 * Projects list. The API refuses a Project that still has Apps; the
 * refusal shows in the dialog, which stays open.
 */
export function DeleteProjectButton({ project }: { project: Project }) {
  const del = useDeleteProject(project.id);
  const client = useQueryClient();
  const navigate = useNavigate();
  const dialog = useRef<HTMLDialogElement>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const titleId = useId();
  const descriptionId = useId();

  const open = () => {
    del.reset();
    dialog.current?.showModal();
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (del.isPending) return;
    del.mutate(undefined, {
      onSuccess: () => {
        dialog.current?.close();
        void navigate("/projects", { replace: true });
        forgetProject(client, project.id);
      },
    });
  };

  return (
    <>
      <button ref={opener} type="button" onClick={open} className={buttonClass.secondary}>
        Delete
      </button>
      <dialog
        ref={dialog}
        aria-labelledby={titleId}
        aria-describedby={descriptionId}
        onClose={() => opener.current?.focus()}
        className="m-auto w-[min(28rem,calc(100vw-2rem))] rounded-lg border bg-card p-0 text-foreground shadow-lg backdrop:bg-black/40"
      >
        <form onSubmit={submit} className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Delete {project.name}?
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            Only a Project with no Apps can be deleted: delete its Apps first.
          </p>
          {del.error && (
            <FormAlert>
              Couldn't delete {project.name}: {del.error.message}
            </FormAlert>
          )}
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => dialog.current?.close()}
              className={buttonClass.secondary}
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={del.isPending}
              className={cn(buttonClass.primary, "bg-destructive")}
            >
              {del.isPending ? "Deleting…" : "Delete Project"}
            </button>
          </div>
        </form>
      </dialog>
    </>
  );
}
