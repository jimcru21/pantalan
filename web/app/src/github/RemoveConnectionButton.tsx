import { useRemoveGitHubConnection } from "@/api/github";
import type { GitHubConnection } from "@/api/generated/httpapi";
import { Dialog } from "@/components/dialog";
import { Spinner } from "@/components/spinner";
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
  const confirm = (close: () => void) =>
    remove.mutate(conn.id, {
      onSuccess: () => {
        close();
        onRemoved(conn);
      },
    });

  return (
    <Dialog
      label="Remove"
      openerClass={buttonClass.dangerSmall}
      width="md"
      described
      onOpen={() => remove.reset()}
    >
      {({ titleId, descriptionId, close }) => (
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
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              onClick={() => confirm(close)}
              disabled={remove.isPending}
              className={cn(buttonClass.primary, "bg-destructive")}
            >
              {remove.isPending && <Spinner />}
              {remove.isPending ? "Removing…" : "Remove Connection"}
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}
