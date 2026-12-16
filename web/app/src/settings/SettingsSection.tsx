import type { ComponentProps, ReactNode } from "react";
import { ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";

/**
 * One setting on the Settings page: its title and what it does on the left,
 * a card with what is set now and how to change it on the right. They stack
 * below lg. `id` makes it an anchor, e.g. /settings#upgrades. `learn`
 * links where it is explained; `api` names its path in the API, for
 * scripts with the Admin Token.
 */
export function SettingsSection({
  id,
  title,
  description,
  learn,
  api,
  children,
}: {
  id: string;
  title: string;
  description: ReactNode;
  learn?: { href: string; label: string };
  api?: string;
  children: ReactNode;
}) {
  return (
    <section
      id={id}
      aria-labelledby={`${id}-title`}
      className="grid scroll-mt-6 gap-x-10 gap-y-3 py-6 first:pt-0 last:pb-0 lg:grid-cols-[minmax(0,16rem)_minmax(0,42rem)]"
    >
      <div className="grid content-start gap-1.5">
        <h2 id={`${id}-title`} className="m-0 text-sm font-semibold">
          {title}
        </h2>
        <div className="grid gap-2 text-meta text-muted-foreground [&_p]:m-0">
          {description}
          {learn && (
            <p>
              <a href={learn.href} target="_blank" rel="noreferrer" className="text-primary">
                {learn.label}
              </a>
            </p>
          )}
          {api && (
            <p>
              API: <span className="font-mono text-code">{api}</span>
            </p>
          )}
        </div>
      </div>
      <div className="min-w-0 self-start rounded-md border bg-card shadow-card">{children}</div>
    </section>
  );
}

/**
 * A section's card before its setting has been read: Reading…, or why it
 * can't be, never an empty form that reads as "nothing set".
 */
export function Reading({
  query,
  what,
}: {
  query: ComponentProps<typeof ReadError>["query"];
  what: string;
}) {
  return (
    <div className="p-3">
      {query.error ? <ReadError query={query} what={what} /> : <Loading what={what} />}
    </div>
  );
}
