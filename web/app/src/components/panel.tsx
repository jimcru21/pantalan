// The cards, tables and alerts the Dashboard's pages are built from.
import type { ReactNode } from "react";
import { arrive } from "@/components/spinner";
import { cn } from "@/lib/utils";

/** An error message inside a card. */
export function Alert({ children }: { children: ReactNode }) {
  return (
    <p
      role="alert"
      className="mx-4 my-3 rounded-sm bg-destructive-soft px-3 py-2.5 text-meta text-destructive"
    >
      {children}
    </p>
  );
}

/** A card with a titled header: a region named by its title; `id` makes it an anchor. */
export function Panel({
  id,
  title,
  action,
  children,
}: {
  id?: string;
  title: string;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section
      id={id}
      aria-label={title}
      className="min-w-0 overflow-x-auto rounded-md border bg-card shadow-card"
    >
      <div className="flex items-center justify-between gap-3 border-b px-4 py-3">
        <h2 className="m-0 text-sm font-semibold">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  );
}

/** Term and value pairs, e.g. an App's settings; `className` adds to or overrides its own. */
export function Facts({ facts, className }: { facts: [string, ReactNode][]; className?: string }) {
  return (
    <dl
      className={cn(
        "m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-6 gap-y-2 p-4",
        className,
      )}
    >
      {facts.map(([term, value]) => (
        <div key={term} className="contents">
          <dt className="text-muted-foreground">{term}</dt>
          <dd className="m-0 [overflow-wrap:anywhere]">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

export type Column = string | { label: string; num: true };

// Below sm, a `stack` table's rows become blocks whose cells wrap, the
// first on a line of its own; the head stays for screen readers only.
const stacked =
  "max-sm:block max-sm:[&_thead]:sr-only max-sm:[&_tbody]:block max-sm:[&_tr]:flex max-sm:[&_tr]:flex-wrap max-sm:[&_tr]:border-b max-sm:[&_tr]:border-hairline max-sm:[&_tr]:py-1.5 max-sm:[&_tr:last-child]:border-b-0 max-sm:[&_td]:border-b-0 max-sm:[&_td]:py-1 max-sm:[&_td]:whitespace-normal max-sm:[&_td]:min-w-0 max-sm:[&_td]:text-left max-sm:[&_td:first-child]:basis-full";

/**
 * A table in its own card, or `bare` inside one. `empty` is the one row a
 * table with no rows shows; `label` names the table. `stack` stacks
 * each row on a phone.
 */
export function Table({
  head,
  empty,
  bare,
  stack,
  label,
  children,
}: {
  head: Column[];
  empty?: ReactNode;
  bare?: boolean;
  stack?: boolean;
  label?: string;
  children: ReactNode;
}) {
  const table = (
    <table aria-label={label} className={cn("w-full border-collapse text-meta", stack && stacked)}>
      <thead>
        <tr>
          {head.map((col) => {
            const { label, num } = typeof col === "string" ? { label: col, num: false } : col;
            return (
              <th
                key={label}
                className={cn(
                  "border-b bg-secondary px-4 py-2 text-left text-xs font-semibold whitespace-nowrap text-muted-foreground",
                  num && "text-right",
                )}
              >
                {label}
              </th>
            );
          })}
        </tr>
      </thead>
      {/* Keyed, so rows taking the empty row's place (e.g. Loading) fade in. */}
      <tbody
        key={empty ? "empty" : "rows"}
        className={cn("[&>tr:last-child>td]:border-b-0", !empty && arrive)}
      >
        {empty ? (
          <tr>
            <Td colSpan={head.length} muted>
              {empty}
            </Td>
          </tr>
        ) : (
          children
        )}
      </tbody>
    </table>
  );
  if (bare) return table;
  return (
    <div className="min-w-0 overflow-x-auto rounded-md border bg-card shadow-card">{table}</div>
  );
}

export function Td({
  num,
  mono,
  bad,
  muted,
  colSpan,
  className,
  children,
}: {
  num?: boolean;
  mono?: boolean;
  bad?: boolean;
  muted?: boolean;
  colSpan?: number;
  /** Adds to or overrides its own classes. */
  className?: string;
  children?: ReactNode;
}) {
  return (
    <td
      colSpan={colSpan}
      className={cn(
        "border-b border-hairline px-4 py-2 text-left align-top whitespace-nowrap",
        num && "text-right tabular-nums",
        mono && "font-mono text-code",
        bad && "text-destructive",
        muted && "text-muted-foreground",
        className,
      )}
    >
      {children}
    </td>
  );
}
