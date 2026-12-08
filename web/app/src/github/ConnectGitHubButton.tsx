import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { useGitHubManifest } from "@/api/github";
import { buttonClass, errorsFor, Field, FormAlert, inputClass } from "@/components/form";

/**
 * Connect GitHub: a dialog with an optional Organization field. The server
 * makes a GitHub App's manifest, and the browser posts it to GitHub in a
 * plain form, as GitHub's manifest flow wants; GitHub returns to
 * /github-connections/created. A native <dialog>, as in DeleteAppButton.
 */
export function ConnectGitHubButton() {
  const manifest = useGitHubManifest();
  const dialog = useRef<HTMLDialogElement>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const toGitHub = useRef<HTMLFormElement>(null);
  const [organization, setOrganization] = useState("");
  const titleId = useId();
  const offer = manifest.data;
  const { byField, other } = errorsFor(manifest.error, ["organization"] as const);

  // Once the manifest is in the hidden form, leave for GitHub.
  useEffect(() => {
    if (offer) toGitHub.current?.submit();
  }, [offer]);

  const open = () => {
    setOrganization("");
    manifest.reset();
    dialog.current?.showModal();
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (manifest.isPending) return;
    const org = organization.trim();
    manifest.mutate({
      ...(org ? { organization: org } : {}),
      dashboard_url: window.location.origin,
    });
  };

  return (
    <>
      <button ref={opener} type="button" onClick={open} className={buttonClass.primary}>
        Connect GitHub
      </button>
      <dialog
        ref={dialog}
        aria-labelledby={titleId}
        onClose={() => opener.current?.focus()}
        className="m-auto w-[min(32rem,calc(100vw-2rem))] rounded-lg border bg-card p-0 text-foreground shadow-lg backdrop:bg-black/40"
      >
        <form onSubmit={submit} className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Connect GitHub
          </h2>
          <p className="m-0 text-meta">
            GitHub creates a private GitHub App that can only read code and metadata. You then
            choose on GitHub which repos it can read.
          </p>
          {other && <FormAlert>{other}</FormAlert>}
          <Field
            label="Organization (optional)"
            hint="Leave empty to connect your own GitHub account."
            error={byField.organization}
          >
            {(c) => (
              <input
                {...c}
                name="organization"
                value={organization}
                onChange={(e) => setOrganization(e.target.value)}
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                className={inputClass}
              />
            )}
          </Field>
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
              disabled={manifest.isPending || !!offer}
              className={buttonClass.primary}
            >
              {manifest.isPending || offer ? "Going to GitHub…" : "Continue to GitHub"}
            </button>
          </div>
        </form>
      </dialog>
      {offer && (
        <form ref={toGitHub} method="post" action={offer.post_url} hidden>
          <input type="hidden" name="manifest" value={JSON.stringify(offer.manifest)} />
        </form>
      )}
    </>
  );
}
