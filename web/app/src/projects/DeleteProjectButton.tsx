import type { FormEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router";
import type { Project } from "@/api/generated/domain";
import { forgetProject, useDeleteProject } from "@/api/projects";
import { Dialog } from "@/components/dialog";
import { Spinner } from "@/components/spinner";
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

  const submit = (event: FormEvent, close: () => void) => {
    event.preventDefault();
    if (del.isPending) return;
    del.mutate(undefined, {
      onSuccess: () => {
        close();
        void navigate("/projects", { replace: true });
        forgetProject(client, project.id);
      },
    });
  };

  return (
    <Dialog
      label="Delete"
      openerClass={buttonClass.secondary}
      width="sm"
      described
      onOpen={() => del.reset()}
    >
      {({ titleId, descriptionId, close }) => (
        <form onSubmit={(e) => submit(e, close)} className="grid gap-4 p-5">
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
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="submit"
              disabled={del.isPending}
              className={cn(buttonClass.primary, "bg-destructive")}
            >
              {del.isPending && <Spinner />}
              {del.isPending ? "Deleting…" : "Delete Project"}
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}
