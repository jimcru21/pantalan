import { useId, useRef } from "react";
import { useRemoveGitHubConnection } from "@/api/github";
import type { GitHubConnection } from "@/api/generated/httpapi";
import { buttonClass, FormAlert } from "@/components/form";
import { cn } from "@/lib/utils";

/**
 * A Connection's Remove: a dialog with a fixed confirmation, allowed even
 * while Apps deploy through it. onRemoved runs once it is gone.
 */
export function RemoveConnectionButton({
  conn,
  onRemoved,
}: {
  conn: GitHubConnection;
  onRemoved: (conn: GitHubConnection) => void;
}) {
  const remove = useRemoveGitHubConnection();
  const dialog = useRef<HTMLDialogElement>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const titleId = useId();
  const descriptionId = useId();

  const open = () => {
    remove.reset();
    dialog.current?.showModal();
  };
  const confirm = () =>
    remove.mutate(conn.id, {
      onSuccess: () => {
        dialog.current?.close();
        onRemoved(conn);
      },
    });

  return (
    <>
      <button ref={opener} type="button" onClick={open} className={buttonClass.small}>
        Remove
      </button>
      <dialog
        ref={dialog}
        aria-labelledby={titleId}
        aria-describedby={descriptionId}
        onClose={() => opener.current?.focus()}
        className="m-auto w-[min(32rem,calc(100vw-2rem))] rounded-lg border bg-card p-0 text-foreground shadow-lg backdrop:bg-black/40"
      >
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Remove the GitHub Connection for {conn.account_name}?
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            Pantalan forgets this Connection's App and can no longer read {conn.account_name}'s
            private repos: Apps deploying from them fail their next Deployment. The App stays on
            GitHub until you delete it there.
          </p>
          {remove.error && (
            <FormAlert>Couldn't remove the Connection: {remove.error.message}</FormAlert>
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
              type="button"
              onClick={confirm}
              disabled={remove.isPending}
              className={cn(buttonClass.primary, "bg-destructive")}
            >
              {remove.isPending ? "Removing…" : "Remove Connection"}
            </button>
          </div>
        </div>
      </dialog>
    </>
  );
}
