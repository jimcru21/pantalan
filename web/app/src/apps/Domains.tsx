import { useRef, useState, type FormEvent } from "react";
import { ExternalLink } from "lucide-react";
import type { App } from "@/api/generated/httpapi";
import { useAddDomain, useRemoveDomain, useUpdateDomain } from "@/api/domains";
import { Alert, Panel } from "@/components/panel";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { cn } from "@/lib/utils";

/**
 * How an App is reached from outside: its oldest serving Domain as a
 * link, with "+N" for its other serving ones, or "Private" when it has
 * none. Links use http://, as the proxy serves only HTTP.
 */
export function DomainLink({
  app,
  className,
  icon = false,
}: {
  app: Pick<App, "domains">;
  className?: string;
  icon?: boolean;
}) {
  const [first, ...others] = app.domains.filter((d) => !d.redirect_to);
  if (!first) return <span className="text-muted-foreground">Private</span>;
  return (
    <span className="inline-flex min-w-0 items-baseline gap-1.5">
      <a
        href={`http://${first.hostname}`}
        target="_blank"
        rel="noreferrer"
        className={cn("inline-flex min-w-0 items-center gap-1", className)}
      >
        <span className="truncate">{first.hostname}</span>
        {icon && <ExternalLink aria-hidden className="size-3.5 shrink-0" />}
      </a>
      {others.length > 0 && (
        <span title={others.map((d) => d.hostname).join(", ")} className="text-muted-foreground">
          +{others.length}
        </span>
      )}
    </span>
  );
}

/**
 * An App's Domains, oldest first, each serving or redirecting to one of
 * the App's serving Domains, with Remove, and a form to add one. A change
 * takes effect at once. With no Domain, it says the App is private.
 */
export function DomainsPanel({ app }: { app: App }) {
  const add = useAddDomain(app.id);
  const update = useUpdateDomain(app.id);
  const remove = useRemoveDomain(app.id);
  const [hostname, setHostname] = useState("");
  const [redirectTo, setRedirectTo] = useState("");
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(add.error, ["hostname", "redirect_to"]);
  const serving = app.domains.filter((d) => !d.redirect_to).map((d) => d.hostname);

  function submit(event: FormEvent) {
    event.preventDefault();
    add.mutate(
      { hostname, ...(redirectTo && { redirect_to: redirectTo }) },
      {
        onSuccess: () => {
          setHostname("");
          setRedirectTo("");
        },
        onError: (err) => focusFieldOf(form.current, err),
      },
    );
  }

  return (
    <Panel title="Domains">
      {app.domains.length > 0 ? (
        <ul aria-label="Domains" className="m-0 list-none divide-y p-0">
          {app.domains.map((d) => (
            <li key={d.hostname} className="flex items-center justify-between gap-3 px-4 py-2.5">
              <a
                href={`http://${d.hostname}`}
                target="_blank"
                rel="noreferrer"
                className="min-w-0 truncate font-mono text-code"
              >
                {d.hostname}
              </a>
              <span className="flex shrink-0 items-center gap-2">
                <select
                  aria-label={`${d.hostname}: serve or redirect`}
                  value={d.redirect_to ?? ""}
                  disabled={update.isPending}
                  onChange={(e) =>
                    update.mutate({ hostname: d.hostname, redirect_to: e.target.value })
                  }
                  className={cn(inputClass, "w-auto py-1")}
                >
                  <option value="">Serves</option>
                  {serving
                    .filter((h) => h !== d.hostname)
                    .map((h) => (
                      <option key={h} value={h}>
                        Redirects to {h}
                      </option>
                    ))}
                </select>
                <button
                  type="button"
                  aria-label={`Remove ${d.hostname}`}
                  disabled={remove.isPending}
                  onClick={() => remove.mutate(d.hostname)}
                  className={buttonClass.small}
                >
                  Remove
                </button>
              </span>
            </li>
          ))}
        </ul>
      ) : (
        <p className="m-0 px-4 py-3 text-muted-foreground">
          No Domains, so the App is private: only Apps in its Project reach it, by its Internal name{" "}
          <span className="font-mono text-code text-foreground">{app.internal_name}</span>.
        </p>
      )}
      {update.error && <Alert>Couldn't change the Domain: {update.error.message}</Alert>}
      {remove.error && <Alert>Couldn't remove the Domain: {remove.error.message}</Alert>}
      <form ref={form} noValidate onSubmit={submit} className="grid gap-3 border-t px-4 py-3">
        {other && <FormAlert>{other}</FormAlert>}
        <Field
          label="Hostname"
          error={byField.hostname}
          hint={
            <>
              A bare hostname, such as shop.example.com. Point its DNS{" "}
              <span className="font-mono">A</span> record at this Node's IP address.
            </>
          }
        >
          {(c) => (
            <input
              {...c}
              name="hostname"
              value={hostname}
              onChange={(e) => setHostname(e.target.value)}
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
              className={`${inputClass} max-w-md font-mono`}
            />
          )}
        </Field>
        <Field
          label="Serve or redirect"
          error={byField.redirect_to}
          hint="A redirect answers with a 308 to the same path on a Domain that serves the App."
        >
          {(c) => (
            <select
              {...c}
              name="redirect_to"
              value={redirectTo}
              onChange={(e) => setRedirectTo(e.target.value)}
              className={`${inputClass} max-w-md`}
            >
              <option value="">Serve the App</option>
              {serving.map((h) => (
                <option key={h} value={h}>
                  Redirect to {h}
                </option>
              ))}
            </select>
          )}
        </Field>
        <div>
          <button type="submit" disabled={add.isPending} className={buttonClass.primary}>
            Add Domain
          </button>
        </div>
      </form>
    </Panel>
  );
}
