import { useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Link } from "react-router";
import { request } from "@/api/client";
import type { App } from "@/api/generated/httpapi";
import { appPaths } from "@/api/paths";
import { Modal } from "@/components/dialog";
import { buttonClass, FormAlert } from "@/components/form";

// A polled App can be out of date when the Admin deploys from another tab.
export function useVolumeDeletionGuard(appId: string) {
  const check = useMutation({
    mutationFn: async () => {
      const app = await request<App>(appPaths.app(appId));
      return app.volumes.filter((v) => v.removed).map((v) => v.path);
    },
  });
  const [prompt, setPrompt] = useState<{
    paths: string[];
    resolve: (confirmed: boolean) => void;
  } | null>(null);
  const cancel = useRef<HTMLButtonElement>(null);

  function confirm() {
    const { promise, resolve } = Promise.withResolvers<boolean>();
    check.mutate(undefined, {
      onSuccess: (paths) => {
        if (paths.length) setPrompt({ paths, resolve });
        else resolve(true);
      },
      onError: () => resolve(false),
    });
    return promise;
  }

  return {
    confirm,
    checking: check.isPending,
    notice: (
      <>
        {check.error && (
          <FormAlert>Couldn't check for pending Volume deletions: {check.error.message}</FormAlert>
        )}
        <Modal
          open={prompt !== null}
          onClose={() => {
            prompt?.resolve(false);
            setPrompt(null);
          }}
          width="lg"
          described
          lazy
          initialFocus={cancel}
        >
          {({ titleId, descriptionId, close }) => (
            <div className="grid gap-4 p-5">
              <h2 id={titleId} className="m-0 text-base font-semibold">
                Deploy and delete Volume files?
              </h2>
              <p id={descriptionId} className="m-0 text-meta">
                Once the new Deployment goes live, files in these Volumes will be permanently
                deleted. To keep them, undo the removals in Volumes before deploying.
              </p>
              <ul className="m-0 grid max-h-48 gap-1 overflow-y-auto pl-5 text-meta">
                {prompt?.paths.map((path) => (
                  <li key={path}>
                    <code className="font-mono text-code [overflow-wrap:anywhere]">{path}</code>
                  </li>
                ))}
              </ul>
              <div className="flex flex-wrap justify-end gap-2">
                <Link
                  to={`/apps/${encodeURIComponent(appId)}/volumes`}
                  onClick={close}
                  className={buttonClass.secondary}
                >
                  Review Volumes
                </Link>
                <button
                  ref={cancel}
                  type="button"
                  className={buttonClass.secondary}
                  onClick={close}
                >
                  Cancel
                </button>
                <button
                  type="button"
                  className={buttonClass.dangerConfirm}
                  onClick={() => {
                    prompt?.resolve(true);
                    close();
                  }}
                >
                  Deploy and delete files
                </button>
              </div>
            </div>
          )}
        </Modal>
      </>
    ),
  };
}
