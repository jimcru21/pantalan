import type { ComponentProps, ReactNode } from "react";
import { ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { cn } from "@/lib/utils";

/**
 * One setting on the Settings page: its title and what it does on the left,
 * a card with what is set now and how to change it on the right. They stack
 * when the settings column is narrow. `id` makes it an anchor, e.g. /settings#upgrades. `learn`
 * links where it is explained; `api` names its path in the API, for
 * scripts with the Admin Token.
 */
export function SettingsSection({
  id,
  title,
  description,
  learn,
  api,
  focusHeading,
  children,
}: {
  id: string;
  title: string;
  description: ReactNode;
  learn?: { href: string; label: string };
  api?: string;
  focusHeading?: boolean;
  children: ReactNode;
}) {
  return (
    <section
      id={id}
      aria-labelledby={`${id}-title`}
      className={cn(
        "grid scroll-mt-6 grid-cols-[minmax(0,1fr)] gap-y-3 py-6 first:pt-0 last:pb-0 @min-[44rem]/settings:grid-cols-[minmax(0,1fr)_minmax(0,2.5fr)] @min-[44rem]/settings:gap-x-6",
        focusHeading && "scroll-mt-[calc(var(--top-bar-height)+var(--shell-inset)+1rem)]",
      )}
    >
      <div className="grid max-w-prose content-start gap-1.5 wrap-anywhere">
        <h2
          id={`${id}-title`}
          className="m-0 text-sm font-semibold"
          tabIndex={focusHeading ? -1 : undefined}
          data-anchor-focus={focusHeading || undefined}
        >
          {title}
        </h2>
        <div className="grid gap-2 text-meta text-muted-foreground [&_p]:m-0">
          {description}
          {learn && (
            <p>
              <a href={learn.href} target="_blank" rel="noreferrer">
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
      <div className="@container min-w-0 self-start rounded-md border bg-card">{children}</div>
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
    <div className="px-4 py-3">
      {query.error ? <ReadError query={query} what={what} /> : <Loading what={what} />}
    </div>
  );
}
